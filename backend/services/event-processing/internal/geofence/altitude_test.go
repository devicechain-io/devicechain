// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package geofence

import (
	"encoding/json"
	"errors"
	"testing"
)

func prismFence(t *testing.T, altitude string) *FenceSet {
	t.Helper()
	flat := polygonFence("air", square(0, 0, 1, 1))
	var env map[string]json.RawMessage
	if err := json.Unmarshal(flat.Geometry, &env); err != nil {
		t.Fatal(err)
	}
	env["kind"] = json.RawMessage(`"POLYGON_2_5D"`)
	if altitude != "" {
		env["altitude"] = json.RawMessage(altitude)
	}
	doc, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	return NewFenceSet(1, []SnapshotFence{{Token: "air", Geometry: doc}})
}

func TestHeightRangeContainment(t *testing.T) {
	fs := prismFence(t, `{"minMeters":-5,"maxMeters":120}`)
	for _, tc := range []struct {
		name   string
		lon    float64
		height float64
		want   bool
	}{
		{"between", 0.5, 60, true},
		{"on the lowest height", 0.5, -5, true},
		{"on the highest height", 0.5, 120, true},
		{"just below", 0.5, -5.001, false},
		{"just above", 0.5, 120.001, false},
		{"right height, outside the footprint", 1.5, 60, false},
	} {
		p := at(tc.lon, 0.5)
		p.Elevation, p.HasElevation = tc.height, true
		if got := mustContain(t, fs, "air", p); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

// A position without a height is unknown inside the footprint and plainly outside elsewhere: it
// must never read as height zero, which this range contains.
func TestMissingHeightIsUnknownOnlyInsideTheFootprint(t *testing.T) {
	fs := prismFence(t, `{"minMeters":-5,"maxMeters":120}`)
	if in, err := fs.Contains("air", at(0.5, 0.5)); !errors.Is(err, ErrNoHeight) {
		t.Fatalf("inside the footprint without a height: got (%v, %v), want ErrNoHeight", in, err)
	}
	if mustContain(t, fs, "air", at(1.5, 0.5)) {
		t.Fatal("outside the footprint without a height read as inside")
	}
}

func TestUnusableHeightRangeIsAnError(t *testing.T) {
	for _, altitude := range []string{"", `null`, `{}`, `{"minMeters":1}`, `{"minMeters":5,"maxMeters":5}`, `{"minMeters":9,"maxMeters":5}`} {
		p := at(0.5, 0.5)
		p.Elevation, p.HasElevation = 5, true
		if in, err := prismFence(t, altitude).Contains("air", p); err == nil {
			t.Errorf("altitude %q answered (%v, nil)", altitude, in)
		}
	}
}

// A 2D fence that carries a height range is refused, never evaluated as if it had none.
func TestFlatFenceWithAHeightRangeIsRefused(t *testing.T) {
	doc := []byte(`{"kind":"POLYGON_2D","geometry":{"type":"Polygon","coordinates":[[[0,0],[1,0],[1,1],[0,1],[0,0]]]},"altitude":{"minMeters":0,"maxMeters":1}}`)
	if _, err := CompileGeometry(doc); err == nil {
		t.Fatal("a flat fence with a height range compiled")
	}
}
