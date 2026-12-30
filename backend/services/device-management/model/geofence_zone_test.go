// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/stretchr/testify/require"
)

const zoneReference = `"frame":{"token":"bay","revision":3}`
const testPrism = `{"kind":"PRISM_3D","zone":{` + zoneReference +
	`,"points":[[0,0],[5,0],[0,5]],"minZ":0,"maxZ":2}}`
const testCorridor = `{"kind":"CORRIDOR_3D","zone":{` + zoneReference +
	`,"points":[[0,0,0],[0,0,6],[1e1,0,9]],"radius":0.5}}`

func zoneBay() *LocalFrame {
	f := &LocalFrame{Revision: 3, LocalFramePlacement: LocalFramePlacement{
		Latitude: 35, Longitude: -115, ElevationMeters: 800, YawDegrees: 90}}
	f.Token = "bay"
	return f
}

func TestZonePositionBudgets(t *testing.T) {
	for raw, want := range map[string]int{testPrism: 4, testCorridor: 3} {
		doc, incoming, err := canonicalizeZone(raw, zoneBay())
		require.NoError(t, err)
		require.Equal(t, want, incoming)
		var stored GeoFenceGeometry
		require.NoError(t, json.Unmarshal([]byte(doc), &stored))
		// A simplified or missing overlay must never discount the source shape.
		for _, outline := range []json.RawMessage{stored.Geometry, []byte(`{"type":"Polygon","coordinates":[]}`)} {
			stored.Geometry = outline
			body, err := json.Marshal(stored)
			require.NoError(t, err)
			if n, err := geoFencePositionsIn(body); err != nil || n != want {
				t.Errorf("repriced %s at %d, want %d: %v", body, n, want, err)
			}
		}
	}
}

func TestZoneBindsFrameRevision(t *testing.T) {
	for _, stale := range []string{
		strings.Replace(testPrism, `"revision":3`, `"revision":2`, 1),
		strings.Replace(testCorridor, "bay", "other", 1),
	} {
		if _, _, err := canonicalizeZone(stale, zoneBay()); err == nil {
			t.Errorf("accepted %s", stale)
		}
	}
}

func TestZoneRoundTripHeights(t *testing.T) {
	raw := strings.Replace(testCorridor, `"revision":3`, `"revision":3,"latitude":1`, 1)
	doc, _, err := canonicalizeZone(raw, zoneBay())
	require.NoError(t, err)
	for _, want := range []string{`"points":[[0,0,0],[0,0,6],[10,0,9]]`, `"type":"LineString"`,
		`"latitude":35,"longitude":-115,"elevationMeters":800,"yawDegrees":90`, `[-115,35]`} {
		require.Contains(t, doc, want)
	}
	if again, _, err := canonicalizeZone(doc, zoneBay()); err != nil || again != doc {
		t.Fatalf("round trip: %s, %v", again, err)
	}
}

func TestZoneWritesStillRefused(t *testing.T) {
	api := newGeoFenceTestApi(t)
	api.Areas3D = true
	ctx := core.WithTenant(context.Background(), "acme")
	if _, err := api.CreateGeoFence(ctx, &GeoFenceCreateRequest{Token: "yard", Geometry: yardGeometry}); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{testPrism, testCorridor} {
		_, _, err := validateGeoFenceGeometry(raw)
		require.ErrorContains(t, err, "reserved")
		if _, err := api.UpdateGeoFence(ctx, "yard", &GeoFenceUpdateRequest{Geometry: dcgraphql.OptionalStringOf(raw)}); err == nil {
			t.Fatal("changed a fence to a zone")
		}
		if _, err := api.CreateGeoFence(ctx, &GeoFenceCreateRequest{Token: "bay", Geometry: raw}); err == nil {
			t.Fatal("created a zone")
		}
	}
}

func TestZoneCanonicalLimits(t *testing.T) {
	for _, raw := range []string{
		strings.Replace(testPrism, "0,5]", "0,5],[0,0]", 1),
		strings.Replace(testPrism, "5,0", "null,0", 1),
		strings.Replace(testPrism, `"maxZ":2`, `"maxZ":0`, 1),
		strings.Replace(testCorridor, "[0,0,6]", "[0,0]", 1),
		strings.Replace(testCorridor, "0.5", "101", 1),
		strings.Replace(testCorridor, "radius", "unknown", 1),
	} {
		if _, _, err := canonicalizeZone(raw, zoneBay()); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
	// 64 short triples on input, each expanding by over 600 decimal places.
	line := strings.Repeat("[1e-300,1e-300,0],[1e-300,1e-300,1],", 32)
	raw := strings.Replace(testCorridor, "[0,0,0],[0,0,6],[1e1,0,9]", strings.TrimSuffix(line, ","), 1)
	if _, _, err := canonicalizeZone(raw, zoneBay()); err == nil || !strings.Contains(err.Error(), "32768") {
		t.Fatalf("stored byte bound: %v", err)
	}
}
