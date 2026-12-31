// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

// All service inserts target the hypertable at READ COMMITTED. The volatile row
// function gets a fresh snapshot after the statement lock, including when an
// enrollment committed while the INSERT waited. The shared lock lasts through commit.
// It is an advisory lock, not one on parquet_exports: a tenant purge deletes from that
// table inside a long sweep, and must not hold up the inserts of every other tenant.
//
// It then lists the exporting tenants once, for the row trigger's WHEN clause: a lookup per
// reading costs a sixth to a quarter of the insert throughput even when nobody exports. The
// list is read after the lock, so it holds an enrollment the INSERT waited for. '|' is
// nobody and '|a|b|' is those two. '*' is too many to list, and the row function looks each up.
var parquetBegin = fmt.Sprintf(`DECLARE
  exporting text;
BEGIN
  IF current_setting('transaction_isolation') <> 'read committed' THEN
    RAISE EXCEPTION 'Parquet capture requires READ COMMITTED';
  END IF;
  PERFORM pg_catalog.pg_advisory_xact_lock_shared(%d);
  PERFORM nextval('"event-management".export_batch_seq');
  SELECT CASE WHEN count(*) > %d OR bool_or(strpos(e.tenant_id, '|') > 0) THEN '*'
         ELSE '|' || coalesce(string_agg(e.tenant_id || '|', ''), '') END INTO exporting
  FROM (SELECT tenant_id FROM "event-management".parquet_exports WHERE enabled LIMIT %d) e;
  PERFORM set_config('devicechain.parquet', exporting, true);
  RETURN NULL;
END;`, parquetWriterKey, parquetListed, parquetListed+1)

// parquetListed is how many exporting tenants the list names before it becomes '*'.
const parquetListed = 64

var parquetWriterKey = rdb.AdvisoryLockKey("event-management/parquet/writers")

// lockParquetWriters waits for every running insert and holds back new ones until tx ends.
// Take it after the lock on parquet_exports, or a purge would hold up all inserts through us.
func lockParquetWriters(tx *gorm.DB) error {
	return tx.Exec("SELECT pg_advisory_xact_lock(?)", parquetWriterKey).Error
}

// An empty list means that parquet_begin did not run, as for an INSERT straight into a
// chunk. Such a row is looked up, and an exporting tenant's then fails on currval.
const parquetStamp = `DECLARE
  exporting text := coalesce(current_setting('devicechain.parquet', true), '');
BEGIN
  NEW.batch_id := NULL;
  IF strpos(exporting, '|' || NEW.tenant_id || '|') > 0 OR exporting IN ('', '*') AND EXISTS (
      SELECT FROM "event-management".parquet_exports WHERE tenant_id = NEW.tenant_id AND enabled) THEN
    NEW.batch_id := currval('"event-management".export_batch_seq');
  END IF;
  RETURN NEW;
END;`

const parquetMark = `BEGIN
  INSERT INTO "event-management".parquet_markers(tenant_id, export_id, batch_id, earliest, latest, count)
  SELECT n.tenant_id, e.token, n.batch_id, min(n.occurred_time), max(n.occurred_time), count(*)
  FROM inserted_rows n JOIN "event-management".parquet_exports e ON e.tenant_id = n.tenant_id AND e.enabled
  WHERE n.batch_id IS NOT NULL GROUP BY n.tenant_id, e.token, n.batch_id;
  RETURN NULL;
END;`

const parquetMeasurements = `"event-management"."measurement_events"`

// def creates the trigger, spelled as pg_get_triggerdef answers it on every supported major,
// so that the WHEN clause can be compared too. A batch_id which the caller supplied
// always reaches the row function, to be erased.
var parquetTriggers = []struct{ name, def, body string }{
	{"parquet_begin", `BEFORE INSERT ON "event-management".measurement_events FOR EACH STATEMENT`, parquetBegin},
	{"parquet_stamp", `BEFORE INSERT ON "event-management".measurement_events FOR EACH ROW ` +
		`WHEN (((new.batch_id IS NOT NULL) OR ` +
		`(COALESCE(current_setting('devicechain.parquet'::text, true), ''::text) = ANY (ARRAY[''::text, '*'::text])) OR ` +
		`(strpos(current_setting('devicechain.parquet'::text, true), (('|'::text || (new.tenant_id)::text) || '|'::text)) > 0)))`, parquetStamp},
	{"parquet_mark", `AFTER INSERT ON "event-management".measurement_events REFERENCING NEW TABLE AS inserted_rows FOR EACH STATEMENT ` +
		`WHEN ((current_setting('devicechain.parquet'::text, true) IS DISTINCT FROM '|'::text))`, parquetMark},
}

// Compare the actual definitions and bodies, so a restart after a change to either repairs
// the installation.
func requireParquetCapture(db *gorm.DB) error {
	var ready bool
	var args []any
	for _, trigger := range parquetTriggers {
		args = append(args, trigger.name, "CREATE TRIGGER "+trigger.name+" "+trigger.def, trigger.body)
	}
	err := db.Raw(`SELECT count(*) = 3 AS ready
		FROM pg_catalog.pg_trigger t JOIN pg_catalog.pg_proc p ON p.oid=t.tgfoid
		JOIN pg_catalog.pg_language l ON l.oid=p.prolang
		JOIN (VALUES (?,?,?), (?,?,?), (?,?,?)) want(name, def, body) ON want.name=t.tgname
		WHERE t.tgrelid='"event-management".measurement_events'::regclass
		  AND t.tgenabled='O' AND t.tgnargs=0 AND NOT t.tgisinternal
		  AND p.pronamespace='"event-management"'::regnamespace AND p.proname=t.tgname
		  AND l.lanname='plpgsql' AND p.provolatile='v' AND NOT p.prosecdef
		  AND p.proconfig=ARRAY['search_path=""']
		  AND split_part(pg_catalog.pg_get_triggerdef(t.oid), ' EXECUTE FUNCTION ', 1)=want.def AND p.prosrc=want.body`, args...).Scan(&ready).Error
	if err != nil {
		return err
	}
	if !ready {
		return ErrParquetCapture
	}
	return nil
}

// Called under the lifecycle lock. Never uninstall during rolling overlap or
// switch-off: a committed enrollment still needs every old and new insert.
func reconcileParquetCapture(db *gorm.DB, enabled bool) error {
	if !enabled {
		return nil
	}
	ctx, cancel := context.WithTimeout(db.Statement.Context, time.Minute)
	defer cancel()
	if err := requireParquetCapture(db.WithContext(ctx)); !errors.Is(err, ErrParquetCapture) {
		return err
	}
	// Serving pods own the schema, including the sequence. INVOKER needs no
	// privilege elevation. Replace all three atomically between writers.
	return rdb.AlterBusyTable(ctx, db, parquetMeasurements, func(tx *gorm.DB) error {
		for _, trigger := range parquetTriggers {
			fn := `"event-management".` + trigger.name + "()"
			for _, stmt := range []string{
				"CREATE OR REPLACE FUNCTION " + fn + ` RETURNS trigger LANGUAGE plpgsql
					VOLATILE SECURITY INVOKER SET search_path = '' AS $$` + trigger.body + "$$",
				"DROP TRIGGER IF EXISTS " + trigger.name + " ON " + parquetMeasurements,
				"CREATE TRIGGER " + trigger.name + " " + trigger.def + " EXECUTE FUNCTION " + fn,
			} {
				if err := tx.Exec(stmt).Error; err != nil {
					return err
				}
			}
		}
		return requireParquetCapture(tx)
	})
}
