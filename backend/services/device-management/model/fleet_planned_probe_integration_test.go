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

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// plannedProbeFixture builds the probe's operations and returns a tenant session and their ids by
// token: "fresh" (every line PLANNED), "posted" (every line POSTED), "others" (every line in one of
// the other non-PLANNED states) and "empty" (no lines).
func plannedProbeFixture(t *testing.T, lines int) (*gorm.DB, map[string]uint) {
	t.Helper()
	_, _, db, ids := plannedProbeFixtureOf(t, lines)
	return db, ids
}

// plannedProbeFixtureOf is plannedProbeFixture that also hands back the api and the cost fixture.
func plannedProbeFixtureOf(t *testing.T, lines int) (*Api, *costFixture, *gorm.DB, map[string]uint) {
	t.Helper()
	api := NewApi(driverPGManager(t))
	f := newCostFixture(t, api)
	// A tenant shaped like a busy one: a history of changes whose lines were all posted, written
	// first, so the fresh change's PLANNED lines sit at the END of the heap (a new change's lines
	// are appended), where a scan that is not the partial index's reaches them last.
	tokens := []string{"posted", "others", "empty", "fresh"}
	for i := range 20 {
		tokens = append([]string{fmt.Sprintf("history%02d", i)}, tokens...)
	}
	require.NoError(t, f.db.Exec(`INSERT INTO "device-management".fleet_operations
 (created_at, updated_at, tenant_id, token, kind, name, dispatch, evidence, request_digest, driver_protocol,
 intent, target_kind, target_count, max_posts_per_second, eff_posts_per_second, settle_deadline_s, initiator)
 SELECT now(), now(), ?, token, 'config.set', 'planned probe', 'RUNNING', 'OPEN', 'x', 1,
 '{"key":"k"}', 'DEVICE_LIST', ?, 50, 25, 3600, 't'
 FROM unnest(?::text[]) WITH ORDINALITY AS t(token, n) ORDER BY n`, f.active, lines, "{"+strings.Join(tokens, ",")+"}").Error)
	// history* and posted: every line POSTED. others: every line in one of the other non-PLANNED
	// states. empty: no lines. fresh: every line PLANNED, inserted last.
	for _, which := range []string{"o.token <> 'fresh' AND o.token <> 'empty'", "o.token = 'fresh'"} {
		require.NoError(t, f.db.Exec(`INSERT INTO "device-management".fleet_operation_lines
 (tenant_id, operation_id, ordinal, target_id, posting)
 SELECT o.tenant_id, o.id, g, ? + o.id * 100000 + g,
 CASE WHEN o.token='fresh' THEN 'PLANNED'
      WHEN o.token='others' THEN (ARRAY['REFUSED','SKIPPED','CANCELLED','DISPATCHING','POSTING_UNKNOWN','POSTED'])[1 + g % 6]
      ELSE 'POSTED' END
 FROM "device-management".fleet_operations o CROSS JOIN generate_series(1, ?) g
 WHERE o.tenant_id=? AND `+which+` ORDER BY o.id, g`, f.devices, lines/2, f.active).Error)
	}
	vacuumLedger(t, f)

	db := api.RDB.DB(core.WithTenant(context.Background(), f.active))
	ids := map[string]uint{}
	for _, token := range []string{"fresh", "posted", "others", "empty"} {
		var op FleetOperation
		require.NoError(t, db.Where("token = ?", token).First(&op).Error)
		ids[token] = op.ID
	}

	return api, f, db, ids
}

// The driver asks whether an operation still has PLANNED lines on every pass, every second, on
// every replica. It needs only the answer to "any?", so the probe must stop at the first index
// entry of idx_fleet_operation_lines_planned however many lines are still to be posted, and read
// nothing at all for an operation whose lines were all posted.
//
// The negative control is the statement the probe replaced: a count over the same predicate, on
// the same fixture, reads every PLANNED line. It shows the fixture is big enough for the bound to
// mean something; with the probe reverted to a count, the bound fails.
func TestFleetPlannedProbeReadsOneIndexEntryOnPostgres(t *testing.T) {
	const lines = 10000
	db, ids := plannedProbeFixture(t, lines)

	for token, want := range map[string]bool{"fresh": true, "posted": false, "others": false, "empty": false} {
		var remains bool
		cost := measureCall(t, db, func(s *gorm.DB) error {
			var err error
			remains, err = fleetPlannedRemains(s, ids[token])
			return err
		})
		require.Equal(t, want, remains, token)
		t.Logf("%s: probe read %d line rows/index entries, %d buffers, %.3f ms", token, cost.LineRows, cost.Buffers, cost.Ms)
		require.LessOrEqual(t, cost.LineRows, int64(1), "%s: the probe stops at the first PLANNED entry", token)

		session, capture := capturing(db)
		_, err := fleetPlannedRemains(session, ids[token])
		require.NoError(t, err)
		require.Len(t, capture.statements, 1)
		var plan string
		require.NoError(t, db.Raw("EXPLAIN (FORMAT JSON) "+capture.statements[0]).Row().Scan(&plan))
		require.Contains(t, plan, `"Index Name": "idx_fleet_operation_lines_planned"`, capture.statements[0])
	}

	// Negative control: the count this replaced, on the same fixture.
	count := measureCall(t, db, func(s *gorm.DB) error {
		var n int64
		return s.Model(&FleetOperationLine{}).Where("operation_id = ? AND posting = ?", ids["fresh"], FleetPostingPlanned).Count(&n).Error
	})
	t.Logf("fresh: the count read %d line rows/index entries, %d buffers, %.3f ms", count.LineRows, count.Buffers, count.Ms)
	require.GreaterOrEqual(t, count.LineRows, int64(lines/2), "the count reads every PLANNED line: the fixture can tell the probe from a count")
}

// Production does not run the probe with its arguments inlined, as the test above explains it:
// pgx sends them as bound parameters of a cached, named prepared statement, and once Postgres
// switches that statement to a GENERIC plan the planner no longer sees the posting value. A
// partial index is usable only when the planner can prove the query implies its predicate
// (posting = 'PLANNED'), and `posting = $3` proves nothing, so a generic plan of a parameterized
// probe cannot use idx_fleet_operation_lines_planned and walks the operation's lines however many
// were posted. This prepares the probe's own statement, with its own placeholders, forces the
// generic plan, and requires the partial index and the one-entry bound on every shape, including
// an operation whose lines were all POSTED (the one a scan of another index reads end to end).
func TestFleetPlannedProbeGenericPlanUsesThePartialIndexOnPostgres(t *testing.T) {
	const lines = 10000
	db, ids := plannedProbeFixture(t, lines)

	for _, token := range []string{"posted", "others", "fresh", "empty"} {
		want := token == "fresh"
		// The statement and arguments the probe hands the driver, placeholders and all.
		recorder := &plannedProbeRecorder{}
		session := db.WithContext(db.Statement.Context)
		recorder.ConnPool, session.Statement.ConnPool = session.Statement.ConnPool, recorder
		remains, err := fleetPlannedRemains(session, ids[token])
		require.NoError(t, err)
		require.Equal(t, want, remains, token)
		require.Len(t, recorder.calls, 1, token)
		call := recorder.calls[0]
		require.Contains(t, call.query, "$1", "%s: the probe binds its arguments", token)

		literals := make([]string, len(call.args))
		for i, arg := range call.args {
			if s, ok := arg.(string); ok {
				literals[i] = "'" + strings.ReplaceAll(s, "'", "''") + "'"
			} else {
				literals[i] = fmt.Sprint(arg)
			}
		}
		execute := "EXECUTE fleet_planned_probe(" + strings.Join(literals, ", ") + ")"
		require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
			require.NoError(t, tx.Exec("SET LOCAL plan_cache_mode = force_generic_plan").Error)
			require.NoError(t, tx.Exec("PREPARE fleet_planned_probe AS "+call.query).Error)
			defer func() { require.NoError(t, tx.Exec("DEALLOCATE fleet_planned_probe").Error) }()

			var got []int64
			require.NoError(t, tx.Raw(execute).Scan(&got).Error)
			require.Equal(t, want, len(got) > 0, "%s: the prepared probe answers like the probe", token)

			cost := measure(t, tx, execute)
			t.Logf("%s: generic plan read %d line rows/index entries, %d buffers, %.3f ms", token, cost.LineRows, cost.Buffers, cost.Ms)
			var plan string
			require.NoError(t, tx.Raw("EXPLAIN (FORMAT JSON) "+execute).Row().Scan(&plan))
			// A generic plan shows the parameters it was planned without; a custom one shows values.
			assert.Contains(t, plan, "$", "%s: the plan is the generic one: %s", token, plan)
			assert.Contains(t, plan, `"Index Name": "idx_fleet_operation_lines_planned"`,
				"%s: the generic plan uses the partial index: %s", token, plan)

			assert.LessOrEqual(t, cost.LineRows, int64(1), "%s: the generic plan stops at the first PLANNED entry", token)
			return nil
		}))
	}
}

// plannedProbeRecorder passes the probe's query to the database and keeps what was sent.
type plannedProbeRecorder struct {
	gorm.ConnPool
	calls []plannedProbeCall
}

type plannedProbeCall struct {
	query string
	args  []any
}

func (r *plannedProbeRecorder) QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	r.calls = append(r.calls, plannedProbeCall{q, args})
	return r.ConnPool.QueryContext(ctx, q, args...)
}
