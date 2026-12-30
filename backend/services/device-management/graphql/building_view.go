// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"errors"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	gql "github.com/devicechain-io/dc-microservice/graphql"
	"gorm.io/gorm"
)

// Only the visible projection reaches field resolution. In particular, aliases
// of position can never reach the model's coordinates when access is withheld.
type buildingView struct {
	token, name, version string
	withheld             bool
	floors               []*viewFloor
}

type viewFloor struct {
	number int
	rooms  []*viewRoom
}

type viewRoom struct {
	key     string
	area    *string
	outline []*localPoint
	devices []*viewDevice
}

type viewDevice struct {
	token    string
	position *localPoint
}

func (r *buildingView) Token() string          { return r.token }
func (r *buildingView) Name() string           { return r.name }
func (r *buildingView) Version() string        { return r.version }
func (r *buildingView) PositionWithheld() bool { return r.withheld }
func (r *buildingView) Floors() []*viewFloor   { return r.floors }
func (r *viewFloor) Rooms() []*viewRoom        { return r.rooms }
func (r *viewRoom) Key() string                { return r.key }
func (r *viewRoom) AreaToken() *string         { return r.area }
func (r *viewRoom) Outline() []*localPoint     { return r.outline }
func (r *viewRoom) Devices() []*viewDevice     { return r.devices }
func (r *viewDevice) Token() string            { return r.token }
func (r *viewDevice) Position() *localPoint    { return r.position }

func (r *viewFloor) Number() (int32, error) {
	return gql.StoredInt32("visible floor number", r.number)
}

func (r *SchemaResolver) BuildingView(ctx context.Context, a struct{ Token string }) (*buildingView, error) {
	if _, err := auth.AuthorizeScoped(ctx, auth.DeviceRead); err != nil {
		return nil, err
	}
	if core.IsSystemContext(ctx) {
		return nil, auth.ErrForbidden
	}
	if !model.BuildingsPreview() {
		return nil, nil
	}
	view, err := r.GetApi(ctx).BuildingView(ctx, a.Token)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, buildingError(err)
	}

	out := &buildingView{token: view.Token, name: view.Name, version: view.Version, withheld: positionWithheld(ctx)}
	var floor *viewFloor
	for _, room := range view.Rooms {
		if floor == nil || room.Floor != floor.number {
			floor = &viewFloor{number: room.Floor}
			out.floors = append(out.floors, floor)
		}
		row := &viewRoom{key: room.Key, area: optional(room.AreaToken)}
		floor.rooms = append(floor.rooms, row)
		for _, p := range room.OutlineMm {
			row.outline = append(row.outline, &localPoint{x: float64(p[0]) / 1000, y: float64(p[1]) / 1000})
		}
		for _, d := range room.Devices {
			device := &viewDevice{token: d.Token}
			if !out.withheld {
				device.position = &localPoint{float64(d.XMm) / 1000, float64(d.YMm) / 1000, float64(d.ZMm) / 1000}
			}
			row.devices = append(row.devices, device)
		}
	}
	return out, nil
}
