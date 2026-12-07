// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/stretchr/testify/require"
)

// 🔴 AN EVENT RECEIVED AFTER ITS DEVICE'S WITHDRAWAL IS REFUSED BY THE NEXT CHECK, WITH NO EVICTION
// AT ALL. The scenarios are the PR #3601 review's findings 1, 3 and 5: this replica's resolver
// is warm for the device (its device-by-token entry, its incarnation and, under the reviewed
// design, a "still holds its token" answer kept for five seconds), the device is deleted
// elsewhere (here, straight in the database, so no local eviction runs) and no broadcast has
// reached this replica yet (late, or lost on a disconnect). Then an event for the token arrives:
//
//   - successor: the token was re-registered at once (the callout-off drain, finding 1a). An
//     accepted event would be the predecessor's measurement attributed to the successor, and
//     could satisfy a sendCommand rule that REACT sends to the token's current holder, the
//     successor (finding 5).
//   - withdrawn: nobody holds the token yet (callout on, the 8 s floor, finding 1b). An
//     accepted event carries the old incarnation with a receipt AFTER the delete, so the
//     successor's token-based history, which starts at the deletion, would show it later.
//   - retokened: the device still exists under the same ID but no longer owns the old token.
//
// Every one of them is refused here, and a refused event has no resolved output: nothing
// reaches persistence, detection or REACT.
func TestAnEventReceivedAfterTheDeleteIsRefusedWithNoEviction(t *testing.T) {
	for _, withdrawal := range []string{"successor", "withdrawn", "retokened"} {
		t.Run(withdrawal, func(t *testing.T) {
			rig := newCountingResolveRig(t, false, nil)
			db := rig.db.WithContext(rig.ctx)
			require.NoError(t, db.AutoMigrate(&model.DeviceTokenIncarnation{}))
			var iproc InboundEventsProcessor
			WithDeviceGenerationCheck(rig.api, 16, time.Minute)(&iproc)
			rig.rez.deviceGeneration = iproc.deviceGeneration
			warm := tempEvent("21")
			warm.ProcessedTime = time.Now()
			warm.OccurredTime = warm.ProcessedTime
			rig.resolve(warm)

			old, err := rig.capi.DevicesByToken(rig.ctx, []string{"dev"})
			require.NoError(t, err)
			require.Len(t, old, 1)
			if withdrawal == "retokened" {
				require.NoError(t, db.Model(&model.Device{}).Where("id = ?", old[0].ID).
					UpdateColumn("token", "replacement").Error)
			} else {
				require.NoError(t, db.Unscoped().Delete(&model.Device{}, old[0].ID).Error)
			}
			late := tempEvent("99")
			late.ProcessedTime = time.Now()
			late.OccurredTime = late.ProcessedTime
			opened := late.ProcessedTime.Add(time.Millisecond)
			if withdrawal == "successor" {
				next := &model.Device{DeviceTypeId: old[0].DeviceTypeId}
				next.Token = old[0].Token
				mustCreate(t, db, next, "successor")
				require.NotEqual(t, old[0].ID, next.ID)
				require.NoError(t, db.Create(&model.DeviceTokenIncarnation{
					TenantId: old[0].TenantId, Token: next.Token, Generation: 1,
					DeviceId: &next.ID, OpenedAt: &opened,
				}).Error)
			}
			// No eviction: the resolver still holds the predecessor.
			held, err := rig.capi.DevicesByToken(rig.ctx, []string{"dev"})
			require.NoError(t, err)
			require.Len(t, held, 1)
			require.Equal(t, old[0].ID, held[0].ID, "the scenario needs the predecessor still cached")

			results, _, err := rig.rez.ResolveEvent(rig.ctx, late)
			require.ErrorIs(t, err, errStaleDeviceIncarnation)
			require.Empty(t, results, "a refused event must have no resolved output")

			if withdrawal == "successor" {
				rig.capi.EvictDeviceByToken(rig.ctx, old[0].Token)
				results, _, err = rig.rez.ResolveEvent(rig.ctx, late)
				require.ErrorIs(t, err, errStaleDeviceIncarnation, "receipt before the successor opened")
				require.Empty(t, results)

				fresh := tempEvent("100")
				fresh.ProcessedTime = opened.Add(time.Millisecond)
				fresh.OccurredTime = fresh.ProcessedTime
				rig.resolve(fresh)
			}
		})
	}
}
