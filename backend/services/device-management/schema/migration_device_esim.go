// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"errors"
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"

	"github.com/devicechain-io/dc-microservice/rdb"
)

var _ = MigrationChain.Register(NewDeviceESIMSchema())

// Frozen migration snapshot. No foreign key to devices: old pods must be able
// to delete devices without touching inventory or changing the devices table.
type deviceESIMSnapshot struct {
	TenantId             string  `gorm:"size:128;primaryKey;not null;uniqueIndex:uix_device_esim_eid;uniqueIndex:uix_device_esim_iccid"`
	DeviceId             uint    `gorm:"primaryKey;autoIncrement:false"`
	EID                  *string `gorm:"column:eid;uniqueIndex:uix_device_esim_eid"`
	ICCID                *string `gorm:"column:iccid;uniqueIndex:uix_device_esim_iccid"`
	ActiveProfile        *string
	ConnectivityProvider *string
	Source               string    `gorm:"not null"`
	ObservedAt           time.Time `gorm:"not null"`
}

func (deviceESIMSnapshot) TableName() string { return "device_esim" }

// NewDeviceESIMSchema creates the table and both indexes atomically. NULL
// identifiers can repeat. The journal trigger covers replacements by old pods.
func NewDeviceESIMSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270406000002",
		Migrate: func(db *gorm.DB) error {
			if err := db.Transaction(func(tx *gorm.DB) error {
				return tx.AutoMigrate(&deviceESIMSnapshot{})
			}); err != nil {
				return err
			}
			return rdb.AlterBusyTable(db.Statement.Context, db, `"device-management".device_replacements`, func(tx *gorm.DB) error {
				if err := tx.Exec(clearESIMAfterReplacement).Error; err != nil {
					return err
				}
				return tx.Exec(installESIMReplacementTrigger).Error
			})
		},
		Rollback: func(*gorm.DB) error {
			return errors.New("rolling back eSIM inventory would discard recorded observations")
		},
	}
}

// Old pods journal a physical replacement without knowing about inventory. The
// trigger keeps their journal insert and inventory invalidation atomic as well.
const clearESIMAfterReplacement = `CREATE OR REPLACE FUNCTION "device-management".clear_esim_after_replacement() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    DELETE FROM "device-management".device_esim
     WHERE tenant_id = NEW.tenant_id AND device_id = NEW.device_id;
    RETURN NEW;
END;
$$;`

const installESIMReplacementTrigger = `CREATE OR REPLACE TRIGGER clear_esim_after_replacement
    AFTER INSERT ON "device-management".device_replacements
    FOR EACH ROW EXECUTE FUNCTION "device-management".clear_esim_after_replacement();`
