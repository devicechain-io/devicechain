// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"context"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewPlacementHistorySchema())

// Historical identities must outlive both parents. Tenant purge owns these rows.
type buildingPlacementHistory struct {
	ID          uint      `gorm:"primaryKey"`
	TenantId    string    `gorm:"not null;size:128"`
	TenantEpoch time.Time `gorm:"not null"`
	BuildingId  uint      `gorm:"not null"`
	DeviceId    uint      `gorm:"not null"`
	DeviceToken string    `gorm:"not null;size:128"`
	FloorKey    string    `gorm:"not null;size:128"`
	SpaceKey    *string   `gorm:"size:128"`
	XMm         *int32    `gorm:"column:x_mm"`
	YMm         *int32    `gorm:"column:y_mm"`
	ZMm         *int32    `gorm:"column:z_mm"`
	Actor       string    `gorm:"not null;size:128"`
	Removed     bool      `gorm:"not null"`
	ValidFrom   time.Time `gorm:"not null;check:ck_pin_interval,valid_to IS NULL OR valid_to >= valid_from"`
	ValidTo     *time.Time
}

func (buildingPlacementHistory) TableName() string { return "building_placement_history" }

func NewPlacementHistorySchema() *gormigrate.Migration {
	return &gormigrate.Migration{ID: "20270710000301", Migrate: func(db *gorm.DB) error {
		row := &buildingPlacementHistory{}
		if !db.Migrator().HasTable(row) {
			if err := db.Migrator().CreateTable(row); err != nil {
				return err
			}
		}
		for _, ddl := range []string{
			`CREATE UNIQUE INDEX IF NOT EXISTS uix_pin_open ON building_placement_history (tenant_id,device_id) WHERE valid_to IS NULL`,
			`CREATE INDEX IF NOT EXISTS ix_pin_time ON building_placement_history (tenant_id,device_id,valid_from)`,
			`CREATE INDEX IF NOT EXISTS ix_pin_expiry ON building_placement_history (valid_to,tenant_id)`,
		} {
			if err := db.Exec(ddl).Error; err != nil {
				return err
			}
		}
		// New writers close the interval before touching the pin. A legacy
		// writer leaves it open. End it here even for an away-and-back move
		// or a delete followed by an identical insert during the rollout.
		if db.Dialector.Name() == "sqlite" {
			for _, event := range []string{"INSERT", "UPDATE", "DELETE"} {
				ref := "NEW"
				if event == "DELETE" {
					ref = "OLD"
				}
				if err := db.Exec("CREATE TRIGGER IF NOT EXISTS end_pin_" + event + " AFTER " + event + ` ON placements
					BEGIN UPDATE building_placement_history SET valid_to = max(valid_from, strftime('%Y-%m-%d %H:%M:%f+00:00','now'))
					WHERE tenant_id = ` + ref + ".tenant_id AND device_id = " + ref + ".device_id AND valid_to IS NULL; END").Error; err != nil {
					return err
				}
			}
			return nil
		}
		if err := db.Exec(`CREATE OR REPLACE FUNCTION "device-management".end_pin() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 UPDATE "device-management".building_placement_history SET valid_to = greatest(valid_from, clock_timestamp())
 WHERE tenant_id = coalesce(OLD.tenant_id, NEW.tenant_id) AND device_id = coalesce(OLD.device_id, NEW.device_id) AND valid_to IS NULL;
 RETURN NULL;
END;
$$`).Error; err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(db.Statement.Context, alarmCycleLockBudget)
		defer cancel()
		return rdb.AlterBusyTable(ctx, db, writerSchema+"placements", func(tx *gorm.DB) error {
			return tx.Exec(`CREATE OR REPLACE TRIGGER end_pin AFTER INSERT OR DELETE OR UPDATE OF building_id, floor_key, space_key, x_mm, y_mm, z_mm, device_token, device_id, tenant_id
				ON "device-management".placements FOR EACH ROW EXECUTE FUNCTION "device-management".end_pin()`).Error
		})
	}}
}
