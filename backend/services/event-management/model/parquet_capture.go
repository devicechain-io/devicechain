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
var parquetBegin = fmt.Sprintf(`BEGIN
  IF current_setting('transaction_isolation') <> 'read committed' THEN
    RAISE EXCEPTION 'Parquet capture requires READ COMMITTED';
  END IF;
  PERFORM pg_catalog.pg_advisory_xact_lock_shared(%d);
  PERFORM nextval('"event-management".export_batch_seq');
  RETURN NULL;
END;`, parquetWriterKey)

var parquetWriterKey = rdb.AdvisoryLockKey("event-management/parquet/writers")

// lockParquetWriters waits for every running insert and holds back new ones until tx ends.
// Take it after the lock on parquet_exports, or a purge would hold up all inserts through us.
func lockParquetWriters(tx *gorm.DB) error {
	return tx.Exec("SELECT pg_advisory_xact_lock(?)", parquetWriterKey).Error
}

const parquetStamp = `BEGIN
  NEW.batch_id := NULL;
  IF EXISTS (SELECT FROM "event-management".parquet_exports
             WHERE tenant_id = NEW.tenant_id AND enabled) THEN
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

var parquetTriggers = []struct{ name, timing, clause, body string }{
	{"parquet_begin", "BEFORE", "FOR EACH STATEMENT", parquetBegin},
	{"parquet_stamp", "BEFORE", "FOR EACH ROW", parquetStamp},
	{"parquet_mark", "AFTER", "REFERENCING NEW TABLE AS inserted_rows FOR EACH STATEMENT", parquetMark},
}

// Compare the actual bodies too, so a restart after a function change repairs
// the installation. pg_trigger masks: INSERT=4, BEFORE=2, ROW=1.
func requireParquetCapture(db *gorm.DB) error {
	var ready bool
	err := db.Raw(`SELECT count(*) = 3 AS ready
		FROM pg_catalog.pg_trigger t JOIN pg_catalog.pg_proc p ON p.oid=t.tgfoid
		JOIN pg_catalog.pg_language l ON l.oid=p.prolang
		WHERE t.tgrelid='"event-management".measurement_events'::regclass
		  AND t.tgenabled='O' AND t.tgqual IS NULL AND t.tgnargs=0 AND NOT t.tgisinternal
		  AND p.pronamespace='"event-management"'::regnamespace AND p.proname=t.tgname
		  AND l.lanname='plpgsql' AND p.provolatile='v' AND NOT p.prosecdef
		  AND p.proconfig=ARRAY['search_path=""']
		  AND ((t.tgname='parquet_begin' AND t.tgtype=6 AND p.prosrc=?)
		    OR (t.tgname='parquet_stamp' AND t.tgtype=7 AND p.prosrc=?)
		    OR (t.tgname='parquet_mark' AND t.tgtype=4 AND t.tgnewtable='inserted_rows' AND p.prosrc=?))`,
		parquetBegin, parquetStamp, parquetMark).Scan(&ready).Error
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
				"CREATE TRIGGER " + trigger.name + " " + trigger.timing + " INSERT ON " + parquetMeasurements +
					" " + trigger.clause + " EXECUTE FUNCTION " + fn,
			} {
				if err := tx.Exec(stmt).Error; err != nil {
					return err
				}
			}
		}
		return requireParquetCapture(tx)
	})
}
