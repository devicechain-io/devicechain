// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"

	"github.com/devicechain-io/dc-microservice/geo"
)

// GeoFenceKindBox3D is an upright box placed in a local frame, such as a gate or a loading bay.
const GeoFenceKindBox3D = "BOX_3D"

// placeGeoFenceBox writes the current placement of the frame a BOX_3D document names into the
// document. Every other document is returned as it is. The author names the frame by token; any
// placement they sent, such as the one in a document read back from here, is replaced.
func (api *Api) placeGeoFenceBox(ctx context.Context, raw string) (string, error) {
	var kind struct {
		Kind string `json:"kind"`
	}
	if json.Unmarshal([]byte(raw), &kind) != nil || kind.Kind != GeoFenceKindBox3D {
		return raw, nil // validateGeoFenceGeometry says what is wrong with it
	}
	if len(raw) > maxGeoFenceRequestBytes {
		return raw, nil
	}
	var doc struct {
		Kind     string          `json:"kind"`
		Geometry json.RawMessage `json:"geometry,omitempty"`
		Box      geo.BoxDocument `json:"box"`
	}
	dec := json.NewDecoder(bytes.NewReader([]byte(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		return "", fmt.Errorf("unable to parse the geofence box: %w", err)
	}
	frames, err := api.LocalFramesByToken(ctx, []string{doc.Box.Frame.Token})
	if err != nil {
		return "", err
	}
	if len(frames) == 0 {
		return "", fmt.Errorf("the geofence box names local frame %q, which does not exist", doc.Box.Frame.Token)
	}
	doc.Box.Frame = frames[0].frozenPlacement()
	doc.Geometry = nil // derived from the box
	placed, err := json.Marshal(doc)
	return string(placed), err
}

func (f *LocalFrame) frozenPlacement() geo.BoxFrameDocument {
	number := func(v float64) *geo.Decimal { d := geo.Decimal(v); return &d }
	return geo.BoxFrameDocument{Token: f.Token, Revision: f.Revision,
		Latitude: number(f.Latitude), Longitude: number(f.Longitude),
		ElevationMeters: number(f.ElevationMeters), YawDegrees: number(f.YawDegrees)}
}

// canonicalizeBox validates a placed box. It returns the box in the stored form and its outline as
// the GeoJSON polygon that maps and the position budget read.
func canonicalizeBox(raw json.RawMessage) (box, outline json.RawMessage, err error) {
	if raw == nil {
		return nil, nil, fmt.Errorf("a %s geofence needs a box object", GeoFenceKindBox3D)
	}
	var doc geo.BoxDocument
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		return nil, nil, fmt.Errorf("unable to parse the geofence box: %w", err)
	}
	shape, err := doc.Box()
	if err != nil {
		return nil, nil, err
	}
	ring := shape.Footprint()
	for _, position := range ring {
		for i, v := range position {
			position[i] = math.Round(v*1e9) / 1e9 // a tenth of a millimetre
		}
	}
	if outline, err = json.Marshal(map[string]any{"type": "Polygon", "coordinates": [][][]float64{ring}}); err != nil {
		return nil, nil, err
	}
	box, err = json.Marshal(doc)
	return box, outline, err
}
