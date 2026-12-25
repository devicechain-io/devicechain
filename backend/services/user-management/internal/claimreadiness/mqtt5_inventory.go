// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package claimreadiness

import (
	"context"
	"crypto/ed25519"
	"errors"
	"time"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
)

// errNoMQTT5Transport is also the reason shown if a listener ever reached the roster: this build
// has no transport that can challenge one.
var errNoMQTT5Transport = errors.New("this build has no transport to an MQTT 5 listener")

// WithMQTT5Absence completes each scan with the MQTT 5 parts for an instance that runs no
// listener. The closure is the one device-management reports CLOSED in that scan, for the tenant
// row that holds the token now. Its admission generation is the roster's too: a listener gets no
// session and no policy answer except from a device-management login that admission governs.
//
// The scan is not repeated for the second read. Device-management rereads its closure under its
// own lock before it signs, so a closure that moved since fails there.
//
// An instance that runs the listener, or might, stays blocked and says why.
func WithMQTT5Absence(scan Scanner, instance string, incarnation func(context.Context, string) (uint, error),
	absent func(context.Context) (MQTT5Absence, error),
) Scanner {
	return func(ctx context.Context, tenant, revision string) Census {
		c := scan(ctx, tenant, revision)
		lease, ok := c.reportedPart(tenant, cj.DeviceManagement, "MQTT5", "LEASE_CLOSED")
		if !ok || len(lease.Digest) != len(cj.MQTT5Closure{}.Digest) {
			return c // the missing closure is the blocker
		}
		ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		closure := func(ctx context.Context) (cj.MQTT5Closure, error) {
			id, err := incarnation(ctx, tenant)
			if err == nil && id == 0 {
				err = errors.New("the tenant has no row")
			}
			return cj.MQTT5Closure{Instance: instance, Tenant: tenant, Incarnation: id,
				Generation: lease.Generation, Digest: [32]byte(lease.Digest)}, err
		}
		expected, refused := closure(ctx)
		if refused == nil && !c.CollectMQTT5Drain(ctx, expected, MQTT5Collector{
			Resolve: func(ctx context.Context, _ string) (MQTT5Inventory, error) {
				var current cj.MQTT5Closure
				proof, err := absent(ctx)
				if err == nil {
					current, err = closure(ctx)
				}
				if err != nil {
					refused = err
					return MQTT5Inventory{}, err
				}
				out := proof.Inventory(current)
				out.AdmissionGeneration = lease.AdmissionGeneration
				return out, nil
			},
			// Never called for an empty roster.
			Sign:  func(context.Context, cj.ActivationPurpose, []byte) ([]byte, error) { return nil, errNoMQTT5Transport },
			Live:  func(string) (ed25519.PublicKey, error) { return nil, errNoMQTT5Transport },
			Probe: func(context.Context, cj.MQTT5Boot, []byte) ([]byte, error) { return nil, errNoMQTT5Transport },
		}) && refused == nil {
			refused = errors.New("the MQTT 5 evidence changed or expired while it was read")
		}
		if refused != nil {
			c.mqtt5Refused = refused.Error()
		}
		return c
	}
}
