// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewControlWriterAdmissionSchema())

// The area migration owner administers both relations. At this stage the
// existing owner-mode logins still overlap. No serving role is provisioned
// here and neither the installer nor replay raises the protocol.
type writerAdmissionSnapshot struct {
	Singleton                   bool
	MinimumProtocol, Generation int64
	RaisedAt                    *time.Time
	InstalledXid                int64
	TenantID                    *string `gorm:"size:128;check:tenant_id IS NULL"`
}

// TableName lets the raw-SQL guards see the always-NULL tenant marker.
func (writerAdmissionSnapshot) TableName() string { return "control_writer_admission" }

func (writerAdmissionSnapshot) ddl() string {
	return `CREATE TABLE "device-management".control_writer_admission (
 singleton boolean PRIMARY KEY CHECK (singleton),
 minimum_protocol bigint NOT NULL CHECK (minimum_protocol >= 0),
 generation bigint NOT NULL CHECK (generation >= 0),
 raised_at timestamptz,
 installed_xid bigint NOT NULL CHECK (installed_xid > 0),
 tenant_id varchar(128) CHECK (tenant_id IS NULL),
 CHECK ((minimum_protocol = 0) = (raised_at IS NULL) AND (raised_at IS NULL OR isfinite(raised_at)))
)`
}

type writerGenerationSnapshot struct {
	RoleName  string
	Principal uint32
	Protocol  int64
	TenantID  *string `gorm:"size:128;check:tenant_id IS NULL"`
}

func (writerGenerationSnapshot) TableName() string { return "control_writer_generations" }

func (writerGenerationSnapshot) ddl() string {
	return `CREATE TABLE "device-management".control_writer_generations (
 role_name name PRIMARY KEY CHECK (role_name <> ''),
 principal oid NOT NULL UNIQUE CHECK (principal <> 0),
 protocol bigint NOT NULL CHECK (protocol > 0),
 tenant_id varchar(128) CHECK (tenant_id IS NULL)
)`
}

// The lock and login lookup are separate commands in a VOLATILE function.
// READ COMMITTED gets a fresh registration snapshot after a wait. Stricter
// snapshots fail serialization on the changed singleton, even on revocation.
//
// A REPEATABLE READ or SERIALIZABLE snapshot taken before this migration
// committed sees neither the singleton nor its table's pg_class row (an SQL
// catalog scan uses the same snapshot, while the regclass lookup does not).
// Such a writer started before the interlock existed and is admitted exactly
// as it was then. A floor row missing from a snapshot that does see the table
// is refused. dc_preserve_writer_floor keeps the first raise waiting for every
// transaction that could still take this path.
const writerAdmissionSource = `
DECLARE
  minimum bigint;
BEGIN
  SELECT minimum_protocol INTO minimum
    FROM "device-management".control_writer_admission WHERE singleton FOR SHARE;
  IF NOT FOUND THEN
    IF EXISTS (SELECT FROM pg_catalog.pg_class
      WHERE oid = '"device-management".control_writer_admission'::pg_catalog.regclass) THEN
      RAISE EXCEPTION 'missing control writer floor' USING ERRCODE = 'DCA02';
    END IF;
    RETURN NULL;
  END IF;
  IF minimum > 0 AND NOT EXISTS (
    SELECT FROM "device-management".control_writer_generations w
    JOIN pg_catalog.pg_roles r ON r.oid = w.principal AND r.rolname = w.role_name
    WHERE r.rolname = session_user AND r.rolcanlogin AND w.protocol >= minimum
  ) THEN
    RAISE EXCEPTION 'writer below control protocol floor' USING ERRCODE = 'DCA01';
  END IF;
  RETURN NULL;
END
`

// Stamp every change in the database. Reject actual deletes row by row so
// a legacy purge can still issue its zero-match tenant DELETE.
//
// The first raise is refused (DCA03) while any transaction that may predate the
// installation is open. A strict snapshot that does not see the installing
// transaction has an xmin no newer than it, and keeps that xmin until it ends,
// with or without an xid of its own. That also covers a writer the guard let
// through at floor 0 for want of a visible singleton. Once every such
// transaction has ended, no new one can appear: a snapshot can be imported only
// from a transaction that is still open.
//
//   - pg_stat_activity shows backend_xid and backend_xmin to every role, unlike
//     the query text, so another role's session cannot hide.
//   - A prepared transaction advertises no xmin, so any in this database refuses.
//     It is read after the sessions: a transaction prepared in between is still
//     found in one of the two.
//   - An xid in another database holds back every snapshot's xmin, so it can delay
//     the raise. It cannot let one through.
//   - xids are widened around the current one, so wraparound cannot reorder them.
//     A stamp ahead of the current xid came from another cluster (a logical
//     restore): it refuses until the next floor-0 change stamps this one.
const writerFloorSource = `
DECLARE
  current_xid bigint;
  session_pid integer;
BEGIN
  IF TG_OP <> 'UPDATE' OR NEW.minimum_protocol < OLD.minimum_protocol THEN
    RAISE EXCEPTION 'cannot remove or lower control writer floor' USING ERRCODE = 'DCA02';
  END IF;
  NEW.generation := OLD.generation + 1;
  NEW.raised_at := CASE WHEN NEW.minimum_protocol > OLD.minimum_protocol
    THEN clock_timestamp() ELSE OLD.raised_at END;
  NEW.installed_xid := OLD.installed_xid;
  IF OLD.minimum_protocol = 0 THEN
    current_xid := pg_catalog.pg_current_xact_id()::text::bigint;
    IF NEW.minimum_protocol = 0 THEN
      IF OLD.installed_xid > current_xid THEN
        NEW.installed_xid := current_xid;
      END IF;
      RETURN NEW;
    END IF;
    PERFORM pg_catalog.pg_stat_clear_snapshot();
    SELECT a.pid INTO session_pid FROM pg_catalog.pg_stat_activity a
      CROSS JOIN LATERAL (VALUES (a.backend_xid), (a.backend_xmin)) held(xid)
      WHERE a.datid = (SELECT oid FROM pg_catalog.pg_database WHERE datname = current_database())
        AND held.xid IS NOT NULL
        AND current_xid - (((current_xid - held.xid::text::bigint + 2147483648) & 4294967295) - 2147483648)
          <= OLD.installed_xid
      LIMIT 1;
    IF FOUND THEN
      RAISE EXCEPTION 'a transaction may predate the control writer interlock' USING ERRCODE = 'DCA03',
        DETAIL = pg_catalog.format('Session %s is still open.', session_pid),
        HINT = 'Raise the floor again when it has ended.';
    END IF;
    IF EXISTS (SELECT FROM pg_catalog.pg_prepared_xacts WHERE database = current_database()) THEN
      RAISE EXCEPTION 'a transaction may predate the control writer interlock' USING ERRCODE = 'DCA03',
        DETAIL = 'A prepared transaction is still open in this database.',
        HINT = 'Commit it or roll it back, then raise the floor again.';
    END IF;
  END IF;
  RETURN NEW;
END
`

// TRUNCATE is refused: it would lock the registrations before the singleton,
// the reverse of the guard's order. Revoke row by row instead.
const writerRegistrationSource = `
BEGIN
  IF TG_OP = 'TRUNCATE' THEN
    RAISE EXCEPTION 'cannot truncate control writer registrations' USING ERRCODE = 'DCA02';
  END IF;
  UPDATE "device-management".control_writer_admission SET generation = generation + 1 WHERE singleton;
  IF NOT FOUND THEN
    RAISE EXCEPTION 'missing control writer floor' USING ERRCODE = 'DCA02';
  END IF;
  RETURN NULL;
END
`

const writerRelations = "control_admission_policies control_activation_stages control_activation_identities " +
	"control_activation_releases control_activation_undo control_activation_aborts control_delivery_holds " +
	"control_admission_journal control_budget_scopes " +
	"control_hold_intents control_claims control_claim_heads control_claim_events entity_attributes device_configuration_revisions"

// ControlWriterRelations names the tables the statement guard is attached to.
func ControlWriterRelations() []string { return strings.Fields(writerRelations) }

const writerSchema = `"device-management".`

// NewControlWriterAdmissionSchema installs the interlock atomically under
// the owner wrapper. A lost marker verifies what committed. Never reseed a
// missing singleton, repair a partial catalog or overwrite registrations.
//
// At a stable floor of 0 the new guard accepts the existing owner-mode writers.
// It is not without effect there. It holds the singleton FOR SHARE, which needs
// UPDATE on a table only the owner can write. A registration change updates that
// row, so a strict snapshot older than the change fails with 40001. Each route's
// own guard keeps its rules, READ COMMITTED for shared attributes among them.
//
// Before anyone raises the floor, old and new pods need DISTINCT serving logins.
// They share the owner login today, so registering it would admit both, and a
// restricted login cannot lock the singleton under the current grants.
func NewControlWriterAdmissionSchema() *gormigrate.Migration {
	// The locks remember across attempts which table was busy.
	locks := rdb.TableLocks{}
	for _, table := range ControlWriterRelations() {
		locks.Tables = append(locks.Tables, writerSchema+table)
	}
	return boundedOwnerMigration("20270414000101", writerInstallAttempts, func(tx *gorm.DB) error {
		var installed bool
		if err := tx.Raw(`SELECT pg_catalog.to_regclass('"device-management".control_writer_admission') IS NOT NULL`).Scan(&installed).Error; err != nil {
			return err
		}
		if !installed {
			// Live writers and a tenant purge take these tables in orders that no
			// single install order satisfies. Take every lock before the first change.
			if err := locks.Acquire(tx); err != nil {
				return err
			}
			if err := installWriterAdmission(tx); err != nil {
				return err
			}
		}
		return CheckControlWriterAdmission(tx)
	})
}

// writerInstallAttempts bounds the attempts to find every guarded table free of
// writers. One waits at most rdb.TableLockWait, so they end inside the wrapper's
// 30 seconds and the caller sees the lock error.
const writerInstallAttempts = 60

// installWriterAdmission creates the interlock and attaches the statement guard.
// The caller already holds every lock these statements need on a guarded table.
func installWriterAdmission(tx *gorm.DB) error {
	for _, q := range []string{
		writerAdmissionSnapshot{}.ddl(), writerGenerationSnapshot{}.ddl(),
		`REVOKE ALL ON "device-management".control_writer_admission, "device-management".control_writer_generations FROM PUBLIC`,
		`INSERT INTO "device-management".control_writer_admission(singleton, minimum_protocol, generation, installed_xid) VALUES (true,0,0,pg_catalog.pg_current_xact_id()::text::bigint)`,
	} {
		if err := tx.Exec(q).Error; err != nil {
			return err
		}
	}
	for _, fn := range []struct{ name, body string }{
		{"dc_admit_control_writer", writerAdmissionSource},
		{"dc_preserve_writer_floor", writerFloorSource},
		{"dc_change_writer_registration", writerRegistrationSource},
	} {
		name := writerSchema + fn.name + "()"
		if err := tx.Exec("CREATE FUNCTION " + name + " RETURNS trigger LANGUAGE plpgsql SET search_path = pg_catalog AS $writer$" + fn.body + "$writer$; REVOKE ALL ON FUNCTION " + name + " FROM PUBLIC").Error; err != nil {
			return err
		}
	}
	install := func(table, trigger, events, level, fn string) error {
		rel := writerSchema + table
		return tx.Exec("CREATE TRIGGER " + trigger + " " + events + " ON " + rel + " FOR EACH " + level + " EXECUTE FUNCTION " + writerSchema + fn + "(); ALTER TABLE " + rel + " ENABLE ALWAYS TRIGGER " + trigger).Error
	}
	if err := install("control_writer_admission", "dc_preserve_writer_floor", "BEFORE UPDATE OR DELETE", "ROW", "dc_preserve_writer_floor"); err != nil {
		return err
	}
	if err := install("control_writer_admission", "dc_no_truncate_writer_floor", "BEFORE TRUNCATE", "STATEMENT", "dc_preserve_writer_floor"); err != nil {
		return err
	}
	if err := install("control_writer_generations", "dc_change_writer_registration", "AFTER INSERT OR UPDATE OR DELETE", "ROW", "dc_change_writer_registration"); err != nil {
		return err
	}
	if err := install("control_writer_generations", "dc_truncate_writer_registrations", "BEFORE TRUNCATE", "STATEMENT", "dc_change_writer_registration"); err != nil {
		return err
	}
	for _, table := range ControlWriterRelations() {
		if err := install(table, "dc_admit_control_writer", "BEFORE INSERT OR UPDATE OR DELETE OR TRUNCATE", "STATEMENT", "dc_admit_control_writer"); err != nil {
			return err
		}
	}
	return nil
}

// CheckControlWriterAdmission pins the instance tables, privileges, routines
// and every attachment. The floor value itself is mutable administrative data.
func CheckControlWriterAdmission(tx *gorm.DB) error {
	if err := checkControlTable(tx, "control_writer_admission", "1024613c7f2330f2e021ae37ffd3b94ef9c93eee31f5fd6fee09a871b93e1664"); err != nil {
		return err
	}
	if err := checkControlTable(tx, "control_writer_generations", "c4cfa73110989bd5dbf7b739b610c26939651c99391790dfade47df3bcd958a8"); err != nil {
		return err
	}
	var ok bool
	if err := tx.Raw(writerCatalog, writerRelations, writerAdmissionSource, writerFloorSource, writerRegistrationSource).Scan(&ok).Error; err != nil {
		return err
	}
	if !ok {
		return errors.New("unexpected device-management control writer admission catalog")
	}
	return nil
}

type writerCatalogKey struct{}

// writerCatalogPass verifies the interlock once for a run of checks. The checks
// given the returned handle reuse that answer, so one readiness pass does not
// repeat the whole inspection for every table inside its short budget. It reports
// whether the interlock is installed.
func writerCatalogPass(tx *gorm.DB) (*gorm.DB, bool, error) {
	ctx := tx.Statement.Context
	if installed, ok := ctx.Value(writerCatalogKey{}).(bool); ok {
		return tx, installed, nil
	}
	var installed bool
	if err := tx.Raw(`SELECT pg_catalog.to_regclass('"device-management".control_writer_admission') IS NOT NULL`).Scan(&installed).Error; err != nil {
		return nil, false, err
	}
	if installed {
		if err := CheckControlWriterAdmission(tx); err != nil {
			return nil, false, err
		}
	}
	return tx.WithContext(context.WithValue(ctx, writerCatalogKey{}, installed)), installed, nil
}

// Historical validators also check today's owner and readiness evidence.
// Preserve the original projection until the new catalog exists. Only a
// fully verified interlock can account for the extra statement triggers.
func writerTableCatalog(tx *gorm.DB, original string) (string, error) {
	_, installed, err := writerCatalogPass(tx)
	if err != nil || !installed {
		return original, err
	}
	return strings.Replace(original, "ON tgrelid=rel.oid", "ON tgrelid=rel.oid AND tgname <> 'dc_admit_control_writer'", 1), nil
}

// Match the full set by relation and trigger, including unexpected uses of
// our functions. Masks include timing, row/statement level and all events.
const writerCatalog = `WITH area AS (
 SELECT oid, nspowner FROM pg_catalog.pg_namespace WHERE nspname='device-management'
), expected(rel,trg,mask,fn) AS (
 SELECT unnest(string_to_array(?, ' ')), 'dc_admit_control_writer', 62, 'dc_admit_control_writer'
 UNION ALL VALUES
 ('control_writer_admission','dc_preserve_writer_floor',27,'dc_preserve_writer_floor'),
 ('control_writer_admission','dc_no_truncate_writer_floor',34,'dc_preserve_writer_floor'),
 ('control_writer_generations','dc_change_writer_registration',29,'dc_change_writer_registration'),
 ('control_writer_generations','dc_truncate_writer_registrations',34,'dc_change_writer_registration')
), routines(fn,body) AS (
 VALUES ('dc_admit_control_writer',?::text),('dc_preserve_writer_floor',?::text),('dc_change_writer_registration',?::text)
), actual AS (
 SELECT c.relname::text rel,t.tgname::text trg,t.tgtype mask,p.proname::text fn,
  (c.relnamespace=a.oid AND c.relkind='r' AND c.relpersistence='p' AND NOT c.relispartition
   AND NOT t.tgisinternal AND t.tgenabled='A' AND t.tgqual IS NULL AND t.tgattr::text=''
   AND t.tgnargs=0 AND t.tgoldtable IS NULL AND t.tgnewtable IS NULL AND t.tgconstraint=0
   AND p.pronamespace=a.oid AND p.pronargs=0) valid
 FROM area a, pg_catalog.pg_trigger t JOIN pg_catalog.pg_class c ON c.oid=t.tgrelid
 JOIN pg_catalog.pg_proc p ON p.oid=t.tgfoid
 WHERE (c.relnamespace=a.oid AND t.tgname IN (SELECT trg FROM expected))
 OR (p.pronamespace=a.oid AND p.proname IN (SELECT fn FROM routines))
)
SELECT (SELECT count(*) FROM "device-management".control_writer_admission WHERE singleton)=1
 AND NOT EXISTS (SELECT FROM expected FULL JOIN actual USING(rel,trg,mask,fn)
   WHERE expected.rel IS NULL OR actual.valid IS NOT TRUE)
 AND (SELECT count(*)=3 AND bool_and(
   p.proowner=a.nspowner AND p.prosrc=r.body AND p.prokind='f' AND p.pronargs=0
   AND p.prorettype='trigger'::regtype AND NOT p.prosecdef AND NOT p.proisstrict
   AND p.provolatile='v' AND l.lanname='plpgsql'
   AND p.proconfig IS NOT DISTINCT FROM ARRAY['search_path=pg_catalog']
   AND NOT EXISTS (SELECT FROM aclexplode(coalesce(p.proacl,acldefault('f',p.proowner))) x WHERE x.grantee<>p.proowner))
   FROM area a JOIN pg_catalog.pg_proc p ON p.pronamespace=a.oid
   JOIN pg_catalog.pg_language l ON l.oid=p.prolang JOIN routines r ON r.fn=p.proname)
 AND NOT EXISTS (SELECT FROM area a JOIN pg_catalog.pg_class c ON c.relnamespace=a.oid
   WHERE c.relname IN ('control_writer_admission','control_writer_generations')
   AND (c.relowner<>a.nspowner OR EXISTS (SELECT FROM aclexplode(c.relacl) x WHERE x.grantee<>c.relowner)
     OR EXISTS (SELECT FROM pg_catalog.pg_attribute WHERE attrelid=c.oid AND attacl IS NOT NULL)))`
