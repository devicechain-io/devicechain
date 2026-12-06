// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/stretchr/testify/require"
)

// 🔴 AN EVENT RECEIVED AFTER ITS DEVICE'S DELETE IS REFUSED BY THE NEXT CHECK, WITH NO EVICTION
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
//
// Every one of them is refused here, and a refused event has no resolved output: nothing
// reaches persistence, detection or REACT.
func TestAnEventReceivedAfterTheDeleteIsRefusedWithNoEviction(t *testing.T) {
	for _, successor := range []bool{true, false} {
		name := "withdrawn"
		if successor {
			name = "successor"
		}
		t.Run(name, func(t *testing.T) {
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
			require.NoError(t, db.Unscoped().Delete(&model.Device{}, old[0].ID).Error)
			if successor {
				next := &model.Device{DeviceTypeId: old[0].DeviceTypeId}
				next.Token = old[0].Token
				mustCreate(t, db, next, "successor")
				require.NotEqual(t, old[0].ID, next.ID)
			}
			// No eviction: the resolver still holds the predecessor.
			held, err := rig.capi.DevicesByToken(rig.ctx, []string{"dev"})
			require.NoError(t, err)
			require.Len(t, held, 1)
			require.Equal(t, old[0].ID, held[0].ID, "the scenario needs the predecessor still cached")

			late := tempEvent("99")
			late.ProcessedTime = time.Now()
			late.OccurredTime = late.ProcessedTime
			results, _, err := rig.rez.ResolveEvent(rig.ctx, late)
			require.ErrorIs(t, err, errStaleDeviceIncarnation)
			require.Empty(t, results, "a refused event must have no resolved output")
		})
	}
}
