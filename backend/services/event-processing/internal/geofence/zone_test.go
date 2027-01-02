// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package geofence

import (
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/geo"
)

const zoneFrame = `"frame":{"token":"bay","revision":3,"latitude":35,"longitude":-115,"elevationMeters":800,"yawDegrees":90}`
const prismDocument = `{"kind":"PRISM_3D","zone":{` + zoneFrame +
	`,"points":[[-1,4],[1,4],[1,6],[-1,6]],"minZ":2,"maxZ":4}}`
const corridorDocument = `{"kind":"CORRIDOR_3D","zone":{` + zoneFrame +
	`,"points":[[0,0,0],[0,10,6],[0,15,6]],"radius":0.5}}`

func TestZoneNeedsHeight(t *testing.T) {
	for _, doc := range []string{prismDocument, corridorDocument} {
		set := NewFenceSet(1, []SnapshotFence{{Token: "bay", Geometry: []byte(doc)}})
		// Even a fix nowhere near the footprint needs height.
		for _, p := range []Position{{}, {Lat: 35, Lon: -115, HasElevation: true, Elevation: math.NaN()}} {
			if in, err := set.Contains("bay", p); in || !errors.Is(err, ErrNoHeight) {
				t.Errorf("%s: got (%v, %v), want ErrNoHeight", set.Fence("bay").Kind(), in, err)
			}
		}
		if _, err := set.Gate("bay", Position{}); !errors.Is(err, ErrNotAGate) {
			t.Errorf("zone used as a crossing gate: %v", err)
		}
	}
}

func TestZoneCacheChargesCompiledVertices(t *testing.T) {
	for doc, want := range map[string]int{prismDocument: 4, corridorDocument: 3} {
		body := []byte(doc)
		cache := NewGeometryCache(want - 1)
		c, err := cache.Get(t.Context(), "tenant", addr(body), serving(body, new(int32)))
		if err != nil {
			t.Fatal(err)
		}
		if c.Vertices() != want || cache.Vertices() != 0 || cache.Stats().NotRetained != 1 {
			t.Errorf("%s: want %d vertices over budget, got %d and %+v", c.Kind(), want, c.Vertices(), cache.Stats())
		}
	}
}

func TestZoneReplayUsesFrozenFrameRevision(t *testing.T) {
	// Both shapes contain a point five metres east, three metres up at revision 3.
	frame := geo.Frame{OriginLat: 35, OriginLon: -115, OriginElevation: 800}
	p := Position{HasElevation: true}
	p.Lat, p.Lon, p.Elevation = frame.ToGeodetic(geo.Local{X: 5, Z: 3})
	for _, doc := range []string{prismDocument, corridorDocument} {
		cache := NewGeometryCache(10)
		resolve := func(version int32, body []byte) *FenceSet {
			t.Helper()
			c, err := cache.Get(t.Context(), "tenant", addr(body), serving(body, new(int32)))
			if err != nil {
				t.Fatal(err)
			}
			return NewFenceSetFromFences(version, []*Fence{NewCompiledFence("zone", c)})
		}
		live := resolve(7, []byte(doc))
		newer := strings.NewReplacer(`"revision":3`, `"revision":4`, `"yawDegrees":90`, `"yawDegrees":0`).Replace(doc)
		if mustContain(t, resolve(8, []byte(newer)), "zone", p) {
			t.Error("the new placement should miss")
		}
		replay := resolve(7, []byte(doc))
		inline := NewFenceSet(7, []SnapshotFence{{Token: "zone", Geometry: []byte(doc)}})
		for _, set := range []*FenceSet{live, replay, inline} {
			if !mustContain(t, set, "zone", p) {
				t.Errorf("%s lost revision 3 on version %d", set.Fence("zone").Kind(), set.Version())
			}
			high := p
			high.Elevation += 5
			if mustContain(t, set, "zone", high) {
				t.Error("accepted a point overhead")
			}
		}
		for _, broken := range []string{`"revision":0`, `"other":3`} {
			if _, err := CompileGeometry([]byte(strings.Replace(doc, `"revision":3`, broken, 1))); err == nil {
				t.Errorf("compiled a zone without a valid frame revision (%s)", broken)
			}
		}
	}
}

func TestZoneRejectsUnknownFields(t *testing.T) {
	for _, doc := range []string{
		strings.Replace(prismDocument, `"zone"`, `"extra":1,"zone"`, 1),
		strings.Replace(prismDocument, `"minZ"`, `"radius":null,"minZ"`, 1),
		strings.Replace(corridorDocument, `"token"`, `"extra":0,"token"`, 1),
		strings.Replace(corridorDocument, `"radius"`, `"radius":3,"radius"`, 1),
		strings.Replace(corridorDocument, `"radius"`, `"Radius"`, 1),
	} {
		if _, err := CompileGeometry([]byte(doc)); err == nil {
			t.Errorf("compiled an ambiguous zone: %s", doc)
		}
	}
}
