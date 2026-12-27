// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/x509trust"
	"github.com/devicechain-io/dc-microservice/x509trust/ocspclient"
	"github.com/nats-io/jwt/v2"
	"github.com/rs/zerolog/log"
)

// errCertificateUndecided is the answer when the check could not be made: never a refusal.
var errCertificateUndecided = errors.New("the device certificate could not be checked")

// CheckDeviceCertificate decides whether certs (PEM, leaf first) authenticate device over HTTPS.
// The caller terminated the TLS and so saw the client prove it holds the leaf's key; everything
// else an MQTT connect checks is checked here, from the same uncached reads. False is a refusal
// and an error is no answer.
//
// A nil device asks about any device of the tenant, for a caller that has to know whether the client
// is one before it reads which. An empty name is a refusal, never that question.
//
// It only reads. It registers no device and completes no renewal: a replacement certificate is
// refused until its device has connected with it over MQTT, which is what retires the old one.
func (c *CalloutResponder) CheckDeviceCertificate(parent context.Context, tenant string, device *string, certs []string) (bool, error) {
	if (device != nil && *device == "") || c.tenantDeleted(tenant) {
		return false, nil
	}
	chain, err := x509trust.ParseChainPEM(certs)
	if err != nil {
		return false, nil
	}
	ctx, cancel := context.WithTimeout(ocspclient.WithConnectBudget(core.WithTenant(parent, tenant)), c.lookupTimeout)
	defer cancel()
	found, err := c.api.ResolveX509Connect(ctx, x509trust.Fingerprint(chain[0]), c.now())
	refusal := c.x509LookupRefusal(tenant, jwt.AuthorizationRequest{}, err)
	if refusal == "" {
		refusal = c.httpsDeviceRefusal(found, device)
	}
	if refusal == "" {
		_, refusal = c.verifyX509(ctx, tenant, chain, found)
	}
	if refusal == "" {
		if err := c.tenantFenced(ctx, tenant); errors.Is(err, rdb.ErrTenantPurged) {
			refusal = x509ResultTenantRefused
		} else if err != nil {
			refusal = x509ResultError
		}
	}
	switch refusal {
	case "":
		return true, nil
	case x509ResultError:
		return false, errCertificateUndecided
	default:
		log.Debug().Str("tenant", tenant).Interface("device", device).Str("result", refusal).
			Msg("A device certificate was refused over HTTPS.")
		return false, nil
	}
}

// httpsDeviceRefusal checks the device and the state of the credential the certificate pins.
func (c *CalloutResponder) httpsDeviceRefusal(found *model.X509Connect, device *string) string {
	switch {
	case found.Device == nil || found.Device.Token == "":
		return x509ResultError
	case device != nil && found.Device.Token != *device:
		return x509ResultClientIDMismatch
	case found.Device.IsDisabled(), found.Device.ConnectUnit.Pending, found.RenewalPending:
		return x509ResultRevoked
	default:
		return ""
	}
}
