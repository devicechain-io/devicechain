// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package geofence

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// gateDocument is a gate 1.4 m deep, 9 m wide and 6 m high that faces east, 100 m north of the
// frame's origin and 30 m up, as device-management stores it.
const gateDocument = `{"kind":"BOX_3D","geometry":{"type":"Polygon","coordinates":[]},"box":{` +
	`"frame":{"token":"course","revision":3,"latitude":35.25,"longitude":-115.75,"elevationMeters":800,"yawDegrees":0},` +
	`"center":{"x":0,"y":100,"z":30},"headingDegrees":90,"size":{"depth":1.4,"width":9,"height":6}}}`

func TestBoxContains(t *testing.T) {
	c, err := CompileGeometry([]byte(gateDocument))
	if err != nil {
		t.Fatal(err)
	}
	gate := c.geom.(*box)
	set := NewFenceSet(1, []SnapshotFence{{Token: "gate", Geometry: json.RawMessage(gateDocument)}})
	for _, tc := range []struct {
		name          string
		east, side, z float64
		want          bool
	}{
		{"centre", 0, 0, 30, true},
		{"just inside every face", 0.69, 4.49, 32.99, true},
		{"in front", 0.71, 0, 30, false},
		{"beside", 0, 4.51, 30, false},
		{"above", 0, 0, 33.01, false},
		{"below", 0, 0, 26.99, false},
	} {
		p := gate.Center
		p.X, p.Y, p.Z = tc.east, 100+tc.side, tc.z
		var pos Position
		pos.Lat, pos.Lon, pos.Elevation = gate.Frame.ToGeodetic(p)
		pos.HasElevation = true
		if in, err := set.Contains("gate", pos); err != nil || in != tc.want {
			t.Errorf("%s: (%v, %v), want %v", tc.name, in, err, tc.want)
		}
		pos.HasElevation, pos.Elevation = false, 0
		in, err := set.Contains("gate", pos)
		beside := tc.east > 0.7 || tc.side > 4.5
		if in || errors.Is(err, ErrNoHeight) == beside || (beside && err != nil) {
			t.Errorf("%s without a height: (%v, %v)", tc.name, in, err)
		}
	}
}

func TestIncompleteBoxIsAnError(t *testing.T) {
	for _, change := range [][2]string{
		{`"z":30`, `"z":null`}, {`,"yawDegrees":0`, ``}, {`"depth":1.4`, `"depth":0`},
		{`"headingDegrees":90`, `"headingDegrees":360`}, {`"y":100`, `"y":10001`}, {`"box":{`, `"crate":{`},
	} {
		doc := strings.Replace(gateDocument, change[0], change[1], 1)
		if doc == gateDocument {
			t.Fatalf("%q is not in the document", change[0])
		}
		if _, err := CompileGeometry([]byte(doc)); err == nil {
			t.Errorf("a box with %s in place of %s compiled", change[1], change[0])
		}
	}
}
