// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"errors"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// AttributeWriterOriginFunctionSource is the body of dc_require_attr_protocol_origin, byte for byte.
// Like AttributeWriterProtocolFunctionSource it is exported only so that the activation check can
// compare a hash of what the database holds with a hash of what this release ships (a test in the
// model package holds the two in step), and nothing may build SQL from it.
//
// 🔴 THIS BODY IS FROZEN THE MOMENT IT SHIPS, for the same reason the first guard's is: an
// already-migrated database keeps the old text, so an edit would read as NOT INSTALLED. A change to
// the rule is a new function and a new appended migration.
//
// The rule: a write that touches a device's SHARED attribute row, in either image, must carry the
// writer-protocol marker, and the marker must NOT be the value this session started with. A value
// the session started with came from a default (ALTER DATABASE/ROLE ... SET, a client's startup
// options, the server configuration), not from a protocol writer, and PostgreSQL applies those when
// a session STARTS: removing the default leaves every session opened under it still marked, for as
// long as the session lives. The first guard cannot see the difference, because current_setting
// returns the same '1' either way, and a catalog inspection cannot see sessions at all. This one
// asks the session itself: SET LOCAL ... TO DEFAULT puts the session's start value in place inside
// a subtransaction, which is then rolled back, so the protocol writer's own mark is untouched.
// A session whose start value is '1' is refused (SQLSTATE DCAP2) whether or not it marked, until
// it reconnects; a protocol writer in any other session is not in the way.
//
// The subtransaction writes nothing, so it is never assigned a transaction id and does not count
// towards the per-backend subtransaction cache.
const AttributeWriterOriginFunctionSource = `
DECLARE
  shared boolean := false;
  started_with text;
BEGIN
  IF TG_OP IN ('INSERT', 'UPDATE') THEN
    IF NEW.entity_type = 'device' AND NEW.scope = 'SHARED' THEN
      shared := true;
    END IF;
  END IF;
  IF TG_OP IN ('UPDATE', 'DELETE') THEN
    IF OLD.entity_type = 'device' AND OLD.scope = 'SHARED' THEN
      shared := true;
    END IF;
  END IF;
  IF shared THEN
    IF current_setting('devicechain.attr_protocol', true) IS DISTINCT FROM '1' THEN
      RAISE EXCEPTION 'device attribute write without the writer protocol marker'
        USING ERRCODE = 'DCAP1';
    END IF;
    BEGIN
      SET LOCAL devicechain.attr_protocol TO DEFAULT;
      started_with := current_setting('devicechain.attr_protocol', true);
      RAISE EXCEPTION USING ERRCODE = 'DCAP0';
    EXCEPTION WHEN SQLSTATE 'DCAP0' THEN
      NULL;
    END;
    IF started_with IS NOT DISTINCT FROM '1' THEN
      RAISE EXCEPTION 'device attribute write from a session that started with the writer protocol marker already set by a default'
        USING ERRCODE = 'DCAP2',
              HINT = 'Remove the default for devicechain.attr_protocol, then reconnect the session.';
    END IF;
  END IF;
  IF TG_OP = 'DELETE' THEN
    RETURN OLD;
  END IF;
  RETURN NEW;
END;
`

// NewAttributeWriterOriginSchema installs the second database guard of the device attribute writer
// protocol: a BEFORE INSERT OR UPDATE OR DELETE row trigger on entity_attributes, enabled ALWAYS,
// that refuses (SQLSTATE DCAP2) a write to a device's SHARED row from a session whose marker was
// set by a default when it started, and (DCAP1) one with no marker at all.
//
// # Why a second trigger and not a new body for the first
//
// The pods of the previous release take part in the protocol during a rolling upgrade, and their
// activation check looks for the first guard by name AND body hash. Replacing that body would make
// every old pod read the guard as NOT_INSTALLED and stop posting fleet operations until the roll
// completed. Adding a trigger leaves the first guard exactly as they expect it, and their writes,
// marked per transaction, pass both guards. The trigger's name sorts after the first one's, so an
// unmarked write is still refused by the first guard with the code it has always had.
//
// # Re-runnability
//
// Migrations run with UseTransaction:false and replay from the top after a failure. The function is
// CREATE OR REPLACE, the trigger is created only when no trigger of that name exists ON THIS TABLE,
// ENABLE ALWAYS is re-run every time, and a trigger of that name with another shape is refused
// loudly rather than left reading NOT_INSTALLED for ever.
//
// PostgreSQL only: the SQLite unit fixtures have no triggers of this kind and a single writer.
func NewAttributeWriterOriginSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270103120000",
		Migrate: func(tx *gorm.DB) error {
			if tx.Dialector.Name() != "postgres" {
				return nil
			}
			if err := tx.Exec(`CREATE OR REPLACE FUNCTION "device-management".dc_require_attr_protocol_origin() RETURNS trigger
LANGUAGE plpgsql AS $dcap$` + AttributeWriterOriginFunctionSource + `$dcap$`).Error; err != nil {
				return err
			}
			if err := tx.Exec(`DO $dcap$
BEGIN
  IF NOT EXISTS (
    SELECT 1 FROM pg_catalog.pg_trigger
    WHERE tgname = 'dc_enforce_attr_protocol_origin'
      AND tgrelid = '"device-management".entity_attributes'::regclass
      AND NOT tgisinternal
  ) THEN
    CREATE TRIGGER dc_enforce_attr_protocol_origin
      BEFORE INSERT OR UPDATE OR DELETE ON "device-management".entity_attributes
      FOR EACH ROW EXECUTE FUNCTION "device-management".dc_require_attr_protocol_origin();
  END IF;
END
$dcap$`).Error; err != nil {
				return err
			}
			if err := tx.Exec(`ALTER TABLE "device-management".entity_attributes ENABLE ALWAYS TRIGGER dc_enforce_attr_protocol_origin`).Error; err != nil {
				return err
			}
			var ok int64
			if err := tx.Raw(`SELECT count(*) FROM pg_catalog.pg_trigger t
JOIN pg_catalog.pg_proc p ON p.oid = t.tgfoid
JOIN pg_catalog.pg_namespace n ON n.oid = p.pronamespace
WHERE t.tgrelid = '"device-management".entity_attributes'::regclass AND t.tgname = 'dc_enforce_attr_protocol_origin'
  AND NOT t.tgisinternal AND (t.tgtype::integer & 31) = 31 AND t.tgqual IS NULL AND t.tgenabled = 'A'
  AND n.nspname = 'device-management' AND p.proname = 'dc_require_attr_protocol_origin' AND p.prosrc = ?`, AttributeWriterOriginFunctionSource).Scan(&ok).Error; err != nil {
				return err
			}
			if ok != 1 {
				return errors.New("a trigger named dc_enforce_attr_protocol_origin already exists on entity_attributes with another shape: " +
					"drop it and re-run, so the attribute writer origin guard is the one this release ships")
			}
			return nil
		},
		Rollback: func(*gorm.DB) error {
			return errors.New("the attribute writer origin guard cannot be rolled back during rolling upgrades")
		},
	}
}
