// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"errors"

	"github.com/devicechain-io/dc-microservice/rdb"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewDeviceCredentialPriorUnitSchema())

// NewDeviceCredentialPriorUnitSchema records which of a device's credentials belong to hardware
// that has been replaced.
//
//   - device_credentials.prior_unit: the credential existed when the device's hardware was
//     replaced. An operator may enable such a credential again, and the unit holding it then
//     connects as it always could, but it is never taken for the unit now in the field.
//   - device_replacements.prior_unit_enabled: a credential of earlier hardware is enabled on the
//     device now, so a session of the outgoing unit can still be opened.
//   - device_replacements.prior_unit_released_at: when the last such credential stopped being
//     usable (disabled, deleted or moved to another device). A session it opened can outlive that
//     by its grant, so the ordinary report topic counts from this time as it does from the swap's.
//
// A credential moved to another device loses its mark, and moved back it does not regain it: the
// operator moving it says whose it is now, and a move back is a second such statement.
//
// 🔑 TRIGGERS, NOT CODE, MAINTAIN BOTH, so a replacement or an edit made by a pod of the previous
// release during the rollout is recorded too. Both columns have constant defaults, so adding them
// rewrites nothing and an older pod's inserts still succeed. Every step can be run again.
func NewDeviceCredentialPriorUnitSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270407000001",
		Migrate: func(db *gorm.DB) error {
			// Replacement and renewal both take credentials first. Purge
			// reaches renewals first, so a cycle can require a retry. Never
			// publish just one end of the replacement or renewal protocol.
			ctx := db.Statement.Context
			if err := rdb.AlterBusyTables(ctx, db, rdb.AccessExclusive, []string{
				writerSchema + "device_credentials",
				writerSchema + "device_certificate_renewals",
				writerSchema + "device_replacements",
			}, func(tx *gorm.DB) error {
				for _, ddl := range priorUnitDDL {
					if err := tx.Exec(ddl).Error; err != nil {
						return err
					}
				}
				return nil
			}); err != nil {
				return err
			}
			// After the triggers have committed: a replacement from here on marks its own device.
			// A kill during backfill repeats both statements on the next start.
			// Retry only a rolled-back transaction. Limit each lock wait, never
			// the time spent updating rows while the statements make progress.
			return retryOwnerMigration(ctx, func() error {
				return db.Transaction(func(tx *gorm.DB) error {
					if err := tx.Exec("SET LOCAL lock_timeout = '5s'").Error; err != nil {
						return err
					}
					if err := tx.Exec(markReplacedCredentials).Error; err != nil {
						return err
					}
					return tx.Exec(flagEnabledReplacedCredentials).Error
				})
			})
		},
		Rollback: func(*gorm.DB) error {
			return errors.New("rolling back would lose which credentials belong to replaced hardware")
		},
	}
}

var priorUnitDDL = []string{
	`ALTER TABLE "device-management".device_credentials
		ADD COLUMN IF NOT EXISTS prior_unit boolean NOT NULL DEFAULT false`,
	`ALTER TABLE "device-management".device_replacements
		ADD COLUMN IF NOT EXISTS prior_unit_enabled boolean NOT NULL DEFAULT false`,
	`ALTER TABLE "device-management".device_replacements
		ADD COLUMN IF NOT EXISTS prior_unit_released_at timestamptz`,

	// A replacement: every other credential of the device belongs to earlier hardware. All of them
	// are locked first, in one order, to wait for an edit that is still uncommitted: if it turns out
	// to enable a credential the replacement saw disabled, the check at the end sees that.
	`CREATE OR REPLACE FUNCTION "device-management".mark_prior_unit_credentials() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    PERFORM 1 FROM "device-management".device_credentials
      WHERE tenant_id = NEW.tenant_id AND device_id = NEW.device_id ORDER BY id FOR UPDATE;
    UPDATE "device-management".device_credentials SET prior_unit = true
     WHERE tenant_id = NEW.tenant_id AND device_id = NEW.device_id
       AND token <> NEW.new_credential_token AND NOT prior_unit;
    IF EXISTS (SELECT 1 FROM "device-management".device_credentials
                WHERE tenant_id = NEW.tenant_id AND device_id = NEW.device_id
                  AND prior_unit AND enabled AND deleted_at IS NULL) THEN
        UPDATE "device-management".device_replacements SET prior_unit_enabled = true WHERE id = NEW.id;
    END IF;
    RETURN NULL;
END;
$$;`,
	`CREATE OR REPLACE TRIGGER mark_prior_unit_credentials
    AFTER INSERT ON "device-management".device_replacements
    FOR EACH ROW EXECUTE FUNCTION "device-management".mark_prior_unit_credentials();`,

	// Moving a credential to another device is the operator saying whose it is now.
	`CREATE OR REPLACE FUNCTION "device-management".move_prior_unit_credential() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    NEW.prior_unit := false;
    RETURN NEW;
END;
$$;`,
	`CREATE OR REPLACE TRIGGER move_prior_unit_credential
    BEFORE UPDATE OF device_id ON "device-management".device_credentials
    FOR EACH ROW WHEN (OLD.device_id IS DISTINCT FROM NEW.device_id)
    EXECUTE FUNCTION "device-management".move_prior_unit_credential();`,

	// Enabling one: the row is updated even when the flag is already set, so the enable holds the
	// replacement's lock and a release that runs beside it waits and then sees it.
	`CREATE OR REPLACE FUNCTION "device-management".flag_prior_unit_enabled() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    UPDATE "device-management".device_replacements SET prior_unit_enabled = true
     WHERE id = (SELECT max(id) FROM "device-management".device_replacements
                  WHERE tenant_id = NEW.tenant_id AND device_id = NEW.device_id);
    RETURN NULL;
END;
$$;`,
	`CREATE OR REPLACE TRIGGER flag_prior_unit_enabled
    AFTER UPDATE OF enabled ON "device-management".device_credentials
    FOR EACH ROW WHEN (NEW.prior_unit AND NEW.enabled AND NOT OLD.enabled)
    EXECUTE FUNCTION "device-management".flag_prior_unit_enabled();`,

	// The last enabled credential of earlier hardware stops being usable: disabled, deleted (soft or
	// hard) or moved to another device. The replacement is locked first, then the device's other
	// credentials are read, so an enable running beside this either committed before (and is seen)
	// or waits for this and sets the flag again.
	`CREATE OR REPLACE FUNCTION "device-management".release_prior_unit() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
    latest bigint;
BEGIN
    SELECT max(id) INTO latest FROM "device-management".device_replacements
     WHERE tenant_id = OLD.tenant_id AND device_id = OLD.device_id;
    IF latest IS NULL THEN
        RETURN NULL;
    END IF;
    PERFORM 1 FROM "device-management".device_replacements WHERE id = latest FOR UPDATE;
    IF NOT EXISTS (SELECT 1 FROM "device-management".device_credentials
                    WHERE tenant_id = OLD.tenant_id AND device_id = OLD.device_id
                      AND prior_unit AND enabled AND deleted_at IS NULL) THEN
        UPDATE "device-management".device_replacements
           SET prior_unit_enabled = false, prior_unit_released_at = clock_timestamp()
         WHERE id = latest AND prior_unit_enabled;
    END IF;
    RETURN NULL;
END;
$$;`,
	`CREATE OR REPLACE TRIGGER release_prior_unit
    AFTER UPDATE OF enabled, deleted_at, device_id ON "device-management".device_credentials
    FOR EACH ROW WHEN (OLD.prior_unit AND OLD.enabled AND OLD.deleted_at IS NULL
                       AND (NOT NEW.enabled OR NEW.deleted_at IS NOT NULL OR NEW.device_id IS DISTINCT FROM OLD.device_id))
    EXECUTE FUNCTION "device-management".release_prior_unit();`,
	`CREATE OR REPLACE TRIGGER release_deleted_prior_unit
    AFTER DELETE ON "device-management".device_credentials
    FOR EACH ROW WHEN (OLD.prior_unit AND OLD.enabled AND OLD.deleted_at IS NULL)
    EXECUTE FUNCTION "device-management".release_prior_unit();`,

	// A certificate renewal hands the same unit a new credential, so it carries the mark over.
	`CREATE OR REPLACE FUNCTION "device-management".inherit_prior_unit() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    UPDATE "device-management".device_credentials SET prior_unit = true
     WHERE id = NEW.id AND tenant_id = NEW.tenant_id AND NOT prior_unit
       AND EXISTS (SELECT 1 FROM "device-management".device_credentials pred
                    WHERE pred.id = NEW.predecessor_credential_id AND pred.tenant_id = NEW.tenant_id
                      AND pred.prior_unit);
    RETURN NULL;
END;
$$;`,
	`CREATE OR REPLACE TRIGGER inherit_prior_unit
    AFTER INSERT ON "device-management".device_certificate_renewals
    FOR EACH ROW EXECUTE FUNCTION "device-management".inherit_prior_unit();`,
}

// Replacements made before this release. A credential is older than the swap when its id is below
// the id of the one the swap minted, which was created under the device's lock. If that one has
// since been deleted, the creation time decides.
const markReplacedCredentials = `UPDATE "device-management".device_credentials c SET prior_unit = true
  FROM (SELECT DISTINCT ON (device_id) tenant_id, device_id, occurred_time, new_credential_token
          FROM "device-management".device_replacements ORDER BY device_id, id DESC) r
  LEFT JOIN "device-management".device_credentials minted
    ON minted.tenant_id = r.tenant_id AND minted.device_id = r.device_id AND minted.token = r.new_credential_token
 WHERE c.tenant_id = r.tenant_id AND c.device_id = r.device_id AND NOT c.prior_unit
   AND c.token <> r.new_credential_token
   AND CASE WHEN minted.id IS NULL THEN c.created_at < r.occurred_time ELSE c.id < minted.id END`

const flagEnabledReplacedCredentials = `UPDATE "device-management".device_replacements r SET prior_unit_enabled = true
 WHERE NOT r.prior_unit_enabled
   AND r.id = (SELECT max(id) FROM "device-management".device_replacements l WHERE l.device_id = r.device_id)
   AND EXISTS (SELECT 1 FROM "device-management".device_credentials c
                WHERE c.tenant_id = r.tenant_id AND c.device_id = r.device_id AND c.prior_unit AND c.enabled
                  AND c.deleted_at IS NULL)`
