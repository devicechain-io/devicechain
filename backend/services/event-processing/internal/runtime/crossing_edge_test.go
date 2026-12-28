// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package runtime

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-processing/internal/detect/core"
	"github.com/devicechain-io/dc-event-processing/internal/geofence"
	"github.com/devicechain-io/dc-event-processing/internal/rules"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/stretchr/testify/require"
)

// A device that moves almost along the gate's plane, a few micrometres to either side of it, goes
// through where its path does: 4.17 m north of the frame's origin. That is past the edge of an opening
// that ends at 4 m, and inside one that starts there.
func TestAPathAlmostAlongTheGateKeepsItsPlace(t *testing.T) {
	rules.SetCrossings(true)
	t.Cleanup(func() { rules.SetCrossings(false) })
	base := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	for _, gate := range []struct {
		centreY  int
		passages []core.Direction
	}{{0, nil}, {8, []core.Direction{core.DirectionReverse}}} {
		t.Run(fmt.Sprintf("centre at y %d", gate.centreY), func(t *testing.T) {
			doc := fmt.Sprintf(`{"kind":"BOX_3D","geometry":{},"box":{"frame":{"token":"f","revision":1,"latitude":10.76,"longitude":0,"elevationMeters":0,"yawDegrees":0},`+
				`"center":{"x":28,"y":%d,"z":0},"headingDegrees":90,"size":{"depth":1,"width":8,"height":4}}}`, gate.centreY)
			fences := geofence.NewFenceSet(1, []geofence.SnapshotFence{{Token: "gate", Geometry: json.RawMessage(doc)}})
			compiled, err := rules.Compile(rules.Rule{ID: "acme/p@1/lap", Name: "Lap", Type: rules.TypeCrossing, Gate: "gate",
				Gap: rules.Duration(300 * time.Millisecond)}, rules.DefaultLimits())
			require.NoError(t, err)
			reg := NewRuleRegistry([]ScopedRule{{Tenant: "acme", ProfileVersionToken: "p@1", Compiled: compiled}})
			engine := core.NewEngine(reg.Cores(), time.Second)
			longitude, elevation := "0.000256", "0"
			for i, latitude := range []string{"10.760000", "10.760055"} {
				at := base.Add(time.Duration(i) * 200 * time.Millisecond)
				entry := resolvedevent.ResolvedLocationEntry{Latitude: &latitude, Longitude: &longitude, Elevation: &elevation, OccurredTime: at}
				plan := reg.Plan(uint64(i+1), "acme", &resolvedevent.ResolvedEvent{SourceDeviceToken: "d", ProfileVersionToken: "p@1",
					EventType: eventtype.Location, OccurredTime: at,
					Payload: &resolvedevent.ResolvedLocationsPayload{Entries: []resolvedevent.ResolvedLocationEntry{entry}}}, at, nil, fences)
				engine.ProcessResolved(uint64(i+1), at, plan.Events)
			}
			engine.Advance(base.Add(time.Minute))
			var passages []core.Direction
			for _, d := range engine.Drain() {
				if d.Crossing != nil {
					passages = append(passages, d.Crossing.Direction)
				}
			}
			require.Equal(t, gate.passages, passages)
		})
	}
}
