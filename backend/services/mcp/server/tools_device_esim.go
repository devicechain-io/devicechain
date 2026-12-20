// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"errors"
	"strings"
)

type deviceResult struct {
	Token       string `json:"token"`
	Name        string `json:"name"`
	Description string `json:"description"`
	ExternalID  string `json:"externalId"`
	DeviceType  struct {
		Token string `json:"token"`
	} `json:"deviceType"`
	ESIM *struct {
		EID                  string `json:"eid"`
		ICCID                string `json:"iccid"`
		ActiveProfile        string `json:"activeProfile"`
		ConnectivityProvider string `json:"connectivityProvider"`
		Source               string `json:"source"`
		ObservedAt           string `json:"observedAt"`
	} `json:"esim"`
}

type DeviceESIMSummary struct {
	Source     string               `json:"source" prov:"platform"`
	ObservedAt string               `json:"observedAt" prov:"platform"`
	Untrusted  *DeviceESIMUntrusted `json:"untrusted,omitempty"`
}

// These values were supplied by the device or an operator. The identifier text
// is exactly what device-management served under the caller's token.
type DeviceESIMUntrusted struct {
	EID                  *Marked `json:"eid,omitempty" prov:"device-reported"`
	ICCID                *Marked `json:"iccid,omitempty" prov:"device-reported"`
	ActiveProfile        *Marked `json:"activeProfile,omitempty" prov:"device-reported"`
	ConnectivityProvider *Marked `json:"connectivityProvider,omitempty" prov:"device-reported"`
}

func (d deviceResult) summary() DeviceSummary {
	out := newDeviceSummary(d.Token, d.Name, d.Description, d.ExternalID, d.DeviceType.Token)
	if esim := d.ESIM; esim != nil {
		source := SourceDevice
		if esim.Source == "OPERATOR_SEED" {
			source = SourceOperator
		}
		out.ESIM = &DeviceESIMSummary{Source: esim.Source, ObservedAt: esim.ObservedAt,
			Untrusted: &DeviceESIMUntrusted{
				EID: mark(source, esim.EID), ICCID: mark(source, esim.ICCID),
				ActiveProfile: mark(source, esim.ActiveProfile), ConnectivityProvider: mark(source, esim.ConnectivityProvider),
			},
		}
	}
	return out
}

const deviceESIMSelection = "esim { eid iccid activeProfile connectivityProvider source observedAt }"

// Only the old schema's validation refusal warrants a retry. Mixed-version
// pods can answer successive requests, so this capability is never cached.
func (t *Tools) queryDeviceInventory(ctx context.Context, current, previous document, token string, vars map[string]any, out any) (unavailable bool, err error) {
	err = t.gql.Query(ctx, current, token, vars, out)
	var response *graphqlResponseError
	if errors.As(err, &response) && response.validation {
		for _, entry := range response.errors {
			if strings.Contains(entry.Message, `Cannot query field "esim" on type "Device"`) {
				return true, t.gql.Query(ctx, previous, token, vars, out)
			}
		}
	}
	return false, err
}
