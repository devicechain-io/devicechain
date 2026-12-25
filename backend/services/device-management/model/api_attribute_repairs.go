// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"maps"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// PendingAttributeRepair survives a restart between migration dedupe and the
// membership/configuration repair. It is removed only with a successful repair.
type PendingAttributeRepair struct {
	ID         uint `gorm:"primaryKey"`
	TenantId   string
	EntityType string
	EntityId   uint
	Scope      string
	AttrKey    string
	CreatedAt  time.Time
}

// refusedRepairDelay is how long a replica leaves a repair alone after a claim refused it.
// The drain runs every second, and each attempt takes the device, family and claims locks.
// It is fixed, so a repair starts at most this long after its claim is released.
const refusedRepairDelay = 10 * time.Second

// repairClock is replaced only by tests.
var repairClock = time.Now

// refusedRepairs remembers, in this process, when each refused repair may run again. It is
// only a pace: losing it on a restart costs one early attempt, and the row stays queued.
type refusedRepairs struct {
	mu    sync.Mutex
	until map[uint]time.Time
}

func (r *refusedRepairs) refuse(id uint) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.until == nil {
		r.until = make(map[uint]time.Time)
	}
	r.until[id] = repairClock().Add(refusedRepairDelay)
}

func (r *refusedRepairs) waiting(id uint) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return repairClock().Before(r.until[id])
}

// expire drops the elapsed entries, so a row deleted meanwhile does not stay in the map.
func (r *refusedRepairs) expire() {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := repairClock()
	maps.DeleteFunc(r.until, func(_ uint, until time.Time) bool { return !now.Before(until) })
}

func (api *Api) DrainAttributeRepairs(ctx context.Context) error {
	var tenants []string
	// Cross-tenant by necessity: which tenants have queued repairs. No row is read here;
	// each tenant's rows are read and repaired under core.WithTenant below.
	if err := api.RDB.DB(core.WithSystemContext(ctx)).Model(&PendingAttributeRepair{}).
		Distinct().Order("tenant_id").Pluck("tenant_id", &tenants).Error; err != nil {
		return err
	}
	api.refusedRepairs.expire()
	var failures []error
	for _, tenant := range tenants {
		tenantCtx := core.WithTenant(ctx, tenant)
		if !attributeClaimsEnabled {
			var rows []PendingAttributeRepair
			if err := api.RDB.DB(tenantCtx).Order("id").Limit(rdb.MaxLookupKeys).Find(&rows).Error; err != nil {
				failures = append(failures, err)
				continue
			}
			for _, row := range rows {
				if err := api.repairAttribute(tenantCtx, row); err != nil {
					failures = append(failures, err)
				}
			}
			continue
		}
		// A refusal leaves the row at the front. Walk the existing queue once
		// by primary key so deferred rows cannot starve the rest of the tenant.
		var last []PendingAttributeRepair
		if err := api.RDB.DB(tenantCtx).Select("id").Order("id DESC").Limit(1).Find(&last).Error; err != nil {
			failures = append(failures, err)
			continue
		}
		if len(last) == 0 {
			continue
		}
		var rows []PendingAttributeRepair
		reported := false
		err := api.RDB.DB(tenantCtx).Where("id <= ?", last[0].ID).FindInBatches(&rows, rdb.MaxLookupKeys, func(*gorm.DB, int) error {
			for _, row := range rows {
				if api.refusedRepairs.waiting(row.ID) {
					continue
				}
				if err := api.repairAttribute(tenantCtx, row); err != nil && !reported {
					failures = append(failures, err)
					reported = true
				}
			}
			return nil
		}).Error
		if err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

func (api *Api) repairAttribute(ctx context.Context, row PendingAttributeRepair) error {
	var change membershipChange
	var minted *DeviceConfigurationRevision
	var attr EntityAttribute
	var device *Device
	var refusal *ConfigurationRefusal
	err := api.runAttributeEntityTx(ctx, row.EntityType, "repair", func(tx *gorm.DB) error {
		change, minted, attr, device, refusal = membershipChange{}, nil, EntityAttribute{}, nil, nil
		// The device's attribute lock and row come BEFORE the queue row. Tenant purge
		// deletes devices before the repair queue, so a repair that held its queue row
		// while waiting on a purged device would close a cycle with the purge.
		if err := lockAttributeOwnerTx(ctx, tx, row.EntityType, row.EntityId); err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return tx.Where("id = ?", row.ID).Delete(&PendingAttributeRepair{}).Error
			}
			return err
		}
		// Serialize drainers; another replica may already have completed this row.
		var pending PendingAttributeRepair
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&pending, row.ID).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		local := NewApi(&rdb.RdbManager{Database: tx})
		owner, err := local.LoadEntity(ctx, row.EntityType, row.EntityId)
		if err != nil {
			return err
		}
		if owner == nil {
			return tx.Delete(&pending).Error
		}
		device, _ = owner.(*Device)
		// Match the owner order: device advisory and row, NOWAIT attribute,
		// then any policy, family and claim locks before configuration.
		read := tx
		if row.EntityType == "device" && tx.Dialector.Name() == "postgres" {
			read = read.Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"})
		} else if row.EntityType != "device" {
			read = read.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		err = read.Where(
			"entity_type = ? AND entity_id = ? AND scope = ? AND attr_key = ?",
			row.EntityType, row.EntityId, row.Scope, row.AttrKey).First(&attr).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return attributeRowError(err)
		}
		if attributeClaimsEnabled && row.EntityType == "device" && membershipScopeEligible(row.EntityType, row.Scope) {
			active, err := api.attributeActivation(tx, api.RDB.EvidencePlacementOf(ctx))
			if err != nil {
				return err
			}
			state := tx.Statement.Context.Value(attributeTxContextKey{}).(*attributeTxState)
			state.activation = &active
			if active.Mode == control.ModeEnforce {
				state.barrier.request = holdRequest{Operation: holdRepair, Actor: "attribute-repair", Path: state.path, Line: row.ID,
					ScopeRef: controlDeviceScopeRef(row.EntityId), Points: []byte(row.AttrKey)}
				if _, err := api.lockedAttributeControl(tx, row.EntityId, active); err != nil {
					return err
				}
			}
		}
		var admit configurationAdmission
		if configurationScopeEligible(row.EntityType, row.Scope) {
			admit = api.prepareConfigurationAdmission(tx, row.EntityId, control.Effect{}, nil)
		}
		if membershipScopeEligible(row.EntityType, row.Scope) {
			change, err = api.recomputeMembershipForAttr(ctx, tx, row.EntityType, row.EntityId, row.AttrKey)
			if err != nil {
				return err
			}
		}
		minted, err = api.reconcileDeviceConfigurationOnTx(ctx, tx, row.EntityType, row.EntityId, row.Scope, row.AttrKey, false, admit)
		if err != nil && !errors.As(err, &refusal) {
			return err
		}
		if err := queueAccessChangeOnTx(tx, row.EntityType, row.EntityId, change); err != nil {
			return err
		}
		if refusal != nil {
			// A claim refuses only the new configuration. Keep the membership just
			// recomputed, so a hold on a group still covers the devices in it, and
			// leave the row queued. The drain asks again after refusedRepairDelay.
			return nil
		}
		return tx.Delete(&pending).Error
	})
	if err != nil {
		return err
	}
	api.publishMintedConfiguration(ctx, row.EntityId, minted)
	api.afterMembershipRecompute(ctx, row.EntityType, row.EntityId, change)
	if refusal != nil {
		api.refusedRepairs.refuse(row.ID)
		return nil
	}
	if device != nil && attr.ID != 0 {
		var value *string
		if attr.Value.Valid {
			value = &attr.Value.String
		}
		api.emitDeviceAttributeForSet(ctx, &EntityAttributeSetRequest{EntityType: row.EntityType,
			Entity: device.Token, Scope: row.Scope, AttrKey: row.AttrKey, ValueType: attr.ValueType, Value: value}, attr.LastUpdated)
	}
	return nil
}
