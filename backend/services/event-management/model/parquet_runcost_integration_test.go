// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"database/sql"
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

const (
	rcOK = `rm.new_rows >= 0 AND rm.already_published >= 0 AND rm.found <= m.count AND rm.found - rm.new_rows = rm.already_published AND rm.found >= 0
		AND ((g.batch_id IS NULL AND rm.found = m.count) OR (g.reason = 'SOURCE_MISSING' AND g.expected = m.count AND g.earliest = m.earliest
		AND g.latest = m.latest AND g.new_rows = rm.new_rows AND g.already_published = rm.already_published AND g.missing > 0 AND g.missing = m.count - rm.found))`
	rcSel   = `SELECT COUNT(*) AS markers, COUNT(g.batch_id) AS gaps, COALESCE(SUM(g.missing), 0) AS missing FROM parquet_run_markers rm `
	rcWhere = ` WHERE rm.tenant_id = @t AND rm.export_id = @x AND rm.run_id = @r AND rm.batch_id > @lo AND rm.batch_id <= @hi `
	rcJoin  = rcSel + `JOIN parquet_markers m ON m.tenant_id = rm.tenant_id AND m.export_id = rm.export_id AND m.batch_id = rm.batch_id
		LEFT JOIN parquet_gaps g ON g.tenant_id = rm.tenant_id AND g.run_id = rm.run_id AND g.batch_id = rm.batch_id AND g.batch_id > @lo AND g.batch_id <= @hi` +
		rcWhere + `AND m.tenant_id = @t AND m.export_id = @x AND m.batch_id > @lo AND m.batch_id <= @hi AND m.assigned AND ` + rcOK
	rcLateral = rcSel + `CROSS JOIN LATERAL (SELECT * FROM parquet_markers k WHERE k.tenant_id = rm.tenant_id AND k.export_id = rm.export_id AND k.batch_id = rm.batch_id OFFSET 0) m
		LEFT JOIN LATERAL (SELECT * FROM parquet_gaps k WHERE k.tenant_id = rm.tenant_id AND k.run_id = rm.run_id AND k.batch_id = rm.batch_id OFFSET 0) g ON true` +
		rcWhere + `AND m.assigned AND ` + rcOK
	rcDel      = `DELETE FROM parquet_markers WHERE tenant_id = @t AND export_id = @x AND assigned AND batch_id > @lo AND batch_id <= @hi AND batch_id `
	rcSub      = `SELECT batch_id FROM parquet_run_markers WHERE tenant_id = @t AND export_id = @x AND run_id = @r AND batch_id > @lo AND batch_id <= @hi`
	rcDelIn    = rcDel + `IN (` + rcSub + `)`
	rcDelArray = rcDel + `= ANY(ARRAY(` + rcSub + `))`
	rcPage     = `SELECT COALESCE(MAX(batch_id), 0) FROM (SELECT batch_id FROM parquet_run_markers WHERE tenant_id = @t AND export_id = @x AND run_id = @r AND batch_id > @lo ORDER BY batch_id LIMIT @page) p`
)

type rcTotals struct{ Markers, Gaps, Missing int64 }

// settleShape runs one candidate over the whole run; page 0 is one statement for all of it.
func settleShape(tx *gorm.DB, pin ParquetRun, check, del string, page int) (sum rcTotals, checked, deleted time.Duration, gone int64, err error) {
	args := func(lo, hi int64) []any {
		return []any{sql.Named("t", pin.TenantId), sql.Named("x", pin.ExportID), sql.Named("r", pin.RunID),
			sql.Named("lo", lo), sql.Named("hi", hi), sql.Named("page", page)}
	}
	walk := func(fn func(lo, hi int64) error) error {
		if page == 0 {
			return fn(0, 1<<62)
		}
		for lo := int64(0); ; {
			var hi int64
			if err := tx.Raw(rcPage, args(lo, 0)...).Scan(&hi).Error; err != nil || hi == 0 {
				return err
			}
			if err := fn(lo, hi); err != nil {
				return err
			}
			lo = hi
		}
	}
	start := time.Now()
	err = walk(func(lo, hi int64) error {
		var p rcTotals
		err := tx.Raw(check, args(lo, hi)...).Scan(&p).Error
		sum.Markers, sum.Gaps, sum.Missing = sum.Markers+p.Markers, sum.Gaps+p.Gaps, sum.Missing+p.Missing
		return err
	})
	checked = time.Since(start)
	if err != nil {
		return
	}
	start = time.Now()
	err = walk(func(lo, hi int64) error {
		res := tx.Exec(del, args(lo, hi)...)
		gone += res.RowsAffected
		return res.Error
	})
	deleted = time.Since(start)
	return
}

func BenchmarkParquetRunCost(b *testing.B) {
	for _, field := range strings.Split(envOr("DC_PQ_RUN_SIZES", "20000,100000"), ",") {
		n, _ := strconv.Atoi(field)
		for _, state := range []string{"none", "stale", "fresh"} {
			b.Run(fmt.Sprintf("%s/%s", field, state), func(b *testing.B) { runCost(b, n, state) })
		}
	}
}

func runCost(b *testing.B, n int, state string) {
	sys := systemDB(newPostgresManager(b, fmt.Sprintf("itrc%d%s%d", n, state, time.Now().UnixNano())))
	tables := "parquet_markers, parquet_run_markers, parquet_gaps, parquet_runs, parquet_jobs, parquet_exports, parquet_parts"
	analyze := func() {
		if state == "fresh" {
			require.NoError(b, sys.Exec("ANALYZE "+tables).Error)
		}
	}
	say := func(what string, d time.Duration, extra string) {
		fmt.Printf("RC n=%d stats=%s %-28s %9.3fs %s\n", n, state, what, d.Seconds(), extra)
	}
	timed := func(what string, fn func() error) {
		start := time.Now()
		err := fn()
		extra := ""
		if err != nil {
			extra = "ERR " + err.Error()
		}
		say(what, time.Since(start), extra)
	}
	if state == "stale" {
		require.NoError(b, sys.Exec(`INSERT INTO parquet_markers (tenant_id,export_id,batch_id,earliest,latest,count,assigned) SELECT 'a','x',i,now(),now(),1,true FROM generate_series(1,5) i`).Error)
		require.NoError(b, sys.Exec(`INSERT INTO parquet_run_markers (tenant_id,export_id,batch_id,run_id,found,new_rows,already_published) SELECT 'a','x',i,'old',1,1,0 FROM generate_series(1,5) i`).Error)
		require.NoError(b, sys.Exec("ANALYZE "+tables).Error)
		require.NoError(b, sys.Exec("DELETE FROM parquet_markers").Error)
		require.NoError(b, sys.Exec("DELETE FROM parquet_run_markers").Error)
	}
	c := rcClaims(b, sys)
	require.NoError(b, sys.Exec(`INSERT INTO parquet_markers (tenant_id,export_id,batch_id,earliest,latest,count) SELECT 'a','x',i,date_trunc('second',now()),date_trunc('second',now()),1 FROM generate_series(1,?::int) i`, n).Error)
	analyze()
	start := time.Now()
	run, err := c.Claim("one")
	require.NoError(b, err)
	require.NotNil(b, run)
	pin := *run
	say("claim (first page)", time.Since(start), "")
	var last int64
	timed("NOW Assign, one page", func() error { _, err := c.Assign(pin); return err })
	require.NoError(b, c.DB.Model(&ParquetRunMarker{}).Select("MAX(batch_id)").Scan(&last).Error)
	left := make([]int64, 0, n)
	for id := last + 1; id <= int64(n); id++ {
		left = append(left, id)
	}
	timed("BOUNDED assign, the rest", func() error {
		return c.DB.Transaction(func(tx *gorm.DB) error {
			return rdb.ForEachKeyBatch(left, func(keys []int64) error {
				links := make([]ParquetRunMarker, len(keys))
				for i, id := range keys {
					links[i] = ParquetRunMarker{TenantId: "a", ExportID: pin.ExportID, BatchID: id, RunID: pin.RunID}
				}
				if err := rdb.CreateChunked(tx, links).Error; err != nil {
					return err
				}
				res := tx.Model(&ParquetMarker{}).Where("tenant_id = ? AND export_id = ? AND assigned IS NULL AND batch_id >= ? AND batch_id <= ? AND batch_id IN ?",
					"a", pin.ExportID, keys[0], keys[len(keys)-1], keys).UpdateColumn("assigned", true)
				require.EqualValues(b, len(keys), res.RowsAffected)
				return res.Error
			})
		})
	})
	analyze()

	// What the worker does to load its markers.
	var ids []int64
	timed("worker: pluck batch ids", func() error {
		return c.DB.Where("tenant_id = ? AND run_id = ?", "a", pin.RunID).Model(&ParquetRunMarker{}).Pluck("batch_id", &ids).Error
	})
	require.Len(b, ids, n)
	var loaded []ParquetMarker
	timed("worker: FindByKeys(all ids)", func() error {
		return rdb.FindByKeys(c.DB.Where("tenant_id = ? AND export_id = ?", "a", pin.ExportID), &loaded, "batch_id", ids)
	})
	timed("same, in key batches", func() error {
		return rdb.ForEachKeyBatch(ids, func(keys []int64) error {
			return rdb.FindByKeys(c.DB.Where("tenant_id = ? AND export_id = ?", "a", pin.ExportID), &loaded, "batch_id", keys)
		})
	})

	for _, order := range []string{"", "batch_id"} {
		loaded = nil
		timed("same + range bounds, order="+order, func() error {
			return rdb.ForEachKeyBatch(ids, func(keys []int64) error {
				q := c.DB.Where("tenant_id = ? AND export_id = ? AND batch_id >= ? AND batch_id <= ?", "a", pin.ExportID, keys[0], keys[len(keys)-1])
				if order != "" {
					q = q.Order(order)
				}
				return rdb.FindByKeys(q, &loaded, "batch_id", keys)
			})
		})
	}

	// One page of 2,000 readings, each from its own batch.
	counts := map[int64]int64{}
	for i := 0; i < 2000; i++ {
		counts[int64(1+i*(n/2000))] = 1
	}
	progress := ParquetProgress{TenantId: "a", RunID: pin.RunID}
	timed("part: membership check", func() error { return progress.batches(c.DB, pin.ExportID, counts, false) })
	timed("part: apply counts", func() error { return progress.batches(c.DB, pin.ExportID, counts, true) })

	// Every hundredth batch lost its reading, the rest is already published.
	require.NoError(b, sys.Exec(`UPDATE parquet_run_markers SET new_rows=0, found=CASE WHEN batch_id%100=0 THEN 0 ELSE 1 END, already_published=CASE WHEN batch_id%100=0 THEN 0 ELSE 1 END`).Error)
	require.NoError(b, sys.Exec(`INSERT INTO parquet_gaps (tenant_id,run_id,batch_id,earliest,latest,expected,new_rows,already_published,missing,reason)
		SELECT tenant_id,?,batch_id,earliest,latest,1,0,0,1,'SOURCE_MISSING' FROM parquet_markers WHERE batch_id%100=0`, pin.RunID).Error)
	require.NoError(b, sys.Exec(`UPDATE parquet_runs SET scan_complete=true, encoder_version='1'`).Error)
	analyze()
	timed("balance pages", func() error { return c.balanceOnly(pin) })
	timed("rootBatches", func() error { return rootBatches(c.DB, pin, &pm.Run{}) })

	// The one shape for all of them: seek a page of run markers on its primary key, then
	// look its keys up in the other table between the page's first and last key.
	bounded := func(tx *gorm.DB, table string, first, last int64) *gorm.DB {
		q := tx.Where("tenant_id = ? AND batch_id >= ? AND batch_id <= ?", "a", first, last)
		if table == "gaps" {
			return q.Where("run_id = ?", pin.RunID).Order("batch_id")
		}
		return q.Where("export_id = ?", pin.ExportID)
	}
	pages := func(tx *gorm.DB) (agree int64, err error) {
		for after := int64(0); ; {
			var links []ParquetResult
			var markers []ParquetMarker
			var gaps []ParquetGap
			if err = tx.Where("tenant_id = ? AND export_id = ? AND run_id = ? AND batch_id > ?", "a", pin.ExportID, pin.RunID, after).
				Order("batch_id").Limit(rdb.KeyBatchSize).Find(&links).Error; err != nil || len(links) == 0 {
				return agree, err
			}
			keys := make([]int64, len(links))
			for i := range links {
				keys[i] = links[i].BatchID
			}
			first, last := keys[0], keys[len(keys)-1]
			if err = rdb.FindByKeys(bounded(tx, "markers", first, last).Where("assigned").Order("batch_id"), &markers, "batch_id", keys); err != nil {
				return agree, err
			}
			if err = rdb.FindByKeys(bounded(tx, "gaps", first, last), &gaps, "batch_id", keys); err != nil {
				return agree, err
			}
			missing := map[int64]int64{}
			for _, g := range gaps {
				missing[g.BatchID] = g.Missing
			}
			for i, m := range markers {
				if m.BatchID == links[i].BatchID && links[i].Found+missing[m.BatchID] == m.Count {
					agree++
				}
			}
			after = last
		}
	}
	remove := func(tx *gorm.DB) (gone int64, err error) {
		err = rdb.ForEachKeyBatch(ids, func(keys []int64) error {
			res := bounded(tx, "markers", keys[0], keys[len(keys)-1]).Where("assigned AND batch_id IN ?", keys).Delete(&ParquetMarker{})
			gone += res.RowsAffected
			return res.Error
		})
		return gone, err
	}
	kept := fmt.Errorf("rolled back")
	err = c.DB.Transaction(func(tx *gorm.DB) error {
		var agree, gone int64
		timed("BOUNDED pages: read+compare", func() (err error) { agree, err = pages(tx); return err })
		timed("BOUNDED pages: delete markers", func() (err error) { gone, err = remove(tx); return err })
		timed("delete run markers (one stmt)", func() error {
			return tx.Where("tenant_id = ? AND run_id = ?", "a", pin.RunID).Delete(&ParquetRunMarker{}).Error
		})
		require.EqualValues(b, n, agree)
		require.EqualValues(b, n, gone)
		return kept
	})
	require.ErrorIs(b, err, kept)
	if os.Getenv("DC_PQ_BOUNDED") != "" {
		require.NoError(b, sys.Exec("UPDATE parquet_markers SET count=2 WHERE batch_id=7").Error)
		agree, err := pages(c.DB)
		require.NoError(b, err)
		fmt.Printf("RC   control BOUNDED: %d of %d batches agree, want %d\n", agree, n, n-1)
		require.EqualValues(b, n-1, agree)
		if os.Getenv("DC_PQ_DUE") != "" && n == 20000 {
			rcDue(b, c, sys, state, say)
		}
		return
	}

	limit := "SET LOCAL statement_timeout='100s'"
	require.NoError(b, sys.Exec("UPDATE parquet_runs SET marker_count=?, new_rows=0, already_published=?, missing=?", n, n-n/100, n/100).Error)
	root := ParquetProgress{TenantId: "a", RunID: pin.RunID}
	require.NoError(b, c.DB.Take(&root).Error)
	undo := fmt.Errorf("undo")
	rolled := func(fn func(tx *gorm.DB) error) {
		err := c.DB.Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec(limit).Error; err != nil {
				return err
			}
			if err := fn(tx); err != nil {
				return err
			}
			return undo
		})
		if err != undo {
			fmt.Println("RC   ended:", err)
		}
	}
	rolled(func(tx *gorm.DB) (err error) {
		timed("NOW checkSettlement", func() error { err = root.checkSettlement(tx, pin.ExportID); return err })
		return err
	})
	rolled(func(tx *gorm.DB) (err error) {
		timed("NOW retireMarkers", func() error { err = root.retireMarkers(tx, pin.ExportID); return err })
		return err
	})
	type shape struct {
		name, check, del string
		page             int
	}
	shapes := []shape{
		{"join, pages of 5000", rcJoin, rcDelIn, 5000}, {"join, pages of 1000", rcJoin, rcDelIn, 1000},
		{"lateral+array, pages of 5000", rcLateral, rcDelArray, 5000}, {"lateral+array, one statement", rcLateral, rcDelArray, 0},
	}
	var good []shape
	for _, s := range shapes {
		rolled(func(tx *gorm.DB) error {
			sum, checked, deleted, gone, err := settleShape(tx, pin, s.check, s.del, s.page)
			right := sum == rcTotals{int64(n), int64(n / 100), int64(n / 100)} && gone == int64(n)
			say(s.name, checked+deleted, fmt.Sprintf("check %.3fs delete %.3fs right=%v err=%v", checked.Seconds(), deleted.Seconds(), right, err))
			if right && checked+deleted < 20*time.Second {
				good = append(good, s)
			}
			return err
		})
	}
	// Control: one batch whose counts no longer agree must be left out of the total.
	require.NoError(b, sys.Exec("UPDATE parquet_markers SET count=2 WHERE batch_id=7").Error)
	for _, s := range good {
		rolled(func(tx *gorm.DB) error {
			sum, _, _, _, err := settleShape(tx, pin, s.check, s.del, s.page)
			fmt.Printf("RC   control %s: %d of %d batches agree, want %d\n", s.name, sum.Markers, n, n-1)
			require.EqualValues(b, n-1, sum.Markers)
			return err
		})
	}
	if os.Getenv("DC_PQ_DUE") != "" && n == 20000 {
		rcDue(b, c, sys, state, say)
	}
}

func (c ParquetClaims) balanceOnly(pin ParquetRun) error {
	return (&Api{}).balanceMarkers(c.DB.Statement.Context, c, pin)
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
