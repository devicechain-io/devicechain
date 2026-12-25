// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func postedSettlementPG(t *testing.T) *postPG {
	t.Helper()
	p := newPostPG(t, "v1")
	pool, poolErr := p.api.RDB.Database.DB()
	require.NoError(t, poolErr)
	pool.SetMaxOpenConns(6)
	for i := range p.lines {
		got, err := p.api.PostFleetLine(p.ctx, p.op.ID, p.lines[i].ID, p.lease)
		require.NoError(t, err)
		require.Equal(t, FleetPosted, got.Outcome)
		require.NoError(t, p.api.RDB.DB(p.ctx).First(&p.lines[i], p.lines[i].ID).Error)
	}
	require.NoError(t, p.api.RDB.DB(p.ctx).Model(p.op).Update("dispatch", "DISPATCHED").Error)
	return p
}

func TestSettlementReportHistoryOnPostgres(t *testing.T) {
	for _, first := range []ConfigurationStatus{ConfigurationApplied, ConfigurationRejected} {
		for _, laterStatus := range []ConfigurationStatus{ConfigurationApplied, ConfigurationReceived} {
			for _, deadlineFirst := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%s/deadline=%v", first, laterStatus, deadlineFirst), func(t *testing.T) {
					p := postedSettlementPG(t)
					db := p.api.RDB.DB(p.ctx)
					line := &p.lines[0]
					require.NoError(t, db.Model(line).Update("settle_by", time.Now().Add(-time.Second)).Error)
					if deadlineFirst {
						_, err := p.api.DeadlineFleetLines(p.ctx)
						require.NoError(t, err)
					}
					var rev DeviceConfigurationRevision
					require.NoError(t, db.Where("device_id = ? AND revision = ?", line.TargetId.Int64, line.PostedRevision.Int64).First(&rev).Error)
					require.NoError(t, p.api.ApplyDeviceConfigurationReport(p.ctx, "dev", rev.Revision, rev.Digest, first, nil))
					other := ConfigurationApplied
					if other == first {
						other = ConfigurationRejected
					}
					require.NoError(t, p.api.ApplyDeviceConfigurationReport(p.ctx, "dev", rev.Revision, rev.Digest, other, nil))
					// A later APPLIED document displaced the key. The deciding revision still wins.
					setConfigAttr(t, p.api, p.ctx, AttributeScopeShared, "k", AttributeValueString, "v2")
					later := readConfig(t, p.api, p.ctx).Desired
					require.NoError(t, p.api.ApplyDeviceConfigurationReport(p.ctx, "dev", later.Revision, later.Digest, laterStatus, nil))
					_, err := p.api.ReconcileFleetLines(p.ctx, true)
					require.NoError(t, err)
					_, err = p.api.DeadlineFleetLines(p.ctx)
					require.NoError(t, err)
					require.NoError(t, db.First(line, line.ID).Error)
					want := "CONFIRMED"
					if first == ConfigurationRejected {
						want = "FAILED"
					}
					require.Equal(t, want, line.Settlement.String)
					require.Equal(t, "REPORT_LOG", line.EvidenceBasis.String)
					require.Equal(t, rev.Revision, line.EvidenceRevision.Int64)
				})
			}
		}
	}
}

func TestSettlementLateCommitSweepAndReportSerializationOnPostgres(t *testing.T) {
	p := postedSettlementPG(t)
	db := p.api.RDB.DB(p.ctx)
	line := &p.lines[0]
	var rev DeviceConfigurationRevision
	require.NoError(t, db.Where("device_id = ? AND revision = ?", line.TargetId.Int64, line.PostedRevision.Int64).First(&rev).Error)
	held := db.Begin()
	require.NoError(t, held.Error)
	defer held.Rollback()
	local := NewApi(&rdb.RdbManager{Database: held})
	require.NoError(t, local.ApplyDeviceConfigurationReport(p.ctx, "dev", rev.Revision, rev.Digest, ConfigurationApplied, nil))
	var second DeviceConfigurationRevision
	require.NoError(t, db.Where("device_id=? AND revision=?", p.lines[1].TargetId.Int64, p.lines[1].PostedRevision.Int64).First(&second).Error)
	require.NoError(t, local.ApplyDeviceConfigurationReport(p.ctx, "dev2", second.Revision, second.Digest, ConfigurationApplied, nil))
	var holder int
	require.NoError(t, held.Raw("SELECT pg_backend_pid()").Scan(&holder).Error)
	pid, done := make(chan int, 1), make(chan error, 1)
	go func() {
		tx := db.Begin()
		if tx.Error != nil {
			done <- tx.Error
			return
		}
		defer tx.Rollback()
		var waiter int
		if err := tx.Raw("SELECT pg_backend_pid()").Scan(&waiter).Error; err != nil {
			done <- err
			return
		}
		pid <- waiter
		err := NewApi(&rdb.RdbManager{Database: tx}).ApplyDeviceConfigurationReport(p.ctx, "dev", rev.Revision, rev.Digest, ConfigurationRejected, nil)
		if err == nil {
			err = tx.Commit().Error
		}
		done <- err
	}()
	var waiter int
	select {
	case waiter = <-pid:
	case err := <-done:
		t.Fatalf("second report could not start: %v", err)
	case <-p.ctx.Done():
		t.Fatal(p.ctx.Err())
	}
	require.Eventually(t, func() bool {
		var blocked int64
		err := db.Raw("SELECT count(*) FROM pg_locks WHERE pid=? AND NOT granted AND ? = ANY(pg_blocking_pids(pid))", waiter, holder).Scan(&blocked).Error
		return err == nil && blocked > 0
	}, 5*time.Second, 10*time.Millisecond, "second report must wait on the first report's configuration lock")
	_, err := p.api.ReconcileFleetLines(p.ctx, true)
	require.NoError(t, err)
	// Retain the actual report transaction past the fast-path window. The
	// second device has no subsequent recent report to mask a missing sweep.
	time.Sleep(31 * time.Second)
	require.NoError(t, held.Commit().Error)
	require.NoError(t, <-done)
	_, err = p.api.ReconcileFleetLines(p.ctx, true)
	require.NoError(t, err)
	require.NoError(t, db.First(&p.lines[1], p.lines[1].ID).Error)
	require.False(t, p.lines[1].EvidenceRevision.Valid, "the committed report is outside the fast window")
	// Both report transactions serialized; APPLIED has the first id and decides.
	require.NoError(t, p.api.SweepFleetSettlement(p.ctx))
	require.NoError(t, db.First(line, line.ID).Error)
	require.Equal(t, "CONFIRMED", line.Settlement.String)
	require.NoError(t, db.First(&p.lines[1], p.lines[1].ID).Error)
	require.Equal(t, "CONFIRMED", p.lines[1].Settlement.String)
}

func TestSettlementUncapturedV18WriterOnPostgres(t *testing.T) {
	frozen, err := os.ReadFile("testdata/configuration_report_v18.go.txt")
	require.NoError(t, err)
	compiled, err := os.ReadFile("configuration_report_v18_integration_test.go")
	require.NoError(t, err)
	want := string(frozen[strings.Index(string(frozen), "func (api *Api)"):])
	got := strings.ReplaceAll(string(compiled[strings.Index(string(compiled), "func (api *Api)"):]), "applyV18ConfigurationReport(", "ApplyDeviceConfigurationReport(")
	require.Equal(t, strings.TrimSpace(want), strings.TrimSpace(got), "the non-capturing writer is a frozen copy")
	for _, capturing := range []bool{false, true} {
		t.Run(fmt.Sprint(capturing), func(t *testing.T) {
			p := postedSettlementPG(t)
			line := &p.lines[0]
			db := p.api.RDB.DB(p.ctx)
			var first DeviceConfigurationRevision
			require.NoError(t, db.Where("device_id=? AND revision=?", line.TargetId.Int64, line.PostedRevision.Int64).First(&first).Error)
			require.NoError(t, p.api.applyV18ConfigurationReport(p.ctx, "dev", first.Revision, first.Digest, ConfigurationApplied, nil))
			setConfigAttr(t, p.api, p.ctx, AttributeScopeShared, "k", AttributeValueString, "v2")
			later := readConfig(t, p.api, p.ctx).Desired
			if capturing {
				require.NoError(t, p.api.ApplyDeviceConfigurationReport(p.ctx, "dev", later.Revision, later.Digest, ConfigurationReceived, nil))
			} else {
				// Both terminal reports go through the frozen non-capturing
				// writer. A newer document retaining the value decides from state.
				later.ID = 0
				later.Revision++
				later.Document = first.Document
				later.Digest = first.Digest
				require.NoError(t, db.Create(later).Error)
				require.NoError(t, p.api.applyV18ConfigurationReport(p.ctx, "dev", later.Revision, later.Digest, ConfigurationApplied, nil))
			}
			_, err := p.api.ReconcileFleetLines(p.ctx, false)
			require.NoError(t, err)
			require.NoError(t, db.First(line, line.ID).Error)
			require.Equal(t, "CONFIRMED", line.Settlement.String)
			require.Equal(t, "LATEST_STATE", line.EvidenceBasis.String)
		})
	}
}

func TestSettlementDisabledDeviceOnPostgres(t *testing.T) {
	for _, value := range []string{"v1", "v2"} {
		t.Run(value, func(t *testing.T) {
			p := newPostPG(t, "v1")
			db := p.api.RDB.DB(p.ctx)
			line := &p.lines[0]
			require.NoError(t, db.Model(p.devs[0]).Update("disabled_at", time.Now()).Error)
			got, err := p.api.PostFleetLine(p.ctx, p.op.ID, line.ID, p.lease)
			require.NoError(t, err)
			require.Equal(t, FleetPosted, got.Outcome)
			require.NoError(t, db.Model(line).Update("settle_by", time.Now().Add(-time.Second)).Error)
			_, err = p.api.DeadlineFleetLines(p.ctx)
			require.NoError(t, err)
			require.NoError(t, db.First(line, line.ID).Error)
			require.Equal(t, "AMBIGUOUS", line.Settlement.String)
			require.Equal(t, "device disabled at deadline", line.Detail)
			require.NoError(t, db.Model(p.devs[0]).Update("disabled_at", nil).Error)
			// Simulate a newer device document, retaining or displacing the value.
			var rev DeviceConfigurationRevision
			require.NoError(t, db.Where("device_id=? AND revision=?", line.TargetId.Int64, line.PostedRevision.Int64).First(&rev).Error)
			rev.ID = 0
			rev.Revision++
			rev.Document = `{"k":"` + value + `"}`
			rev.Digest = ConfigurationDigest([]byte(rev.Document))
			require.NoError(t, db.Create(&rev).Error)
			require.NoError(t, p.api.ApplyDeviceConfigurationReport(p.ctx, "dev", rev.Revision, rev.Digest, ConfigurationApplied, nil))
			_, err = p.api.ReconcileFleetLines(p.ctx, true)
			require.NoError(t, err)
			require.NoError(t, db.First(line, line.ID).Error)
			want := "CONFIRMED"
			if value == "v2" {
				want = "SUPERSEDED"
			}
			require.Equal(t, want, line.Settlement.String)
		})
	}
}

func TestSettlementFiftySilentDevicesAndProtocolOnPostgres(t *testing.T) {
	api, ctx, _, tokens := fleetPGFixture(t, 50)
	op, err := api.CreateFleetOperation(ctx, setReq("silent", tokens...), "creator")
	require.NoError(t, err)
	db := api.RDB.DB(ctx)
	require.NoError(t, db.Model(op).Update("dispatch", "DISPATCHED").Error)
	require.NoError(t, db.Model(&FleetOperationLine{}).Where("operation_id=?", op.ID).Updates(map[string]any{"posting": "POSTED", "posted_revision": 5, "settle_by": time.Now().Add(-time.Second)}).Error)
	var before, after []FleetOperationLine
	require.NoError(t, db.Where("operation_id=?", op.ID).Order("id").Find(&before).Error)
	require.NoError(t, db.Model(op).Update("driver_protocol", newerConfigProtocol()).Error)
	_, err = api.ReconcileFleetLines(ctx, true)
	require.NoError(t, err)
	_, err = api.ReconcileFleetLines(ctx, false)
	require.NoError(t, err)
	_, err = api.DeadlineFleetLines(ctx)
	require.NoError(t, err)
	require.NoError(t, db.Where("operation_id=?", op.ID).Order("id").Find(&after).Error)
	require.Equal(t, before, after)
	require.NoError(t, db.Model(op).Update("driver_protocol", 1).Error)
	n, err := api.DeadlineFleetLines(ctx)
	require.NoError(t, err)
	require.EqualValues(t, 50, n)
	for range 2 {
		_, err = api.ReconcileFleetLines(ctx, false)
		require.NoError(t, err)
		_, err = api.DeadlineFleetLines(ctx)
		require.NoError(t, err)
	}
	var count int64
	require.NoError(t, db.Model(&FleetOperationLine{}).Where("operation_id=? AND settlement='AMBIGUOUS' AND evidence_revision IS NULL", op.ID).Count(&count).Error)
	require.EqualValues(t, 50, count)
	require.NoError(t, db.First(op, op.ID).Error)
	require.Equal(t, "OPEN", op.Evidence)
}

func TestSettlementConcurrentTenThousandOnPostgres(t *testing.T) {
	api := NewApi(newPostgresRdbManager(t))
	pool, poolErr := api.RDB.Database.DB()
	require.NoError(t, poolErr)
	pool.SetMaxOpenConns(6)
	ctx, cancel := context.WithTimeout(core.WithTenant(context.Background(), fmt.Sprintf("settleload%d", time.Now().UnixNano())), 2*time.Minute)
	defer cancel()
	op := &FleetOperation{Token: "load", Kind: "config.set", Name: "load", Dispatch: "DISPATCHED", Evidence: "OPEN", DriverProtocol: 1, RequestDigest: "x", Intent: `{"key":"k"}`, TargetKind: "DEVICE_LIST", TargetCount: 10000, MaxPostsPerSecond: 50, EffPostsPerSecond: 50, SettleDeadlineS: 60, Initiator: "test"}
	db := api.RDB.DB(ctx)
	require.NoError(t, db.Create(op).Error)
	lines := make([]FleetOperationLine, 10000)
	reports := make([]DeviceConfigurationReport, 10000)
	revisions := make([]DeviceConfigurationRevision, 10000)
	for i := range lines {
		// Synthetic device ids are isolated by tenant; the journal intentionally has no device FK.
		id := uint(op.ID)*100000 + uint(i) + 1
		lines[i] = FleetOperationLine{OperationId: int64(op.ID), Ordinal: int32(i + 1), TargetId: sql.NullInt64{Int64: int64(id), Valid: true}, Posting: "POSTED", PostedRevision: sql.NullInt64{Int64: 5, Valid: true}, PostedValue: sql.NullString{String: `{"present":true,"valueType":"STRING","value":"v"}`, Valid: true}, SettleBy: sql.NullTime{Time: time.Now().Add(-time.Minute), Valid: true}}
		reports[i] = DeviceConfigurationReport{DeviceId: id, Revision: 5, Status: "APPLIED", Source: "REPORT", Digest: "x", CreatedAt: time.Now()}
		revisions[i] = DeviceConfigurationRevision{DeviceId: id, Revision: 5, Document: `{"k":"v"}`, Digest: "x"}
	}
	require.NoError(t, db.CreateInBatches(lines, 500).Error)
	require.NoError(t, db.CreateInBatches(revisions, 500).Error)
	// Half expire before any report is committed. They must flip once when
	// evidence arrives, while the other half settle directly from evidence.
	require.NoError(t, db.Model(&FleetOperationLine{}).Where("operation_id=? AND ordinal>5000", op.ID).Update("settle_by", time.Now().Add(time.Hour)).Error)
	ambiguous, err := api.DeadlineFleetLines(ctx)
	require.NoError(t, err)
	require.EqualValues(t, 5000, ambiguous)
	require.NoError(t, db.Model(&FleetOperationLine{}).Where("operation_id=?", op.ID).Update("settle_by", time.Now().Add(-time.Minute)).Error)
	require.NoError(t, db.CreateInBatches(reports, 500).Error)
	var wg sync.WaitGroup
	counts := make([]int64, 3)
	errs := make([]error, 3)
	start := make(chan struct{})
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			if i == 2 {
				counts[i], errs[i] = api.DeadlineFleetLines(ctx)
			} else {
				counts[i], errs[i] = api.ReconcileFleetLines(ctx, false)
			}
		}(i)
	}
	close(start)
	wg.Wait()
	for _, err := range errs {
		require.NoError(t, err)
	}
	require.EqualValues(t, 10000+5000, ambiguous+counts[0]+counts[1]+counts[2], "UPDATE-count oracle: initial decisions plus AMBIGUOUS-to-evidence flips")
	var n int64
	require.NoError(t, db.Model(&FleetOperationLine{}).Where("operation_id = ? AND settlement = 'CONFIRMED'", op.ID).Count(&n).Error)
	require.EqualValues(t, 10000, n)
}

// TestSettlementWritesPerLineOnPostgres is the deterministic half of the
// settlement rate gate: what each settled line costs the database, counted
// rather than timed. A pass that adds a statement or a row write per line
// fails here on every run, whatever the runner's speed. Today a scalar line
// costs one UPDATE and one row write. A keyed (protocol-2) line costs one
// UPDATE and three row writes: the line, plus the counter row and the wave row
// that the counter trigger rewrites.
func TestSettlementWritesPerLineOnPostgres(t *testing.T) {
	for _, keyed := range []bool{false, true} {
		name, rowWrites := "scalar", 1
		if keyed {
			name, rowWrites = "keyed", 3
		}
		t.Run(name, func(t *testing.T) {
			api := NewApi(driverPGManager(t))
			ctx, cancel := context.WithTimeout(core.WithTenant(context.Background(), "settlewrites"), 2*time.Minute)
			defer cancel()
			reports := seedSettlementRatePG(t, api, ctx, 0, keyed)
			rate := newSettlementRate(t, api, ctx)
			// Evidence arrives as it does in production, a batch at a time, each
			// followed by the reconciler's pass over what is new.
			var ingest []func()
			for batch := 0; batch < len(reports); batch += 100 {
				rows := reports[batch : batch+100]
				ingest = append(ingest, func() {
					for i := range rows {
						rows[i].CreatedAt = time.Now()
					}
					require.NoError(t, api.RDB.DB(ctx).Create(&rows).Error)
				})
			}
			statements, writes := countSettlementCost(t, api, ingest, func() {
				require.NoError(t, rate.reconcile(ctx))
			})
			require.EqualValues(t, len(reports), rate.decided)
			t.Logf("%d lines settled with %d statements and row writes %v", rate.decided, statements, writes)
			total := 0
			for _, n := range writes {
				total += n
			}
			require.Equal(t, rowWrites*len(reports), total, "row writes per settled line: %v", writes)
			require.Equal(t, len(reports), writes["fleet_operation_lines"])
			if keyed {
				// The counter and wave rows the trigger rewrites carry the same buckets as the
				// lines (kept per PR when the throughput run moved to the perf lane).
				db := api.RDB.DB(ctx)
				var op FleetOperationCounter
				var wave FleetOperationWave
				require.NoError(t, db.First(&op).Error)
				require.NoError(t, db.First(&wave).Error)
				var confirmed int64
				require.NoError(t, db.Model(&FleetOperationLine{}).Where("posting = 'POSTED' AND settlement = 'CONFIRMED'").Count(&confirmed).Error)
				require.EqualValues(t, len(reports), confirmed)
				want := FleetOperationCountBuckets{Posted: confirmed}
				require.Equal(t, want, op.FleetOperationCountBuckets)
				require.Equal(t, want, wave.FleetOperationCountBuckets)
			}
			// One UPDATE per line, plus page reads and page locks amortized over
			// the page. A second statement per line doubles this.
			require.LessOrEqual(t, statements, len(reports)+len(reports)/10, "statements per settled line")
		})
	}
}

// countSettlementCost counts the statements the API issues and the rows
// updated in the fleet tables during the passes, not during the ingestion
// between them. Row writes include the counter trigger's, which no
// client-side count can see.
func countSettlementCost(t *testing.T, api *Api, ingest []func(), pass func()) (int, map[string]int) {
	t.Helper()
	db := api.RDB.Database.WithContext(core.WithSystemContext(context.Background()))
	for _, ddl := range []string{
		`CREATE TABLE IF NOT EXISTS settlement_row_writes (tbl text NOT NULL)`,
		`CREATE OR REPLACE FUNCTION settlement_row_write() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN INSERT INTO settlement_row_writes VALUES (TG_TABLE_NAME); RETURN NULL; END $$`,
	} {
		require.NoError(t, db.Exec(ddl).Error)
	}
	for _, table := range []string{"fleet_operation_lines", "fleet_operation_counters", "fleet_operation_waves", "fleet_operation_stripes"} {
		require.NoError(t, db.Exec(`CREATE TRIGGER settlement_row_write AFTER UPDATE ON `+table+
			` FOR EACH ROW EXECUTE FUNCTION settlement_row_write()`).Error)
	}
	var counting atomic.Bool
	var statements atomic.Int64
	var mu sync.Mutex
	kinds := map[string]int{}
	count := func(tx *gorm.DB) {
		// A subquery argument is rendered by a dry run, not executed.
		if counting.Load() && !tx.DryRun {
			statements.Add(1)
			sqlText := tx.Statement.SQL.String()
			if len(sqlText) > 60 {
				sqlText = sqlText[:60]
			}
			mu.Lock()
			kinds[sqlText]++
			mu.Unlock()
		}
	}
	defer func() { t.Logf("statement kinds: %v", kinds) }()
	cb := api.RDB.Database.Callback()
	require.NoError(t, cb.Query().After("gorm:query").Register("test:count_query", count))
	require.NoError(t, cb.Update().After("gorm:update").Register("test:count_update", count))
	require.NoError(t, cb.Create().After("gorm:create").Register("test:count_create", count))
	require.NoError(t, cb.Delete().After("gorm:delete").Register("test:count_delete", count))
	require.NoError(t, cb.Raw().After("gorm:raw").Register("test:count_raw", count))
	require.NoError(t, cb.Row().After("gorm:row").Register("test:count_row", count))
	for _, batch := range ingest {
		batch()
		counting.Store(true)
		pass()
		counting.Store(false)
	}
	var rows []struct {
		Tbl string
		N   int
	}
	require.NoError(t, db.Raw(`SELECT tbl, count(*) AS n FROM settlement_row_writes GROUP BY tbl`).Scan(&rows).Error)
	writes := map[string]int{}
	for _, r := range rows {
		writes[r.Tbl] = r.N
	}
	return int(statements.Load()), writes
}

// seedSettlementRatePG seeds one tenant's 1,000 POSTED lines and returns the
// APPLIED reports that settle them: scalar protocol-1 device-list lines, or
// keyed protocol-2 snapshot lines.
func seedSettlementRatePG(t *testing.T, api *Api, ctx context.Context, tenant int, keyed bool) []DeviceConfigurationReport {
	t.Helper()
	if keyed {
		return keyedSettlementLoadPG(t, api, ctx, tenant)
	}
	db := api.RDB.DB(ctx)
	op := &FleetOperation{Token: "load", Kind: "config.set", Name: "load", Dispatch: "DISPATCHED", DriverProtocol: 1, RequestDigest: "x", Intent: `{"key":"k"}`, TargetKind: "DEVICE_LIST", TargetCount: 1000, MaxPostsPerSecond: 50, EffPostsPerSecond: 50, SettleDeadlineS: 60, Initiator: "test"}
	require.NoError(t, db.Create(op).Error)
	lines := make([]FleetOperationLine, 1000)
	revisions := make([]DeviceConfigurationRevision, 1000)
	reports := make([]DeviceConfigurationReport, 1000)
	for i := range lines {
		id := uint(op.ID)*100000 + uint(i) + 1
		lines[i] = FleetOperationLine{OperationId: int64(op.ID), Ordinal: int32(i + 1), TargetId: sql.NullInt64{Int64: int64(id), Valid: true}, Posting: "POSTED", PostedRevision: sql.NullInt64{Int64: 5, Valid: true}, PostedValue: sql.NullString{String: `{"present":true,"valueType":"STRING","value":"v"}`, Valid: true}}
		revisions[i] = DeviceConfigurationRevision{DeviceId: id, Revision: 5, Document: `{"k":"v"}`, Digest: "x"}
		reports[i] = DeviceConfigurationReport{DeviceId: id, Revision: 5, Status: "APPLIED", Source: "REPORT", Digest: "x"}
	}
	require.NoError(t, db.CreateInBatches(lines, 500).Error)
	require.NoError(t, db.CreateInBatches(revisions, 500).Error)
	return reports
}

func keyedSettlementLoadPG(t *testing.T, api *Api, ctx context.Context, tenant int) []DeviceConfigurationReport {
	t.Helper()
	const count = 1000
	f := seedSnapshotPlanner(t, api, ctx, count, true)
	base := 100000 * (tenant + 1)
	require.NoError(t, f.db.Model(&FleetTargetSnapshotMember{}).Where("snapshot_id = ?", f.snap.ID).Updates(map[string]any{
		"device_id": gorm.Expr("device_id + ?", base), "device_incarnation": gorm.Expr("device_id + ?", base),
	}).Error)
	f.req.ConfigSet = nil
	patch := snapshotPatchFixture()
	patch.Waves = nil
	op, err := api.planFleetSnapshot(ctx, f.snap.ID, f.req, "creator", patch, fleetSnapshotPlanHooks{})
	require.NoError(t, err)
	now := time.Now().UTC()
	require.NoError(t, f.db.Model(&FleetOperationContract{}).Where("operation_id = ?", op.ID).
		Updates(map[string]any{"approved_at": now, "activated_at": now}).Error)
	require.NoError(t, f.db.Model(op).Updates(map[string]any{"claims_required": true, "dispatch": "DISPATCHED"}).Error)
	require.NoError(t, f.db.Model(&FleetOperationLine{}).Where("operation_id = ?", op.ID).Updates(map[string]any{
		"posting": "POSTED", "image_version": 2, "posted_value": settlementPatchImage,
		"posted_revision": 5, "claim_verdict": settlementStampJSON(t, op.TenantId, true),
	}).Error)
	docs := make([]DeviceConfigurationRevision, count)
	reports := make([]DeviceConfigurationReport, count)
	large := `{"zone":7,"other":"` + strings.Repeat("x", 64000) + `"}`
	for i, line := range f.lines(op) {
		id := uint(line.TargetId.Int64)
		doc := `{"zone":7}`
		if i%5 == 0 {
			doc = large
		}
		docs[i] = DeviceConfigurationRevision{DeviceId: id, Revision: 5, Document: doc, Digest: "x"}
		reports[i] = DeviceConfigurationReport{DeviceId: id, Revision: 5, Status: "APPLIED", Source: "REPORT", Digest: "x"}
	}
	require.NoError(t, f.db.CreateInBatches(docs, 100).Error)
	return reports
}

// Race the three evidence paths with foreground writers. A previously
// resolved verdict must receive its contradiction exactly once, regardless
// of which pass wins. The erased target may have settled before erasure.
func TestKeyedSettlementWritersOnPostgres(t *testing.T) {
	api := NewApi(driverPGManager(t))
	ctx, cancel := context.WithTimeout(core.WithTenant(context.Background(), "settlementrace"), time.Minute)
	defer cancel()
	f := seedSnapshotPlanner(t, api, ctx, 6, true)
	require.NoError(t, f.db.Model(&FleetTargetSnapshotMember{}).Where("snapshot_id = ?", f.snap.ID).
		Update("device_incarnation", gorm.Expr("device_id")).Error)
	op := startWaveFixture(t, f)
	t.Cleanup(func() {
		// Abort cannot reach a dormant snapshot operation; end it directly.
		db := api.RDB.DB(core.WithTenant(context.Background(), "settlementrace"))
		require.NoError(t, db.Model(&FleetOperation{}).Where("id = ?", op.ID).Update("dispatch", FleetDispatchAborted).Error)
	})
	lines := f.lines(op)
	require.NoError(t, f.db.Model(op).Update("claims_required", true).Error)
	require.NoError(t, f.db.Model(&FleetOperationLine{}).Where("operation_id = ? AND wave_no = 0", op.ID).Updates(map[string]any{
		"posting": "POSTED", "image_version": 2, "posted_value": settlementPatchImage,
		"posted_revision": 5, "claim_verdict": settlementStampJSON(t, op.TenantId, true), "settle_by": time.Now().Add(-time.Minute),
	}).Error)
	require.NoError(t, f.db.Model(&lines[0]).Update("settlement", "RESOLVED_FAILED").Error)
	for _, line := range lines[:2] {
		require.NoError(t, f.db.Create(&DeviceConfigurationRevision{DeviceId: uint(line.TargetId.Int64), Revision: 5, Document: `{"zone":7}`, Digest: "x"}).Error)
		settlementReport(t, f.db, &line, 5, "APPLIED", "REPORT")
	}
	writers := []func() error{
		func() error { _, err := api.ReconcileFleetLines(ctx, true); return err },
		func() error { _, err := api.ReconcileFleetLines(ctx, false); return err },
		func() error { _, err := api.DeadlineFleetLines(ctx); return err },
		func() error { _, err := api.finishDriven(ctx, &FleetDriveResult{}, op); return err },
		// Abort reaches snapshot operations only once they are maintainable
		// (served activation). A pause is the control writer open to them now.
		func() error { _, err := api.PauseFleetOperation(ctx, op.Token, alice.Name); return err },
		func() error {
			return f.db.Transaction(func(tx *gorm.DB) error {
				return redactFleetDeviceOnTx(tx, uint(lines[1].TargetId.Int64))
			})
		},
	}
	start, done := make(chan struct{}), make(chan error, len(writers))
	for _, write := range writers {
		go func() { <-start; done <- write() }()
	}
	close(start)
	for range writers {
		require.NoError(t, <-done)
	}
	_, err := api.ReconcileFleetLines(ctx, false)
	require.NoError(t, err)
	lines = f.lines(op)
	require.Equal(t, "RESOLVED_FAILED", lines[0].Settlement.String)
	require.True(t, lines[1].RedactedAt.Valid)
	var contradictions int64
	require.NoError(t, f.db.Model(&FleetOperationEvent{}).Where("kind = 'CONTRADICTING_EVIDENCE'").Count(&contradictions).Error)
	require.EqualValues(t, 1, contradictions)
	var counter FleetOperationCounter
	require.NoError(t, f.db.First(&counter).Error)
	require.Equal(t, FleetOperationCountBuckets{Posted: 2, Planned: 4}, counter.FleetOperationCountBuckets)
	var waves []FleetOperationWave
	require.NoError(t, f.db.Order("wave_no").Find(&waves).Error)
	require.Len(t, waves, 3)
	require.Equal(t, FleetOperationCountBuckets{Posted: 2}, waves[0].FleetOperationCountBuckets)
	for _, wave := range waves[1:] {
		require.Equal(t, FleetOperationCountBuckets{Planned: int64(wave.FrozenSize)}, wave.FleetOperationCountBuckets)
	}
}

// Each settlement page locks its lines in the page's own transaction, before its first
// UPDATE, and releases them when that page commits. A second session probes at every
// page's first UPDATE: the page's last line must already be locked (a pre-lock run on
// another handle would have committed and released it), and the previous page's lines
// must be free (a transaction spanning pages would still hold them while it waits for
// lines erasure may hold, with counters already locked).
func TestSettlementPageLocksBelongToThePageTransactionOnPostgres(t *testing.T) {
	prev := fleetSettlementBatch
	fleetSettlementBatch = 400
	t.Cleanup(func() { fleetSettlementBatch = prev })

	api := NewApi(driverPGManager(t))
	ctx, cancel := context.WithTimeout(core.WithTenant(context.Background(), "pagelocks"), 2*time.Minute)
	defer cancel()
	reports := seedSettlementRatePG(t, api, ctx, 0, false)
	require.NoError(t, api.RDB.DB(ctx).Create(&reports).Error)

	probe := api.RDB.Database.WithContext(core.WithSystemContext(context.Background()))
	lockable := func(id uint) bool {
		err := probe.Transaction(func(tx *gorm.DB) error {
			return tx.Exec("SELECT id FROM fleet_operation_lines WHERE id = ? FOR UPDATE NOWAIT", id).Error
		})
		if err == nil {
			return true
		}
		require.True(t, rdb.IsLockNotAvailable(err), "probe failed for another reason: %v", err)
		return false
	}
	var updates, pages int
	var failures []string
	require.NoError(t, api.RDB.Database.Callback().Update().Before("gorm:update").Register("test:page_locks", func(tx *gorm.DB) {
		if tx.Statement.Table != "fleet_operation_lines" || tx.DryRun {
			return
		}
		updates++
		if (updates-1)%fleetSettlementBatch != 0 {
			return
		}
		pages++
		var open []uint
		require.NoError(t, probe.Raw("SELECT id FROM fleet_operation_lines WHERE tenant_id = 'pagelocks' AND settlement IS NULL ORDER BY id LIMIT ?", fleetSettlementBatch).Scan(&open).Error)
		if len(open) == 0 || lockable(open[len(open)-1]) {
			failures = append(failures, fmt.Sprintf("page %d: its last line was not locked before the first update", pages))
		}
		var done []uint
		require.NoError(t, probe.Raw("SELECT id FROM fleet_operation_lines WHERE tenant_id = 'pagelocks' AND settlement IS NOT NULL ORDER BY id DESC LIMIT 1").Scan(&done).Error)
		if len(done) != 0 && !lockable(done[0]) {
			failures = append(failures, fmt.Sprintf("page %d: the previous page's line %d was still locked", pages, done[0]))
		}
	}))
	t.Cleanup(func() { _ = api.RDB.Database.Callback().Update().Remove("test:page_locks") })

	n, err := api.ReconcileFleetLines(ctx, false)
	require.NoError(t, err)
	require.EqualValues(t, len(reports), n)
	require.Equal(t, 3, pages, "1000 lines in pages of 400")
	require.Empty(t, failures)
}
