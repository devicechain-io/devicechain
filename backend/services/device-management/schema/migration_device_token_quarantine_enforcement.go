// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewDeviceTokenQuarantineEnforcementSchema())

// Keep enrollment authorization off devices. Old pods can keep reusing
// prepared SELECT * statements across this migration.
type deviceCertificateReset struct {
	TenantId    string    `gorm:"primaryKey;size:128;not null"`
	DeviceId    uint      `gorm:"primaryKey;autoIncrement:false;not null"`
	RequestedAt time.Time `gorm:"not null"`
}

type deviceTokenIncarnation struct {
	TenantId   string `gorm:"primaryKey;size:128;not null"`
	Token      string `gorm:"primaryKey;size:128;not null"`
	Generation int64  `gorm:"not null"`
	DeviceId   *uint
	OpenedAt   *time.Time
}

func NewDeviceTokenQuarantineEnforcementSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270112160017",
		Migrate: func(tx *gorm.DB) error {
			if err := tx.AutoMigrate(&deviceCertificateReset{}, &deviceTokenIncarnation{}); err != nil || tx.Dialector.Name() != "postgres" {
				return err
			}
			return tx.Transaction(func(tx *gorm.DB) error {
				for _, sql := range []string{
					`CREATE SEQUENCE IF NOT EXISTS "device-management".device_token_deletion_generation`,
					`ALTER TABLE "device-management".device_token_tombstones
						ADD COLUMN IF NOT EXISTS generation bigint NOT NULL DEFAULT nextval('"device-management".device_token_deletion_generation'),
						ADD COLUMN IF NOT EXISTS recovery_xid text,
						ADD COLUMN IF NOT EXISTS first_sweep_at timestamptz,
						ADD COLUMN IF NOT EXISTS sweep_safe_after timestamptz`,
					`INSERT INTO "device-management".device_token_incarnations (tenant_id, token, generation)
						SELECT tenant_id, token, generation FROM "device-management".device_token_tombstones
						ON CONFLICT (tenant_id, token) DO NOTHING`,
					deviceTokenQuarantineTriggerFunction,
					`CREATE OR REPLACE TRIGGER device_token_quarantine
						AFTER INSERT OR DELETE OR UPDATE OF tenant_id, token, deleted_at
						ON "device-management".devices FOR EACH ROW
						EXECUTE FUNCTION "device-management".enforce_device_token_quarantine()`,
					openDeviceTokenIncarnationFunction,
					`DROP TRIGGER IF EXISTS open_device_token_incarnation ON "device-management".device_token_incarnations`,
					`CREATE CONSTRAINT TRIGGER open_device_token_incarnation
						AFTER UPDATE ON "device-management".device_token_incarnations
						DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
						WHEN (NEW.generation > 0 AND NEW.device_id IS NOT NULL AND NEW.opened_at IS NULL)
						EXECUTE FUNCTION "device-management".open_device_token_incarnation()`,
				} {
					if err := tx.Exec(sql).Error; err != nil {
						return err
					}
				}
				return nil
			})
		},
		Rollback: func(tx *gorm.DB) error {
			if tx.Dialector.Name() == "postgres" {
				for _, sql := range []string{
					`DROP TRIGGER IF EXISTS open_device_token_incarnation ON "device-management".device_token_incarnations`,
					`DROP FUNCTION IF EXISTS "device-management".open_device_token_incarnation()`,
					`DROP TRIGGER IF EXISTS device_token_quarantine ON "device-management".devices`,
					`DROP FUNCTION IF EXISTS "device-management".enforce_device_token_quarantine()`,
					`ALTER TABLE "device-management".device_token_tombstones
						DROP COLUMN IF EXISTS recovery_xid, DROP COLUMN IF EXISTS generation,
						DROP COLUMN IF EXISTS first_sweep_at, DROP COLUMN IF EXISTS sweep_safe_after`,
					`DROP SEQUENCE IF EXISTS "device-management".device_token_deletion_generation`,
				} {
					if err := tx.Exec(sql).Error; err != nil {
						return err
					}
				}
			}
			return dropTables(tx, []string{"device_token_incarnations", "device_certificate_resets"})
		},
	}
}

// The live token's unique index serializes admissions against deletion of
// the previous live row. The AFTER trigger checks the tombstone after that
// index has accepted the write. A hard delete of an already soft-deleted row
// never refreshes the tombstone. A tenant with a standing erasure fence is
// already unavailable and its purge must not create new retained data.
const deviceTokenQuarantineTriggerFunction = `
CREATE OR REPLACE FUNCTION "device-management".enforce_device_token_quarantine()
RETURNS trigger LANGUAGE plpgsql AS $function$
DECLARE
    withdrew boolean := false;
    acquiring boolean := false;
    saved_xid text;
    deleted_generation bigint;
BEGIN
    CASE TG_OP
        WHEN 'INSERT' THEN acquiring := NEW.deleted_at IS NULL;
        WHEN 'DELETE' THEN withdrew := OLD.deleted_at IS NULL;
        WHEN 'UPDATE' THEN
            withdrew := OLD.deleted_at IS NULL AND (NEW.deleted_at IS NOT NULL
                OR (OLD.tenant_id, OLD.token) IS DISTINCT FROM (NEW.tenant_id, NEW.token));
            acquiring := NEW.deleted_at IS NULL AND (OLD.deleted_at IS NOT NULL
                OR (OLD.tenant_id, OLD.token) IS DISTINCT FROM (NEW.tenant_id, NEW.token));
    END CASE;
    IF withdrew THEN
        DELETE FROM "device-management".device_certificate_resets
        WHERE tenant_id = OLD.tenant_id AND device_id = OLD.id;
        IF NOT EXISTS (SELECT 1 FROM "device-management".purged_tenants
                       WHERE token = OLD.tenant_id AND completed_at IS NULL) THEN
            INSERT INTO "device-management".device_token_tombstones AS tombstones
                (tenant_id, token, deleted_at, strict_mqtt, awaiting_session_end, recovery_fingerprint)
            VALUES (OLD.tenant_id, OLD.token, clock_timestamp(), false, true, '')
            ON CONFLICT (tenant_id, token) DO UPDATE SET
                deleted_at = EXCLUDED.deleted_at,
                generation = EXCLUDED.generation,
                strict_mqtt = false,
                awaiting_session_end = true,
                barrier_sequence = NULL,
                barrier_epoch = NULL,
                drained_at = NULL,
                recovery_fingerprint = '',
                recovery_xid = NULL,
                first_sweep_at = NULL,
                sweep_safe_after = NULL
            RETURNING tombstones.generation INTO deleted_generation;
            INSERT INTO "device-management".device_token_incarnations (tenant_id, token, generation)
            VALUES (OLD.tenant_id, OLD.token, deleted_generation)
            ON CONFLICT (tenant_id, token) DO UPDATE SET
                generation = EXCLUDED.generation, device_id = NULL, opened_at = NULL;
        END IF;
    END IF;
    IF acquiring THEN
        SELECT recovery_xid INTO saved_xid
        FROM "device-management".device_token_tombstones
        WHERE tenant_id = NEW.tenant_id AND token = NEW.token FOR UPDATE;
        IF FOUND THEN
            IF saved_xid IS DISTINCT FROM pg_current_xact_id()::text THEN
                RAISE EXCEPTION USING ERRCODE = 'DC001', MESSAGE = 'device token is quarantined';
            END IF;
            DELETE FROM "device-management".device_token_tombstones
            WHERE tenant_id = NEW.tenant_id AND token = NEW.token;
        END IF;
        -- An older REPEATABLE READ snapshot cannot see a tombstone inserted
        -- after it began. The unique incarnation row forces a serialization
        -- refusal even in that snapshot.
        INSERT INTO "device-management".device_token_incarnations
            (tenant_id, token, generation, device_id)
        VALUES (NEW.tenant_id, NEW.token, 0, NEW.id)
        ON CONFLICT (tenant_id, token) DO UPDATE SET device_id = EXCLUDED.device_id, opened_at = NULL;
    END IF;
    RETURN NULL;
END;
$function$
`

// Stamp at the end of the recovery transaction. The insert may precede commit
// by arbitrarily long, during which a report may still belong to the old device.
const openDeviceTokenIncarnationFunction = `
CREATE OR REPLACE FUNCTION "device-management".open_device_token_incarnation()
RETURNS trigger LANGUAGE plpgsql AS $function$
BEGIN
    UPDATE "device-management".device_token_incarnations
    SET opened_at = clock_timestamp()
    WHERE tenant_id = NEW.tenant_id AND token = NEW.token AND generation = NEW.generation
      AND device_id = NEW.device_id AND opened_at IS NULL;
    RETURN NULL;
END;
$function$
`
