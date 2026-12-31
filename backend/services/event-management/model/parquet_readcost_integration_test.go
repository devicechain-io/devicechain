// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const readCostBatch = 23

// seedReadCost stores one compressed day of rows readings of 1,000 devices. Batches 1..sparse
// have 23 readings each, spread over the whole day. Batches 1000001.. are 23 neighbours, as live
// ingest writes them.
func seedReadCost(b *testing.B, db *gorm.DB, day time.Time, rows, sparse int) {
	b.Helper()
	step := rows / (sparse * readCostBatch)
	began := time.Now()
	require.NoError(b, db.Exec(`INSERT INTO "event-management".measurement_events
		(tenant_id, occurred_time, payload_id, event_id, device_token, event_type, name, value, unit, data_type, batch_id)
		SELECT 't', ?::timestamptz + i * (interval '86399 seconds' / ?), sha256(int8send(i)), sha256(int8send(-i)),
			'devicepulse-' || lpad((i % 1000)::text, 5, '0'), 1, 'speed_kph', (i * 7919 % 1300) / 10.0, 'kph', 'float',
			CASE WHEN i % ? = 0 AND i / ? < ? THEN i / ? % ? + 1 ELSE 1000001 + i / 23 END
		FROM generate_series(0::bigint, ?::bigint - 1) i`,
		day, rows, step, step, sparse*readCostBatch, step, sparse, rows).Error)
	require.NoError(b, db.Exec(enableCompressionStmt("measurement_events")).Error)
	require.NoError(b, db.Exec(`SELECT compress_chunk(c, if_not_compressed => true) FROM show_chunks('"event-management".measurement_events') c`).Error)
	require.NoError(b, db.Exec(`ANALYZE "event-management".measurement_events`).Error)
	var chunks, compressed int
	require.NoError(b, db.Raw(`SELECT count(*), count(*) FILTER (WHERE is_compressed) FROM timescaledb_information.chunks
		WHERE hypertable_name = 'measurement_events'`).Row().Scan(&chunks, &compressed))
	require.Equal(b, 1, chunks)
	require.Equal(b, 1, compressed)
	fmt.Fprintf(os.Stderr, "SEED rows=%d sparse=%d in %.0fs\n", rows, sparse, time.Since(began).Seconds())
}

// BenchmarkParquetReadCost is a measurement. DC_PQ_ROWS readings in the day (default 1000000).
func BenchmarkParquetReadCost(b *testing.B) {
	rows := atoiEnv(b, "DC_PQ_ROWS", 1_000_000)
	instance := fmt.Sprintf("pqread%d", time.Now().UnixNano())
	mgr := newPostgresManager(b, instance)
	api, db := NewApi(mgr), systemDB(mgr)
	ctx := core.WithTenant(context.Background(), "t")
	day := time.Now().UTC().Truncate(24 * time.Hour).Add(-10 * 24 * time.Hour)
	const sparse = 1000
	seedReadCost(b, db, day, rows, sparse)
	// The worker's own loop: halve the window on a timeout, go on after the last key.
	read := func(label string, markers []ParquetMarker) {
		chunks, err := api.MeasurementChunks(ctx)
		require.NoError(b, err)
		windows, err := PlanWindows(markers, chunks)
		require.NoError(b, err)
		var got, pages, timeouts, unsplit int
		var first, longest time.Duration
		began := time.Now()
		for i := 0; i < len(windows); i++ {
			w := windows[i]
			var after *MeasurementKey
			for {
				at := time.Now()
				page, err := api.ReadMeasurementPage(ctx, w, after, 2000, 8<<20)
				took := time.Since(at)
				longest = max(longest, took)
				if first == 0 {
					first = took
				}
				if errors.Is(err, ErrMeasurementTimeout) {
					timeouts++
					left, right, ok := w.Halve(after)
					if !ok {
						// Nothing is left to split after the window's last reading. The worker
						// ends its turn here, and a later turn reads the same page again.
						unsplit++
						require.Less(b, unsplit, 10, "the last page of a window keeps timing out")
						continue
					}
					w = left
					windows = append(windows, right)
					continue
				}
				require.NoError(b, err)
				pages++
				if len(page) == 0 {
					break
				}
				got += len(page)
				after = &page[len(page)-1].MeasurementKey
			}
		}
		fmt.Fprintf(os.Stderr, "READ rows=%d %s markers=%d readings=%d pages=%d timeouts=%d unsplit=%d first_ms=%d longest_ms=%d total_ms=%d\n", rows, label,
			len(markers), got, pages, timeouts, unsplit, first.Milliseconds(), longest.Milliseconds(), time.Since(began).Milliseconds())
		require.Equal(b, len(markers)*readCostBatch, got, "every reading of the batches is found")
	}
	span := func(from int64, n int) []ParquetMarker {
		var ms []ParquetMarker
		require.NoError(b, db.Raw(`SELECT 't' AS tenant_id, 'x' AS export_id, batch_id, min(occurred_time) AS earliest, max(occurred_time) AS latest, count(*) AS count
			FROM "event-management".measurement_events WHERE batch_id >= ? AND batch_id < ? AND tenant_id = 't' GROUP BY batch_id`, from, from+int64(n)).Scan(&ms).Error)
		require.Len(b, ms, n)
		return ms
	}
	for range 3 {
		for _, n := range []int{1, 100, 1000} {
			read("sparse", span(1, n))
		}
	}
	for _, m := range span(1000001+int64(rows/readCostBatch/2)+1, 200) {
		if m.Count == readCostBatch { // a live batch that lost no reading to the sparse ones
			read("live", []ParquetMarker{m})
			break
		}
	}
	for _, n := range []int{1, 1000} {
		explainSparse(b, db, day, n)
	}
	if rows <= 1_000_000 {
		// The plans of the two statements as the reader itself binds them, with 100 markers.
		explain := true
		require.NoError(b, mgr.Database.Callback().Query().After("gorm:query").Register("pq:plan", func(tx *gorm.DB) {
			q := tx.Statement.SQL.String()
			if !explain || !strings.Contains(q, "octet_length") && !strings.Contains(q, "AS value") {
				return
			}
			lines, err := tx.Statement.ConnPool.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+q, tx.Statement.Vars...)
			require.NoError(b, err)
			defer lines.Close()
			for lines.Next() {
				var line string
				require.NoError(b, lines.Scan(&line))
				fmt.Fprintf(os.Stderr, "APPPLAN %.260s\n", line)
			}
		}))
		chunks, err := api.MeasurementChunks(ctx)
		require.NoError(b, err)
		windows, err := PlanWindows(span(1, 100), chunks)
		require.NoError(b, err)
		_, err = api.ReadMeasurementPage(ctx, windows[0], nil, 2000, 8<<20)
		require.NoError(b, err)
		explain = false
	}
	if os.Getenv("DC_PQ_BALANCE") == "0" {
		return
	}
	balanceCost(b, mgr.Database, api, day, span(1, sparse), "sparse")
	live := span(1000001, 6000)
	var whole []ParquetMarker
	for _, m := range live {
		if m.Count == readCostBatch && len(whole) < sparse {
			whole = append(whole, m)
		}
	}
	require.Len(b, whole, sparse)
	balanceCost(b, mgr.Database, api, day, whole, "live")
}

func explainSparse(b *testing.B, db *gorm.DB, day time.Time, n int) {
	ids := make([]int64, n)
	for i := range ids {
		ids[i] = int64(i + 1)
	}
	var plan []string
	require.NoError(b, db.Raw(`EXPLAIN (ANALYZE, BUFFERS) SELECT `+measurementSizes+` FROM "event-management".measurement_events
		WHERE tenant_id = 't' AND batch_id IN ? AND occurred_time >= ? AND occurred_time < ? ORDER BY occurred_time, payload_id LIMIT 2000`,
		ids, day, day.Add(24*time.Hour)).Scan(&plan).Error)
	for _, line := range plan {
		fmt.Fprintf(os.Stderr, "PLAN %d %.300s\n", n, line)
	}
}

// balanceCost balances a run of 100,000 markers. The given markers are 1,000 of them and each
// lacks one reading: the marker counts 24, the scan found the 23 that are stored.
func balanceCost(b *testing.B, base *gorm.DB, api *Api, day time.Time, short []ParquetMarker, label string) {
	db := base.WithContext(core.WithSystemContext(context.Background()))
	const total = 100_000
	require.NoError(b, db.Exec(`TRUNCATE "event-management".parquet_exports, "event-management".parquet_markers, "event-management".parquet_jobs,
		"event-management".parquet_runs, "event-management".parquet_run_markers, "event-management".parquet_gaps`).Error)
	cycle := time.Now().UTC().Truncate(time.Hour).Add(-24 * time.Hour)
	require.NoError(b, db.Create(&ParquetExport{TenantId: "t", Token: "x", Enabled: true, Revision: 1, Generation: 1, Delivery: ParquetActive}).Error)
	require.NoError(b, db.Create(&ParquetJob{TenantId: "t", ExportID: "x", Revision: 1, DestinationID: "dest", Schedule: ParquetHourly, NextCycle: cycle}).Error)
	require.NoError(b, db.Exec(`INSERT INTO "event-management".parquet_markers (tenant_id, export_id, batch_id, earliest, latest, count)
		SELECT 't', 'x', 50000000 + i, ?, ?, 23 FROM generate_series(1, ?) i`, day, day.Add(time.Second), total-len(short)).Error)
	for i := range short {
		short[i].Count = readCostBatch + 1
	}
	require.NoError(b, db.CreateInBatches(&short, 1000).Error)
	require.NoError(b, db.Exec(`ANALYZE "event-management".parquet_markers`).Error)
	c := ParquetClaims{DB: base.WithContext(core.WithTenant(context.Background(), "t"))}
	began := time.Now()
	pin, err := c.Claim("one")
	require.NoError(b, err)
	require.NotNil(b, pin)
	for done := false; !done; {
		done, err = c.Assign(*pin)
		require.NoError(b, err)
	}
	fmt.Fprintf(os.Stderr, "BALANCE %s assign_ms=%d\n", label, time.Since(began).Milliseconds())
	require.NoError(b, db.Exec(`UPDATE "event-management".parquet_run_markers SET found = 23, new_rows = 23, already_published = 0`).Error)
	at := day
	require.NoError(b, c.CheckpointEmpty(*pin, ChunkRange{at, at.Add(time.Microsecond)}, nil, true))

	// The planted defect: the scan lost one reading that is still stored. It must be refused.
	m := short[len(short)/2]
	require.ErrorIs(b, api.confirmParquetGap(c.DB.Statement.Context, m, readCostBatch-1), ErrParquetBalanceConflict)
	require.NoError(b, api.confirmParquetGap(c.DB.Statement.Context, m, readCostBatch))
	fmt.Fprintf(os.Stderr, "BALANCE %s control: a stored reading the scan missed is refused\n", label)

	var spent time.Duration
	turns := 0
	limit := time.Now().Add(20 * time.Minute)
	for {
		turns++
		// A successor takes over when the lease has run out. Do not count that wait.
		require.NoError(b, db.Exec(`UPDATE "event-management".parquet_runs SET lease_until = now() - interval '1 second'`).Error)
		next, err := c.Claim(fmt.Sprint("turn", turns))
		require.NoError(b, err)
		require.NotNil(b, next)
		ctx, cancel := context.WithTimeout(c.DB.Statement.Context, ParquetTurn)
		at := time.Now()
		err = api.BalanceParquet(ctx, *next)
		cancel()
		spent += time.Since(at)
		var gaps int64
		require.NoError(b, db.Model(&ParquetGap{}).Count(&gaps).Error)
		fmt.Fprintf(os.Stderr, "BALANCE %s turn=%d turn_ms=%d gaps=%d err=%v\n", label, turns, time.Since(at).Milliseconds(), gaps, err)
		if err == nil {
			require.EqualValues(b, len(short), gaps)
			break
		}
		if time.Now().After(limit) {
			fmt.Fprintf(os.Stderr, "BALANCE %s NOT FINISHED after 20 minutes, turns=%d gaps=%d\n", label, turns, gaps)
			return
		}
	}
	fmt.Fprintf(os.Stderr, "BALANCE %s markers=%d missing=%d turns=%d total_ms=%d\n", label, total, len(short), turns, spent.Milliseconds())
}
