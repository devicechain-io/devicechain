// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"github.com/devicechain-io/dc-microservice/unitswap/unitclient"
	"gorm.io/gorm"
)

// Sends that were on the wire when the unit closed normally end within one publish.
const (
	settleTries = 4
	settleWait  = 2 * time.Second
)

// ClaimsReplacement serves replacements for a tenant that enforces claims. Only there does every
// command send leave a row in command-delivery's ledger, which is what makes Drain's answer complete. It has
// no RouteProof, so it cannot be wired until an owner of that evidence exists.
type ClaimsReplacement struct {
	*unitclient.Client
	Api  *Api
	wait time.Duration
}

// Admit reads the activation under the owner fence, with the database clock after its lock waits.
func (r ClaimsReplacement) Admit(tx *gorm.DB) (control.PolicyStamp, error) {
	var none control.PolicyStamp
	if !attributeClaimsEnabled {
		return none, unitswap.ErrUnavailable
	}
	active, err := r.Api.readAttributeActivation(tx, r.Api.RDB.EvidencePlacementOf(tx.Statement.Context), true)
	if err != nil {
		return none, fmt.Errorf("%w: the tenant's claims enforcement cannot be confirmed now. Try again: %w", unitswap.ErrBlocked, err)
	}
	if !active.Verified {
		return none, fmt.Errorf("%w: this tenant does not enforce claims. A platform operator checks tenantControlAdmissionReadiness and then calls requestTenantControlEnforcement on the admin API", unitswap.ErrBlocked)
	}
	return active.PolicyStamp, nil
}

// Drain asks command-delivery for the sends that have not ended. It asks again for a few seconds
// and then leaves the operation pending: a stopped sender has no upper limit, so time proves nothing.
func (r ClaimsReplacement) Drain(ctx context.Context, b unitswap.Binding, active control.PolicyStamp) error {
	wait := r.wait
	if wait == 0 {
		wait = settleWait
	}
	for try := 1; ; try++ {
		got, err := r.Settle(ctx, b, active)
		if err != nil {
			return fmt.Errorf("replacement %s remains pending: %w", b.Operation, err)
		}
		if got.Open == 0 {
			return nil
		}
		if try == settleTries {
			return fmt.Errorf("%w: replacement %s remains pending: %d command sends to the old device have not ended (command-delivery pod UIDs: %s). "+
				"Wait, then resume this operation: a running pod ends its own sends. Do not delete the pod. If it no longer exists, a platform operator "+
				"finds it with blockedCommandPublishers and decides with assumeCommandPublisherSends on the admin API",
				unitswap.ErrBlocked, b.Operation, got.Open, strings.Join(got.Pods, ", "))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
}

// Qualify runs in the swap transaction with the device and the operation locked. The drain counted
// the sends of one activation, so any other one refuses, and a resume starts again.
func (r ClaimsReplacement) Qualify(tx *gorm.DB, _ unitswap.Binding, want control.PolicyStamp) error {
	got, err := r.Admit(tx)
	if err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf("%w: the tenant's claims activation changed during the replacement. Resume this operation", unitswap.ErrBlocked)
	}
	return nil
}
