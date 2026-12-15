// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(newPendingOwnershipBridge())

// v1.16 inserts a blank row to lock a first presence claim and a populated
// row for a heartbeat. Neither path can read a soft-deleted conflict. Hand
// the pending stamp to the insert atomically, before either conflict arm.
// The SQL snapshots only the columns needed by the bridge.
const pendingOwnershipFunction = `CREATE OR REPLACE FUNCTION "device-state".take_pending_ownership() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    pending_id bigint;
    pending_anchors text[];
    pending_at timestamptz;
BEGIN
    DELETE FROM "device-state".device_states
    WHERE tenant_id = NEW.tenant_id AND device_token = NEW.device_token
        AND deleted_at = TIMESTAMPTZ '1970-01-01 00:00:00+00'
        AND (incarnation IS NULL OR incarnation <= NEW.incarnation)
    RETURNING incarnation, scope_anchors, scope_anchors_at INTO pending_id, pending_anchors, pending_at;
    IF FOUND AND pending_id IS NOT DISTINCT FROM NEW.incarnation
        AND (NEW.scope_anchors_at IS NULL OR NEW.scope_anchors_at < pending_at) THEN
        NEW.scope_anchors := pending_anchors;
        NEW.scope_anchors_at := pending_at;
    END IF;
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
