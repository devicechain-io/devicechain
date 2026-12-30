// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/json"
	"fmt"

	"github.com/devicechain-io/dc-microservice/geo"
)

// roomPrism uses a validated publication's frozen frame. XY is already in
// local metres. Only the floor offset is needed to place the room vertically.
func (p *buildingPlan) roomPrism(key string) (string, error) {
	for _, floor := range p.Floors {
		for _, room := range floor.Rooms {
			if room.Key != key {
				continue
			}
			f := p.Frame
			doc := geo.ZoneDocument{Kind: geo.KindPrism3D}
			doc.Zone.Frame = geo.BoxFrameDocument{
				Token: f.Token, Revision: f.Revision,
				Latitude: &f.Latitude, Longitude: &f.Longitude,
				ElevationMeters: &f.ElevationMeters, YawDegrees: &f.YawDegrees,
			}
			for _, point := range room.Polygon {
				x, y := geo.Decimal(point[0]), geo.Decimal(point[1])
				doc.Zone.Points = append(doc.Zone.Points, []*geo.Decimal{&x, &y})
			}
			doc.Zone.MinZ = new(geo.Decimal(floor.Z))
			doc.Zone.MaxZ = new(geo.Decimal(roundToScale(floor.Z+floor.Height, 3)))
			raw, err := json.Marshal(doc)
			if err != nil {
				return "", fmt.Errorf("room %s: %w", key, err)
			}
			canonical, _, err := canonicalZone(string(raw), nil)
			if err != nil {
				return "", fmt.Errorf("room %s: %w", key, err)
			}
			return canonical, nil
		}
	}
	return "", fmt.Errorf("room %s is missing from the published plan", key)
}
