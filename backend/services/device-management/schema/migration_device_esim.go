// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"database/sql"
	"errors"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewDeviceESIMSchema())

// esimIdentifierIndexes refuse one EID or ICCID on two live devices of a tenant. They also
// serve the exact-identifier filters. Each is partial, so it holds only devices with a
// recorded identifier, and a soft-deleted device does not keep its identifiers.
var esimIdentifierIndexes = []struct{ name, column string }{
	{"uix_devices_tenant_esim_eid", "esim_eid"},
	{"uix_devices_tenant_esim_iccid", "esim_iccid"},
}

// NewDeviceESIMSchema adds the eSIM inventory columns to devices and the two indexes that keep
// an identifier unique within a tenant.
//
// The columns are nullable and have no default, so replicas of the previous release keep
// inserting and updating devices without them. No snapshot struct: the DDL names the table and
// every column literally and touches no rows.
//
// # Rolling upgrade: an old pod's cached read fails once per connection
//
// An old pod's whole-row reads of devices are `SELECT *`, prepared once per pooled connection.
// The first execution of each after the columns are added fails with "cached plan must not
// change result type" (SQLSTATE 0A000), and the next one prepares again and succeeds. Every
// earlier migration that added a column to this table behaved the same way, and
// NewDropAlarmMessageSchema and the fleet planning migration record it as accepted.
//
// # Indexes
//
// Built CONCURRENTLY: devices is written by every registration and edit, and a build reads the
// whole table even when no row qualifies. A failed concurrent build leaves an INVALID index
// that IF NOT EXISTS would skip for ever, so a replay drops one first, as
// NewBoundedProbeIndexesSchema does.
func NewDeviceESIMSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270406000002",
		Migrate: func(tx *gorm.DB) error {
			// Bound the exclusive lock wait so a busy old pod cannot leave device traffic
			// queued behind this ALTER. Commit before the concurrent index builds.
			if err := tx.Transaction(func(tx *gorm.DB) error {
				if err := tx.Exec(`SET LOCAL lock_timeout = '500ms'`).Error; err != nil {
					return err
				}
				if err := tx.Exec(`ALTER TABLE "device-management"."devices"
			ADD COLUMN IF NOT EXISTS esim_eid text,
			ADD COLUMN IF NOT EXISTS esim_iccid text,
			ADD COLUMN IF NOT EXISTS esim_active_profile text,
			ADD COLUMN IF NOT EXISTS esim_connectivity_provider text,
			ADD COLUMN IF NOT EXISTS esim_source text,
			ADD COLUMN IF NOT EXISTS esim_observed_at timestamptz;`).Error; err != nil {
					return err
				}
				if err := tx.Exec(clearESIMAfterReplacement).Error; err != nil {
					return err
				}
				return tx.Exec(installESIMReplacementTrigger).Error
			}); err != nil {
				return err
			}
			for _, index := range esimIdentifierIndexes {
				if err := buildESIMIdentifierIndex(tx, index.name, index.column); err != nil {
					return err
				}
			}
			return nil
		},
		Rollback: func(*gorm.DB) error {
			return errors.New("rolling back eSIM inventory would discard recorded observations")
		},
	}
}

func buildESIMIdentifierIndex(tx *gorm.DB, name, column string) error {
	var valid sql.NullBool
	if err := tx.Raw(`SELECT i.indisvalid FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
 JOIN pg_namespace n ON n.oid = c.relnamespace
 WHERE n.nspname = 'device-management' AND c.relname = ?`, name).Scan(&valid).Error; err != nil {
		return err
	}
	if valid.Valid && !valid.Bool {
		if err := tx.Exec(`DROP INDEX CONCURRENTLY IF EXISTS "device-management".` + name).Error; err != nil {
			return err
		}
	}
	return tx.Exec(`CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS ` + name +
		` ON "device-management"."devices" (tenant_id, ` + column + `) ` +
		`WHERE deleted_at IS NULL AND ` + column + ` IS NOT NULL`).Error
}

// Old pods journal a physical replacement without knowing about inventory. The
// trigger keeps their journal insert and inventory invalidation atomic as well.
const clearESIMAfterReplacement = `CREATE OR REPLACE FUNCTION "device-management".clear_esim_after_replacement() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    UPDATE "device-management".devices
       SET esim_eid = NULL, esim_iccid = NULL, esim_active_profile = NULL,
           esim_connectivity_provider = NULL, esim_source = NULL, esim_observed_at = NULL
     WHERE id = NEW.device_id AND tenant_id = NEW.tenant_id AND esim_observed_at IS NOT NULL;
    RETURN NEW;
END;
$$;`

const installESIMReplacementTrigger = `CREATE OR REPLACE TRIGGER clear_esim_after_replacement
    AFTER INSERT ON "device-management".device_replacements
    FOR EACH ROW EXECUTE FUNCTION "device-management".clear_esim_after_replacement();`
