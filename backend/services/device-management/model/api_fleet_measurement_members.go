// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"fmt"
	"strings"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

type FleetMeasurementTarget struct {
	GroupToken      *string
	DeviceTypeToken *string
	CustomerToken   *string
}

// FleetMeasurementMembers returns a complete current roster or a refusal. It
// caps the visible Device rows, including for static groups with hidden edges.
func (api *Api) FleetMeasurementMembers(ctx context.Context, target FleetMeasurementTarget, cap int) ([]EntityMember, error) {
	scope, err := auth.AuthorizeScoped(ctx, auth.DeviceRead)
	if err != nil {
		return nil, err
	}
	if _, ok := core.TenantFromContext(ctx); !ok || core.IsSystemContext(ctx) {
		return nil, auth.ErrForbidden
	}
	selectors := 0
	for _, token := range []*string{target.GroupToken, target.DeviceTypeToken, target.CustomerToken} {
		if token != nil {
			if strings.TrimSpace(*token) == "" {
				return nil, fleetErr(FleetCodeInvalidRequest, "a target token must be non-empty")
			}
			selectors++
		}
	}
	if selectors != 1 || cap < 1 || cap > 20000 {
		return nil, fleetErr(FleetCodeInvalidRequest, "provide exactly one target and a cap between 1 and 20000")
	}

	members := make([]EntityMember, 0)
	err = api.RDB.ReadSnapshot(ctx, rdb.SnapshotOptions{}, func(ctx context.Context, tx *gorm.DB) error {
		devices := tx.Model(&Device{})
		switch {
		case target.GroupToken != nil:
			group, err := fleetSnapshotGroup(tx, *target.GroupToken)
			if err != nil {
				return err
			}
			// Internal membership facts have no scoped rule. The Device query
			// stays on the same snapshot with the original caller's scope.
			store := tx.WithContext(fleetSnapshotStoreContext(ctx))
			if MembershipMode(group.MembershipMode) != MembershipDynamic {
				members, err = staticGroupDevices(store, tx, group, 0, cap+1)
				return err
			}
			if !group.ActiveVersion.Valid {
				return fleetErr(string(RejectGroupNotPublished), "the device group has no published selector")
			}
			var frozen EntityGroupVersion
			if err := store.Where("entity_group_id = ? AND version = ?", group.ID, group.ActiveVersion.Int32).First(&frozen).Error; err != nil {
				return err
			}
			frag, params, _, err := api.lowerSelectorSource(ctx, frozen.MemberType, frozen.Selector)
			if err != nil {
				return err
			}
			devices = devices.Where(frag, params...)
		case target.DeviceTypeToken != nil:
			var typ DeviceType
			if err := tx.Select("id").Where("token = ?", *target.DeviceTypeToken).First(&typ).Error; err != nil {
				return err
			}
			devices = devices.Where("device_type_id = ?", typ.ID)
		case target.CustomerToken != nil:
			// Customer's NamedAnchor rule refuses out-of-scope and absent
			// targets alike. Scoped callers may only follow ownership edges.
			var customer Customer
			if err := tx.Select("id").Where("token = ?", *target.CustomerToken).First(&customer).Error; err != nil {
				return err
			}
			devices = devices.Scopes(rdb.EdgeTo(deviceOwnership, rdb.EdgeTarget{
				Kind: auth.AnchorKindCustomer, Token: *target.CustomerToken, TrackedOnly: scope.IsScoped(),
			}))
		}
		return devices.Select("devices.id", "devices.token").Limit(cap + 1).Find(&members).Error
	})
	if err != nil {
		return nil, err
	}
	if len(members) > cap {
		return nil, fleetErr(fmt.Sprintf("FLEET_LIMIT_%d", cap), "target exceeds the cap of %d visible devices", cap)
	}
	return members, nil
}
