// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const fleetTestStepBudget = 2 * time.Minute

func fleetTestStep(t *testing.T, parent context.Context, name string, run func(context.Context)) {
	t.Helper()
	start := time.Now()
	ctx, cancel := context.WithTimeout(parent, fleetTestStepBudget)
	defer cancel()
	// Deferred so a fatal assertion still reports the phase and its duration.
	defer func() { t.Logf("F6S step %s took %s", name, time.Since(start)) }()
	run(ctx)
}

func newSnapshotCopyFixture(t *testing.T, n int) snapshotPlannerFixture {
	t.Helper()
	api, ctx := fleetFixture(t, 0)
	require.NoError(t, api.RDB.DB(core.WithSystemContext(ctx)).AutoMigrate(&FleetTargetSnapshot{}, &FleetTargetSnapshotMember{}))
	return seedSnapshotPlanner(t, api, ctx, n, true)
}

func TestSnapshotCopy100K(t *testing.T) {
	f := newSnapshotCopyFixture(t, 100_000)
	// fleetDropSnapshotPlan takes the next page in lock order (id). Without an
	// index in that order the remaining lines are sorted on every page of both
	// recoveries. Production gets it from schema.NewFleetLineLockOrderIndexSchema;
	// this fixture AutoMigrates the live structs, so it builds the same index.
	require.NoError(t, f.db.Exec("CREATE INDEX ix_fleet_operation_lines_lock_order ON fleet_operation_lines (tenant_id, operation_id, id)").Error)
	var ids []uint
	q := f.db.Session(&gorm.Session{DryRun: true}).Model(&FleetOperationLine{}).
		Where("operation_id = ?", 1).Scopes(fleetLineLockOrder).Limit(fleetSnapshotPlanChunk+1).Pluck("id", &ids)
	require.NoError(t, q.Error)
	var plan []struct{ Detail string }
	require.NoError(t, f.db.Raw("EXPLAIN QUERY PLAN "+q.Statement.SQL.String(), q.Statement.Vars...).Scan(&plan).Error)
	require.Contains(t, fmt.Sprint(plan), "SEARCH fleet_operation_lines")
	require.NotContains(t, fmt.Sprint(plan), "TEMP B-TREE")
	checkSnapshotCopy100K(t, f)
}

func checkSnapshotCopy100K(t *testing.T, f snapshotPlannerFixture) {
	t.Helper()
	step := func(name string, check func(snapshotPlannerFixture)) {
		fleetTestStep(t, f.ctx, name, func(ctx context.Context) {
			stage := f
			stage.ctx, stage.db = ctx, f.api.RDB.DB(ctx)
			check(stage)
		})
	}
	var baseline snapshotPlannerUsage
	step("measure baseline charge", func(f snapshotPlannerFixture) {
		baseline = f.usage()
		f.api.FleetCeiling = snapshotTier(t, `{"fleetTargetsPerOperation":100000,"fleetUnpostedLines":100000,
		"fleetEvidenceOpenLines":100000,"fleetRetainedLines":500000}`)
	})
	// Lose a response halfway through. A new API must continue from the
	// durable prefix and fill the very last slot of the original reservation.
	commits, stopAt := 0, 0
	hooks := fleetSnapshotPlanHooks{afterCommit: func() error {
		commits++
		if commits == stopAt {
			return errSnapshotTestInterrupted
		}
		return nil
	}}
	var op *FleetOperation
	for _, want := range []int32{50_000, 100_000} {
		step(fmt.Sprintf("copy through %d rows", want), func(f snapshotPlannerFixture) {
			stopAt = int(want) / 1000
			_, err := f.plan(hooks)
			require.ErrorIs(t, err, errSnapshotTestInterrupted)
			op = f.op()
			require.Equal(t, FleetDispatchPlanning, op.Dispatch)
			require.Equal(t, sql.NullInt32{Int32: want, Valid: true}, op.PlanningCursor)
			require.Equal(t, op.PlanningCursor, op.PlanningCopied)
			require.NotEqual(t, op.RequestDigest, op.PlanningDigest.String)
			require.Equal(t, snapshotPlannerUsage{Reserved: 100_000, Retained: 100_000}, f.usage())
			var count int64
			require.NoError(t, f.db.Model(&FleetOperationLine{}).Where("operation_id = ?", op.ID).Count(&count).Error)
			require.EqualValues(t, want, count)
		})
	}
	// Check the stored identities in bounded reads independent of copy page size.
	step("verify 100000 frozen identities", func(f snapshotPlannerFixture) {
		for after := 0; after < 100_000; {
			var rows []FleetOperationLine
			require.NoError(t, f.db.Select("ordinal", "target_id", "target_incarnation", "target_key", "posting").
				Where("operation_id = ? AND ordinal > ?", op.ID, after).Order("ordinal").Limit(1536).Find(&rows).Error)
			require.NotEmpty(t, rows)
			for _, l := range rows {
				after++
				if int(l.Ordinal) != after || !l.TargetId.Valid || l.TargetId.Int64 != int64(999+after) ||
					!l.TargetIncarnation.Valid || l.TargetIncarnation.Int64 != int64(1999+after) ||
					l.TargetKey != fmt.Sprintf("d%d", after) || l.Posting != FleetPostingPlanned {
					t.Fatalf("wrong frozen identity at ordinal %d: %+v", after, l)
				}
			}
		}
	})

	var ready *FleetOperation
	step("seal completed copy", func(f snapshotPlannerFixture) {
		var err error
		ready, err = f.plan(fleetSnapshotPlanHooks{})
		require.NoError(t, err)
		require.Equal(t, op.ID, ready.ID)
		require.Equal(t, FleetDispatchReady, ready.Dispatch)
		require.Equal(t, op.PlanningDigest.String, ready.PlanDigest)
		require.Equal(t, snapshotPlannerUsage{Actual: 100_000, Retained: 100_000}, f.usage())
	})
	step("review sealed copy", func(f snapshotPlannerFixture) {
		review, err := f.api.reviewFleetSnapshotPlan(f.ctx, ready.ID, ready.ContractDigest)
		require.NoError(t, err)
		require.EqualValues(t, 100_000, review.Count)
		require.Equal(t, ready.PlanDigest, review.PlanDigest)
		digest, err := ledger.Digest(review)
		require.NoError(t, err)
		require.Equal(t, ready.ContractDigest, digest)
	})

	judge := func(t *testing.T, assertion string, expected, observed any) {
		t.Helper()
		require.Equal(t, expected, observed, assertion)
	}
	step("recover sealed copy", func(f snapshotPlannerFixture) {
		snapshotPlannerRecover(f, judge, true, baseline)
	})

	// Strand a different operation above PostgreSQL's 65,535 bind limit.
	f.req.Token = "abandoned"
	commits, stopAt = 0, 66
	step("stage abandoned 66000-row copy", func(f snapshotPlannerFixture) {
		_, err := f.plan(hooks)
		require.ErrorIs(t, err, errSnapshotTestInterrupted)
		prefix := f.op()
		require.EqualValues(t, 66_000, prefix.PlanningCopied.Int32)
		var count int64
		require.NoError(t, f.db.Model(&FleetOperationLine{}).Where("operation_id = ?", prefix.ID).Count(&count).Error)
		require.EqualValues(t, 66_000, count)
		require.Equal(t, snapshotPlannerUsage{Reserved: 100_000, Retained: 100_000}, f.usage())
	})
	step("recover abandoned copy", func(f snapshotPlannerFixture) {
		snapshotPlannerRecover(f, judge, false, baseline)
	})
}

func TestSnapshotCopyReadsOnlyNextIdentities(t *testing.T) {
	f := newSnapshotCopyFixture(t, 2001)
	var queries []string
	require.NoError(t, f.db.Callback().Query().After("gorm:query").Register("test:copy_reads", func(tx *gorm.DB) {
		if tx.Statement.Table == (FleetTargetSnapshotMember{}).TableName() {
			queries = append(queries, tx.Statement.SQL.String())
		}
	}))
	for i := 1; i <= 2; i++ {
		_, err := f.plan(fleetSnapshotPlanHooks{afterCommit: func() error { return errSnapshotTestInterrupted }})
		require.ErrorIs(t, err, errSnapshotTestInterrupted)
		require.Len(t, queries, i, "reservation and replay must not scan membership")
		q := queries[i-1]
		require.Contains(t, q, "SELECT ordinal, device_id, device_incarnation AS incarnation, device_token AS token FROM")
		require.Contains(t, q, "tenant_id")
		require.Contains(t, q, "ORDER BY ordinal LIMIT")
		require.NotContains(t, q, "OFFSET")
		if i > 1 {
			require.Contains(t, q, "ordinal >")
		}
		require.EqualValues(t, i*1000, f.op().PlanningCursor.Int32)
	}
}

func TestSnapshotCopyFraming(t *testing.T) {
	op := &FleetOperation{PlanningSpec: sql.NullString{Valid: true}}
	rows := make([]fleetSnapshotPlanMember, 1003)
	for i := range rows {
		rows[i] = fleetSnapshotPlanMember{int32(i + 1), int64(i + 10), int64(i + 20), fmt.Sprint(i), nil}
	}
	sum := func(seed string, members []fleetSnapshotPlanMember) string {
		d, err := fleetSnapshotPlanContribution(op, seed, members)
		require.NoError(t, err)
		return d
	}
	want := sum("seed", rows)
	for _, split := range []int{1, 31, 32, 513, 1000} {
		require.Equal(t, want, sum(sum("seed", rows[:split]), rows[split:]))
	}
	rows[999].Incarnation++
	require.NotEqual(t, want, sum("seed", rows))
}

func TestSnapshotCopyLegacyCheckpoint(t *testing.T) {
	f := newSnapshotCopyFixture(t, 67)
	_, err := f.plan(fleetSnapshotPlanHooks{beforeCommit: func(*gorm.DB) error { return errSnapshotTestInterrupted }})
	require.ErrorIs(t, err, errSnapshotTestInterrupted)
	op := f.op()
	// Build an old writer's checkpoint and final digest independently,
	// including the short frame at the end.
	digest := op.RequestDigest
	for start := 0; start < 67; start += 32 {
		var frame []map[string]any
		for i := start; i < min(start+32, 67); i++ {
			token := fmt.Sprintf("d%d", i+1)
			frame = append(frame, map[string]any{"ordinal": i + 1, "deviceId": 1000 + i, "incarnation": 2000 + i, "token": token})
			if start == 0 {
				require.NoError(t, f.db.Create(&FleetOperationLine{
					OperationId: int64(op.ID), Ordinal: int32(i + 1), Posting: FleetPostingPlanned, TargetKey: token,
					TargetId:          sql.NullInt64{Int64: int64(1000 + i), Valid: true},
					TargetIncarnation: sql.NullInt64{Int64: int64(2000 + i), Valid: true},
				}).Error)
			}
		}
		digest, err = ledger.Digest(map[string]any{"previous": digest, "members": frame})
		require.NoError(t, err)
		if start == 0 {
			require.NoError(t, f.db.Model(op).Updates(map[string]any{
				"planning_spec": nil, "planning_cursor": 32, "planning_copied": 32, "planning_digest": digest,
			}).Error)
		}
	}
	ready, err := f.plan(fleetSnapshotPlanHooks{})
	require.NoError(t, err)
	require.Equal(t, digest, ready.PlanDigest)
	_, err = f.api.reviewFleetSnapshotPlan(f.ctx, op.ID, ready.ContractDigest)
	require.NoError(t, err)
}

func TestSnapshotCopyConcurrentReplay(t *testing.T) {
	f := newSnapshotCopyFixture(t, 2003)
	pool, err := f.db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	checkSnapshotCopyConcurrentReplay(t, f)
}

func checkSnapshotCopyConcurrentReplay(t *testing.T, f snapshotPlannerFixture) {
	t.Helper()
	_, err := f.plan(fleetSnapshotPlanHooks{afterCommit: func() error { return errSnapshotTestInterrupted }})
	require.ErrorIs(t, err, errSnapshotTestInterrupted)
	prefix := f.op()
	start := make(chan struct{})
	type result struct {
		op  *FleetOperation
		err error
	}
	done := make(chan result, 2)
	for range 2 {
		go func() {
			<-start
			op, err := f.plan(fleetSnapshotPlanHooks{})
			done <- result{op, err}
		}()
	}
	close(start)
	a, b := <-done, <-done
	require.NoError(t, a.err)
	require.NoError(t, b.err)
	for _, op := range []*FleetOperation{a.op, b.op} {
		require.Equal(t, prefix.ID, op.ID)
		require.Equal(t, FleetDispatchReady, op.Dispatch)
		require.Equal(t, a.op.ContractDigest, op.ContractDigest)
	}
	require.Len(t, f.lines(prefix), 2003)
}

func TestSnapshotCopyInvalidResume(t *testing.T) {
	for _, change := range []string{"gap", "incarnation", "spec", "rollback", "expiry"} {
		t.Run(change, func(t *testing.T) {
			f := newSnapshotCopyFixture(t, 2003)
			_, err := f.plan(fleetSnapshotPlanHooks{afterCommit: func() error { return errSnapshotTestInterrupted }})
			require.ErrorIs(t, err, errSnapshotTestInterrupted)
			prefix := f.op()
			require.True(t, prefix.PlanningSpec.Valid)
			var input fleetSnapshotPlanRequest
			require.NoError(t, json.Unmarshal([]byte(prefix.PlanningSpec.String), &input))
			digest, err := ledger.Digest(input)
			require.NoError(t, err)
			require.Equal(t, prefix.RequestDigest, digest)
			hooks := fleetSnapshotPlanHooks{}
			switch change {
			case "gap":
				require.NoError(t, f.db.Where("snapshot_id = ? AND ordinal = 1500", f.snap.ID).Delete(&FleetTargetSnapshotMember{}).Error)
			case "incarnation":
				require.NoError(t, f.db.Model(&FleetTargetSnapshotMember{}).Where("snapshot_id = ? AND ordinal = 1000", f.snap.ID).
					Update("device_incarnation", 99999).Error)
			case "spec":
				require.NoError(t, f.db.Model(prefix).Update("planning_spec", strings.Replace(prefix.PlanningSpec.String, "creator", "other", 1)).Error)
			case "rollback":
				hooks.beforeCommit = func(*gorm.DB) error { return errSnapshotTestInterrupted }
			case "expiry":
				require.NoError(t, f.api.expireFleetTargetSnapshot(f.ctx, f.snap.ID))
			}
			_, err = f.plan(hooks)
			now := f.op()
			require.Empty(t, now.ContractDigest)
			switch change {
			case "expiry":
				require.ErrorIs(t, err, errFleetSnapshotPlanExpired)
				require.Equal(t, FleetDispatchAborted, now.Dispatch)
				require.Empty(t, f.lines(now))
				require.Equal(t, snapshotPlannerUsage{}, f.usage())
				return
			case "incarnation":
				requireFleetCode(t, err, FleetCodeSnapshotIncomplete)
				require.Equal(t, FleetDispatchPlanning, now.Dispatch)
				return
			case "gap":
				requireFleetCode(t, err, FleetCodeSnapshotIncomplete)
			case "spec":
				requireFleetCode(t, err, FleetCodeConflict)
			case "rollback":
				require.ErrorIs(t, err, errSnapshotTestInterrupted)
			}
			require.Equal(t, prefix.PlanningCursor, now.PlanningCursor)
			require.Equal(t, prefix.PlanningCopied, now.PlanningCopied)
			require.Equal(t, prefix.PlanningDigest, now.PlanningDigest)
			require.Len(t, f.lines(now), 1000)
		})
	}
}
