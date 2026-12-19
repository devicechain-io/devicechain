// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"

	"github.com/devicechain-io/dc-device-management/model"
)

// Only the enforcing device SHARED path rechecks the scoped owner
// under the device lock. All other attributes keep tenant-wide access.
func authorizeAttributeWrite(ctx context.Context, kind, scope string) error {
	if control.Enforced && kind == "device" && scope == "SHARED" {
		_, err := auth.AuthorizeScoped(ctx, auth.DeviceWrite)
		return err
	}
	return auth.Authorize(ctx, auth.DeviceWrite)
}

// Set (upsert) an entity attribute.
func (r *SchemaResolver) SetEntityAttribute(ctx context.Context, args struct {
	Request model.EntityAttributeSetRequest
}) (*EntityAttributeResolver, error) {
	if err := authorizeAttributeWrite(ctx, args.Request.EntityType, args.Request.Scope); err != nil {
		return nil, err
	}

	api := r.GetApi(ctx)
	set, err := api.SetEntityAttribute(ctx, &args.Request)
	if err != nil {
		return nil, err
	}
	return &EntityAttributeResolver{M: *set, S: r, C: ctx}, nil
}

// Delete an entity attribute by its natural key (entity, scope, key).
func (r *SchemaResolver) DeleteEntityAttribute(ctx context.Context, args struct {
	EntityType string
	Entity     string
	Scope      string
	AttrKey    string
}) (bool, error) {
	if err := authorizeAttributeWrite(ctx, args.EntityType, args.Scope); err != nil {
		return false, err
	}

	api := r.GetApi(ctx)
	return api.DeleteEntityAttribute(ctx, args.EntityType, args.Entity, args.Scope, args.AttrKey)
}
