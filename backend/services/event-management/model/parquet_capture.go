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
// devicechain.parquet says for this INSERT which tenants export: '|' is nobody, and '*' is
// followed by an entry per tenant met so far, '|a|+' for one that exports and '|b|-' for one
// that does not. It is started after the lock, so it knows an enrollment the INSERT waited
// for, and no enrollment can change while it is in use. A lookup per reading instead has
// cost up to a quarter of the insert throughput, even when nobody exports.
var parquetBegin = fmt.Sprintf(`BEGIN
  IF pg_catalog.current_setting('transaction_isolation') OPERATOR(pg_catalog.<>) 'read committed' THEN
    RAISE EXCEPTION 'Parquet capture requires READ COMMITTED';
  END IF;
  PERFORM pg_catalog.pg_advisory_xact_lock_shared(%d);
  PERFORM pg_catalog.nextval('"event-management".export_batch_seq'),
    pg_catalog.set_config('devicechain.parquet', CASE WHEN EXISTS (
      SELECT FROM "event-management".parquet_exports WHERE enabled) THEN '*' ELSE '|' END, true);
  RETURN NULL;
END;`, parquetWriterKey)

var parquetWriterKey = rdb.AdvisoryLockKey("event-management/parquet/writers")

// lockParquetWriters waits for every running insert and holds back new ones until tx ends.
// Take it after the lock on parquet_exports, or a purge would hold up all inserts through us.
func lockParquetWriters(tx *gorm.DB) error {
	return tx.Exec("SELECT pg_advisory_xact_lock(?)", parquetWriterKey).Error
}

// parquetLookup runs for the first row of each tenant, and for a row whose batch_id the
// caller supplied, which it refuses: such a row comes from a copy of another database, and
// its batch would count as captured here. An empty setting means that parquet_begin did not run, as
// for an INSERT straight into a chunk: no marker would follow, so an exporting tenant's row
// is refused.
const parquetLookup = `DECLARE
  known pg_catalog.text := COALESCE(pg_catalog.current_setting('devicechain.parquet', true), '');
  exporting pg_catalog.bool;
BEGIN
  IF NEW.batch_id IS NOT NULL THEN
    RAISE EXCEPTION 'measurement_events.batch_id is set by the capture trigger, never by a writer'
      USING HINT = 'Load readings without the batch_id column.';
  END IF;
  exporting := EXISTS (SELECT FROM "event-management".parquet_exports e
                       WHERE e.tenant_id OPERATOR(pg_catalog.=) NEW.tenant_id AND e.enabled);
  IF known OPERATOR(pg_catalog.<>) '' THEN
    known := pg_catalog.set_config('devicechain.parquet',
      pg_catalog.concat(known, '|', NEW.tenant_id, CASE WHEN exporting THEN '|+' ELSE '|-' END), true);
  ELSIF exporting THEN
    RAISE EXCEPTION 'Parquet capture was bypassed: insert into measurement_events, not into one of its chunks';
  END IF;
  RETURN NEW;
END;`

// parquetStamp runs for every reading of an exporting tenant, after parquet_lookup by name.
// It has no search_path setting, which costs more than all it does, and so names no operator.
const parquetStamp = `BEGIN
  NEW.batch_id := pg_catalog.currval('"event-management".export_batch_seq');
  RETURN NEW;
END;`

const parquetMark = `BEGIN
  INSERT INTO "event-management".parquet_markers(tenant_id, export_id, batch_id, earliest, latest, count)
  SELECT b.tenant_id, e.token, b.batch_id, b.earliest, b.latest, b.count
  FROM (SELECT tenant_id, batch_id, pg_catalog.min(occurred_time) AS earliest,
               pg_catalog.max(occurred_time) AS latest, pg_catalog.count(*) AS count
        FROM inserted_rows WHERE batch_id IS NOT NULL GROUP BY tenant_id, batch_id) b
  JOIN "event-management".parquet_exports e
    ON e.tenant_id OPERATOR(pg_catalog.=) b.tenant_id AND e.enabled;
  RETURN NULL;
END;`

const parquetMeasurements = `"event-management"."measurement_events"`

const (
	parquetKnown  = `current_setting('devicechain.parquet'::text, true)`
	parquetTenant = `(('|'::text || (new.tenant_id)::text) || `
	parquetPath   = `search_path=""`
)

// def creates the trigger, spelled as pg_get_triggerdef answers it on every supported major,
// so that the WHEN clause can be compared too. PostgreSQL fires row triggers by name.
var parquetTriggers = []struct{ name, def, config, body string }{
	{"parquet_begin", `BEFORE INSERT ON "event-management".measurement_events FOR EACH STATEMENT`, "", parquetBegin},
	{"parquet_lookup", `BEFORE INSERT ON "event-management".measurement_events FOR EACH ROW ` +
		`WHEN (((new.batch_id IS NOT NULL) OR (strpos(NULLIF(COALESCE(` + parquetKnown +
		`, ''::text), '|'::text), ` + parquetTenant + `'|'::text)) = 0)))`, "", parquetLookup},
	{"parquet_mark", `AFTER INSERT ON "event-management".measurement_events REFERENCING NEW TABLE AS inserted_rows FOR EACH STATEMENT ` +
		`WHEN ((strpos(` + parquetKnown + `, '|+'::text) > 0))`, "", parquetMark},
	{"parquet_stamp", `BEFORE INSERT ON "event-management".measurement_events FOR EACH ROW ` +
		`WHEN ((strpos(` + parquetKnown + `, ` + parquetTenant + `'|+'::text)) > 0))`, "", parquetStamp},
}

// Compare the actual definitions and bodies, so a restart after a change to either repairs
// the installation.
func requireParquetCapture(db *gorm.DB) error {
	var ready bool
	var args []any
	for _, trigger := range parquetTriggers {
		args = append(args, trigger.name, "CREATE TRIGGER "+trigger.name+" "+trigger.def, trigger.config, trigger.body)
	}
	err := db.Raw(`SELECT count(*) = 4 AS ready
		FROM pg_catalog.pg_trigger t JOIN pg_catalog.pg_proc p ON p.oid=t.tgfoid
		JOIN pg_catalog.pg_language l ON l.oid=p.prolang
		JOIN (VALUES (?,?,?,?), (?,?,?,?), (?,?,?,?), (?,?,?,?)) want(name, def, config, body) ON want.name=t.tgname
		WHERE t.tgrelid='"event-management".measurement_events'::regclass
		  AND t.tgenabled='O' AND t.tgnargs=0 AND NOT t.tgisinternal
		  AND p.pronamespace='"event-management"'::regnamespace AND p.proname=t.tgname
		  AND l.lanname='plpgsql' AND p.provolatile='v' AND NOT p.prosecdef
		  AND coalesce(array_to_string(p.proconfig, ','), '')=want.config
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
	// privilege elevation. Replace all of them atomically between writers.
	return rdb.AlterBusyTable(ctx, db, parquetMeasurements, func(tx *gorm.DB) error {
		for _, trigger := range parquetTriggers {
			fn, config := `"event-management".`+trigger.name+"()", ""
			if trigger.config != "" {
				config = "SET search_path = ''"
			}
			for _, stmt := range []string{
				"CREATE OR REPLACE FUNCTION " + fn + ` RETURNS trigger LANGUAGE plpgsql
					VOLATILE SECURITY INVOKER ` + config + ` AS $$` + trigger.body + "$$",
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
