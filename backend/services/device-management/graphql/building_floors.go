// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import gql "github.com/devicechain-io/dc-microservice/graphql"

type buildingFloor struct {
	key, name, short string
	order            int
	z, height        float64
	rooms            []*buildingRoom
	picture          *buildingPicture
}

func (r *buildingPlan) Floors() []*buildingFloor   { return r.floors }
func (r *buildingFloor) Key() string               { return r.key }
func (r *buildingFloor) Name() string              { return r.name }
func (r *buildingFloor) Short() string             { return r.short }
func (r *buildingFloor) Z() float64                { return r.z }
func (r *buildingFloor) Height() float64           { return r.height }
func (r *buildingFloor) Rooms() []*buildingRoom    { return r.rooms }
func (r *buildingFloor) Picture() *buildingPicture { return r.picture }
func (r *placement) FloorKey() *string             { return r.floor }

func (r *buildingFloor) Order() (int32, error) {
	return gql.StoredInt32("floor order", r.order)
}
