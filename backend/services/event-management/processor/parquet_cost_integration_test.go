// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package processor

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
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
//	D  B without parquet_mark; E  B without the row triggers; F  parquet_begin alone
//	O  50 other tenants exporting, the writing tenant not; X is the same with 100
//	M  the writing tenant and 50 others exporting; W is the same with 100
//	N  C without parquet_mark; S  C without parquet_stamp; L  C without parquet_lookup
//	K  a floor, not a safe design: C with only nextval, an unconditional stamp and the marker
//	   insert; no lock, no setting, no lookup, no join
//	H  the lowest floor: one constant marker row per statement and nothing else
//	P  the planted defect: C plus a trigger that queues every reading twice
//
// A small letter is the same arm with the capture of another build, read from DC_PQ_OTHER.
// That build writes the file when it runs this with DC_PQ_DUMP.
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
	exporting := func(arm byte) bool { return strings.IndexByte("CMWPNSLKH", arm) >= 0 }
	// The capture functions and triggers as they are installed now, one statement each.
	const parts = `FROM pg_trigger t JOIN pg_proc p ON p.oid = t.tgfoid
		WHERE t.tgrelid = '"event-management".measurement_events'::regclass AND t.tgname LIKE 'parquet_%'`
	installed := func() (stmts []string) {
		scan(&stmts, "SELECT pg_get_functiondef(p.oid) "+parts+" ORDER BY t.tgname")
		var triggers []string
		scan(&triggers, "SELECT pg_get_triggerdef(t.oid) "+parts+" ORDER BY t.tgname")
		return append(stmts, triggers...)
	}
	var other []string
	if path := env("DC_PQ_OTHER", ""); path != "" {
		data, err := os.ReadFile(path)
		if err == nil {
			err = json.Unmarshal(data, &other)
		}
		if err != nil || len(other) != 8 {
			b.Fatalf("%s: %d statements, %v", path, len(other), err)
		}
	}
	setup := func(arm byte, swap bool) {
		truncateEvents(b, mgr)
		exec(`TRUNCATE "event-management".parquet_markers, "event-management".parquet_exports`)
		exec("DROP TRIGGER IF EXISTS pq_planted ON " + me)
		if arm == 'A' {
			for _, n := range []string{"parquet_begin", "parquet_lookup", "parquet_stamp", "parquet_mark"} {
				exec("DROP TRIGGER IF EXISTS " + n + " ON " + me)
			}
		} else if err := model.ApplyDataLifecyclePolicies(context.Background(), mgr,
			model.DataLifecyclePolicy{ParquetExportEnabled: true, ChunkIntervalHours: 24, CompressAfterDays: 7}); err != nil {
			b.Fatal(err)
		}
		if swap {
			for _, n := range []string{"parquet_begin", "parquet_lookup", "parquet_stamp", "parquet_mark"} {
				exec("DROP TRIGGER " + n + " ON " + me)
			}
			for _, stmt := range other {
				exec(stmt)
			}
		}
		if other != nil && arm != 'A' && slices.Equal(installed(), other) != swap {
			b.Fatalf("arm %c: the other build's capture installed is %v, want %v", arm, !swap, swap)
		}
		for _, n := range map[byte][]string{'D': {"parquet_mark"}, 'N': {"parquet_mark"}, 'S': {"parquet_stamp"}, 'L': {"parquet_lookup"}, 'E': {"parquet_lookup", "parquet_stamp"}, 'F': {"parquet_mark", "parquet_lookup", "parquet_stamp"}}[arm] {
			exec("DROP TRIGGER " + n + " ON " + me)
		}
		if others := map[byte]int{'O': 50, 'M': 50, 'X': 100, 'W': 100}[arm]; others > 0 {
			exec(`INSERT INTO "event-management".parquet_exports
				(tenant_id, token, enabled, coverage_start, revision, incarnation, delivery, generation)
				SELECT 'other-tenant-' || i, 'x' || i, true, now(), 1, '0001-01-01 UTC', 'ACTIVE', 1 FROM generate_series(1, ?::int) i`, others)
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
				BEGIN INSERT INTO "event-management".pq_queue SELECT * FROM fresh UNION ALL SELECT * FROM fresh; RETURN NULL; END $$`)
			exec("CREATE TRIGGER pq_planted AFTER INSERT ON " + me +
				` REFERENCING NEW TABLE AS fresh FOR EACH STATEMENT EXECUTE FUNCTION "event-management".pq_planted()`)
		}
		if arm == 'K' || arm == 'H' {
			for _, n := range []string{"parquet_begin", "parquet_lookup", "parquet_stamp", "parquet_mark"} {
				exec("DROP TRIGGER " + n + " ON " + me)
			}
			fn := func(name, body, trigger string) {
				exec(`CREATE OR REPLACE FUNCTION "event-management".` + name + `() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN ` + body + ` END;$$`)
				exec("CREATE TRIGGER " + name + " " + trigger + ` EXECUTE FUNCTION "event-management".` + name + "()")
			}
			const marker = `INSERT INTO "event-management".parquet_markers(tenant_id, export_id, batch_id, earliest, latest, count) `
			if arm == 'K' {
				fn("parquet_begin", `PERFORM nextval('"event-management".export_batch_seq'); RETURN NULL;`, "BEFORE INSERT ON "+me+" FOR EACH STATEMENT")
				fn("parquet_stamp", `NEW.batch_id := currval('"event-management".export_batch_seq'); RETURN NEW;`, "BEFORE INSERT ON "+me+" FOR EACH ROW")
				fn("parquet_mark", marker+`SELECT tenant_id, repeat('ab', 32), batch_id, min(occurred_time), max(occurred_time), count(*)
					FROM inserted_rows GROUP BY tenant_id, batch_id; RETURN NULL;`,
					"AFTER INSERT ON "+me+" REFERENCING NEW TABLE AS inserted_rows FOR EACH STATEMENT")
			} else {
				fn("parquet_mark", marker+`VALUES ('`+fenceCostTenant+`', repeat('ab', 32), nextval('"event-management".export_batch_seq'), now(), now(), 1); RETURN NULL;`,
					"AFTER INSERT ON "+me+" FOR EACH STATEMENT")
			}
		}
		var triggers int
		scan(&triggers, "SELECT count(*) FROM pg_trigger WHERE tgrelid = ?::regclass AND NOT tgisinternal AND tgname LIKE 'parquet_%'", me)
		if want := 4 - map[byte]int{'A': 4, 'D': 1, 'E': 2, 'F': 3, 'N': 1, 'S': 1, 'L': 1, 'K': 1, 'H': 3}[arm]; triggers != want {
			b.Fatalf("arm %c has %d capture triggers", arm, triggers)
		}
	}
	if path := env("DC_PQ_DUMP", ""); path != "" {
		setup('B', false)
		data, err := json.Marshal(installed())
		if err == nil {
			err = os.WriteFile(path, data, 0o644)
		}
		if err != nil {
			b.Fatal(err)
		}
		return
	}
	unit, dt := "kph", "float"
	base := time.Now().UTC().Truncate(24 * time.Hour).Add(-24 * time.Hour)
	run := func(shape string, writers, batch, readings int, label byte) {
		arm := label &^ 0x20 // the capital letter
		setup(arm, label != arm)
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
		var timed bool
		scan(&timed, "SELECT current_setting('track_functions') = 'pl'")
		if timed {
			exec("SELECT pg_stat_reset()")
		}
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

		// Only with track_functions=pl. A backend reports about once a second, so the last
		// part of a second can be missing: read time per call, not totals.
		if timed {
			var fns []struct {
				Funcname string
				Calls    int64
				Us       float64
			}
			scan(&fns, `SELECT funcname, calls, 1000 * total_time / calls AS us FROM pg_stat_user_functions
				WHERE schemaname = 'event-management' AND funcname LIKE 'parquet_%' AND calls > 0 ORDER BY funcname`)
			for _, f := range fns {
				fmt.Fprintf(os.Stderr, "FN shape=%s arm=%c fn=%s calls=%d us_per_call=%.2f\n", shape, label, f.Funcname, f.Calls, f.Us)
			}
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
		want, wantTagged := 0, 0
		if exporting(arm) && arm != 'S' && arm != 'L' {
			wantTagged = total
			if arm != 'N' {
				want = total
			}
		}
		if arm == 'H' { // its markers match no batch
			if markers != int(commits1-commits0)+1 {
				b.Fatalf("arm H wrote %d markers for %d commits", markers, commits1-commits0)
			}
			marked, want, bad = total, total, 0
			wantTagged = 0
		}
		if stored != total || tagged != wantTagged || marked != want || bad != 0 && arm != 'N' {
			b.Fatalf("arm %c stored=%d of %d tagged=%d want %d marked=%d want %d bad=%d", label, stored, total, tagged, wantTagged, marked, want, bad)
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
			shape, label, n/elapsed.Seconds(), wal/n, commits1-commits0, markers, settle/n, elapsed.Seconds())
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
