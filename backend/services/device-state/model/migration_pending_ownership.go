// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(newPendingOwnershipBridge())

// v1.16 inserts a blank row to lock a first presence claim and a populated
// row for a heartbeat. Neither path can read a soft-deleted conflict, so a
// pending ownership stamp (hidden under the reserved epoch marker) must become
// visible before either conflict arm. The trigger runs as the inserting login,
// which the previous release only grants INSERT and UPDATE on this table, so it
// reveals the row with an UPDATE and never deletes. The insert then meets the
// revealed row in its ordinary conflict arm. The SQL snapshots only the columns
// the bridge needs.
const pendingOwnershipFunction = `CREATE OR REPLACE FUNCTION "device-state".take_pending_ownership() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    UPDATE "device-state".device_states SET deleted_at = NULL
    WHERE tenant_id = NEW.tenant_id AND device_token = NEW.device_token
        AND deleted_at = TIMESTAMPTZ '1970-01-01 00:00:00+00';
    RETURN NEW;
END;
$$;`

const pendingOwnershipTrigger = `CREATE OR REPLACE TRIGGER take_pending_ownership
BEFORE INSERT ON "device-state".device_states FOR EACH ROW
WHEN (NEW.deleted_at IS NULL)
EXECUTE FUNCTION "device-state".take_pending_ownership();`

func newPendingOwnershipBridge() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270311120000",
		Migrate: func(db *gorm.DB) error {
			return db.Transaction(func(tx *gorm.DB) error {
				if err := tx.Exec(`SET LOCAL lock_timeout = '5s'`).Error; err != nil {
					return err
				}
				if err := tx.Exec(pendingOwnershipFunction).Error; err != nil {
					return err
				}
				return tx.Exec(pendingOwnershipTrigger).Error
			})
		},
	}
}
