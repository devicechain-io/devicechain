// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Every statement here asks about one fixed posting state of a fleet operation line, and the
// literal is a partial index's own predicate (idx_fleet_operation_lines_planned,
// uix_fleet_operation_lines_reverses, idx_fleet_operation_lines_deadline). pgx runs them as cached
// prepared statements with bound parameters, and once Postgres switches a statement to a GENERIC
// plan the planner cannot prove that `posting = $n` implies the index predicate, so the index is
// unusable and the statement walks every line it can reach. Each test records the statement the
// production caller itself sends, prepares it, forces the generic plan, and requires the partial
// index and a bound on the line rows and index entries read.
//
// The negative control is the same statement with its posting literal bound back to a parameter
// (boundPosting), on the same fixture: it must NOT use the index.

const (
	fleetPlannedIndex  = "idx_fleet_operation_lines_planned"
	fleetReversesIndex = "uix_fleet_operation_lines_reverses"
	fleetDeadlineIndex = "idx_fleet_operation_lines_deadline"
)

// recordLineStatements runs call on a session that records the statements it sends to the driver,
// and returns those that read fleet_operation_lines and contain every one of substrings.
func recordLineStatements(db *gorm.DB, call func(*gorm.DB), substrings ...string) []plannedProbeCall {
	recorder := &plannedProbeRecorder{}
	session := db.WithContext(db.Statement.Context)
	recorder.ConnPool, session.Statement.ConnPool = session.Statement.ConnPool, recorder
	call(session)
	var out []plannedProbeCall
next:
	for _, c := range recorder.calls {
		if !strings.Contains(c.query, "fleet_operation_lines") {
			continue
		}
		for _, s := range substrings {
			if !strings.Contains(c.query, s) {
				continue next
			}
		}
		out = append(out, c)
	}
	return out
}

func onlyStatement(t *testing.T, label string, calls []plannedProbeCall) plannedProbeCall {
	t.Helper()
	require.Len(t, calls, 1, label)
	return calls[0]
}

// boundPosting is the statement as it was written before the literal: the posting literal replaced
// by one more bound parameter carrying the same value.
func boundPosting(t *testing.T, call plannedProbeCall, literal string) plannedProbeCall {
	t.Helper()
	predicate := "posting = '" + literal + "'"
	require.Contains(t, call.query, predicate, "the statement spells the posting literal")
	args := append(append([]any{}, call.args...), literal)
	return plannedProbeCall{
		query: strings.ReplaceAll(call.query, predicate, fmt.Sprintf("posting = $%d", len(args))),
		args:  args,
	}
}

// genericPlanOf prepares the statement, forces the generic plan, and returns its EXPLAIN text and
// what executing it read.
func genericPlanOf(t *testing.T, db *gorm.DB, pageCost string, call plannedProbeCall) (string, planCost) {
	t.Helper()
	var cost planCost
	plan := withGenericPlan(t, db, pageCost, call, func(tx *gorm.DB, execute string) {
		cost = measure(t, tx, execute)
	})
	return plan, cost
}

func genericLineWork(t *testing.T, db *gorm.DB, pageCost string, call plannedProbeCall) planWork {
	t.Helper()
	var work planWork
	withGenericPlan(t, db, pageCost, call, func(tx *gorm.DB, execute string) {
		work = measureWork(t, tx, execute, "fleet_operation_lines")
	})
	return work
}

func withGenericPlan(t *testing.T, db *gorm.DB, pageCost string, call plannedProbeCall, measure func(*gorm.DB, string)) string {
	t.Helper()
	literals := make([]string, len(call.args))
	for i, arg := range call.args {
		switch v := arg.(type) {
		case string:
			literals[i] = "'" + strings.ReplaceAll(v, "'", "''") + "'"
		case sql.NullInt32:
			require.True(t, v.Valid)
			literals[i] = fmt.Sprint(v.Int32)
		case time.Time:
			literals[i] = "'" + v.Format(time.RFC3339Nano) + "'"
		default:
			literals[i] = fmt.Sprint(arg)
		}
	}
	execute := "EXECUTE fleet_posting_probe"
	if len(literals) > 0 {
		execute += "(" + strings.Join(literals, ", ") + ")"
	}
	var plan string
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		setPlanPageCost(t, tx, pageCost)
		require.NoError(t, tx.Exec("SET LOCAL plan_cache_mode = force_generic_plan").Error)
		require.NoError(t, tx.Exec("PREPARE fleet_posting_probe AS "+call.query).Error)
		defer func() { require.NoError(t, tx.Exec("DEALLOCATE fleet_posting_probe").Error) }()
		require.NoError(t, tx.Raw("EXPLAIN (FORMAT JSON) "+execute).Row().Scan(&plan))
		measure(tx, execute)
		return nil
	}))
	if len(call.args) > 0 { // a statement with no parameters has only one plan
		require.Contains(t, plan, "$", "the plan is the generic one: %s", plan)
	}
	return plan
}

// requireGenericIndex requires the statement's generic plan to use index and to read at most
// maxRows line rows and index entries, and its bound-posting variant to do neither.
func requireGenericIndex(t *testing.T, db *gorm.DB, label string, call plannedProbeCall, literal, index string, maxRows int64) {
	t.Helper()
	forPlanPageCosts(t, func(t *testing.T, pageCost string) {
		plan, cost := genericPlanOf(t, db, pageCost, call)
		t.Logf("%s: generic plan read %d line rows/index entries, %d buffers, %.3f ms", label, cost.LineRows, cost.Buffers, cost.Ms)
		require.Contains(t, plan, `"Index Name": "`+index+`"`, "%s: the generic plan uses the partial index: %s", label, plan)
		require.LessOrEqual(t, cost.LineRows, maxRows, "%s: line rows and index entries read", label)

		boundPlan, boundCost := genericPlanOf(t, db, pageCost, boundPosting(t, call, literal))
		t.Logf("%s: with posting bound it read %d", label, boundCost.LineRows)
		require.NotContains(t, boundPlan, `"Index Name": "`+index+`"`, "%s: negative control: a bound posting cannot use the partial index: %s", label, boundPlan)
	})
}

// addBackoffOperation adds an operation of `lines` lines where all but the last were POSTED and the
// last is PLANNED and backing off for an hour: the due-line select's expensive case, a pass with
// nothing due.
func addBackoffOperation(t *testing.T, f *costFixture, db *gorm.DB, lines int) uint {
	t.Helper()
	require.NoError(t, f.db.Exec(`INSERT INTO "device-management".fleet_operations
 (created_at, updated_at, tenant_id, token, kind, name, dispatch, evidence, request_digest, driver_protocol,
 intent, target_kind, target_count, max_posts_per_second, eff_posts_per_second, settle_deadline_s, initiator)
 VALUES (now(), now(), ?, 'backoff', 'config.set', 'backoff', 'RUNNING', 'OPEN', 'x', 1,
 '{"key":"k"}', 'DEVICE_LIST', ?, 50, 25, 3600, 't')`, f.active, lines).Error)
	require.NoError(t, f.db.Exec(`INSERT INTO "device-management".fleet_operation_lines
 (tenant_id, operation_id, ordinal, target_id, posting, next_attempt_at)
 SELECT o.tenant_id, o.id, g, ? + o.id * 100000 + g,
 CASE WHEN g < ? THEN 'POSTED' ELSE 'PLANNED' END,
 CASE WHEN g < ? THEN NULL ELSE now() + interval '1 hour' END
 FROM "device-management".fleet_operations o CROSS JOIN generate_series(1, ?) g
 WHERE o.tenant_id = ? AND o.token = 'backoff' ORDER BY g`, f.devices, lines, lines, lines, f.active).Error)
	vacuumLedger(t, f)
	var op FleetOperation
	require.NoError(t, db.Where("token = ?", "backoff").First(&op).Error)
	return op.ID
}

func TestFleetExecutionV2PostgresPartitionedDueGenericPlan(t *testing.T) {
	api, f, db, ids := plannedProbeFixtureOf(t, 10000)
	const lines = `"device-management".fleet_operation_lines`
	op := &FleetOperation{ID: ids["empty"], TenantId: f.active, TargetKind: fleetTargetKindSnapshot, TargetCount: 100000}
	op.ActiveWave.Valid = true
	require.NoError(t, f.db.Exec(`INSERT INTO `+lines+`
 (tenant_id, operation_id, ordinal, target_id, posting, wave_no)
 SELECT ?, ?, g, ?::bigint + g, 'PLANNED', 0 FROM generate_series(1, 100000) g`,
		f.active, op.ID, f.devices+int64(op.ID)*100000).Error)
	vacuumLedger(t, f)

	// Freeze three full batches without posting any of them.
	uids := []string{"a", "b", "c"}
	for rank, uid := range uids {
		replica := NewApi(api.RDB)
		replica.fleetDriver.scale = true
		replica.fleetDriver.inventory = postingPods{uid, uids}
		due, err := replica.selectFleetDueLines(db, op, fleetScaleBatch, replica.fleetScaleMode())
		require.NoError(t, err)
		require.Len(t, due, fleetScaleBatch)
		for i, line := range due {
			require.EqualValues(t, rank*100000/3+i+1, line.Ordinal)
		}
	}

	// Capture one probe, including the empty case before stealing starts.
	check := func(label string, want ...int32) {
		t.Helper()
		bounds := fleetOrdinalRange(op.TargetCount, 2, 3)
		var due []FleetOperationLine
		call := onlyStatement(t, label, recordLineStatements(db, func(s *gorm.DB) {
			var err error
			due, err = fleetDueLinesInRange(s, op, fleetScaleBatch, &bounds)
			require.NoError(t, err)
		}))
		require.Len(t, due, len(want))
		for i, ordinal := range want {
			require.Equal(t, ordinal, due[i].Ordinal)
		}
		forPlanPageCosts(t, func(t *testing.T, pageCost string) {
			work := assertDueLineWork(t, db, pageCost, call, label, 2*fleetScaleBatch)
			require.GreaterOrEqual(t, strings.Count(work.explain, `"Index Name":`), 2, work.explain)
			require.Contains(t, work.explain, "ordinal > $", work.explain)
			require.Contains(t, work.explain, "ordinal <= $", work.explain)
		})
	}
	want := make([]int32, fleetScaleBatch)
	for i := range want {
		want[i] = 66667 + int32(i)
	}
	check("fresh", want...)
	// An elapsed retry in each of the first and last partitions, a future
	// retry and a different wave. Neither foreign hint may fill the batch.
	require.NoError(t, f.db.Exec(`UPDATE `+lines+` SET
 next_attempt_at = CASE WHEN ordinal = 66669 THEN now() + interval '1 day'
                        WHEN ordinal IN (1, 66667) THEN now() - interval '1 day' END,
 wave_no = CASE WHEN ordinal = 66668 THEN 1 ELSE 0 END
 WHERE operation_id = ? AND ordinal IN (1, 66667, 66668, 66669)`, op.ID).Error)
	for i := 1; i < len(want); i++ {
		want[i] += 2
	}
	check("mixed", want...)
	require.NoError(t, f.db.Exec(`UPDATE `+lines+` SET next_attempt_at = now() + interval '1 day'
 WHERE operation_id = ? AND ordinal > 66666`, op.ID).Error)
	vacuumLedger(t, f)
	check("empty")

	// With c idle and b absent, c wraps past a to recover b's work.
	require.NoError(t, f.db.Exec(`UPDATE `+lines+` SET posting = 'POSTED'
 WHERE operation_id = ? AND ordinal <= 33333`, op.ID).Error)
	api.fleetDriver.scale = true
	for _, members := range [][]string{uids, {"a", "c"}} {
		api.fleetDriver.inventory = postingPods{"c", members}
		due, err := api.selectFleetDueLines(db, op, fleetScaleBatch, api.fleetScaleMode())
		require.NoError(t, err)
		require.Len(t, due, fleetScaleBatch)
		require.EqualValues(t, 100000/len(members)+1, due[0].Ordinal)
	}

	// Retry time precedes ordinal in the wave index. Record the cost of
	// foreign elapsed retries separately: LIMIT bounds results, not pages.
	require.NoError(t, f.db.Exec(`UPDATE `+lines+` SET next_attempt_at = now() - interval '1 hour'
 WHERE operation_id = ? AND ordinal BETWEEN 33334 AND 66666`, op.ID).Error)
	vacuumLedger(t, f)
	bounds := fleetOrdinalRange(op.TargetCount, 2, 3)
	call := onlyStatement(t, "foreign retries", recordLineStatements(db, func(s *gorm.DB) {
		due, err := fleetDueLinesInRange(s, op, fleetScaleBatch, &bounds)
		require.NoError(t, err)
		require.Empty(t, due)
	}))
	forPlanPageCosts(t, func(t *testing.T, pageCost string) {
		work := genericLineWork(t, db, pageCost, call)
		require.NotContains(t, work.explain, "Seq Scan")
	})
}

func TestFleetDueLinesGenericPlanUsesThePartialIndexOnPostgres(t *testing.T) {
	forPlanPageCosts(t, checkFleetDueLinesWork)
}

func checkFleetDueLinesWork(t *testing.T, pageCost string) {
	_, f, db, ids := plannedProbeFixtureOf(t, 10000)
	ids["backoff"] = addBackoffOperation(t, f, db, 128)
	const lines = `"device-management".fleet_operation_lines`
	// The fresh operation starts with 5,000 planned lines. Double it and
	// measure it before any retries are planted: a batch of 10 must read 10.
	require.NoError(t, f.db.Exec(`INSERT INTO `+lines+`
 (tenant_id, operation_id, ordinal, target_id, posting)
 SELECT ?, ?, g, ?::bigint + g, 'PLANNED' FROM generate_series(5001, 10000) g`,
		f.active, ids["fresh"], f.devices+int64(ids["fresh"])*100000).Error)
	vacuumLedger(t, f)
	var fresh []FleetOperationLine
	call := onlyStatement(t, "10k immediately due", recordLineStatements(db, func(s *gorm.DB) {
		var err error
		fresh, err = fleetDueLines(s, &FleetOperation{ID: ids["fresh"]}, 10)
		require.NoError(t, err)
	}))
	require.Len(t, fresh, 10)
	for i, line := range fresh {
		require.EqualValues(t, i+1, line.Ordinal)
	}
	assertDueLineWork(t, db, pageCost, call, "10k immediately due", 10)
	// Mix null, elapsed and future retry times in ordinal order.
	require.NoError(t, f.db.Exec(`UPDATE `+lines+` SET next_attempt_at = CASE
 WHEN ordinal = 2 THEN now() + interval '1 day' ELSE now() - interval '1 day' END
 WHERE operation_id = ? AND ordinal IN (1, 2, 4)`, ids["fresh"]).Error)

	small := map[string]planWork{}
	var controlSmall [2]planWork
	for _, large := range []bool{false, true} {
		if large {
			// Grow both the posted history and the future range of the same operation.
			require.NoError(t, f.db.Exec(`INSERT INTO `+lines+`
 (tenant_id, operation_id, ordinal, target_id, posting, next_attempt_at)
 SELECT ?, ?, g, ?::bigint + g, CASE WHEN g % 2 = 0 THEN 'POSTED' ELSE 'PLANNED' END,
 CASE WHEN g % 2 <> 0 THEN now() + interval '1 day' END
 FROM generate_series(129, 10000) g`, f.active, ids["backoff"],
				f.devices+int64(ids["backoff"])*100000).Error)
		}
		vacuumLedger(t, f)
		for _, token := range []string{"backoff", "posted", "others", "empty", "fresh"} {
			var due []FleetOperationLine
			calls := recordLineStatements(db, func(s *gorm.DB) {
				var err error
				due, err = fleetDueLines(s, &FleetOperation{ID: ids[token]}, 10)
				require.NoError(t, err)
			})
			call := onlyStatement(t, token, calls)
			if token == "fresh" {
				var ordinals []int
				for _, line := range due {
					ordinals = append(ordinals, int(line.Ordinal))
				}
				require.Equal(t, []int{1, 3, 4, 5, 6, 7, 8, 9, 10, 11}, ordinals)
			} else {
				require.Empty(t, due, token)
			}
			work := assertDueLineWork(t, db, pageCost, call, token, 32)
			if !large {
				small[token] = work
			} else {
				require.Empty(t, work.growth(small[token], 32, 48), token)
			}
			if token == "backoff" {
				// Binding posting loses the partial predicate. The volatile cutoff
				// loses the index range even with the partial predicate intact.
				volatile := call
				volatile.query = strings.Replace(volatile.query, "(SELECT clock_timestamp())", "clock_timestamp()", 1)
				require.NotEqual(t, call.query, volatile.query)
				for i, control := range []plannedProbeCall{boundPosting(t, call, FleetPostingPlanned), volatile} {
					bad := genericLineWork(t, db, pageCost, control)
					if !large {
						controlSmall[i] = bad
					} else {
						require.NotEmpty(t, bad.growth(controlSmall[i], 32, 48), "control %d must exceed the same work budget", i)
					}
				}
			}
		}
	}
}

func assertDueLineWork(t *testing.T, db *gorm.DB, pageCost string, call plannedProbeCall, label string, rowCap int64) planWork {
	t.Helper()
	work := genericLineWork(t, db, pageCost, call)
	require.LessOrEqual(t, max(work.scanRows, work.bitmapEntries), rowCap, "%s: %s", label, work.explain)
	return work
}

// The dependency-line count behind the undecided-line hold runs when every remaining line is backing
// off. An operation whose lines were all posted has none, and must not read them to say so.
func TestFleetDependencyLinesGenericPlanUsesThePartialIndexOnPostgres(t *testing.T) {
	_, f, db, ids := plannedProbeFixtureOf(t, 10000)
	ids["backoff"] = addBackoffOperation(t, f, db, 10000)

	for _, token := range []string{"backoff", "posted", "others", "empty"} {
		var n int64
		calls := recordLineStatements(db, func(s *gorm.DB) {
			require.NoError(t, fleetDependencyLines(s, &FleetOperation{ID: ids[token]}).Count(&n).Error)
		}, "last_error_code")
		require.EqualValues(t, 0, n, token)
		requireGenericIndex(t, db, token, onlyStatement(t, token, calls), FleetPostingPlanned, fleetPlannedIndex, 1)
	}
}

// Admission counts every PLANNED line under the tenant and then the whole instance, under the
// admission locks, on every create. The retained history is the bulk of the table.
func TestFleetUnpostedLinesGenericPlanUsesThePartialIndexOnPostgres(t *testing.T) {
	forPlanPageCosts(t, checkFleetUnpostedLinesWork)
}

func checkFleetUnpostedLinesWork(t *testing.T, pageCost string) {
	api := NewApi(driverPGManager(t))
	f := newCostFixture(t, api)
	f.addOperations(t, f.active, "running", 1, 1)
	f.addOperations(t, f.active, "noise", 4, 1)
	foreign := f.prefix + "other"
	f.addOperations(t, foreign, "running", 1, 1)
	db := api.RDB.DB(core.WithTenant(context.Background(), f.active))
	count := func(session *gorm.DB, want int64) plannedProbeCall {
		var n int64
		calls := recordLineStatements(session, func(s *gorm.DB) {
			var err error
			n, err = fleetUnpostedLines(s)
			require.NoError(t, err)
		})
		require.Equal(t, want, n)
		return onlyStatement(t, "unposted count", calls)
	}
	type probe struct {
		db   *gorm.DB
		want int64
	}
	const planned = int64(costLinesPerOp - costPostedPerOp/2)
	// Vacuum makes both counts eligible to skip heap visibility checks.
	vacuumLedger(t, f)
	scopes := []probe{{db, planned}, {f.db, 2 * planned}}
	var small, boundSmall [2]planWork
	for i, scope := range scopes {
		call := count(scope.db, scope.want)
		small[i] = genericLineWork(t, scope.db, pageCost, call)
		boundSmall[i] = genericLineWork(t, scope.db, pageCost, boundPosting(t, call, FleetPostingPlanned))
	}
	for _, tenant := range []string{f.active, foreign} {
		f.addOperations(t, tenant, "noise", 24, 1)
	}
	vacuumLedger(t, f)
	for i, scope := range scopes {
		call := count(scope.db, scope.want)
		require.Empty(t, genericLineWork(t, scope.db, pageCost, call).growth(small[i], 32, 32))
		bound := genericLineWork(t, scope.db, pageCost, boundPosting(t, call, FleetPostingPlanned))
		require.NotEmpty(t, bound.growth(boundSmall[i], 32, 32), "binding posting must lose the bounded path")
	}

	// Other tenants' planned lines are unrelated only to the tenant-scoped count.
	f.addOperations(t, foreign, "running", 24, 1)
	vacuumLedger(t, f)
	call := count(db, planned)
	require.Empty(t, genericLineWork(t, db, pageCost, call).growth(small[0], 32, 32))
	for _, index := range []string{"ix_fleet_operation_lines_due_first", "ix_fleet_operation_lines_due_retry"} {
		require.NoError(t, f.db.Exec(`DROP INDEX "device-management".`+index).Error)
	}
	require.NotEmpty(t, genericLineWork(t, db, pageCost, call).growth(small[0], 32, 32), "losing the tenant seek must exceed the same budget")

	// Simulate a failed concurrent build. Duplicate planned tenants leave
	// the index invalid. Replay must replace it, and then safely run again.
	require.ErrorContains(t, f.db.Exec(`CREATE UNIQUE INDEX CONCURRENTLY ix_fleet_operation_lines_due_first
 ON "device-management".fleet_operation_lines (tenant_id) WHERE posting = 'PLANNED' AND next_attempt_at IS NULL`).Error, "23505")
	for range 2 {
		require.NoError(t, schema.NewBoundedProbeIndexesSchema().Migrate(f.db))
	}
	require.Empty(t, genericLineWork(t, db, pageCost, call).growth(small[0], 32, 32), "replay restores the bounded tenant seek")
}

// Starting or resuming an operation counts the candidate's PLANNED lines (and, separately, the
// tenant's open evidence) under the admission locks.
func TestFleetCandidatePlannedCountGenericPlanUsesThePartialIndexOnPostgres(t *testing.T) {
	_, f, db, ids := plannedProbeFixtureOf(t, 10000)
	ids["backoff"] = addBackoffOperation(t, f, db, 10000)

	for token, want := range map[string]int64{"fresh": 5000, "backoff": 1, "posted": 0, "others": 0, "empty": 0} {
		calls := recordLineStatements(db, func(s *gorm.DB) {
			_, err := fleetEvidenceOpenCount(s, &FleetOperation{ID: ids[token]})
			require.NoError(t, err)
		}, "operation_id")
		call := onlyStatement(t, token, calls)
		var got int64
		require.NoError(t, db.Raw("SELECT count(*) FROM \"device-management\".fleet_operation_lines WHERE operation_id = ? AND posting = 'PLANNED'", ids[token]).Scan(&got).Error)
		require.Equal(t, want, got, token)
		requireGenericIndex(t, db, token, call, FleetPostingPlanned, fleetPlannedIndex, want)
	}
}

// Abort locks the operation's PLANNED lines in id order before cancelling them.
func TestFleetLockPlannedLinesGenericPlanUsesThePartialIndexOnPostgres(t *testing.T) {
	_, _, db, ids := plannedProbeFixtureOf(t, 10000)

	for token, want := range map[string]int{"fresh": 5000, "posted": 0, "others": 0, "empty": 0} {
		var got []uint
		var calls []plannedProbeCall
		tx := db.Begin()
		require.NoError(t, tx.Error)
		calls = recordLineStatements(tx, func(s *gorm.DB) {
			var err error
			got, err = fleetLockPlannedLines(s, ids[token])
			require.NoError(t, err)
		})
		require.NoError(t, tx.Rollback().Error)
		require.Len(t, got, want, token)
		require.IsIncreasing(t, got, token)
		// The prepared statement runs in a transaction of its own, after the rollback released the locks.
		requireGenericIndex(t, db, token, onlyStatement(t, token, calls), FleetPostingPlanned, fleetPlannedIndex, int64(want)+1)
	}
}

// The executor state and the gauge ask the same any-PLANNED question as the driver: both call
// fleetPlannedRemains, whose generic plan TestFleetPlannedProbeGenericPlanUsesThePartialIndexOnPostgres
// holds to one index entry, so there is no second statement of theirs to prepare.

// The reversal lookups ask whether a line has an applied reversal. Almost always it has none, and
// without the unique partial index an absent match is a walk of the tenant's lines.
func TestFleetReversalLookupsGenericPlanUseTheReversesIndexOnPostgres(t *testing.T) {
	_, _, db, ids := plannedProbeFixtureOf(t, 10000)

	var orig FleetOperationLine
	require.NoError(t, db.Where("operation_id = ? AND posting = ?", ids["posted"], FleetPostingPosted).First(&orig).Error)
	var other FleetOperationLine
	require.NoError(t, db.Where("operation_id = ? AND posting = ? AND id <> ?", ids["posted"], FleetPostingPosted, orig.ID).First(&other).Error)

	// The batch check: which of these lines were reversed.
	calls := recordLineStatements(db, func(s *gorm.DB) {
		reversed, err := fleetReversedLines(s, []FleetOperationLine{orig})
		require.NoError(t, err)
		require.False(t, reversed[orig.ID])
	}, "reverses_line_id")
	requireGenericIndex(t, db, "reversed batch", onlyStatement(t, "reversed batch", calls), FleetPostingPosted, fleetReversesIndex, 1)

	// The competing reversal check of a reversal being posted.
	calls = recordLineStatements(db, func(s *gorm.DB) {
		winners, err := fleetCompetingReversal(s, orig.ID, other.ID)
		require.NoError(t, err)
		require.Empty(t, winners)
	})
	requireGenericIndex(t, db, "competing reversal", onlyStatement(t, "competing reversal", calls), FleetPostingPosted, fleetReversesIndex, 1)

	// reversedBy of one line.
	calls = recordLineStatements(db, func(s *gorm.DB) {
		contra, err := fleetReversingLine(s, orig.ID)
		require.NoError(t, err)
		require.Nil(t, contra)
	})
	requireGenericIndex(t, db, "reversedBy", onlyStatement(t, "reversedBy", calls), FleetPostingPosted, fleetReversesIndex, 1)

	// With a reversal applied, the three answer it, and still read one entry.
	require.NoError(t, db.Exec(`UPDATE "device-management".fleet_operation_lines SET reverses_line_id = ? WHERE id = ?`, orig.ID, other.ID).Error)
	reversed, err := fleetReversedLines(db, []FleetOperationLine{orig})
	require.NoError(t, err)
	require.True(t, reversed[orig.ID])
	contra, err := fleetReversingLine(db, orig.ID)
	require.NoError(t, err)
	require.NotNil(t, contra)
	require.Equal(t, other.ID, contra.ID)
	winners, err := fleetCompetingReversal(db, orig.ID, orig.ID)
	require.NoError(t, err)
	require.Len(t, winners, 1)
	winners, err = fleetCompetingReversal(db, orig.ID, other.ID)
	require.NoError(t, err)
	require.Empty(t, winners)
	calls = recordLineStatements(db, func(s *gorm.DB) {
		_, err := fleetReversingLine(s, orig.ID)
		require.NoError(t, err)
	})
	requireGenericIndex(t, db, "reversedBy present", onlyStatement(t, "reversedBy present", calls), FleetPostingPosted, fleetReversesIndex, 1)
}

// The metrics refresh asks, for each tenant, for the oldest settlement deadline already past.
func TestFleetOverdueSettleByGenericPlanUsesTheDeadlineIndexOnPostgres(t *testing.T) {
	_, _, db, _ := plannedProbeFixtureOf(t, 10000)

	calls := recordLineStatements(db, func(s *gorm.DB) {
		overdue, err := fleetOverdueSettleBy(s, time.Now())
		require.NoError(t, err)
		require.Empty(t, overdue)
	}, "settle_by")
	requireGenericIndex(t, db, "overdue", onlyStatement(t, "overdue", calls), FleetPostingPosted, fleetDeadlineIndex, 1)
}
