// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package geofence

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
)

// Hovering on the centre plane and going straight up is no step to either side of it.
func TestStraightUpStaysOnTheGatePlane(t *testing.T) {
	for _, at := range [][2]float64{{0, 0}, {0, 180}, {0, -180}, {47, 8}, {35.25, -115.75}, {0, 33}} {
		doc := fmt.Sprintf(`{"kind":"BOX_3D","box":{"frame":{"token":"f","revision":1,"latitude":%v,"longitude":%v,"elevationMeters":0,"yawDegrees":0},
			"center":{"x":0,"y":0,"z":0},"headingDegrees":90,"size":{"depth":1,"width":4,"height":4}},
			"geometry":{"type":"Polygon","coordinates":[[[0,0],[1,0],[1,1],[0,0]]]}}`, at[0], at[1])
		set := NewFenceSet(1, []SnapshotFence{{Token: "gate", Geometry: json.RawMessage(doc)}})
		for _, height := range []float64{0, 1, 0.3, -1} {
			v, err := set.Gate("gate", Position{Lat: at[0], Lon: at[1], Elevation: height, HasElevation: true})
			if err != nil || v.Depth != 0 {
				t.Errorf("%v at %v m: (%+v, %v)", at, height, v, err)
			}
		}
	}
}

func TestGateView(t *testing.T) {
	flat := `{"kind":"POLYGON_2D","geometry":{"type":"Polygon","coordinates":[[[0,0],[1,0],[1,1],[0,0]]]}}`
	moved := strings.Replace(gateDocument, `"y":100`, `"y":101`, 1)
	set := NewFenceSet(1, []SnapshotFence{{Token: "gate", Geometry: json.RawMessage(gateDocument)},
		{Token: "moved", Geometry: json.RawMessage(moved)}, {Token: "flat", Geometry: json.RawMessage(flat)}})
	c, err := CompileGeometry([]byte(gateDocument))
	if err != nil {
		t.Fatal(err)
	}
	b := c.geom.(*box)
	p := b.Center
	p.X, p.Y, p.Z = -2, 100-4.5, 33 // two metres before a gate that faces east, at its right and top edges
	pos := Position{HasElevation: true}
	pos.Lat, pos.Lon, pos.Elevation = b.Frame.ToGeodetic(p)
	v, err := set.Gate("gate", pos)
	if err != nil || math.Abs(v.Depth+2) > 1e-3 || math.Abs(v.Side-1) > 1e-3 || math.Abs(v.Up-1) > 1e-3 {
		t.Fatalf("(%+v, %v)", v, err)
	}
	if other, err := set.Gate("moved", pos); err != nil || other.Gate == v.Gate {
		t.Errorf("a moved gate must be another gate: (%+v, %v)", other, err)
	}
	if _, err := set.Gate("flat", pos); !errors.Is(err, ErrNotAGate) {
		t.Errorf("a flat fence is no gate: %v", err)
	}
	if _, err := set.Gate("missing", pos); err == nil {
		t.Error("a missing gate gave a view")
	}
	pos.HasElevation = false
	if _, err := set.Gate("gate", pos); !errors.Is(err, ErrNoHeight) {
		t.Errorf("a position with no height: %v", err)
	}
}
