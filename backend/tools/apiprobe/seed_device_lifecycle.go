// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"fmt"
	"io"
)

// seedDeviceLifecycle writes rows that tablesweep checks directly. The throwaway
// device and the certificate device are private to this seed, so verify and the
// read sweep keep using the devices recorded by the entity loop.
func seedDeviceLifecycle(ctx context.Context, q querier, url string, base *baseline, deployed deployedAreas, st *state, w io.Writer) error {
	const area = "device-management"
	if !deployed.has(area) {
		return nil
	}

	tombstone, reset := true, true
	if base != nil {
		schema := base.schemas[area]
		// Older releases already serve deleteDevice. The quarantine query marks
		// the releases where deleting a device leaves a tombstone.
		tombstone = rootFieldTakes(schema, "query", "deviceTokenQuarantine", "token") &&
			rootFieldTakes(schema, "mutation", "deleteDevice", "token")
		reset = rootFieldTakes(schema, "mutation", "resetDeviceCertificates", "deviceToken")
	}

	if tombstone {
		if err := seedDeviceTokenTombstone(ctx, q, url, st); err != nil {
			return err
		}
		fmt.Fprintln(w, "  seeded  device-token-tombstone")
	} else {
		fmt.Fprintln(w, "  skipped device-token-tombstone: the baseline needs both deleteDevice and deviceTokenQuarantine")
	}

	if reset {
		if err := seedDeviceCertificateReset(ctx, q, url, st); err != nil {
			return err
		}
		fmt.Fprintln(w, "  seeded  device-certificate-reset")
	} else {
		fmt.Fprintln(w, "  skipped device-certificate-reset: the baseline does not serve resetDeviceCertificates")
	}

	if base == nil || rootFieldTakes(base.schemas[area], "mutation", "seedDeviceEsim", "request") {
		const doc = `mutation($req:DeviceESIMSeedRequest!){seedDeviceEsim(request:$req)}`
		var out struct {
			Stored bool `json:"seedDeviceEsim"`
		}
		req := map[string]any{"deviceToken": st.tokens["device"], "iccid": "8947010000123456784"}
		if err := q.Query(ctx, url, doc, map[string]any{"req": req}, &out); err != nil {
			return failWith(exitRefused, "seed eSIM inventory: %w", err)
		}
		if !out.Stored {
			return failWith(exitMissing, "seedDeviceEsim returned false")
		}
		fmt.Fprintln(w, "  seeded  device-esim")
	} else {
		fmt.Fprintln(w, "  skipped device-esim: the baseline does not serve seedDeviceEsim")
	}
	return nil
}

func seedDeviceTokenTombstone(ctx context.Context, q querier, url string, st *state) error {
	token := st.tok("deleted-device")
	created, err := createLifecycleDevice(ctx, q, url, map[string]any{
		"token": token, "deviceTypeToken": st.tokens["deviceType"],
	})
	if err != nil {
		return err
	}
	if created != token {
		return failWith(exitShape, "create throwaway device returned %q, expected %q", created, token)
	}

	var out struct {
		Deleted bool `json:"deleteDevice"`
	}
	if err := q.Query(ctx, url, bcDeleteDeviceDoc, map[string]any{"token": token}, &out); err != nil {
		return failWith(exitRefused, "delete throwaway device %q: %w", token, err)
	}
	if !out.Deleted {
		return failWith(exitMissing, "delete throwaway device %q returned false", token)
	}
	return nil
}

func seedDeviceCertificateReset(ctx context.Context, q querier, url string, st *state) error {
	const createProfile = `mutation($req:ProvisioningProfileCreateRequest!){createProvisioningProfile(request:$req){profile{token}}}`
	profileToken := st.tok("certificate-reset-profile")
	var profile struct {
		Created struct {
			Profile struct{ Token string }
		} `json:"createProvisioningProfile"`
	}
	if err := q.Query(ctx, url, createProfile, map[string]any{"req": map[string]any{
		"token":            profileToken,
		"provisionKey":     "apiprobe-certificate-reset-" + st.tenant,
		"deviceTypeToken":  st.tokens["deviceType"],
		"strategy":         "CHECK_PRE_PROVISIONED",
		"credentialType":   "X509_CERTIFICATE",
		"enabled":          false,
		"trustAnchorToken": st.tok("device-trust-anchor"),
	}}, &profile); err != nil {
		return failWith(exitRefused, "create certificate reset provisioning profile: %w", err)
	}
	if profile.Created.Profile.Token != profileToken {
		return failWith(exitShape, "create certificate reset provisioning profile returned token %q", profile.Created.Profile.Token)
	}

	// The server derives an earmarked certificate device's token from the
	// external ID. The reset writes its row even when there are zero pins.
	token, err := createLifecycleDevice(ctx, q, url, map[string]any{
		"token":                    "",
		"externalId":               st.tok("certificate-reset-device"),
		"deviceTypeToken":          st.tokens["deviceType"],
		"provisioningProfileToken": profileToken,
	})
	if err != nil {
		return err
	}
	const resetCertificates = `mutation($deviceToken:String!){resetDeviceCertificates(deviceToken:$deviceToken)}`
	var out struct {
		Removed *int `json:"resetDeviceCertificates"`
	}
	if err := q.Query(ctx, url, resetCertificates, map[string]any{"deviceToken": token}, &out); err != nil {
		return failWith(exitRefused, "reset certificates on %q: %w", token, err)
	}
	if out.Removed == nil {
		return failWith(exitShape, "reset certificates on %q returned no count", token)
	}
	return nil
}

func createLifecycleDevice(ctx context.Context, q querier, url string, request map[string]any) (string, error) {
	const doc = `mutation($req:DeviceCreateRequest!){createDevice(request:$req){token}}`
	var out struct {
		Device struct{ Token string } `json:"createDevice"`
	}
	if err := q.Query(ctx, url, doc, map[string]any{"req": request}, &out); err != nil {
		return "", failWith(exitRefused, "create device for lifecycle coverage: %w", err)
	}
	if out.Device.Token == "" {
		return "", failWith(exitShape, "create device for lifecycle coverage returned no token")
	}
	return out.Device.Token, nil
}
