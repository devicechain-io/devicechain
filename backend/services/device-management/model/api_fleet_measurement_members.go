// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/entity"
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
	return api.fleetMembers(ctx, target, cap, nil)
}

type FleetRoster struct {
	GroupID uint
	Version int32
	Epoch   string
	Members []EntityMember
}

// FleetMeasurementRoster pins the group and tenant to the same snapshot as its devices.
func (api *Api) FleetMeasurementRoster(ctx context.Context, group string, cap int) (*FleetRoster, error) {
	// Authorize refuses scoped sessions. fleetMembers also checks device:read.
	claims, _ := auth.ClaimsFromContext(ctx)
	tenant, _ := core.TenantFromContext(ctx)
	if !auth.IsHumanSession(claims) || claims.Tenant != tenant {
		return nil, auth.ErrForbidden
	}
	if err := auth.Authorize(ctx, auth.EventRead); err != nil {
		return nil, err
	}
	out := &FleetRoster{}
	members, err := api.fleetMembers(ctx, FleetMeasurementTarget{GroupToken: &group}, cap, out)
	if err != nil {
		return nil, err
	}
	out.Members = members
	return out, nil
}

func (api *Api) fleetMembers(ctx context.Context, target FleetMeasurementTarget, cap int, roster *FleetRoster) ([]EntityMember, error) {
	scope, err := auth.AuthorizeScoped(ctx, auth.DeviceRead)
	if err != nil {
		return nil, err
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || core.IsSystemContext(ctx) {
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
	maxCap := 20000
	opts := rdb.SnapshotOptions{}
	if roster != nil {
		maxCap = 1_000 // Matches the group history Reader's fleetseries.MaxMembers.
		opts.StatementTimeout = rdb.SnapshotTimeoutForCaller(ctx)
	}
	if selectors != 1 || cap < 1 || cap > maxCap {
		return nil, fleetErr(FleetCodeInvalidRequest, "provide exactly one target and a cap between 1 and %d", maxCap)
	}

	members := make([]EntityMember, 0)
	err = api.RDB.ReadSnapshot(ctx, opts, func(ctx context.Context, tx *gorm.DB) error {
		devices := tx.Model(&Device{})
		switch {
		case target.GroupToken != nil:
			group, err := fleetSnapshotGroup(tx, *target.GroupToken)
			if err != nil {
				return err
			}
			if roster != nil {
				observe, inc := rdb.ObserveFreshTenantIncarnation(ctx)
				if err := rdb.CheckTenantFence(observe, tx, tenant); err != nil {
					return err
				}
				if !inc.Known {
					return auth.ErrForbidden
				}
				roster.Epoch = inc.Epoch.UTC().Format(time.RFC3339Nano)
				roster.GroupID = group.ID
				if group.ActiveVersion.Valid {
					roster.Version = group.ActiveVersion.Int32
				}
			}
			// Internal membership facts have no scoped rule. The Device query
			// stays on the same snapshot with the original caller's scope.
			store := tx.WithContext(fleetSnapshotStoreContext(ctx))
			if MembershipMode(group.MembershipMode) != MembershipDynamic {
				if scope.IsScoped() {
					members, err = visibleStaticGroupDevices(store, tx, group, cap+1)
				} else {
					members, err = staticGroupDevices(store, tx, group, 0, cap+1)
				}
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

// visibleStaticGroupDevices walks the CALLER'S visible devices in id order and probes the
// group's membership for each chunk, so the work is bounded by what the caller can see and
// never by how many hidden devices the group holds (walking the group's edges first would let
// response time reveal that number). Each chunk is two statements with no join, like
// staticGroupDevices, so cold statistics cannot choose a bad plan: a keyset page of visible
// devices, then the group's edges restricted to that page's ids and id range.
func visibleStaticGroupDevices(edgeDB, deviceDB *gorm.DB, group *EntityGroup, limit int) ([]EntityMember, error) {
	const chunk = 1000
	members := make([]EntityMember, 0, limit)
	var after uint
	for len(members) < limit {
		var visible []EntityMember
		if err := deviceDB.Model(&Device{}).Where("devices.id > ?", after).
			Select("devices.id", "devices.token").Order("devices.id").Limit(chunk).Find(&visible).Error; err != nil {
			return nil, err
		}
		if len(visible) == 0 {
			break
		}
		ids := make([]uint64, len(visible))
		for i, device := range visible {
			ids[i] = uint64(device.Id)
		}
		var inGroup []uint64
		if err := edgeDB.Model(&EntityRelationship{}).
			Joins("JOIN entity_relationship_types rt ON rt.id = entity_relationships.relationship_type_id AND rt.tenant_id = entity_relationships.tenant_id").
			Where("rt.token = ?", MembershipRelationshipType).
			Where("entity_relationships.source_type = ?", string(entity.TypeGroup)).
			Where("entity_relationships.source_id = ?", group.ID).
			Where("entity_relationships.target_type = ?", group.MemberType).
			Where("entity_relationships.target_id IN ?", ids).
			Where("entity_relationships.target_id BETWEEN ? AND ?", ids[0], ids[len(ids)-1]).
			Distinct("entity_relationships.target_id").
			Pluck("entity_relationships.target_id", &inGroup).Error; err != nil {
			return nil, err
		}
		member := make(map[uint64]struct{}, len(inGroup))
		for _, id := range inGroup {
			member[id] = struct{}{}
		}
		for _, device := range visible {
			if _, ok := member[uint64(device.Id)]; ok && len(members) < limit {
				members = append(members, device)
			}
		}
		after = visible[len(visible)-1].Id
		if len(visible) < chunk {
			break
		}
	}
	return members, nil
}
