// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rules

import (
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-processing/internal/detect/predicate"
	"github.com/devicechain-io/dc-event-processing/internal/geofence"
)

func TestNegatedZoneSkipsUnknown(t *testing.T) {
	cr, err := Compile(Rule{
		ID: "acme/deviation", Name: "Deviation", Type: TypeThreshold,
		When: Condition{CEL: `!geo.inFence("route")`},
	}, testLimits)
	if err != nil {
		t.Fatal(err)
	}
	const frame = `"frame":{"token":"floor","revision":1,"latitude":0,"longitude":0,"elevationMeters":0,"yawDegrees":0}`
	for _, doc := range []string{
		`{"kind":"CORRIDOR_3D","zone":{` + frame + `,"points":[[0,0,0],[1,0,1]],"radius":1}}`,
		`{"kind":"PRISM_3D","zone":{` + frame + `,"points":[[-1,-1],[1,-1],[0,1]],"minZ":0,"maxZ":1}}`,
	} {
		set := geofence.NewFenceSet(1, []geofence.SnapshotFence{{Token: "route", Geometry: []byte(doc)}})
		in := predicate.Input{Device: "d", Occurred: time.Unix(1, 0), Position: &geofence.Position{}, Fences: set}
		if e, err := cr.BuildEvent(1, "d", "", in); err == nil || e.Match {
			t.Errorf("negated rule answered without height: %+v, %v", e, err)
		}
		in.Position.HasElevation = true
		for _, outside := range []bool{false, true} {
			if outside {
				in.Position.Elevation = 10
			}
			if e, err := cr.BuildEvent(1, "d", "", in); err != nil || e.Match != outside {
				t.Errorf("outside=%v: got match=%v, err=%v", outside, e.Match, err)
			}
		}
		broken := geofence.NewFenceSet(2, []geofence.SnapshotFence{{Token: "route", Geometry: []byte(strings.Replace(doc, `"points"`, `"absent"`, 1))}})
		in.Fences = broken
		if e, err := cr.BuildEvent(1, "d", "", in); err == nil || e.Match {
			t.Errorf("negated rule matched a broken zone: %+v, %v", e, err)
		}
	}
}
