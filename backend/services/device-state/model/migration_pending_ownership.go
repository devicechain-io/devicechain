// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(newPendingOwnershipBridge())

// v1.16 folds only non-deleted parents. On its first insert, make the
// pending row visible inside the writer's transaction and suppress that
// insert. Returning NEW after the UPDATE would make ON CONFLICT update
// the same tuple twice. Zero rows written also forces heartbeat fallback,
// so both writers read the stamp and filter children under the row lock.
//
// A stale batch may accept no report. At commit recheck the current row,
// not the trigger's snapshot, and restore the marker in that case. Other
// sessions never see the intermediate state. Serialize first inserts on
// missing keys so a racing stamp cannot slip past the trigger's lookup.
// The SQL below is the frozen snapshot of the columns used by the bridge.
var pendingOwnershipDDL = []string{
	`CREATE OR REPLACE FUNCTION "device-state".inherit_pending_ownership() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'UPDATE' THEN
        UPDATE "device-state".device_states SET deleted_at = OLD.deleted_at
        WHERE tenant_id = NEW.tenant_id AND id = NEW.id AND deleted_at IS NULL
          AND last_activity_time IS NULL AND presence_time IS NULL;
        RETURN NULL;
    END IF;
    IF EXISTS (SELECT FROM "device-state".device_states
               WHERE tenant_id = NEW.tenant_id AND device_token = NEW.device_token AND deleted_at IS NULL) THEN
        RETURN NEW;
    END IF;
    PERFORM pg_advisory_xact_lock(hashtext(NEW.tenant_id), hashtext(NEW.device_token));
    IF NEW.deleted_at IS NULL THEN
        UPDATE "device-state".device_states SET deleted_at = NULL
        WHERE tenant_id = NEW.tenant_id AND device_token = NEW.device_token AND deleted_at = 'epoch';
        IF FOUND THEN
            RETURN NULL;
        END IF;
    END IF;
    RETURN NEW;
END;
$$;`,
	`CREATE OR REPLACE TRIGGER inherit_pending_ownership BEFORE INSERT ON "device-state".device_states
FOR EACH ROW EXECUTE FUNCTION "device-state".inherit_pending_ownership();`,
	`DROP TRIGGER IF EXISTS restore_pending_ownership ON "device-state".device_states;`,
	`CREATE CONSTRAINT TRIGGER restore_pending_ownership AFTER UPDATE OF deleted_at ON "device-state".device_states
DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (OLD.deleted_at = to_timestamp(0) AND NEW.deleted_at IS NULL)
EXECUTE FUNCTION "device-state".inherit_pending_ownership();`,
}

func newPendingOwnershipBridge() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20261215120000",
		Migrate: func(db *gorm.DB) error {
			return db.Transaction(func(tx *gorm.DB) error {
				if err := tx.Exec("SET LOCAL lock_timeout = '5s'").Error; err != nil {
					return err
				}
				for _, ddl := range pendingOwnershipDDL {
					if err := tx.Exec(ddl).Error; err != nil {
						return err
					}
				}
				return nil
			})
		},
	}
}
