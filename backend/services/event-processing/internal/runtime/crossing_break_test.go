// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package runtime

import (
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-processing/internal/detect/core"
	"github.com/devicechain-io/dc-event-processing/internal/geofence"
	"github.com/devicechain-io/dc-event-processing/internal/rules"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/geo"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/stretchr/testify/require"
)

// A position the gate cannot judge breaks the path: the positions around it are not joined, because
// where the device was between them is unknown.
func TestAnUnusablePositionBreaksTheCrossing(t *testing.T) {
	const box = `{"kind":"BOX_3D","geometry":{},"box":{"frame":{"token":"f","revision":1,"latitude":10,"longitude":20,"elevationMeters":0,"yawDegrees":0},` +
		`"center":{"x":0,"y":0,"z":10},"headingDegrees":90,"size":{"depth":1,"width":4,"height":4}}}`
	const flat = `{"kind":"POLYGON_2D","geometry":{"type":"Polygon","coordinates":[[[0,0],[1,0],[1,1],[0,0]]]}}`
	set := func(token, doc string) *geofence.FenceSet {
		return geofence.NewFenceSet(1, []geofence.SnapshotFence{{Token: token, Geometry: json.RawMessage(doc)}})
	}
	gate := set("gate", box)
	rules.SetCrossings(true)
	t.Cleanup(func() { rules.SetCrossings(false) })
	compiled, err := rules.Compile(rules.Rule{ID: "acme/p@1/lap", Name: "Lap", Type: rules.TypeCrossing, Gate: "gate",
		Gap: rules.Duration(300 * time.Millisecond)}, rules.DefaultLimits())
	require.NoError(t, err)
	reg := NewRuleRegistry([]ScopedRule{{Tenant: "acme", ProfileVersionToken: "p@1", Compiled: compiled}})
	text := func(v float64) *string { s := strconv.FormatFloat(v, 'f', -1, 64); return &s }
	base := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	frame := geo.Frame{OriginLat: 10, OriginLon: 20}

	for name, middle := range map[string]struct {
		x, y       float64
		noHeight   bool
		noPosition bool
		fences     *geofence.FenceSet
		crossings  int
	}{
		"judged":               {-1, 0, false, false, gate, 1},
		"another kind of data": {0, 0, false, true, gate, 1},
		"no height":            {0, 50, true, false, gate, 0},
		"gate missing":         {0, 50, false, false, set("other", box), 0},
		"not a box":            {0, 50, false, false, set("gate", flat), 0},
		"fences unknown":       {0, 50, false, false, nil, 0},
	} {
		t.Run(name, func(t *testing.T) {
			engine := core.NewEngine(reg.Cores(), time.Second)
			send := func(seq int, x, y float64, noHeight, noPosition bool, fences *geofence.FenceSet) PlanResult {
				at := base.Add(time.Duration(seq) * 100 * time.Millisecond)
				lat, lon, h := frame.ToGeodetic(geo.Local{X: x, Y: y, Z: 10})
				entry := resolvedevent.ResolvedLocationEntry{Latitude: text(lat), Longitude: text(lon), Elevation: text(h), OccurredTime: at}
				if noHeight {
					entry.Elevation = nil
				}
				ev := &resolvedevent.ResolvedEvent{SourceDeviceToken: "d", ProfileVersionToken: "p@1", EventType: eventtype.Location, OccurredTime: at,
					Payload: &resolvedevent.ResolvedLocationsPayload{Entries: []resolvedevent.ResolvedLocationEntry{entry}}}
				if noPosition {
					ev.EventType, ev.Payload = eventtype.Alert, nil
				}
				plan := reg.Plan(uint64(seq), "acme", ev, at, nil, fences)
				engine.ProcessResolved(uint64(seq), at, plan.Events)
				return plan
			}
			send(1, -2, 0, false, false, gate)
			plan := send(2, middle.x, middle.y, middle.noHeight, middle.noPosition, middle.fences)
			send(3, 2, 0, false, false, gate)
			engine.Advance(base.Add(time.Minute))
			found := 0
			for _, d := range engine.Drain() {
				if d.Crossing != nil {
					found++
				}
			}
			require.Equal(t, middle.crossings, found)
			require.Equal(t, middle.crossings == 0, plan.EvalErrors == 1, "an unusable position is still counted")
		})
	}
}
