// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"errors"
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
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
		ID: "20270410000033",
		Migrate: func(db *gorm.DB) error {
			return db.Transaction(func(tx *gorm.DB) error {
				if err := tx.Exec("SET LOCAL lock_timeout = '500ms'").Error; err != nil {
					return err
				}
				if err := tx.AutoMigrate(&unitReplacementSnapshot{}); err != nil {
					return err
				}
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
 WHERE t.tgrelid='"device-management".device_replacements'::regclass
 AND t.tgname='block_unprepared_replacement' AND t.tgenabled='A'
 AND t.tgtype=7 AND t.tgqual IS NULL AND t.tgnargs=0
 AND p.oid='"device-management".block_unprepared_replacement()'::regprocedure
 AND l.lanname='plpgsql' AND NOT p.prosecdef AND p.provolatile='v'
 AND p.proconfig IS NULL AND p.prosrc=?)`, unitOperationBody).Scan(&installed).Error
	if err != nil {
		return err
	}
	if !installed {
		return errors.New("replacement journal veto is missing, not ENABLE ALWAYS, or incompatible: re-arm it with " +
			"ALTER TABLE \"device-management\".device_replacements ENABLE ALWAYS TRIGGER block_unprepared_replacement " +
			"signed in as the instance's database owner, or, if the trigger is missing, delete the row with id 20270410000033 " +
			"from device_management_migrations so the upgrade reinstalls it; then run dcctl upgrade again")
	}
	return nil
}
