// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"fmt"

	"github.com/devicechain-io/dc-event-processing/internal/runtime"
	"github.com/devicechain-io/dc-event-processing/model"
)

// loadMembership runs on the startup goroutine before any live consumers.
// Route each row before indexing it, including versions with no devices. A
// failed scan aborts startup and must never install a partial publication gate.
func (rp *ResolvedEventsProcessor) loadMembership(ctx context.Context) (int, int, error) {
	d := rp.armer
	rp.armer = nil
	rostered, profiles := 0, 0
	err := rp.RosterStore.WalkMembership(ctx, rp.ProfileActiveStore, func(r model.DeviceRoster) error {
		owner, err := rp.ruleWorker(r.Tenant)
		if err != nil {
			return err
		}
		if owner == rp {
			d.LoadDevice(runtime.RosterEntry{Tenant: r.Tenant, DeviceToken: r.DeviceToken, ProfileToken: r.ProfileToken, ExpectedSince: r.ExpectedSince})
			rostered++
		}
		return nil
	}, func(a model.ProfileActive) error {
		owner, err := rp.ruleWorker(a.Tenant)
		if err != nil {
			return err
		}
		if owner == rp {
			d.LoadActive(runtime.ActiveEntry{Tenant: a.Tenant, ProfileToken: a.ProfileToken, ActiveVersionToken: a.ActiveVersionToken, PublishedAt: a.PublishedAt})
			profiles++
		}
		return nil
	})
	if err != nil {
		return 0, 0, fmt.Errorf("load dead-man membership: %w", err)
	}
	rp.armer = d
	return rostered, profiles, nil
}
