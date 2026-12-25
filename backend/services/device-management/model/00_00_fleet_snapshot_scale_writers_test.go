// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFleetSnapshotScaleChecksEveryWriterBeforeFoldingPodUIDs(t *testing.T) {
	compatible, incompatible := scalePod("b"), scalePod("b")
	incompatible.ImageID = "localhost:5000/device-management@sha256:" + strings.Repeat("b", 64)
	for _, tc := range []struct {
		name          string
		first, second SnapshotScalePod
	}{
		{"compatible first", compatible, incompatible},
		{"incompatible first", incompatible, compatible},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := snapshotPostFixture(t, false, FleetConfigSetIntent{Key: "k", Unset: true})
			require.NoError(t, schema.NewFleetScalePacingSchema().Migrate(e.api.RDB.Database))
			replicas := []*Api{e.api, NewApi(e.api.RDB)}
			pods := []SnapshotScalePod{scalePod("a"), scalePod("b")}
			clock := &scaleClock{now: time.Now()}
			for i, api := range replicas {
				api.FleetCeiling = e.api.FleetCeiling
				api.PrincipalStanding = &fakeStanding{answer: map[string]bool{alice.Name: true}}
				api.EnableSnapshotScalePreview(pods[i].UID, func(context.Context) ([]SnapshotScalePod, error) { return pods, nil })
				api.snapshotScale.now = func() time.Time { return clock.now }
			}
			for elapsed := time.Duration(0); elapsed <= snapshotScaleSettle; elapsed += SnapshotScaleCensusPeriod {
				clock.advance(SnapshotScaleCensusPeriod)
				for _, api := range replicas {
					require.NoError(t, api.RunSnapshotScaleCensus(e.ctx))
				}
			}

			// The next census is inside both live leases. Only the second
			// digest in pod b can cause withdrawal, whichever order it appears in.
			pods = []SnapshotScalePod{scalePod("a"), tc.first, tc.second}
			clock.advance(SnapshotScaleCensusPeriod)
			grants := 0
			fleetPermitHook = func(_ time.Time, n int) { grants += n }
			t.Cleanup(func() { fleetPermitHook = nil })
			for _, api := range replicas {
				require.True(t, api.FleetScalePacing())
				require.NoError(t, api.RunSnapshotScaleCensus(e.ctx))
				assert.False(t, api.FleetScalePacing(), "replica %s retained its lease", api.snapshotScale.self)
				result, err := api.DriveFleetOperation(e.ctx, e.op.Token, DefaultFleetCaps)
				require.NoError(t, err)
				assert.Zero(t, result.Posted, "replica %s posted", api.snapshotScale.self)
			}
			assert.Zero(t, grants, "permits charged")
			assert.Zero(t, countRevisions(t, e.api, e.ctx))
		})
	}
}
