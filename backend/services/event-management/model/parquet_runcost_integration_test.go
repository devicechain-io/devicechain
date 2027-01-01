// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	pm "github.com/devicechain-io/dc-event-management/internal/parquetmanifest"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// BenchmarkParquetRunCost times every per-run statement of the export over one large run, with
// no statistics, with those of an almost empty table, and with fresh ones: a plan that is
// quadratic without statistics outlives the 60 s lease. Every step has a third of that. Run it
// with -benchtime=1x against a server with autovacuum=off, or "none" may not last. Read the RC
// lines. DC_PQ_RUN_SIZES (default 20000,100000), DC_PQ_RUN_STATS (none,stale,fresh).
func BenchmarkParquetRunCost(b *testing.B) {
	for _, field := range strings.Split(envOr("DC_PQ_RUN_SIZES", "20000,100000"), ",") {
		n, err := strconv.Atoi(field)
		require.NoError(b, err)
		for _, state := range strings.Split(envOr("DC_PQ_RUN_STATS", "none,stale,fresh"), ",") {
			b.Run(field+"/"+state, func(b *testing.B) { runCost(b, n, state) })
		}
	}
}

func runCost(b *testing.B, n int, state string) {
	sys := systemDB(newPostgresManager(b, fmt.Sprintf("itrc%d%s%d", n, state, time.Now().UnixNano())))
	const tables = "parquet_markers, parquet_run_markers, parquet_gaps, parquet_runs, parquet_jobs, parquet_exports, parquet_parts"
	exec := func(sql string, args ...any) {
		b.Helper()
		require.NoError(b, sys.Exec(sql, args...).Error)
	}
	analyze := func() {
		if state == "fresh" {
			exec("ANALYZE " + tables)
		}
	}
	say := func(what string, d time.Duration, extra string) {
		fmt.Fprintf(os.Stderr, "RC n=%d stats=%s %-28s %8.3fs %s\n", n, state, what, d.Seconds(), extra)
	}
	timed := func(what string, fn func() error) {
		b.Helper()
		start := time.Now()
		err := fn()
		took := time.Since(start)
		say(what, took, "")
		require.NoError(b, err, what)
		require.Less(b, took, ParquetTurn/3, what)
	}
	if state == "stale" {
		exec(`INSERT INTO parquet_markers (tenant_id,export_id,batch_id,earliest,latest,count,assigned) SELECT 'a','x',i,now(),now(),1,true FROM generate_series(1,5) i`)
		exec(`INSERT INTO parquet_run_markers (tenant_id,export_id,batch_id,run_id,found,new_rows,already_published) SELECT 'a','x',i,'old',1,1,0 FROM generate_series(1,5) i`)
		exec("ANALYZE " + tables)
		exec("DELETE FROM parquet_markers")
		exec("DELETE FROM parquet_run_markers")
	}
	c := rcClaims(b, sys)
	exec(`INSERT INTO parquet_markers (tenant_id,export_id,batch_id,earliest,latest,count)
		SELECT 'a','x',i,date_trunc('second',now()),date_trunc('second',now()),1 FROM generate_series(1,?::int) i`, n)
	analyze()
	run, err := c.Claim("one")
	require.NoError(b, err)
	require.NotNil(b, run)
	pin := *run
	timed("assign, all pages", func() error {
		for {
			if done, err := c.Assign(pin); done || err != nil {
				return err
			}
		}
	})
	analyze()

	var ids []int64
	require.NoError(b, c.DB.Model(&ParquetRunMarker{}).Where("tenant_id = 'a' AND run_id = ?", pin.RunID).Pluck("batch_id", &ids).Error)
	require.Len(b, ids, n)
	timed("worker's marker lookup", func() error {
		loaded := 0
		err := rdb.ForEachKeyBatch(ids, func(keys []int64) error {
			var markers []ParquetMarker
			q := c.DB.Where("tenant_id = 'a' AND export_id = ?", pin.ExportID)
			err := ParquetBatchKeys(q, keys).Order("batch_id").Find(&markers).Error
			loaded += len(markers)
			return err
		})
		require.Equal(b, n, loaded)
		return err
	})
	counts := map[int64]int64{} // one page of 2,000 readings, each from its own batch
	for i := range 2000 {
		counts[int64(1+i*(n/2000))] = 1
	}
	progress := ParquetProgress{TenantId: "a", RunID: pin.RunID}
	timed("part: membership check", func() error { return progress.batches(c.DB, pin.ExportID, counts, "") })
	timed("part: apply counts", func() error { return progress.batches(c.DB, pin.ExportID, counts, "new_rows") })

	// Every hundredth batch lost its reading, the rest is already published.
	exec(`UPDATE parquet_run_markers SET new_rows=0, found=(batch_id%100<>0)::int, already_published=(batch_id%100<>0)::int`)
	exec(`INSERT INTO parquet_gaps (tenant_id,run_id,batch_id,earliest,latest,expected,new_rows,already_published,missing,reason)
		SELECT tenant_id,?,batch_id,earliest,latest,1,0,0,1,'SOURCE_MISSING' FROM parquet_markers WHERE batch_id%100=0`, pin.RunID)
	exec(`UPDATE parquet_runs SET scan_complete=true, encoder_version='1'`)
	analyze()
	timed("balance pages", func() error { return (&Api{}).balanceMarkers(c.DB.Statement.Context, c, pin) })
	timed("rootBatches", func() error { return rootBatches(c.DB, pin, &pm.Run{}) })

	require.NoError(b, progress.saveProgress(c.DB, map[string]any{"root_key": "manifest", "root_bytes": []byte("root"),
		"root_sha256": settlementDigest[:], "root_length": 4, "marker_count": n, "new_rows": 0,
		"already_published": n - n/100, "missing": n / 100}))
	settle := func() error { return c.Settle(pin, "manifest", settlementDigest, 4) }
	// Control: one batch, on the last page, whose counts no longer agree undoes the whole settlement.
	exec("UPDATE parquet_markers SET count=2 WHERE batch_id=?", n-1)
	start := time.Now()
	require.ErrorIs(b, settle(), ErrParquetBalanceConflict)
	say("settle, refused at the end", time.Since(start), "")
	exec("UPDATE parquet_markers SET count=1 WHERE batch_id=?", n-1)
	var left int64
	require.NoError(b, sys.Model(&ParquetMarker{}).Count(&left).Error)
	require.EqualValues(b, n, left)
	exec("UPDATE parquet_runs SET lease_until=now()+interval '1 minute'")
	timed("Settle", settle)
	require.NoError(b, sys.Model(&ParquetMarker{}).Count(&left).Error)
	require.Zero(b, left)
	if n == 20000 {
		rcDue(b, c, sys, state, say)
	}
}

// rcDue measures the claim list over 5,000 exporting tenants with 20 finished runs each.
func rcDue(b *testing.B, c ParquetClaims, sys *gorm.DB, state string, say func(string, time.Duration, string)) {
	for _, q := range []string{
		`INSERT INTO parquet_exports (tenant_id,token,enabled,coverage_start,revision,incarnation,delivery,generation)
			SELECT 't'||i,e.token,e.enabled,e.coverage_start,e.revision,e.incarnation,e.delivery,e.generation FROM parquet_exports e, generate_series(1,5000) i WHERE e.tenant_id='a'`,
		`INSERT INTO parquet_jobs (tenant_id,incarnation,export_id,revision,destination_id,schedule,next_cycle)
			SELECT 't'||i,j.incarnation,j.export_id,j.revision,j.destination_id,j.schedule,now()-interval '1 hour' FROM parquet_jobs j, generate_series(1,5000) i WHERE j.tenant_id='a'`,
		`INSERT INTO parquet_runs (tenant_id,run_id,incarnation,export_id,revision,destination_id,cycle,part,state,lease_owner,epoch,lease_until,error_class,created_at)
			SELECT 't'||i,'r'||k,r.incarnation,r.export_id,r.revision,r.destination_id,now()-k*interval '1 hour',0,CASE WHEN k=1 AND i%2=0 THEN 'ACTIVE' ELSE 'PUBLISHED' END,'',1,now()-interval '1 minute','',now()
			FROM parquet_runs r, generate_series(1,5000) i, generate_series(1,20) k WHERE r.tenant_id='a'`,
	} {
		require.NoError(b, sys.Exec(q).Error)
	}
	if state == "fresh" {
		require.NoError(b, sys.Exec("ANALYZE parquet_exports, parquet_jobs, parquet_runs").Error)
	}
	start := time.Now()
	due, err := ParquetClaims{DB: sys}.Due(time.Now(), 10)
	require.NoError(b, err)
	require.Len(b, due, 10)
	say("Due, 5000 tenants", time.Since(start), "")
}

func rcClaims(b *testing.B, db *gorm.DB) ParquetClaims {
	require.NoError(b, db.Create(&ParquetExport{TenantId: "a", Token: "x", Enabled: true, Revision: 1, Generation: 1, Delivery: ParquetActive}).Error)
	require.NoError(b, db.Create(&ParquetJob{TenantId: "a", ExportID: "x", Revision: 1, DestinationID: "dest", Schedule: ParquetHourly,
		NextCycle: time.Now().UTC().Truncate(time.Hour).Add(-24 * time.Hour)}).Error)
	return ParquetClaims{DB: db.WithContext(core.WithTenant(b.Context(), "a"))}
}
