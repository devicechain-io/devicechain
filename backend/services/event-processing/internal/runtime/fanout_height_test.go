// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package runtime

import (
	"testing"

	"github.com/devicechain-io/dc-event-processing/internal/geofence"
)

// A rule's missing-height error must still be recognised after the compiled predicate has wrapped
// it: NoHeight feeds the metric and the preview's explanation. The unknown fence is the control
// that not every evaluation error is counted as a missing height.
func TestPlanCountsAMissingHeightApartFromOtherErrors(t *testing.T) {
	v := NewFenceSetView()
	v.Put("acme", geofence.NewFenceSet(1, []geofence.SnapshotFence{{Token: "air", Geometry: []byte(
		`{"kind":"POLYGON_2_5D","geometry":{"type":"Polygon","coordinates":[[[0,0],[1,0],[1,1],[0,1],[0,0]]]},` +
			`"altitude":{"minMeters":0,"maxMeters":120}}`)}}))
	ev := located("d1", "p@1", 1, geoBase, [2]float64{0.5, 0.5})

	for _, tc := range []struct {
		fence    string
		noHeight int
	}{{"air", 1}, {"unknown", 0}} {
		res := planThroughView(fenceRuleReg(t, "acme", "p@1", tc.fence), v, 1, "acme", ev)
		if len(res.Events) != 0 || res.EvalErrors != 1 || res.NoHeight != tc.noHeight {
			t.Errorf("fence %q: %d events, EvalErrors %d, NoHeight %d; want 0, 1, %d",
				tc.fence, len(res.Events), res.EvalErrors, res.NoHeight, tc.noHeight)
		}
	}
}
