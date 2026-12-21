// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ReadControlFloor returns a positive observation of presence or absence on the
// current primary. This read shares the command evidence cap and timeout.
func (api *Api) ReadControlFloor(ctx context.Context) (control.ClaimFloor, error) {
	return api.readControlFloor(ctx, api.RDB.EvidencePlacementOf(ctx))
}

func (api *Api) readControlFloor(ctx context.Context, placement rdb.EvidencePlacement) (floor control.ClaimFloor, err error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" || core.IsSystemContext(ctx) || placement.Group < 0 {
		return floor, errors.New("claim floor requires a routed tenant")
	}
	floor.Tenant, floor.Group, floor.Placement = tenant, placement.Group, placement.Generation
	err = api.commandControlReadTx(ctx, func(tx *gorm.DB) error {
		now, err := fleetDBNow(tx)
		if err != nil {
			return err
		}
		incarnation, err := controljournal.EvidenceIncarnation(tx, tenant, now)
		if err != nil {
			return err
		}
		if !incarnation.Epoch.IsZero() {
			floor.Incarnation = incarnation.Epoch.UnixMicro()
		}
		if attributeClaimsEnabled {
			route, err := controljournal.FloorRoute(ctx, controljournal.DeviceManagement, tenant, floor.Incarnation, placement, now)
			if err != nil {
				return err
			}
			floor.Placement = route.Live
		}
		floor.ObservedAt = now
		var head ControlClaimHead
		result := tx.Limit(1).Find(&head)
		if result.Error != nil {
			return result.Error
		}
		floor.Presence = control.FloorAbsent
		if result.RowsAffected == 1 {
			floor.Presence = control.FloorPresent
			floor.Generation, floor.CoverageEpoch = head.Generation, head.CoverageEpoch
		}
		return nil
	})
	if err == nil && (api.RDB.EvidencePlacementOf(ctx) != placement || !floor.Valid()) {
		err = errors.New("claim floor placement or version is unavailable")
	}
	return floor, err
}

// RelayControlFloors publishes pending committed generations. Concurrent relays
// can publish the same generation. Acknowledging it cannot clear a later one.
func (api *Api) RelayControlFloors(ctx context.Context, publish func(context.Context, control.ClaimFloor) error) error {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	var failed error
	for group, base := range api.RDB.EvidenceStores() {
		store := base
		if base.Dialector.Name() == "postgres" {
			var err error
			store, err = api.commandEvidence.store(group, base)
			if err != nil {
				failed = errors.Join(failed, err)
				continue
			}
		}
		var tenants []string
		err := api.commandEvidence.withSlot(func() error {
			return store.WithContext(core.WithSystemContext(ctx)).Model(&ControlClaimHead{}).
				Where("published_generation < generation OR published_coverage_epoch < coverage_epoch").
				Order("tenant_id").Limit(64).Pluck("tenant_id", &tenants).Error
		})
		if err != nil {
			failed = errors.Join(failed, err)
			continue
		}
		for _, tenant := range tenants {
			tenantCtx := core.WithTenant(ctx, tenant)
			// The physical store can stay at generation zero while the
			// published observation follows the tenant's live generation.
			placement := api.RDB.EvidencePlacementOf(tenantCtx)
			floor, err := api.readControlFloor(tenantCtx, placement)
			if err == nil && floor.Group == group && floor.Presence == control.FloorPresent {
				err = publish(tenantCtx, floor)
				if err == nil {
					err = api.commandEvidence.withSlot(func() error {
						return api.acknowledgeControlFloor(tenantCtx, store, placement, floor)
					})
				}
			}
			failed = errors.Join(failed, err)
		}
	}
	return failed
}

func (api *Api) acknowledgeControlFloor(ctx context.Context, db *gorm.DB, placement rdb.EvidencePlacement, floor control.ClaimFloor) error {
	if placement.Group != floor.Group || api.RDB.EvidencePlacementOf(ctx) != placement {
		return nil
	}
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var head ControlClaimHead
		query := tx.Where("generation = ? AND coverage_epoch = ? AND (published_generation < generation OR published_coverage_epoch < coverage_epoch)",
			floor.Generation, floor.CoverageEpoch)
		if tx.Dialector.Name() == "postgres" {
			query = query.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"})
		}
		res := query.Limit(1).Find(&head)
		if res.Error != nil || res.RowsAffected == 0 || head.TenantId != floor.Tenant {
			return res.Error
		}
		// Check the incarnation of the locked head at the original observation
		// time, but require continuity to still be valid after publication.
		incarnation, err := controljournal.EvidenceIncarnation(tx, floor.Tenant, floor.ObservedAt)
		if err != nil {
			return err
		}
		if (!incarnation.Epoch.IsZero() || floor.Incarnation != 0) && incarnation.Epoch.UnixMicro() != floor.Incarnation {
			return nil
		}
		live := placement.Generation
		if attributeClaimsEnabled {
			now, err := fleetDBNow(tx)
			if err != nil {
				return err
			}
			route, err := controljournal.FloorRoute(ctx, controljournal.DeviceManagement, floor.Tenant, floor.Incarnation, placement, now)
			if err != nil {
				return err
			}
			live = route.Live
		}
		if live != floor.Placement || api.RDB.EvidencePlacementOf(ctx) != placement {
			return nil
		}
		return tx.Model(&head).Where("generation = ? AND coverage_epoch = ?", floor.Generation, floor.CoverageEpoch).
			UpdateColumns(map[string]any{"published_generation": floor.Generation, "published_coverage_epoch": floor.CoverageEpoch}).Error
	})
}
