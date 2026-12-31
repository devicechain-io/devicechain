// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
)

type roomFence struct{ key, name, token string }

func (f *roomFence) RoomKey() string    { return f.key }
func (f *roomFence) RoomName() string   { return f.name }
func (f *roomFence) FenceToken() string { return f.token }

func (r *buildingPlan) RoomFences(ctx context.Context) ([]*roomFence, error) {
	if err := buildingAuthority(ctx, auth.DeviceRead); err != nil {
		return nil, err
	}
	if r.fences == nil { // A successful read of zero bindings returns an empty slice.
		return nil, model.ErrFeatureOff
	}
	return r.fences, nil
}

func (r *SchemaResolver) BindRoomFence(ctx context.Context, a struct{ Request model.RoomFenceRequest }) (*GeoFenceResolver, error) {
	if err := requireFenceAuthoring(ctx); err != nil {
		return nil, err
	}
	f, err := r.GetApi(ctx).BindRoomFence(ctx, a.Request)
	if err != nil {
		return nil, buildingError(err)
	}
	return &GeoFenceResolver{M: *f, S: r, C: ctx}, nil
}

func (r *SchemaResolver) RetireRoomFence(ctx context.Context, a struct{ Request model.RoomFenceRequest }) (bool, error) {
	if err := requireFenceAuthoring(ctx); err != nil {
		return false, err
	}
	err := r.GetApi(ctx).RetireRoomFence(ctx, a.Request)
	return err == nil, buildingError(err)
}

type roomFenceChange struct {
	key, geometry string
	a             model.ZoneConfirmation
}

func (c *roomFenceChange) RoomKey() string        { return c.key }
func (c *roomFenceChange) Geometry() string       { return c.geometry }
func (c *roomFenceChange) FenceToken() string     { return c.a.FenceToken }
func (c *roomFenceChange) GeometryDigest() string { return c.a.GeometryDigest }
func (c *roomFenceChange) FrameId() string        { return c.a.FrameId }
func (c *roomFenceChange) FrameToken() string     { return c.a.FrameToken }
func (c *roomFenceChange) FrameRevision() int32   { return c.a.FrameRevision }
func (c *roomFenceChange) FenceSetVersion() int32 { return c.a.FenceSetVersion }

func (r *SchemaResolver) PreviewBuildingPublication(ctx context.Context, a struct{ Token, ExpectedUpdatedAt string }) ([]*roomFenceChange, error) {
	if err := requireFenceAuthoring(ctx); err != nil {
		return nil, err
	}
	changes, err := r.GetApi(ctx).ReviewRoomFences(ctx, a.Token, a.ExpectedUpdatedAt)
	if err != nil {
		return nil, buildingError(err)
	}
	out := make([]*roomFenceChange, 0, len(changes))
	for _, c := range changes {
		out = append(out, &roomFenceChange{c.Key, c.Geometry, c.ZoneConfirmation})
	}
	return out, nil
}
