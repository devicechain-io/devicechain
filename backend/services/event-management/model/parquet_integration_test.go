// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestIntegrationParquetMigrationReplay(t *testing.T) {
	m := NewParquetSchema()
	mgr := newPostgresManagerWith(t, freshInstance(t, "itparquet"), migrationsBefore(t, m.ID))
	db := systemDB(mgr)
	twoChunkSeed(t, db)
	compressAllBut(t, db, "measurement_events", 1)
	for range 2 {
		require.NoError(t, m.Migrate(db))
	}
	var rows int64
	require.NoError(t, db.Raw(`SELECT count(*) FROM "event-management".measurement_events WHERE batch_id IS NULL`).Scan(&rows).Error)
	require.EqualValues(t, 4, rows)
	require.NoError(t, db.Raw(`SELECT sum(count_value) FROM "event-management".measurement_rollups`).Scan(&rows).Error)
	require.EqualValues(t, 4, rows)
	require.NoError(t, db.Exec(`SELECT nextval('"event-management".export_batch_seq')`).Error)

	plan, err := tenantpurge.Classify(db.Statement.Context, db)
	require.NoError(t, err)
	for _, name := range []string{"parquet_exports", "parquet_markers"} {
		require.Contains(t, plan.OfClass(tenantpurge.ClassDirect), tenantpurge.Entry{
			Table: tenantpurge.Table{Schema: "event-management", Name: name}, Class: tenantpurge.ClassDirect, Column: "tenant_id",
		})
	}
}

func TestIntegrationParquetWriterBarrier(t *testing.T) {
	instance := freshInstance(t, "itparquetlock")
	api := newPostgresApi(t, instance)
	api.ParquetExportEnabled = true
	db := systemDB(api.RDB)
	require.NoError(t, reconcileParquetCapture(db, true))
	probedDestination(t, db, "acme")
	observer := connectInstance(t, instance)
	ctx := core.WithTenant(t.Context(), "acme")
	writer := db.Begin()
	require.NoError(t, writer.Error)
	defer writer.Rollback()
	_, err := api.CreateMeasurementEvents(ctx, writer, []*MeasurementEventCreateRequest{parquetReading("acme", 1)})
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() {
		_, err := api.SetParquetExport(ctx, time.Time{}, 0, true)
		done <- err
	}()
	waitForLockWaiter(t, observer, 2*time.Second)
	var n int64
	require.NoError(t, db.Model(&ParquetExport{}).Count(&n).Error)
	require.Zero(t, n)
	require.NoError(t, writer.Commit().Error)
	require.NoError(t, <-done)
	var first ParquetExport
	require.NoError(t, api.RDB.DB(ctx).First(&first).Error)
	require.True(t, first.Enabled)
	require.False(t, first.CoverageStart.IsZero())
	require.EqualValues(t, 1, first.Revision)
	_, err = api.SetParquetExport(ctx, first.Incarnation, 0, false)
	require.ErrorIs(t, err, ErrParquetRevision)
	// A waiting INSERT must see the committed change despite its older statement snapshot.
	require.NoError(t, db.Exec(`UPDATE "event-management".parquet_exports SET enabled=false`).Error)
	change := db.Begin()
	defer change.Rollback()
	require.NoError(t, lockParquetWriters(change))
	require.NoError(t, change.Exec(`UPDATE "event-management".parquet_exports SET enabled=true`).Error)
	request := parquetReading("acme", 2)
	go func() {
		_, err := api.CreateMeasurementEvent(ctx, request)
		done <- err
	}()
	waitForLockWaiter(t, observer, 2*time.Second)
	require.NoError(t, change.Commit().Error)
	require.NoError(t, <-done)
	require.NoError(t, db.Model(&ParquetMarker{}).Count(&n).Error)
	require.EqualValues(t, 1, n)
	off, err := api.SetParquetExport(ctx, first.Incarnation, first.Revision, false)
	require.NoError(t, err)
	require.False(t, off.Enabled)
	require.EqualValues(t, 2, off.Revision)
	_, err = api.SetParquetExport(ctx, off.Incarnation, off.Revision, true)
	require.ErrorIs(t, err, ErrParquetState)
	c := ParquetClaims{DB: api.RDB.DB(ctx)}
	run := firstClaim(t, c)
	require.Equal(t, first.Token, run.ExportID)
	settleSingleMarker(t, c, run)
	closed := closeEmptyDrain(t, c)
	require.EqualValues(t, 3, closed.Revision)
	next, err := api.SetParquetExport(ctx, off.Incarnation, closed.Revision, true)
	require.NoError(t, err)
	require.NotEqual(t, first.Token, next.Token)
	require.EqualValues(t, 4, next.Revision)
}

func TestIntegrationParquetOpposingWriters(t *testing.T) {
	instance := freshInstance(t, "itopposing")
	api := newPostgresApi(t, instance)
	observer := connectInstance(t, instance)
	db := systemDB(api.RDB)
	require.NoError(t, reconcileParquetCapture(db, true))
	api.ParquetExportEnabled = true
	for _, tenant := range []string{"acme", "beta"} {
		probedDestination(t, db, tenant)
		_, err := api.SetParquetExport(core.WithTenant(t.Context(), tenant), time.Time{}, 0, true)
		require.NoError(t, err)
	}
	// Two open transactions cannot both create the chunk of a new day: make both days first.
	for _, hour := range []int{0, 24} {
		_, err := api.CreateMeasurementEvent(core.WithTenant(t.Context(), "other"), parquetReading("other", hour))
		require.NoError(t, err)
	}
	// Both transactions have written one tenant before the enrollment update
	// queues. Each must still be able to finish in the opposite order.
	for i := range 10 {
		left, right := db.Begin(), db.Begin()
		defer left.Rollback()
		defer right.Rollback()
		insert := func(tx *gorm.DB, tenant string, hour int) error {
			_, err := api.CreateMeasurementEvents(core.WithTenant(t.Context(), tenant), tx,
				[]*MeasurementEventCreateRequest{parquetReading(tenant, i*4+hour)})
			return err
		}
		require.NoError(t, insert(left, "acme", 0))
		require.NoError(t, insert(right, "beta", 1))
		done := make(chan error, 1)
		go func() {
			done <- db.Transaction(func(tx *gorm.DB) error {
				if err := lockParquetWriters(tx); err != nil {
					return err
				}
				return tx.Exec(`UPDATE "event-management".parquet_exports SET revision=revision+1`).Error
			})
		}()
		waitForLockWaiter(t, observer, 2*time.Second)
		require.NoError(t, insert(left, "beta", 2))
		require.NoError(t, insert(right, "acme", 3))
		require.NoError(t, left.Commit().Error)
		require.NoError(t, right.Commit().Error)
		require.NoError(t, <-done)
	}
	var n int64
	require.NoError(t, db.Model(&ParquetMarker{}).Count(&n).Error)
	require.EqualValues(t, 40, n)
}

// A sweep keeps its locks on the export tables for as long as it runs.
func TestIntegrationParquetPurgeBesideInsert(t *testing.T) {
	api := newPostgresApi(t, freshInstance(t, "itparquetsweep"))
	db := systemDB(api.RDB)
	require.NoError(t, reconcileParquetCapture(db, true))
	api.ParquetExportEnabled = true
	for _, tenant := range []string{"acme", "gone"} {
		probedDestination(t, db, tenant)
		_, err := api.SetParquetExport(core.WithTenant(t.Context(), tenant), time.Time{}, 0, true)
		require.NoError(t, err)
	}
	sweep := db.Begin()
	defer sweep.Rollback()
	for _, table := range []string{"parquet_exports", "parquet_markers"} {
		require.NoError(t, sweep.Exec(`DELETE FROM "event-management".`+table+` WHERE tenant_id='gone'`).Error)
	}
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SET LOCAL lock_timeout='2s'").Error; err != nil {
			return err
		}
		_, err := api.CreateMeasurementEvents(core.WithTenant(t.Context(), "acme"), tx,
			[]*MeasurementEventCreateRequest{parquetReading("acme", 1)})
		return err
	})
	require.NoError(t, err, "another tenant's insert waited for the sweep")
}

func parquetReading(tenant string, hour int) *MeasurementEventCreateRequest {
	at := time.Date(2025, 1, 1, hour, 0, 0, 0, time.UTC)
	return &MeasurementEventCreateRequest{Event: pgEvent(tenant, "d", "", at, "temp"),
		EntryOccurredTime: at, Name: "temp", Value: f64(21)}
}

func TestIntegrationParquetInstallation(t *testing.T) {
	api := newPostgresApi(t, freshInstance(t, "itcapture"))
	db := systemDB(api.RDB)
	ctx := core.WithTenant(t.Context(), "acme")
	api.ParquetExportEnabled = true
	probedDestination(t, db, "acme")
	enroll := func() error {
		_, err := api.SetParquetExport(ctx, time.Time{}, 0, true)
		return err
	}
	require.ErrorIs(t, enroll(), ErrParquetCapture)
	require.NoError(t, reconcileParquetCapture(db, true))
	var before, after string
	const version = `SELECT string_agg(t.xmin::text || ':' || p.xmin::text, ',' ORDER BY t.tgname)
		FROM pg_trigger t JOIN pg_proc p ON p.oid=t.tgfoid
		WHERE t.tgrelid='"event-management".measurement_events'::regclass AND t.tgname LIKE 'parquet_%'`
	require.NoError(t, db.Raw(version).Scan(&before).Error)
	require.NotEmpty(t, before)
	require.NoError(t, reconcileParquetCapture(db, true))
	require.NoError(t, db.Raw(version).Scan(&after).Error)
	require.Equal(t, before, after)
	require.NoError(t, db.Exec(`ALTER TABLE "event-management".measurement_events DISABLE TRIGGER parquet_stamp`).Error)
	require.ErrorIs(t, enroll(), ErrParquetCapture)
	require.NoError(t, db.Exec(`ALTER TABLE "event-management".measurement_events ENABLE TRIGGER parquet_stamp`).Error)
	require.NoError(t, db.Exec(`CREATE OR REPLACE FUNCTION "event-management".parquet_stamp()
		RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NEW; END $$`).Error)
	require.ErrorIs(t, enroll(), ErrParquetCapture)
	require.NoError(t, reconcileParquetCapture(db, true))
	// The right function behind a WHEN clause that skips every row captures nothing.
	for _, stmt := range []string{
		`DROP TRIGGER parquet_stamp ON "event-management".measurement_events`,
		`CREATE TRIGGER parquet_stamp BEFORE INSERT ON "event-management".measurement_events FOR EACH ROW
			WHEN (NEW.batch_id IS NOT NULL) EXECUTE FUNCTION "event-management".parquet_stamp()`,
	} {
		require.NoError(t, db.Exec(stmt).Error)
	}
	require.ErrorIs(t, enroll(), ErrParquetCapture)
	require.NoError(t, reconcileParquetCapture(db, true))
	require.NoError(t, enroll())
	require.NoError(t, db.Exec(`ALTER TABLE "event-management".measurement_events ADD COLUMN later_field bigint`).Error)
	require.NoError(t, requireParquetCapture(db))
}

func TestIntegrationParquetCapture(t *testing.T) {
	api := newPostgresApi(t, freshInstance(t, "itstamp"))
	db := systemDB(api.RDB)
	ctx := core.WithTenant(t.Context(), "acme")
	store := api.RDB.DB(ctx)
	seed := parquetReading("acme", 0)
	_, err := api.CreateMeasurementEvent(ctx, seed)
	require.NoError(t, err)
	compressAllBut(t, db, "measurement_events", 0)
	require.NoError(t, reconcileParquetCapture(db, true))
	api.ParquetExportEnabled = true
	probedDestination(t, db, "acme")
	probedDestination(t, db, "beta")
	first, err := api.SetParquetExport(ctx, time.Time{}, 0, true)
	require.NoError(t, err)
	beta, err := api.SetParquetExport(core.WithTenant(t.Context(), "beta"), time.Time{}, 0, true)
	require.NoError(t, err)
	api.ParquetExportEnabled = false
	require.NoError(t, reconcileParquetCapture(db, false))

	// Conflict with a compressed, pre-install row, then redeliver the entire statement.
	requests := []*MeasurementEventCreateRequest{seed, parquetReading("acme", 1), parquetReading("acme", 2)}
	for range 2 {
		_, err = api.CreateMeasurementEvents(ctx, store, requests)
		require.NoError(t, err)
	}
	var markers []ParquetMarker
	require.NoError(t, store.Find(&markers).Error)
	require.Len(t, markers, 1)
	require.EqualValues(t, 2, markers[0].Count)
	require.True(t, markers[0].Earliest.Equal(requests[1].EntryOccurredTime))
	require.True(t, markers[0].Latest.Equal(requests[2].EntryOccurredTime))

	parents, rows, err := BuildMeasurementRows([]*MeasurementEventCreateRequest{
		parquetReading("acme", 3), parquetReading("acme", 24*60), parquetReading("acme", 24*120),
	})
	require.NoError(t, err)
	require.NoError(t, api.CreateEventRows(rdb.WithPlainInsert(ctx), store, &EventRows{Parents: parents, Measurements: rows}))
	require.NoError(t, store.Transaction(func(tx *gorm.DB) error {
		require.NoError(t, tx.SavePoint("before_insert").Error)
		for _, hour := range []int{4, 5, 6} {
			_, err := api.CreateMeasurementEvents(ctx, tx, []*MeasurementEventCreateRequest{parquetReading("acme", hour)})
			require.NoError(t, err)
			if hour == 4 {
				require.NoError(t, tx.RollbackTo("before_insert").Error)
			}
		}
		return nil
	}))
	_, derived, err := BuildMeasurementRows([]*MeasurementEventCreateRequest{parquetReading("acme", 7)})
	require.NoError(t, err)
	derived[0].EventId = seed.EventId
	require.NoError(t, store.Transaction(func(tx *gorm.DB) error {
		n, err := InsertDerivedMeasurementRows(tx, derived)
		require.EqualValues(t, 1, n)
		return err
	}))

	// The Go paths neither bind batch_id nor mix tenants within a statement.
	require.NoError(t, db.Exec(`INSERT INTO "event-management".measurement_events
		(tenant_id,event_id,payload_id,device_token,event_type,occurred_time,name,value)
		SELECT tenant,'\x01',decode(id,'hex'),'d',1,'2025-05-01 01:00Z','temp',1
		FROM (VALUES ('acme','41'),('beta','42'),('other','43'),('beta','44')) v(tenant,id)`).Error)
	var bad int
	require.NoError(t, db.Raw(`SELECT count(*) FROM "event-management".measurement_events
		WHERE tenant_id='other' AND batch_id IS NOT NULL`).Scan(&bad).Error)
	require.Zero(t, bad)
	require.NoError(t, db.Exec(`SELECT compress_chunk(c, if_not_compressed=>true, recompress=>true)
		FROM show_chunks('"event-management".measurement_events') c`).Error)
	require.NoError(t, db.Raw(`WITH actual AS (
		SELECT tenant_id,batch_id,count(*) n,min(occurred_time) lo,max(occurred_time) hi
		FROM "event-management".measurement_events WHERE batch_id IS NOT NULL GROUP BY 1,2)
		SELECT count(*) FROM actual FULL JOIN "event-management".parquet_markers m USING(tenant_id,batch_id)
		WHERE n IS DISTINCT FROM m.count OR lo IS DISTINCT FROM earliest OR hi IS DISTINCT FROM latest`).Scan(&bad).Error)
	require.Zero(t, bad)
	require.NoError(t, db.Order("batch_id, tenant_id").Find(&markers).Error)
	var counts []int64
	for _, m := range markers {
		if m.TenantId == "beta" {
			require.Equal(t, beta.Token, m.ExportID)
		} else {
			require.Equal(t, "acme", m.TenantId)
			require.Equal(t, first.Token, m.ExportID)
		}
		counts = append(counts, m.Count)
	}
	require.Equal(t, []int64{2, 3, 1, 1, 1, 1, 2}, counts)
	require.Equal(t, markers[5].BatchID, markers[6].BatchID)
}

// One statement with many tenants, few or all of them exporting: every reading of an exporting
// tenant has its batch and marker, nobody else's has, and a batch_id from the caller is refused.
func TestIntegrationParquetCaptureTenants(t *testing.T) {
	api := newPostgresApi(t, freshInstance(t, "ittenants"))
	db := systemDB(api.RDB)
	require.NoError(t, reconcileParquetCapture(db, true))
	enable := func(from, to int) {
		t.Helper()
		require.NoError(t, db.Exec(`INSERT INTO "event-management".parquet_exports
			(tenant_id, token, enabled, coverage_start, revision, incarnation, delivery, generation)
			SELECT 't' || i, 'x' || i, true, now(), 1, '0001-01-01 UTC', 'ACTIVE', 1 FROM generate_series(?::int, ?::int) i`, from, to).Error)
	}
	day := 0
	check := func(exporting int, known string) {
		t.Helper()
		// t1 begins t10, t begins them all and 1 ends t1: none may match the other's entry.
		for _, load := range []string{
			`INSERT INTO "event-management".measurement_events
				(tenant_id,event_id,payload_id,device_token,event_type,occurred_time,name,value)`,
			`COPY`,
		} {
			day++
			require.NoError(t, db.Exec(`DELETE FROM "event-management".parquet_markers`).Error)
			rows := fmt.Sprintf(`SELECT v, '\x01'::bytea, convert_to(v || '/%d/' || n, 'UTF8'), 'd', 1,
				'2025-06-01 01:00Z'::timestamptz + %d * interval '1 day', 'temp', 1::float8
				FROM (SELECT 't' || i FROM generate_series(1, 70) i UNION ALL VALUES ('t'), ('1'), ('other')) s(v), generate_series(1, 2) n`, day, day)
			require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
				if load == "COPY" {
					file := fmt.Sprintf("/tmp/pq-list-%d-%d", time.Now().UnixNano(), day)
					if err := tx.Exec("COPY (" + rows + ") TO '" + file + "'").Error; err != nil {
						return err
					}
					load = `COPY "event-management".measurement_events
						(tenant_id,event_id,payload_id,device_token,event_type,occurred_time,name,value) FROM '` + file + "'"
					rows = ""
				}
				if err := tx.Exec(load + " " + rows).Error; err != nil {
					return err
				}
				var set string
				require.NoError(t, tx.Raw(`SELECT left(current_setting('devicechain.parquet', true), 1)`).Scan(&set).Error)
				require.Equal(t, known, set)
				return nil
			}))
			var got struct{ Stored, Tagged, Wrong, Unmarked, Markers int }
			require.NoError(t, db.Raw(`SELECT count(*) AS stored, count(m.batch_id) AS tagged,
				count(*) FILTER (WHERE (m.batch_id IS NOT NULL) <> (e.tenant_id IS NOT NULL)) AS wrong,
				count(*) FILTER (WHERE e.tenant_id IS NOT NULL AND k.count IS DISTINCT FROM 2) AS unmarked,
				(SELECT count(*) FROM "event-management".parquet_markers) AS markers
				FROM "event-management".measurement_events m
				LEFT JOIN "event-management".parquet_exports e ON e.tenant_id = m.tenant_id AND e.enabled
				LEFT JOIN "event-management".parquet_markers k ON k.tenant_id = m.tenant_id AND k.batch_id = m.batch_id
				WHERE m.occurred_time = '2025-06-01 01:00Z'::timestamptz + ? * interval '1 day'`, day).Scan(&got).Error)
			require.Equal(t, struct{ Stored, Tagged, Wrong, Unmarked, Markers int }{146, 2 * exporting, 0, 0, exporting}, got, load)
		}
	}
	check(0, "|")
	enable(1, 1)
	check(1, "*")
	enable(2, 70)
	check(70, "*")

	// A copied batch_id is refused whether or not the tenant exports, and the statement stores nothing.
	for _, tenant := range []string{"t1", "other"} {
		require.ErrorContains(t, db.Exec(`INSERT INTO "event-management".measurement_events
			(tenant_id,event_id,payload_id,device_token,event_type,occurred_time,name,value,batch_id)
			VALUES ('t2','\x01','\x7801','d',1,'2025-06-01 01:00Z','temp',1,NULL),
			       (?,'\x01','\x7802','d',1,'2025-06-01 01:00Z','temp',1,-99)`, tenant).Error, "never by a writer")
	}
	var copied int
	require.NoError(t, db.Raw(`SELECT count(*) FROM "event-management".measurement_events
		WHERE payload_id IN ('\x7801','\x7802')`).Scan(&copied).Error)
	require.Zero(t, copied)

	// Without the statement trigger an exporting tenant's reading is refused, not lost.
	var chunk string
	require.NoError(t, db.Raw(`SELECT c::text FROM show_chunks('"event-management".measurement_events') c LIMIT 1`).Scan(&chunk).Error)
	direct := func(tenant string) error {
		return db.Connection(func(tx *gorm.DB) error {
			if err := tx.Exec("DISCARD ALL").Error; err != nil {
				return err
			}
			return tx.Exec(`INSERT INTO `+chunk+` (tenant_id,event_id,payload_id,device_token,event_type,occurred_time,name,value)
				SELECT ?, '\x01', '\x77', 'd', 1, min(occurred_time), 'temp', 1 FROM `+chunk, tenant).Error
		})
	}
	require.ErrorContains(t, direct("t1"), "Parquet capture was bypassed")
	require.NoError(t, direct("other"))
}
