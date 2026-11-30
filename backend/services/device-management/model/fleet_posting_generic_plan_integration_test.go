// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"fmt"
	"strings"
	"testing"
	"time"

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
		query: strings.Replace(call.query, predicate, fmt.Sprintf("posting = $%d", len(args)), 1),
		args:  args,
	}
}

// genericPlanOf prepares the statement, forces the generic plan, and returns its EXPLAIN text and
// what executing it read.
func genericPlanOf(t *testing.T, db *gorm.DB, call plannedProbeCall) (string, planCost) {
	t.Helper()
	literals := make([]string, len(call.args))
	for i, arg := range call.args {
		switch v := arg.(type) {
		case string:
			literals[i] = "'" + strings.ReplaceAll(v, "'", "''") + "'"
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
	var cost planCost
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		require.NoError(t, tx.Exec("SET LOCAL plan_cache_mode = force_generic_plan").Error)
		require.NoError(t, tx.Exec("PREPARE fleet_posting_probe AS "+call.query).Error)
		defer func() { require.NoError(t, tx.Exec("DEALLOCATE fleet_posting_probe").Error) }()
		require.NoError(t, tx.Raw("EXPLAIN (FORMAT JSON) "+execute).Row().Scan(&plan))
		cost = measure(t, tx, execute)
		return nil
	}))
	if len(call.args) > 0 { // a statement with no parameters has only one plan
		require.Contains(t, plan, "$", "the plan is the generic one: %s", plan)
	}
	return plan, cost
}

// requireGenericIndex requires the statement's generic plan to use index and to read at most
// maxRows line rows and index entries, and its bound-posting variant to do neither.
func requireGenericIndex(t *testing.T, db *gorm.DB, label string, call plannedProbeCall, literal, index string, maxRows int64) {
	t.Helper()
	plan, cost := genericPlanOf(t, db, call)
	t.Logf("%s: generic plan read %d line rows/index entries, %d buffers, %.3f ms", label, cost.LineRows, cost.Buffers, cost.Ms)
	require.Contains(t, plan, `"Index Name": "`+index+`"`, "%s: the generic plan uses the partial index: %s", label, plan)
	require.LessOrEqual(t, cost.LineRows, maxRows, "%s: line rows and index entries read", label)

	boundPlan, boundCost := genericPlanOf(t, db, boundPosting(t, call, literal))
	t.Logf("%s: with posting bound it read %d", label, boundCost.LineRows)
	require.NotContains(t, boundPlan, `"Index Name": "`+index+`"`, "%s: negative control: a bound posting cannot use the partial index: %s", label, boundPlan)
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

// The driver's due-line select runs every pass, on every replica, for every operation it drives.
// With 9,999 lines posted and the last one PLANNED and backing off, a plan that cannot use the
// partial index reads all 10,000 to find nothing due.
func TestFleetDueLinesGenericPlanUsesThePartialIndexOnPostgres(t *testing.T) {
	_, f, db, ids := plannedProbeFixtureOf(t, 10000)
	ids["backoff"] = addBackoffOperation(t, f, db, 10000)

	for _, token := range []string{"backoff", "posted", "others", "empty", "fresh"} {
		var due []FleetOperationLine
		calls := recordLineStatements(db, func(s *gorm.DB) {
			var err error
			due, err = fleetDueLines(s, ids[token], 10)
			require.NoError(t, err)
		})
		call := onlyStatement(t, token, calls)
		if token == "fresh" {
			require.Len(t, due, 10, token)
			require.EqualValues(t, 1, due[0].Ordinal, token)
		} else {
			require.Empty(t, due, token)
		}
		// Nothing due reads at most the one backing-off entry; a fresh operation reads its PLANNED
		// range and no more (the index's key order is not ordinal order, so the LIMIT does not bound it).
		bound := int64(1)
		if token == "fresh" {
			bound = 5000
		}
		requireGenericIndex(t, db, token, call, FleetPostingPlanned, fleetPlannedIndex, bound)
	}
}

// The dependency-line count behind the undecided-line hold runs when every remaining line is backing
// off. An operation whose lines were all posted has none, and must not read them to say so.
func TestFleetDependencyLinesGenericPlanUsesThePartialIndexOnPostgres(t *testing.T) {
	_, f, db, ids := plannedProbeFixtureOf(t, 10000)
	ids["backoff"] = addBackoffOperation(t, f, db, 10000)

	for _, token := range []string{"backoff", "posted", "others", "empty"} {
		var n int64
		calls := recordLineStatements(db, func(s *gorm.DB) {
			require.NoError(t, fleetDependencyLines(s, ids[token]).Count(&n).Error)
		}, "last_error_code")
		require.EqualValues(t, 0, n, token)
		requireGenericIndex(t, db, token, onlyStatement(t, token, calls), FleetPostingPlanned, fleetPlannedIndex, 1)
	}
}

// Admission counts every PLANNED line under the tenant and then the whole instance, under the
// admission locks, on every create. The retained history is the bulk of the table.
func TestFleetUnpostedLinesGenericPlanUsesThePartialIndexOnPostgres(t *testing.T) {
	_, f, db, _ := plannedProbeFixtureOf(t, 10000)

	// The fixture's PLANNED lines are the "fresh" operation's 5,000, in this tenant; an instance-wide
	// count also sees other tests' rows, so it is bounded by what it counts, not by a constant.
	for label, session := range map[string]*gorm.DB{"tenant": db, "system": f.db} {
		var n int64
		calls := recordLineStatements(session, func(s *gorm.DB) {
			var err error
			n, err = fleetUnpostedLines(s)
			require.NoError(t, err)
		})
		require.GreaterOrEqual(t, n, int64(5000), label)
		requireGenericIndex(t, session, label, onlyStatement(t, label, calls), FleetPostingPlanned, fleetPlannedIndex, n)
	}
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
