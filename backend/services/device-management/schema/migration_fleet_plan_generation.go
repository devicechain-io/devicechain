// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"errors"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewFleetPlanGenerationSchema())

// Only the private planner arms a counter. The existing statement trigger
// updates it even for zero bucket deltas, including old writers' erasures.
// Piggyback on that write to preserve the line -> counter lock order.
type fleetPlanGenerationCounter struct {
	PlanGeneration int64 `gorm:"not null;default:0"`
}

func (fleetPlanGenerationCounter) TableName() string { return "fleet_operation_counters" }

type fleetPlanSourceMember struct {
	SnapshotId int64
}

func (fleetPlanSourceMember) TableName() string { return "fleet_target_snapshot_members" }

func NewFleetPlanGenerationSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270303000001",
		Migrate: func(db *gorm.DB) error {
			if !db.Migrator().HasColumn(&fleetPlanGenerationCounter{}, "plan_generation") {
				return errors.New("missing fleet plan generation")
			}
			if err := db.Transaction(func(tx *gorm.DB) error {
				if tx.Dialector.Name() == "sqlite" {
					return tx.Exec(`CREATE TRIGGER IF NOT EXISTS dc_fleet_plan_generation
AFTER UPDATE ON fleet_operation_counters WHEN OLD.plan_generation > 0 AND NEW.plan_generation = OLD.plan_generation
BEGIN
  UPDATE fleet_operation_counters SET plan_generation = OLD.plan_generation + 1
    WHERE tenant_id = OLD.tenant_id AND operation_id = OLD.operation_id;
END`).Error
				}
				if err := tx.Exec(`CREATE OR REPLACE FUNCTION "device-management".dc_fleet_plan_generation()
RETURNS trigger LANGUAGE plpgsql AS $generation$
BEGIN
  NEW.plan_generation := OLD.plan_generation + 1;
  RETURN NEW;
END;
$generation$`).Error; err != nil {
					return err
				}
				return tx.Exec(`CREATE OR REPLACE TRIGGER dc_fleet_plan_generation
BEFORE UPDATE ON "device-management".fleet_operation_counters FOR EACH ROW
WHEN (OLD.plan_generation > 0) EXECUTE FUNCTION "device-management".dc_fleet_plan_generation()`).Error
			}); err != nil {
				return err
			}
			return db.Transaction(installFleetSourceInvalidation)
		},
		Rollback: func(*gorm.DB) error {
			return errors.New("snapshot verification cannot be disabled during a rolling upgrade")
		},
	}
}

// Normal snapshot writers never change a completed member. Invalidate a
// verified prefix even if an identity is corrected in place. Lock the counter
// even at generation zero so a concurrent first page cannot miss this write.
// Expiry/purge already takes the source header exclusively.
func installFleetSourceInvalidation(tx *gorm.DB) error {
	if !tx.Migrator().HasColumn(&fleetPlanSourceMember{}, "snapshot_id") {
		return errors.New("missing fleet snapshot members")
	}
	if tx.Dialector.Name() == "sqlite" {
		return tx.Exec(`CREATE TRIGGER IF NOT EXISTS dc_fleet_source_changed
AFTER UPDATE ON fleet_target_snapshot_members
BEGIN
  UPDATE fleet_operation_counters SET plan_generation = plan_generation
    WHERE tenant_id = OLD.tenant_id AND operation_id IN
      (SELECT id FROM fleet_operations WHERE tenant_id = OLD.tenant_id AND snapshot_id = OLD.snapshot_id AND dispatch = 'PLANNING');
END`).Error
	}
	if err := tx.Exec(`CREATE OR REPLACE FUNCTION "device-management".dc_fleet_source_changed()
RETURNS trigger LANGUAGE plpgsql AS $source$
BEGIN
  UPDATE "device-management".fleet_operation_counters c SET plan_generation = c.plan_generation
  FROM "device-management".fleet_operations o
  WHERE o.id = c.operation_id AND o.tenant_id = c.tenant_id AND o.dispatch = 'PLANNING'
    AND EXISTS (SELECT FROM old_members m WHERE m.tenant_id = o.tenant_id AND m.snapshot_id = o.snapshot_id);
  RETURN NULL;
END;
$source$`).Error; err != nil {
		return err
	}
	return tx.Exec(`CREATE OR REPLACE TRIGGER dc_fleet_source_changed
AFTER UPDATE ON "device-management".fleet_target_snapshot_members
REFERENCING OLD TABLE AS old_members FOR EACH STATEMENT EXECUTE FUNCTION "device-management".dc_fleet_source_changed()`).Error
}
