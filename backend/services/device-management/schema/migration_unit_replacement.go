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

var _ = MigrationChain.Register(NewUnitReplacementSchema())

// One operation per outgoing generation, retained for replay. No FK from
// this new history to devices: a legacy device deletion must still work.
type unitReplacementSnapshot struct {
	TenantId         string    `gorm:"primaryKey;size:128;not null;uniqueIndex:uix_unit_expected"`
	Operation        string    `gorm:"primaryKey;size:36;not null"`
	DeviceID         uint      `gorm:"not null;uniqueIndex:uix_unit_expected"`
	Expected         uint      `gorm:"not null;uniqueIndex:uix_unit_expected"`
	Actor            string    `gorm:"size:256;not null"`
	PreparedAt       time.Time `gorm:"not null"`
	CommandsClosed   *time.Time
	UpdatesClosed    *time.Time
	QualifiedXid     *string
	Generation       *uint
	CommandsReleased *time.Time
	UpdatesReleased  *time.Time
}

func (unitReplacementSnapshot) TableName() string { return "unit_replacements" }

func NewUnitReplacementSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270412000033",
		Migrate: func(db *gorm.DB) error {
			if err := db.Transaction(func(tx *gorm.DB) error {
				return tx.AutoMigrate(&unitReplacementSnapshot{})
			}); err != nil {
				return err
			}
			return rdb.AlterBusyTable(db.Statement.Context, db, `"device-management".device_replacements`, func(tx *gorm.DB) error {
				if err := tx.Exec(requireUnitOperation).Error; err != nil {
					return err
				}
				if err := tx.Exec(`CREATE OR REPLACE TRIGGER block_unprepared_replacement BEFORE INSERT ON "device-management".device_replacements
 FOR EACH ROW EXECUTE FUNCTION "device-management".block_unprepared_replacement()`).Error; err != nil {
					return err
				}
				// ALWAYS: an ordinary trigger does not fire under session_replication_role =
				// replica, and a writer veto that a session setting switches off is no veto.
				// Re-run every time, so a replay re-arms a trigger left at ORIGIN.
				return tx.Exec(`ALTER TABLE "device-management".device_replacements ENABLE ALWAYS TRIGGER block_unprepared_replacement`).Error
			})
		},
		Rollback: func(*gorm.DB) error { return errors.New("cannot remove the physical replacement writer fence") },
	}
}

// Authenticate the prepared transition, not just the presence of a setting.
// The committing transaction pins qualification under the device and
// operation locks BEFORE any credential DML. No fresh device lock here:
// the old writer might already hold credential locks. An old writer has
// neither a transaction-local name nor this transaction's qualification.
const requireUnitOperation = `CREATE OR REPLACE FUNCTION "device-management".block_unprepared_replacement() RETURNS trigger
    LANGUAGE plpgsql
    AS $$` + unitOperationBody + `$$;`

const unitOperationBody = `
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM "device-management".unit_replacements u
        WHERE u.tenant_id = NEW.tenant_id AND u.device_id = NEW.device_id
          AND u.operation = NULLIF(current_setting('devicechain.replacement_operation', true), '')
          AND u.qualified_xid = pg_current_xact_id()::text
          AND u.commands_closed IS NOT NULL AND u.updates_closed IS NOT NULL
          AND u.generation IS NULL AND NEW.id > u.expected
          AND u.expected = COALESCE((SELECT max(r.id) FROM "device-management".device_replacements r
              WHERE r.tenant_id = NEW.tenant_id AND r.device_id = NEW.device_id), 0)
    ) THEN
        RAISE EXCEPTION 'physical replacement requires a qualified operation and owner acknowledgements' USING ERRCODE = '23514';
    END IF;
    RETURN NEW;
END;
`

// CheckUnitVeto checks the live trigger even when gormigrate finds a marker
// and skips the migration. Leave unrelated AFTER triggers (eSIM) alone.
func CheckUnitVeto(db *gorm.DB) error {
	var installed bool
	err := db.Raw(`SELECT EXISTS (
 SELECT 1 FROM pg_catalog.pg_trigger t
 JOIN pg_catalog.pg_proc p ON p.oid=t.tgfoid
 JOIN pg_catalog.pg_language l ON l.oid=p.prolang
 WHERE t.tgrelid=to_regclass('"device-management".device_replacements')
 AND t.tgname='block_unprepared_replacement' AND t.tgenabled='A'
 AND t.tgtype=7 AND t.tgqual IS NULL AND t.tgnargs=0
 AND p.oid=to_regprocedure('"device-management".block_unprepared_replacement()')
 AND l.lanname='plpgsql' AND NOT p.prosecdef AND p.provolatile='v'
 AND p.proconfig IS NULL AND p.prosrc=?)`, unitOperationBody).Scan(&installed).Error
	if err != nil {
		return err
	}
	if !installed {
		return errors.New(unitVetoRepair)
	}
	return nil
}

// unitVetoRepair is what CheckUnitVeto answers whenever the veto is not exactly the one migration
// 20270412000033 installs: missing (trigger or function), not ENABLE ALWAYS, or drifted (another
// event, a condition, or another function body). The catalog lookups use to_regclass and
// to_regprocedure, so a missing function reaches this message instead of a cast error.
const unitVetoRepair = "replacement journal veto is missing, not ENABLE ALWAYS, or altered. " +
	"Sign in to the instance's database with the login in Secret dci-<instance>-rdb-dm-serve, which acts as the owner of this schema. " +
	"If the trigger and function are otherwise intact and only switched off, re-arm it: " +
	`ALTER TABLE "device-management".device_replacements ENABLE ALWAYS TRIGGER block_unprepared_replacement. ` +
	"If the trigger or its function is missing, or either was changed (another event, a condition or another function body), " +
	"ENABLE ALWAYS does not help: have the upgrade reinstall both by deleting exactly one row, " +
	`DELETE FROM "device-management".device_management_migrations WHERE id = '20270412000033' (it must report DELETE 1), ` +
	"then run dcctl upgrade again; the preflight re-applies the migration and checks the veto before any pod rolls"
