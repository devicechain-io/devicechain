// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

// What does a latest STRING reading cost the projection's hot write path, and has that cost
// moved since the released writer? A measurement against a REAL PostgreSQL, through device-state's
// real migration chain, at a FIXED offered load. It changes no storage layout and proposes none:
// it exists so the next layout decision is argued from numbers.
//
// It is a benchmark so that hack/integration-tests.sh lists it as a measurement rig rather than
// running it, and it also needs DC_LATEST_TEXT_COST=1, so a stray -bench . does not start an
// hour-long run. One measurement per invocation, so -benchtime=1x:
//
//	DC_LATEST_TEXT_COST=1 DC_IT_PGPORT=$PORT go test -tags integration -run '^$' \
//	  -bench BenchmarkLatestTextCost -benchtime=1x -count=1 -timeout 0 -v -p 1 ./model/
//
// Run the server with a CPU limit (docker run --cpus), so the database is the bottleneck a
// database node is in a cluster; an unconstrained server on a large box hides the effect.
//
// CALIBRATE BEFORE TRUSTING A RUN. The defaults are the load shape, not an operating point: a
// server with CPU to spare absorbs 1,200 x 4 KiB/s of incompressible text and control 1 fails,
// which is the harness saying it cannot see the effect there. Run the three cells
// DC_LTC_CELLS='^(numeric-first|4KiB-(random|compressible)/released-v1.10)$' for a minute or two
// while lowering the server's CPU limit and raising DC_LTC_RATE, until the rate sits between what
// the server can take with incompressible text and what it can take without. Too high a rate
// fails control 2 instead, because then the numeric load alone is past the knee.
//
// Knobs (defaults in brackets): DC_LTC_DEVICES [12000], DC_LTC_RATE events/s [12000],
// DC_LTC_SECONDS per cell [300], DC_LTC_WRITERS [10], DC_LTC_BATCH [64], DC_LTC_TEXT_EVERY [10],
// DC_LTC_CELLS (a regular expression over cell names; the controls are judged only when every
// cell they read has run), DC_LTC_OUT (a file that receives the markdown report as well).
//
// THE LOAD. Every device reports one numeric reading in turn, round-robin, at the offered rate.
// In a text cell every DC_LTC_TEXT_EVERY-th reading of each device (staggered across devices, so
// text arrives evenly) also carries one STRING reading that differs from the device's previous
// one. Events are scheduled by the clock, not by the writers: a writer that falls behind leaves a
// backlog, which shows as an achieved rate under the offered one and as lag, where a closed loop
// would have quietly slowed the load down to whatever the database could take.
//
// THE THREE WRITERS, each on a database of its own built by the migration chain:
//
//   - released-v1.10: the chain as v1.10.0 shipped it (no digest column, no sibling table, stock
//     TOAST autovacuum) and v1.10's latest_measurements statement, frozen below as literal SQL;
//   - current-off-row: the full chain and the real MergeProjectionBatch, which stores long text
//     off-row in the sibling;
//   - historical-dual-write: the full chain and the writer main carried between the sibling
//     table's arrival and the return to inline-only, which wrote long text inline AND to the
//     sibling. No release shipped it. It is here as a control with a known direction: it writes
//     roughly twice the text, so a harness that cannot tell it from inline-only measures nothing.
//
// The device_states write is the live one in all three, in the same transaction as the latest
// rows, so what differs between the writers is the text path and the schema alone.
//
// THE CONTROLS. A check is worth nothing until it has been shown to fail, so the run judges itself
// and FAILS when a control does not hold:
//
//  1. released-v1.10 at 4 KiB of incompressible text must show the cliff (a rate shortfall, lag, a
//     batch p99 blow-up or a HOT collapse). If it does not, the harness is not sensitive enough on
//     this box and NO other number in the run is to be trusted: raise the rate or lower the
//     server's CPU limit.
//  2. released-v1.10 at 4 KiB of compressible text must NOT show it, which separates the storage
//     effect (a value pushed out of line) from the size of the payload.
//  3. the numeric cell is run first and again last, and the two must agree, which separates
//     everything above from the machine drifting under the run.
package model

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"fmt"
	"math/rand"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
)

const (
	ltcReleased = "released-v1.10"
	ltcCurrent  = "current-off-row"
	ltcDual     = "historical-dual-write"

	ltcTenant = "acme"

	// ltcReleasedMigrations is how many migrations v1.10.0's chain holds; the last one adds
	// latest_measurements.text_value. ltcOpen checks the cut against the resulting schema.
	ltcReleasedMigrations = 9
)

// SNAPSHOT of v1.10's latestMeasurementUpsert statement: text_value assigned unconditionally, no
// digest. The same literal backend/tools/migrationdiff replays as the previous release's writer.
// Never replace it with the live builder: the point of the cell is that it does not move.
const ltcReleasedLatestSQL = `INSERT INTO "device-state"."latest_measurements" AS t ("tenant_id","created_at","updated_at","device_token","name","value","text_value","classifier","unit","data_type","occurred_time") ` +
	`SELECT $1::text, unnest($2::timestamptz[]), unnest($3::timestamptz[]), unnest($4::text[]), unnest($5::text[]), unnest($6::text[]::numeric[]), unnest($7::text[]), unnest($8::int8[]), unnest($9::text[]), unnest($10::text[]), unnest($11::timestamptz[]) ` +
	`ON CONFLICT ("tenant_id","device_token","name") DO UPDATE SET "value" = excluded.value, "text_value" = excluded.text_value, "classifier" = excluded.classifier, "unit" = excluded.unit, "data_type" = excluded.data_type, "occurred_time" = excluded.occurred_time, "updated_at" = excluded.updated_at ` +
	`WHERE (t.occurred_time < excluded.occurred_time) AND t."tenant_id" = $1::text`

// ltcHistoricalTextUpsert is the sibling statement of the dual-writing writer, as main carried it
// before the return to inline-only: digest-gated, and admitted only for a main row whose digest
// the main upsert just wrote.
var ltcHistoricalTextUpsert = rdb.NewColumnUpsert(func(r *LatestMeasurementText) *string { return &r.TenantId },
	[]string{"tenant_id", "device_token", "name"}, rdb.Upsert{
		Set: []rdb.Assignment{
			rdb.SetTo("text_digest", "excluded.text_digest"),
			rdb.SetTo("text_value", "excluded.text_value"),
			rdb.SetTo("updated_at", "excluded.updated_at"),
		},
		Where:  "t.text_digest IS DISTINCT FROM excluded.text_digest",
		Source: &rdb.SourceMatch{Model: &LatestMeasurement{}, Columns: []string{"device_token", "name", "text_digest"}},
	},
	rdb.TextColumn("device_token", func(r *LatestMeasurementText) string { return r.DeviceToken }),
	rdb.TextColumn("name", func(r *LatestMeasurementText) string { return r.Name }),
	rdb.BytesColumn("text_digest", func(r *LatestMeasurementText) []byte { return r.TextDigest }),
	rdb.TextColumn("text_value", func(r *LatestMeasurementText) string { return r.TextValue }),
	rdb.TimeColumn("created_at", func(r *LatestMeasurementText) time.Time { return r.CreatedAt }),
	rdb.TimeColumn("updated_at", func(r *LatestMeasurementText) time.Time { return r.UpdatedAt }),
)

type ltcCell struct {
	name   string
	writer string
	size   int  // bytes of text; 0 is the numeric cell
	random bool // incompressible (base64 of random bytes) or one repeated letter
}

type ltcKnobs struct {
	devices, rate, seconds, writers, maxBatch, every int
}

type ltcTableStats struct {
	ins, upd, hot, dead           int64
	heap, indexes, toast          int64
	toastDead, toastIns, autovacs int64
}

type ltcSnapshot struct {
	tables                 map[string]ltcTableStats
	walBytes, walFPI       int64
	ckptTimed, ckptRequest int64
}

type ltcResult struct {
	cell                 ltcCell
	offered, achieved    float64
	backlog, refused     int64
	p50, p99, max        time.Duration // one batch's transaction
	lagP99, lagMax       time.Duration // commit time less the schedule of the batch's oldest event
	before, after        ltcSnapshot
	elapsed              time.Duration
	textReadings, events int64
}

var ltcTables = []string{"device_states", "latest_measurements", "latest_measurement_texts"}

func BenchmarkLatestTextCost(b *testing.B) {
	if os.Getenv("DC_LATEST_TEXT_COST") != "1" {
		b.Skip("set DC_LATEST_TEXT_COST=1 to run the latest-text cost measurement")
	}
	k := ltcKnobs{
		devices: atoiEnv("DC_LTC_DEVICES", 12000), rate: atoiEnv("DC_LTC_RATE", 12000),
		seconds: atoiEnv("DC_LTC_SECONDS", 300), writers: atoiEnv("DC_LTC_WRITERS", 10),
		maxBatch: atoiEnv("DC_LTC_BATCH", 64), every: atoiEnv("DC_LTC_TEXT_EVERY", 10),
	}
	const firstNumeric, lastNumeric = "numeric-first", "numeric-last"
	cells := []ltcCell{{name: firstNumeric, writer: ltcCurrent}, {name: "numeric-" + ltcReleased, writer: ltcReleased}}
	// Compressible before incompressible and the small size before the large, so the cells
	// expected to hurt run after the ones expected not to; the writers are interleaved inside
	// each shape, so drift across the run lands on all three.
	for _, shape := range []struct {
		name   string
		size   int
		random bool
	}{{"1KiB-compressible", 1024, false}, {"4KiB-compressible", 4096, false}, {"1KiB-random", 1024, true}, {"4KiB-random", 4096, true}} {
		for _, w := range []string{ltcReleased, ltcCurrent, ltcDual} {
			cells = append(cells, ltcCell{name: shape.name + "/" + w, writer: w, size: shape.size, random: shape.random})
		}
	}
	cells = append(cells, ltcCell{name: lastNumeric, writer: ltcCurrent})

	filter := regexp.MustCompile(itEnv("DC_LTC_CELLS", ".*"))
	var report strings.Builder
	results := map[string]ltcResult{}
	var order []string
	for i, c := range cells {
		if !filter.MatchString(c.name) {
			continue
		}
		fmt.Printf("ltc: cell %d/%d %s ...\n", i+1, len(cells), c.name)
		r := ltcRun(b, c, k, i)
		if len(order) == 0 {
			report.WriteString(ltcHeader(b, r, k))
		}
		results[c.name] = r
		order = append(order, c.name)
		fmt.Printf("ltc: %s achieved %.0f/s of %.0f, batch p99 %.1f ms, lag p99 %.0f ms\n", c.name, r.achieved, r.offered,
			ltcMillis(r.p99), ltcMillis(r.lagP99))
	}
	report.WriteString(ltcTablesMarkdown(results, order))

	// The controls. Each is judged only when the cells it reads ran.
	failed := false
	judge := func(name string, ok bool, detail string) {
		verdict := "HOLDS"
		if !ok {
			verdict, failed = "FAILS", true
		}
		fmt.Fprintf(&report, "- control %s: **%s** (%s)\n", name, verdict, detail)
	}
	report.WriteString("\n### Controls\n\n")
	base, haveBase := results[firstNumeric]
	if cliff, ok := results["4KiB-random/"+ltcReleased]; ok && haveBase {
		is, why := ltcCliff(cliff, base)
		judge("cliff exposed by released-v1.10 at 4 KiB random", is, why)
	}
	if calm, ok := results["4KiB-compressible/"+ltcReleased]; ok && haveBase {
		is, why := ltcCliff(calm, base)
		judge("no cliff for released-v1.10 at 4 KiB compressible", !is, why)
	}
	if last, ok := results[lastNumeric]; ok && haveBase {
		rateOK := last.achieved >= 0.95*base.achieved && base.achieved >= 0.95*last.achieved
		p99OK := last.p99 <= 2*base.p99 && base.p99 <= 2*last.p99
		judge("numeric cell repeats (drift)", rateOK && p99OK, fmt.Sprintf("first %.0f/s p99 %.1f ms, last %.0f/s p99 %.1f ms",
			base.achieved, ltcMillis(base.p99), last.achieved, ltcMillis(last.p99)))
	}

	fmt.Print("\n" + report.String() + "\n")
	if out := os.Getenv("DC_LTC_OUT"); out != "" {
		if err := os.WriteFile(out, []byte(report.String()), 0o644); err != nil {
			b.Fatalf("write the report: %v", err)
		}
	}
	if failed {
		b.Errorf("a control failed: the numbers above are not to be trusted until it holds")
	}
}

// ltcCliff is the cliff's definition, relative to the numeric cell: the writers fell behind the
// offered load, or a batch's p99 blew up, or HOT updates collapsed on the latest-value table.
func ltcCliff(r, base ltcResult) (bool, string) {
	var why []string
	if r.achieved < 0.95*r.offered {
		why = append(why, fmt.Sprintf("achieved %.0f/s of %.0f offered", r.achieved, r.offered))
	}
	if r.lagP99 >= time.Second {
		why = append(why, fmt.Sprintf("lag p99 %.1f s", r.lagP99.Seconds()))
	}
	if r.p99 >= 5*base.p99 {
		why = append(why, fmt.Sprintf("batch p99 %.1f ms against %.1f ms numeric", ltcMillis(r.p99), ltcMillis(base.p99)))
	}
	if hot := r.hotRatio("latest_measurements"); hot < 0.9 {
		why = append(why, fmt.Sprintf("latest_measurements HOT ratio %.2f", hot))
	}
	if len(why) == 0 {
		return false, fmt.Sprintf("achieved %.0f/s of %.0f, batch p99 %.1f ms, lag p99 %.0f ms, HOT %.2f", r.achieved, r.offered,
			ltcMillis(r.p99), ltcMillis(r.lagP99), r.hotRatio("latest_measurements"))
	}
	return true, strings.Join(why, "; ")
}

func ltcMillis(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

func (r ltcResult) delta(table string) ltcTableStats {
	a, z := r.before.tables[table], r.after.tables[table]
	return ltcTableStats{ins: z.ins - a.ins, upd: z.upd - a.upd, hot: z.hot - a.hot, toastIns: z.toastIns - a.toastIns,
		autovacs: z.autovacs - a.autovacs}
}

func (r ltcResult) hotRatio(table string) float64 {
	d := r.delta(table)
	if d.upd == 0 {
		return 1
	}
	return float64(d.hot) / float64(d.upd)
}

// ltcOpen migrates a database of its own for one cell, through the chain the cell's writer
// shipped with, and proves the chain is the one it claims to be from the schema it built.
func ltcOpen(b *testing.B, c ltcCell, ordinal int) *Api {
	b.Helper()
	port, err := strconv.Atoi(itEnv("DC_IT_PGPORT", "5432"))
	if err != nil {
		b.Fatalf("DC_IT_PGPORT must be numeric: %v", err)
	}
	host, user, pass := itEnv("DC_IT_PGHOST", "localhost"), itEnv("DC_IT_PGUSER", "postgres"),
		itEnv("DC_IT_PGPASSWORD", "postgres")
	instance := fmt.Sprintf("dsltc%d_%02d", time.Now().UnixNano()%1_000_000_000, ordinal)
	if err := rdbtest.EnsureDatabase(context.Background(), host, port, user, pass, instance, ""); err != nil {
		b.Fatalf("create the cell's database: %v", err)
	}
	chain := Migrations
	if c.writer == ltcReleased {
		chain = append([]*gormigrate.Migration(nil), Migrations[:ltcReleasedMigrations]...)
		if last, want := chain[len(chain)-1].ID, NewLatestMeasurementTextValueSchema().ID; last != want {
			b.Fatalf("the released chain must end at the text_value migration %s, ends at %s", want, last)
		}
	}
	mgr := &rdb.RdbManager{
		Microservice: &core.Microservice{InstanceId: instance, FunctionalArea: "device-state"},
		Migrations:   chain,
		InstanceConfig: config.DatastoreConfiguration{
			Type: "timescaledb",
			Configuration: map[string]interface{}{
				"hostname": host, "port": port, "username": user, "password": pass,
			},
		},
	}
	if err := mgr.ExecuteInitialize(context.Background()); err != nil {
		b.Fatalf("run migrations on the real server: %v", err)
	}
	b.Cleanup(func() {
		if sqldb, err := mgr.Database.DB(); err == nil {
			_ = sqldb.Close()
		}
	})
	// The schema is the evidence for which chain ran: the released one has neither the digest
	// column nor the sibling table, the full one has both.
	var digest, sibling int64
	if err := mgr.Database.Raw(`SELECT count(*) FROM information_schema.columns WHERE table_schema = 'device-state'
		AND table_name = 'latest_measurements' AND column_name = 'text_digest'`).Scan(&digest).Error; err != nil {
		b.Fatalf("read the schema: %v", err)
	}
	if err := mgr.Database.Raw(`SELECT count(*) FROM information_schema.tables WHERE table_schema = 'device-state'
		AND table_name = 'latest_measurement_texts'`).Scan(&sibling).Error; err != nil {
		b.Fatalf("read the schema: %v", err)
	}
	want := int64(1)
	if c.writer == ltcReleased {
		want = 0
	}
	if digest != want || sibling != want {
		b.Fatalf("%s: the migration chain built digest column=%d sibling table=%d, want %d of each", c.writer, digest, sibling, want)
	}
	return NewApi(mgr)
}

// ltcWriter returns the cell's batch write. current-off-row is the real MergeProjectionBatch; the
// other two run the live device_states merge and then their own latest-value statement, in one
// transaction, bound to the tenant the way MergeProjectionBatch binds it.
func ltcWriter(api *Api, writer string) func(context.Context, []ProjectionUpdate) error {
	if writer == ltcCurrent {
		return api.MergeProjectionBatch
	}
	return func(ctx context.Context, updates []ProjectionUpdate) error {
		devices := map[string][]int{}
		stripped := make([]ProjectionUpdate, len(updates))
		for i, u := range updates {
			devices[u.DeviceToken] = append(devices[u.DeviceToken], i)
			stripped[i] = u
			stripped[i].Measurements = nil
		}
		tokens := make([]string, 0, len(devices))
		for tok := range devices {
			tokens = append(tokens, tok)
		}
		sort.Strings(tokens)
		var rows []LatestMeasurement
		for _, tok := range tokens {
			var readings []LatestMeasurementInput
			for _, i := range devices[tok] {
				readings = append(readings, updates[i].Measurements...)
			}
			rows = append(rows, coalesceMeasurements(tok, readings)...)
		}
		ctx, ev := withEvictions(ctx)
		if err := api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
			tdb := tx.WithContext(core.WithTenant(ctx, ltcTenant))
			// device_states first, then the latest rows: the table order of the real batch.
			if err := mergeTenantBatch(tdb, devices, stripped); err != nil {
				return err
			}
			if writer == ltcReleased {
				return ltcReleasedLatest(tdb, rows)
			}
			return ltcDualLatest(tdb, rows)
		}); err != nil {
			return err
		}
		api.reportEvictions(ev)
		return nil
	}
}

func ltcReleasedLatest(tdb *gorm.DB, rows []LatestMeasurement) error {
	if len(rows) == 0 {
		return nil
	}
	now := tdb.NowFunc()
	n := len(rows)
	stamps, tokens, names, occurred := make([]time.Time, n), make([]string, n), make([]string, n), make([]time.Time, n)
	values, texts, units, types := make([]*string, n), make([]*string, n), make([]*string, n), make([]*string, n)
	classifiers := make([]*int64, n)
	for i, r := range rows {
		stamps[i], tokens[i], names[i], occurred[i] = now, r.DeviceToken, r.Name, r.OccurredTime
		if r.Value.Valid {
			v := strconv.FormatFloat(r.Value.Float64, 'f', -1, 64)
			values[i] = &v
		}
		texts[i], units[i], types[i] = r.TextValue, r.Unit, r.DataType
	}
	return tdb.Exec(ltcReleasedLatestSQL, ltcTenant, stamps, stamps, tokens, names, values, texts, classifiers, units, types, occurred).Error
}

// ltcDualLatest is the dual-writing writer, frozen: the live main statement with long text
// kept inline beside a plain SHA-256 digest (over 256 bytes, the line it drew), then the sibling
// statement for every long text, as main carried it before inline-only. It must not call the
// live upsertLatestMeasurements, which now stores long text off-row.
func ltcDualLatest(tdb *gorm.DB, rows []LatestMeasurement) error {
	if len(rows) == 0 {
		return nil
	}
	const historicalInlineBytes = 256
	now := tdb.NowFunc()
	for i := range rows {
		stampLatest(now, &rows[i].CreatedAt, &rows[i].UpdatedAt)
		rows[i].TextDigest = nil
		if text := rows[i].TextValue; text != nil && len(*text) > historicalInlineBytes {
			digest := sha256.Sum256([]byte(*text))
			rows[i].TextDigest = digest[:]
		}
	}
	if _, err := latestMeasurementUpsert.Upsert(tdb, pointers(rows)); err != nil {
		return err
	}
	var texts []LatestMeasurementText
	for i := range rows {
		if text := rows[i].TextValue; text != nil && len(*text) > historicalInlineBytes {
			digest := sha256.Sum256([]byte(*text))
			texts = append(texts, LatestMeasurementText{TenantId: rows[i].TenantId, DeviceToken: rows[i].DeviceToken,
				Name: rows[i].Name, TextDigest: digest[:], TextValue: *text, CreatedAt: now, UpdatedAt: now})
		}
	}
	if len(texts) == 0 {
		return nil
	}
	_, err := ltcHistoricalTextUpsert.Upsert(tdb, pointers(texts))
	return err
}

// ltcText is one STRING reading: size bytes, different from the device's previous reading either
// way, so both shapes rewrite the value and differ only in whether PostgreSQL can compress it.
func ltcText(c ltcCell, rnd *rand.Rand, reading int64) string {
	if !c.random {
		return strings.Repeat(string(rune('a'+reading%26)), c.size)
	}
	raw := make([]byte, c.size*3/4)
	_, _ = rnd.Read(raw)
	return base64.StdEncoding.EncodeToString(raw)
}

func ltcUpdate(c ltcCell, k ltcKnobs, rnd *rand.Rand, dev int, reading int64, at time.Time, withText bool) ProjectionUpdate {
	at = at.Truncate(time.Microsecond)
	u := ProjectionUpdate{Tenant: ltcTenant, DeviceToken: fmt.Sprintf("dev-%06d", dev), OccurredAt: at,
		Measurements: []LatestMeasurementInput{{Name: "temperature",
			Value: sql.NullFloat64{Float64: float64(reading%100) + 0.5, Valid: true}, OccurredTime: at}}}
	if withText && c.size > 0 {
		text, typ := ltcText(c, rnd, reading), "STRING"
		u.Measurements = append(u.Measurements, LatestMeasurementInput{Name: "payload", TextValue: &text, DataType: &typ, OccurredTime: at})
	}
	return u
}

func ltcRun(b *testing.B, c ltcCell, k ltcKnobs, ordinal int) ltcResult {
	b.Helper()
	api := ltcOpen(b, c, ordinal)
	write := ltcWriter(api, c.writer)
	ctx := context.Background()

	// Seed every row the window will touch, through the cell's own writer, so the window is
	// steady-state updates and the text rows already hold a value of the cell's shape.
	seedAt := time.Now().UTC().Add(-time.Hour)
	seedRnd := rand.New(rand.NewSource(int64(ordinal) + 1))
	for from := 0; from < k.devices; from += k.maxBatch {
		batch := make([]ProjectionUpdate, 0, k.maxBatch)
		for d := from; d < min(from+k.maxBatch, k.devices); d++ {
			batch = append(batch, ltcUpdate(c, k, seedRnd, d, -1, seedAt.Add(time.Duration(d)*time.Microsecond), true))
		}
		if err := write(ctx, batch); err != nil {
			b.Fatalf("%s: seed: %v", c.name, err)
		}
	}
	// Every cell starts just after a checkpoint, so none inherits another's full-page-image debt.
	if err := api.RDB.Database.Exec("CHECKPOINT").Error; err != nil {
		b.Fatalf("%s: checkpoint: %v", c.name, err)
	}
	time.Sleep(2 * time.Second) // the statistics of the seed are flushed within a second
	r := ltcResult{cell: c, offered: float64(k.rate), before: ltcSnap(b, api)}

	total := int64(k.rate) * int64(k.seconds)
	queue := make(chan int64, total)
	start := time.Now().UTC()
	deadline := start.Add(time.Duration(k.seconds) * time.Second)
	scheduled := func(seq int64) time.Time {
		return start.Add(time.Duration(seq * int64(time.Second) / int64(k.rate)))
	}
	go func() { // the clock offers the load; nothing a writer does can slow it
		defer close(queue)
		tick := time.NewTicker(2 * time.Millisecond)
		defer tick.Stop()
		var sent int64
		for sent < total {
			due := min(int64(time.Since(start).Seconds()*float64(k.rate)), total)
			for ; sent < due; sent++ {
				queue <- sent
			}
			<-tick.C
		}
	}()

	var committed, refused, texts atomic.Int64
	var mu sync.Mutex
	var latencies, lags []time.Duration
	var wg sync.WaitGroup
	for w := 0; w < k.writers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			rnd := rand.New(rand.NewSource(int64(ordinal)*1000 + int64(w)))
			var mine, myLags []time.Duration
			defer func() {
				mu.Lock()
				latencies, lags = append(latencies, mine...), append(lags, myLags...)
				mu.Unlock()
			}()
			for {
				// A writer takes the events waiting for it, up to the batch bound, as the
				// processor's writers do. Past the deadline the backlog is left where it is.
				seq, ok := <-queue
				if !ok || time.Now().After(deadline) {
					return
				}
				seqs := []int64{seq}
			fill:
				for len(seqs) < k.maxBatch {
					select {
					case s, ok := <-queue:
						if !ok {
							break fill
						}
						seqs = append(seqs, s)
					default:
						break fill
					}
				}
				batch := make([]ProjectionUpdate, len(seqs))
				var withText int64
				for i, s := range seqs {
					dev, reading := int(s%int64(k.devices)), s/int64(k.devices)
					text := (reading+int64(dev))%int64(k.every) == 0
					batch[i] = ltcUpdate(c, k, rnd, dev, reading, scheduled(s), text)
					if text && c.size > 0 {
						withText++
					}
				}
				began := time.Now()
				if err := write(ctx, batch); err != nil {
					refused.Add(int64(len(seqs)))
					continue
				}
				done := time.Now()
				mine = append(mine, done.Sub(began))
				myLags = append(myLags, done.Sub(scheduled(seqs[0])))
				committed.Add(int64(len(seqs)))
				texts.Add(withText)
			}
		}(w)
	}
	wg.Wait()
	r.elapsed = time.Since(start)
	r.events, r.refused, r.textReadings = committed.Load(), refused.Load(), texts.Load()
	r.backlog = total - r.events - r.refused
	r.achieved = float64(r.events) / r.elapsed.Seconds()
	time.Sleep(2 * time.Second)
	r.after = ltcSnap(b, api)

	sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
	sort.Slice(lags, func(i, j int) bool { return lags[i] < lags[j] })
	if n := len(latencies); n > 0 {
		r.p50, r.p99, r.max = latencies[n/2], latencies[n*99/100], latencies[n-1]
		r.lagP99, r.lagMax = lags[n*99/100], lags[n-1]
	}
	if sqldb, err := api.RDB.Database.DB(); err == nil {
		_ = sqldb.Close() // the next cell gets the server to itself
	}
	return r
}

func ltcSnap(b *testing.B, api *Api) ltcSnapshot {
	b.Helper()
	db := api.RDB.Database
	s := ltcSnapshot{tables: map[string]ltcTableStats{}}
	for _, table := range ltcTables {
		var t ltcTableStats
		rows, err := db.Raw(`SELECT s.n_tup_ins, s.n_tup_upd, s.n_tup_hot_upd, s.n_dead_tup,
				pg_relation_size(c.oid), pg_indexes_size(c.oid),
				CASE WHEN c.reltoastrelid <> 0 THEN pg_total_relation_size(c.reltoastrelid) ELSE 0 END,
				COALESCE(ts.n_dead_tup, 0), COALESCE(ts.n_tup_ins, 0),
				s.autovacuum_count + COALESCE(ts.autovacuum_count, 0)
			FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
			JOIN pg_stat_all_tables s ON s.relid = c.oid
			LEFT JOIN pg_stat_all_tables ts ON ts.relid = c.reltoastrelid
			WHERE n.nspname = 'device-state' AND c.relname = ?`, table).Rows()
		if err != nil {
			b.Fatalf("read the statistics of %s: %v", table, err)
		}
		for rows.Next() { // no row for a table the cell's chain did not build
			if err := rows.Scan(&t.ins, &t.upd, &t.hot, &t.dead, &t.heap, &t.indexes, &t.toast, &t.toastDead, &t.toastIns,
				&t.autovacs); err != nil {
				b.Fatalf("scan the statistics of %s: %v", table, err)
			}
		}
		_ = rows.Close()
		s.tables[table] = t
	}
	if err := db.Raw(`SELECT wal_bytes::bigint, wal_fpi FROM pg_stat_wal`).Row().Scan(&s.walBytes, &s.walFPI); err != nil {
		b.Fatalf("read pg_stat_wal: %v", err)
	}
	// The checkpoint counters moved to a view of their own in PostgreSQL 17.
	var version int
	if err := db.Raw(`SELECT current_setting('server_version_num')::int`).Row().Scan(&version); err != nil {
		b.Fatalf("read the server version: %v", err)
	}
	q := `SELECT checkpoints_timed, checkpoints_req FROM pg_stat_bgwriter`
	if version >= 170000 {
		q = `SELECT num_timed, num_requested FROM pg_stat_checkpointer`
	}
	if err := db.Raw(q).Row().Scan(&s.ckptTimed, &s.ckptRequest); err != nil {
		b.Fatalf("read the checkpoint counters: %v", err)
	}
	return s
}

// ltcHeader records the knobs and the server settings the numbers depend on. It reads them
// through the first cell's result only for the offered rate; the settings are the server's.
func ltcHeader(b *testing.B, r ltcResult, k ltcKnobs) string {
	b.Helper()
	api := newPostgresProjectionApi(b, "ltcsettings")
	var sb strings.Builder
	fmt.Fprintf(&sb, "### Latest-text cost\n\nLoad: %d devices, %d events/s offered for %d s per cell, %d writers, batches of up to %d, "+
		"one STRING reading on every %d-th reading of a device (%.0f text readings/s).\n\nServer: ",
		k.devices, k.rate, k.seconds, k.writers, k.maxBatch, k.every, r.offered/float64(k.every))
	for i, name := range []string{"server_version", "shared_buffers", "max_wal_size", "checkpoint_timeout", "wal_compression",
		"full_page_writes", "synchronous_commit", "default_toast_compression"} {
		var v string
		if err := api.RDB.Database.Raw(`SELECT current_setting(?)`, name).Row().Scan(&v); err != nil {
			b.Fatalf("read %s: %v", name, err)
		}
		if i > 0 {
			sb.WriteString(", ")
		}
		fmt.Fprintf(&sb, "%s=%s", name, v)
	}
	sb.WriteString(".\n\n")
	return sb.String()
}

func ltcTablesMarkdown(results map[string]ltcResult, order []string) string {
	const mb = 1 << 20
	var sb strings.Builder
	sb.WriteString("| cell | achieved/s | backlog | refused | batch p50 / p99 / max ms | lag p99 / max ms | WAL MB/s | FPI | checkpoints timed / requested |\n")
	sb.WriteString("| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |\n")
	for _, name := range order {
		r := results[name]
		fmt.Fprintf(&sb, "| %s | %.0f | %d | %d | %.1f / %.1f / %.0f | %.0f / %.0f | %.2f | %d | %d / %d |\n", name, r.achieved,
			r.backlog, r.refused, ltcMillis(r.p50), ltcMillis(r.p99), ltcMillis(r.max), ltcMillis(r.lagP99), ltcMillis(r.lagMax),
			float64(r.after.walBytes-r.before.walBytes)/mb/r.elapsed.Seconds(), r.after.walFPI-r.before.walFPI,
			r.after.ckptTimed-r.before.ckptTimed, r.after.ckptRequest-r.before.ckptRequest)
	}
	sb.WriteString("\nlm = latest_measurements, ds = device_states, sib = latest_measurement_texts. Sizes are at the end of the cell; " +
		"dead tuples are the statistics' count at the end of the cell; TOAST sizes include the TOAST index.\n\n")
	sb.WriteString("| cell | lm updates/s | lm HOT | ds HOT | lm dead | ds dead | lm TOAST dead | lm heap MB | lm TOAST MB | sib updates/s | sib heap + TOAST MB | autovacuums lm / sib |\n")
	sb.WriteString("| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |\n")
	for _, name := range order {
		r := results[name]
		lm, sib := r.after.tables["latest_measurements"], r.after.tables["latest_measurement_texts"]
		fmt.Fprintf(&sb, "| %s | %.0f | %.3f | %.3f | %d | %d | %d | %.1f | %.1f | %.0f | %.1f | %d / %d |\n", name,
			float64(r.delta("latest_measurements").upd)/r.elapsed.Seconds(), r.hotRatio("latest_measurements"),
			r.hotRatio("device_states"), lm.dead, r.after.tables["device_states"].dead, lm.toastDead,
			float64(lm.heap)/mb, float64(lm.toast)/mb, float64(r.delta("latest_measurement_texts").upd)/r.elapsed.Seconds(),
			float64(sib.heap+sib.toast)/mb, r.delta("latest_measurements").autovacs, r.delta("latest_measurement_texts").autovacs)
	}
	return sb.String()
}
