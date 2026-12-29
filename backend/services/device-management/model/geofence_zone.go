// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/json"
	"errors"
	"math"

	"github.com/devicechain-io/dc-microservice/geo"
)

// canonicalizeZone prepares a document against the tenant frame held by the
// caller. Both write paths still refuse these kinds in validateGeoFenceGeometry.
func canonicalizeZone(raw string, current *LocalFrame) (string, int, error) {
	if len(raw) > maxGeoFenceRequestBytes || current == nil {
		return "", 0, errors.New("a bounded zone document and its current frame are required")
	}
	frozen := current.frozenPlacement()
	doc, err := geo.DecodeZone([]byte(raw), &frozen)
	if err != nil {
		return "", 0, err
	}

	// Project the base or centreline. Never trust an author's map coordinates.
	line := make([][2]geo.Decimal, 0, doc.Positions())
	for _, p := range doc.Zone.Points {
		point := geo.Local{X: float64(*p[0]), Y: float64(*p[1])}
		if doc.Kind == geo.KindCorridor3D {
			point.Z = float64(*p[2])
		}
		lat, lon, _ := doc.Frame.ToGeodetic(point)
		line = append(line, [2]geo.Decimal{geo.Decimal(math.Round(lon*1e9) / 1e9), geo.Decimal(math.Round(lat*1e9) / 1e9)})
	}
	outline := map[string]any{"type": "LineString", "coordinates": line}
	if doc.Kind == geo.KindPrism3D {
		line = append(line, line[0])
		outline = map[string]any{"type": "Polygon", "coordinates": [][][2]geo.Decimal{line}}
	}
	doc.Geometry, err = json.Marshal(outline)
	if err != nil {
		return "", 0, err
	}
	canonical, err := json.Marshal(doc)
	if err != nil {
		return "", 0, err
	}
	return boundedGeoFenceGeometry(canonical, doc.Positions())
}
