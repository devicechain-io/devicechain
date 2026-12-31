// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package processor

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	emconfig "github.com/devicechain-io/dc-event-management/config"
	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog"
)

// BenchmarkParquetCapture is a measurement: what the Parquet capture triggers cost the real
// persistence processor (grouped plain INSERTs), saturated. Every run empties the store,
// checkpoints, and reports readings per second and WAL bytes per reading. The arms alternate
// A B C C B A in one process and database, so drift of the machine falls on all of them.
//
//	A  export switch off, no triggers installed
//	B  triggers installed by the service's own reconcile, no tenant exporting
//	C  triggers installed, the writing tenant exporting
//	D  B without parquet_mark; E  B without parquet_stamp; F  parquet_begin alone
//	G  B with no search_path setting on parquet_stamp; H is the same with the tenant exporting
//	J  the candidate: parquet_begin lists the exporting tenants once per statement and
//	   parquet_stamp runs only for their rows; K is the same with the tenant exporting
//	P  the planted defect: C plus a trigger that copies every reading (the rejected queue)
//
// DC_PQ_ARMS (default ABCCBA), DC_PQ_ROUNDS (2), DC_PQ_EVENTS (40000), DC_PQ_SHAPES as
// writers:maxBatch:readings[,..]. Run with -benchtime=1x. Read the PQ lines.
func BenchmarkParquetCapture(b *testing.B) {
	level := zerolog.GlobalLevel()
	zerolog.SetGlobalLevel(zerolog.WarnLevel)
	b.Cleanup(func() { zerolog.SetGlobalLevel(level) })
	env := func(k, d string) string { return itEnv(k, d) }
	rounds, _ := strconv.Atoi(env("DC_PQ_ROUNDS", "2"))
	events, _ := strconv.Atoi(env("DC_PQ_EVENTS", "40000"))
	mgr, _ := newFenceBenchManager(b, "empqcost", true)
	sys := mgr.DB(core.WithSystemContext(context.Background()))
	exec := func(sql string, args ...any) {
		b.Helper()
		if err := sys.Exec(sql, args...).Error; err != nil {
			b.Fatalf("%s: %v", sql, err)
		}
	}
	scan := func(dest any, sql string, args ...any) {
		b.Helper()
		if err := sys.Raw(sql, args...).Scan(dest).Error; err != nil {
			b.Fatalf("%s: %v", sql, err)
		}
	}
	const me = `"event-management".measurement_events`
	exporting := func(arm byte) bool { return strings.IndexByte("CHKP", arm) >= 0 }
	setup := func(arm byte) {
		truncateEvents(b, mgr)
		exec(`TRUNCATE "event-management".parquet_markers, "event-management".parquet_exports`)
		exec("DROP TRIGGER IF EXISTS pq_planted ON " + me)
		if arm == 'A' {
			for _, n := range []string{"parquet_begin", "parquet_stamp", "parquet_mark"} {
				exec("DROP TRIGGER IF EXISTS " + n + " ON " + me)
			}
		} else if err := model.ApplyDataLifecyclePolicies(context.Background(), mgr,
			model.DataLifecyclePolicy{ParquetExportEnabled: true, ChunkIntervalHours: 24, CompressAfterDays: 7}); err != nil {
			b.Fatal(err)
		}
		for _, n := range map[byte][]string{'D': {"parquet_mark"}, 'E': {"parquet_stamp"}, 'F': {"parquet_mark", "parquet_stamp"}}[arm] {
			exec("DROP TRIGGER " + n + " ON " + me)
		}
		switch arm {
		case 'G', 'H':
			exec(`ALTER FUNCTION "event-management".parquet_stamp() RESET search_path`)
		case 'J', 'K':
			var body string
			scan(&body, `SELECT prosrc FROM pg_proc WHERE oid = '"event-management".parquet_begin()'::regprocedure`)
			body = strings.Replace(body, "RETURN NULL;", `PERFORM pg_catalog.set_config('devicechain.parquet_tenants',
				COALESCE((SELECT pg_catalog.array_agg(tenant_id)::text FROM "event-management".parquet_exports WHERE enabled), '{}'), true);
				RETURN NULL;`, 1)
			exec(`CREATE OR REPLACE FUNCTION "event-management".parquet_begin() RETURNS trigger LANGUAGE plpgsql SET search_path = '' AS $$` + body + "$$")
			exec(`CREATE OR REPLACE FUNCTION "event-management".parquet_stamp() RETURNS trigger LANGUAGE plpgsql AS $$
				BEGIN NEW.batch_id := pg_catalog.currval('"event-management".export_batch_seq'); RETURN NEW; END $$`)
			exec("DROP TRIGGER parquet_stamp ON " + me)
			exec("CREATE TRIGGER parquet_stamp BEFORE INSERT ON " + me + ` FOR EACH ROW
				WHEN (NEW.tenant_id = ANY (current_setting('devicechain.parquet_tenants', true)::text[]))
				EXECUTE FUNCTION "event-management".parquet_stamp()`)
		}
		if exporting(arm) {
			exec(`INSERT INTO "event-management".parquet_exports
				(tenant_id, token, enabled, coverage_start, revision, incarnation, delivery, generation)
				VALUES (?, repeat('ab', 32), true, now(), 1, '0001-01-01 UTC', 'ACTIVE', 1)`, fenceCostTenant)
		}
		if arm == 'P' {
			exec(`CREATE TABLE IF NOT EXISTS "event-management".pq_queue (LIKE ` + me + `)`)
			exec(`TRUNCATE "event-management".pq_queue`)
			exec(`CREATE OR REPLACE FUNCTION "event-management".pq_planted() RETURNS trigger LANGUAGE plpgsql AS $$
				BEGIN INSERT INTO "event-management".pq_queue SELECT * FROM fresh; RETURN NULL; END $$`)
			exec("CREATE TRIGGER pq_planted AFTER INSERT ON " + me +
				` REFERENCING NEW TABLE AS fresh FOR EACH STATEMENT EXECUTE FUNCTION "event-management".pq_planted()`)
		}
		var triggers int
		scan(&triggers, "SELECT count(*) FROM pg_trigger WHERE tgrelid = ?::regclass AND NOT tgisinternal AND tgname LIKE 'parquet_%'", me)
		if want := 3 - map[byte]int{'A': 3, 'D': 1, 'E': 1, 'F': 2}[arm]; triggers != want {
			b.Fatalf("arm %c has %d capture triggers", arm, triggers)
		}
	}
	unit, dt := "kph", "float"
	base := time.Now().UTC().Truncate(24 * time.Hour).Add(-24 * time.Hour)
	run := func(shape string, writers, batch, readings int, arm byte) {
		setup(arm)
		reg := prometheus.NewRegistry()
		ms := &core.Microservice{InstanceId: "bench", FunctionalArea: "event-management"}
		ms.UseMetricsRegistry(reg)
		linger := emconfig.DefaultPersistenceLingerMillis
		proc := NewEventPersistenceProcessor(ms, nil, nil, core.NewNoOpLifecycleCallbacks(), model.NewApi(mgr), NewPersistMetrics(ms),
			WithPersistence(emconfig.PersistenceConfiguration{Writers: writers, MaxBatch: batch, LingerMillis: &linger}))
		if err := proc.Initialize(context.Background()); err != nil {
			b.Fatal(err)
		}
		acksAt := make([]atomic.Int64, events+1)
		var acked atomic.Int64
		msgs := make([]messaging.Message, events+1)
		for i := range msgs {
			// One reading per device in turn, 160us apart, as BenchmarkWalPerEventReport writes them.
			at := base.Add(time.Duration(i) * 160 * time.Microsecond)
			ev := fenceCostMeasurement("", at, 0)
			ev.AltId = nil
			ev.SourceDeviceToken = fmt.Sprintf("devicepulse-%05d", i%6000)
			entries := make([]resolvedevent.ResolvedMeasurementEntry, readings)
			for j := range entries {
				entries[j] = resolvedevent.ResolvedMeasurementEntry{Name: fmt.Sprintf("speed_kph_%d", j), Value: strconv.Itoa(i % 130), Unit: &unit, DataType: &dt}
			}
			ev.Payload = &resolvedevent.ResolvedMeasurementsPayload{Entries: []resolvedevent.ResolvedMeasurementsEntry{{OccurredTime: at, Entries: entries}}}
			bytes, err := resolvedevent.MarshalResolvedEvent(&ev)
			if err != nil {
				b.Fatal(err)
			}
			msgs[i] = messaging.NewConsumedMessage("instance1."+fenceCostTenant+".resolved-events", bytes, 1, nil,
				pacedAck{at: acksAt, idx: i, n: &acked})
		}
		wait := func(n int64) {
			for deadline := time.Now().Add(5 * time.Minute); acked.Load() < n; time.Sleep(200 * time.Microsecond) {
				if time.Now().After(deadline) {
					b.Fatalf("arm %c: %d of %d acknowledged", arm, acked.Load(), n)
				}
			}
		}
		// The chunk of the day exists before the clock starts.
		proc.handOff(context.Background(), msgs[events])
		wait(1)
		exec("CHECKPOINT")
		var from, to string
		var wal float64
		_, commits0 := histogramOf(reg, "persist_batch_size")
		scan(&from, "SELECT pg_current_wal_insert_lsn()::text")
		start := time.Now()
		for _, m := range msgs[:events] {
			proc.handOff(context.Background(), m)
		}
		wait(int64(events) + 1)
		elapsed := time.Since(start)
		scan(&to, "SELECT pg_current_wal_insert_lsn()::text")
		scan(&wal, "SELECT pg_wal_lsn_diff(?::pg_lsn, ?::pg_lsn)", to, from)
		_, commits1 := histogramOf(reg, "persist_batch_size")
		if err := proc.ExecuteStop(context.Background()); err != nil {
			b.Fatal(err)
		}

		// The arm did what its name says, or its numbers mean nothing.
		total := (events + 1) * readings
		var stored, tagged, marked, markers, bad int
		scan(&stored, "SELECT count(*) FROM "+me)
		scan(&tagged, "SELECT count(batch_id) FROM "+me)
		scan(&markers, `SELECT count(*) FROM "event-management".parquet_markers`)
		scan(&marked, `SELECT coalesce(sum(count), 0) FROM "event-management".parquet_markers`)
		scan(&bad, `WITH actual AS (SELECT tenant_id, batch_id, count(*) n, min(occurred_time) lo, max(occurred_time) hi
			FROM `+me+` WHERE batch_id IS NOT NULL GROUP BY 1, 2)
			SELECT count(*) FROM actual FULL JOIN "event-management".parquet_markers m USING (tenant_id, batch_id)
			WHERE n IS DISTINCT FROM m.count OR lo IS DISTINCT FROM earliest OR hi IS DISTINCT FROM latest`)
		want := 0
		if exporting(arm) {
			want = total
		}
		if stored != total || tagged != want || marked != want || bad != 0 {
			b.Fatalf("arm %c stored=%d of %d tagged=%d marked=%d want %d bad=%d", arm, stored, total, tagged, marked, want, bad)
		}
		settle := 0.0
		if want > 0 {
			scan(&from, "SELECT pg_current_wal_insert_lsn()::text")
			exec(`DELETE FROM "event-management".parquet_markers`)
			scan(&to, "SELECT pg_current_wal_insert_lsn()::text")
			scan(&settle, "SELECT pg_wal_lsn_diff(?::pg_lsn, ?::pg_lsn)", to, from)
		}
		n := float64(events * readings)
		fmt.Fprintf(os.Stderr, "PQ shape=%s arm=%c readings_s=%.0f wal=%.2f commits=%d markers=%d settle_wal=%.2f elapsed=%.2f\n",
			shape, arm, n/elapsed.Seconds(), wal/n, commits1-commits0, markers, settle/n, elapsed.Seconds())
	}
	var shapes [][3]int
	for _, s := range strings.Split(env("DC_PQ_SHAPES", "10:23:1"), ",") {
		var v [3]int
		if _, err := fmt.Sscanf(s, "%d:%d:%d", &v[0], &v[1], &v[2]); err != nil {
			b.Fatalf("shape %q: %v", s, err)
		}
		shapes = append(shapes, v)
	}
	for _, v := range shapes {
		name := fmt.Sprintf("%d:%d:%d", v[0], v[1], v[2])
		run("warmup", v[0], v[1], v[2], 'A')
		for range rounds {
			for _, arm := range []byte(env("DC_PQ_ARMS", "ABCCBA")) {
				run(name, v[0], v[1], v[2], arm)
			}
		}
	}
}
