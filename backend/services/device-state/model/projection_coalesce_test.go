// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"

	"github.com/devicechain-io/dc-device-state/internal/coalesce"
)

func projectionUpdateKey(u ProjectionUpdate) coalesce.Key {
	return coalesce.Key{Tenant: u.Tenant, Device: u.DeviceToken}
}

// coalescedProjection plans a window cut into one-member input batches. The
// processor tests exercise reception, including envelope members and window cuts.
func coalescedProjection(api *Api, ctx context.Context, updates []ProjectionUpdate) error {
	batches := make([][]ProjectionUpdate, 0, len(updates))
	for _, u := range updates {
		batches = append(batches, []ProjectionUpdate{u})
	}
	coalesce.Join(batches, projectionUpdateKey)
	for _, batch := range batches {
		if len(batch) == 0 {
			continue
		}
		if err := api.MergeProjectionBatch(ctx, batch); err != nil {
			return err
		}
	}
	return nil
}

func TestCoalescedProjectionMatchesSerialOracle(t *testing.T) {
	for _, c := range equivalenceCases() {
		t.Run(c.name, func(t *testing.T) {
			assertEquivalentWith(t, newSQLiteProjectionApi, c, coalescedProjection)
		})
	}
}

func TestCoalescedProjectionReplayUsesSerialDisposition(t *testing.T) {
	for _, c := range projectionReplayCases() {
		t.Run(c.name, func(t *testing.T) {
			assertProjectionReplayWith(t, newSQLiteProjectionApi(t, "replay"), c, coalescedProjection)
		})
	}
	// The diagnostic drop counter can increment again on redelivery. The
	// coalescer must give exactly the same count and evictions as serial replay.
	assertDroppedBatchCompositionWith(t, newSQLiteProjectionApi, coalescedProjection, true)
}
