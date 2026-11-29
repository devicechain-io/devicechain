// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// The reconciler lag is an instance-wide reading, so every test here that asserts on its value or
// its plan runs on an instance database of its own (driverPGManager), which holds nothing but its
// own fixture. On the shared integration database another test's leftovers would move the answer,
// and its statistics would move the plan.

// fleetReconcilerLagBeforeForTest is the per-tenant measurement this change replaced, kept as the
// oracle the instance-wide one is compared with: the instance's lag is the largest tenant's.
func fleetReconcilerLagBeforeForTest(db *gorm.DB, tenant string) (time.Duration, error) {
	r, l, o := fleetSettlementTable(db, "DeviceConfigurationReport"), fleetSettlementTable(db, "FleetOperationLine"), fleetSettlementTable(db, "FleetOperation")
	var age *float64
	err := db.Raw(`SELECT EXTRACT(EPOCH FROM clock_timestamp() - min(r.created_at)) FROM `+r+` r JOIN `+l+` l ON l.target_id=r.device_id AND l.tenant_id=r.tenant_id AND l.posted_revision<=r.revision
 JOIN `+o+` o ON o.id=l.operation_id AND o.tenant_id=l.tenant_id
 WHERE r.tenant_id=? AND l.posting='POSTED' AND l.evidence_revision IS NULL AND l.redacted_at IS NULL
 AND (`+fleetSettlementProtocol+`)`, tenant, ledger.SupportedDriverProtocol).Scan(&age).Error
	if err != nil || age == nil {
		return 0, err
	}
	return time.Duration(*age * float64(time.Second)), nil
}

// reportScan is what the plan's scans of the report log did, summed over them: how many times
// they ran, the shared buffers they touched, the rows their filters removed, and (the largest
// over them) the rows one run read, returned or filtered, as EXPLAIN averages it per loop.
type reportScan struct {
	loops, buffers, filtered int64
	perLoop                  float64
}

func reportScans(n planNode) reportScan {
	var out reportScan
	if n.Relation == "device_configuration_reports" {
		out = reportScan{loops: int64(n.Loops), buffers: n.Hit + n.Read, filtered: int64(n.Filtered * n.Loops), perLoop: n.Rows + n.Filtered}
	}
	for _, child := range n.Plans {
		c := reportScans(child)
		out.loops, out.buffers, out.filtered = out.loops+c.loops, out.buffers+c.buffers, out.filtered+c.filtered
		out.perLoop = max(out.perLoop, c.perLoop)
	}
	return out
}

// lagReading is one measurement and what its statement's plan did.
type lagReading struct {
	lines   int64
	reports reportScan
	buffers int64
	ms      float64
	lag     time.Duration
	since   time.Duration // since the fixture's waiting reports were written, when the lag was read
}

// readLag measures the lag on api's own database, EXPLAINs the very statement the measurement
// issued, compares the answer with the replaced per-tenant read over every tenant of the fixture,
// and checks that the gauge publishes it.
func readLag(t *testing.T, api *Api, f *costFixture, inserted time.Time) lagReading {
	t.Helper()
	var out lagReading
	db := api.RDB.Database
	session, capture := capturing(db)
	var err error
	out.since = time.Since(inserted)
	out.lag, err = NewApi(&rdb.RdbManager{Database: session}).FleetReconcilerLag(context.Background())
	require.NoError(t, err)
	require.Len(t, capture.statements, 1, "one statement")
	cost := measure(t, db, capture.statements[0])
	var text string
	require.NoError(t, db.Raw("EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+capture.statements[0]).Row().Scan(&text))
	var plan []struct {
		Plan planNode `json:"Plan"`
	}
	require.NoError(t, json.Unmarshal([]byte(text), &plan))
	out.lines, out.reports, out.buffers, out.ms = cost.LineRows, reportScans(plan[0].Plan), cost.Buffers, cost.Ms

	var tenants []string
	require.NoError(t, f.db.Raw(`SELECT DISTINCT tenant_id FROM "device-management".fleet_operation_lines`).Scan(&tenants).Error)
	require.Equal(t, tenants, onlyPrefixed(tenants, f.prefix), "the instance database holds only this fixture")
	var want time.Duration
	for _, tenant := range tenants {
		age, err := fleetReconcilerLagBeforeForTest(f.db, tenant)
		require.NoError(t, err)
		want = max(want, age)
	}
	require.InDelta(t, want.Seconds(), out.lag.Seconds(), 1, "the instance-wide lag is the largest tenant's")

	require.NoError(t, api.MeasureFleetReconcilerLag(context.Background()))
	require.InDelta(t, out.lag.Seconds(), reconcilerLag(), 1, "the gauge publishes the measurement")
	return out
}

func analyzeReports(t *testing.T, f *costFixture) {
	t.Helper()
	f.analyze(t)
	require.NoError(t, f.db.Exec(`ANALYZE "device-management".device_configuration_reports`).Error)
}

// The reconciler lag is one instance-wide statement per replica a minute, so what it reads matters:
// the lines with no verdict yet and, for each, the first report at or after its posted revision, and
// nothing that grows with the report log's retained, decided history or with the AMBIGUOUS backlog
// (lines a deadline settled, which stay awaiting evidence until retention). Measured with EXPLAIN
// (ANALYZE, BUFFERS) on the statement the measurement issues, at two sizes of decided history,
// beside an AMBIGUOUS backlog with no reports and one tenant whose reports are waiting.
func TestReconcilerLagReadsTheAwaitingLinesNotTheReportHistoryOnPostgres(t *testing.T) {
	api := NewApi(driverPGManager(t))
	f := newCostFixture(t, api)
	t.Cleanup(func() {
		require.NoError(t, f.db.Exec(`DELETE FROM "device-management".device_configuration_reports WHERE tenant_id LIKE ?`, f.prefix+"%").Error)
	})
	// The AMBIGUOUS backlog: posted lines past their deadline, no report for any of them.
	f.addOperations(t, f.active, "history", 6, 1)
	// The waiting tenant: one RUNNING change with posted lines, three of whose devices reported.
	waiting := f.prefix + "waiting"
	inserted := time.Now()
	f.addOperations(t, waiting, "running", 1, 1)
	require.NoError(t, f.db.Exec(`INSERT INTO "device-management".device_configuration_reports (created_at, tenant_id, device_id, revision, digest, status, source)
 SELECT now() - (interval '1 second' * (100 + 10 * k)), l.tenant_id, l.target_id, 5, 'x', 'APPLIED', 'REPORT'
 FROM (SELECT tenant_id, target_id, row_number() OVER (ORDER BY id) k FROM "device-management".fleet_operation_lines
 WHERE tenant_id = ? AND posting = 'POSTED') l WHERE l.k <= 3`, waiting).Error)
	// A newer release's change, with a waiting report older than all of them: not this release's to settle.
	newer := f.prefix + "newer"
	f.addOperations(t, newer, "running", 1, 99)
	require.NoError(t, f.db.Exec(`INSERT INTO "device-management".device_configuration_reports (created_at, tenant_id, device_id, revision, digest, status, source)
 SELECT now() - interval '1 hour', tenant_id, target_id, 5, 'x', 'APPLIED', 'REPORT' FROM "device-management".fleet_operation_lines
 WHERE tenant_id = ? AND posting = 'POSTED' LIMIT 1`, newer).Error)

	noise := 0
	addHistory := func(tenants, revisions int) {
		t.Helper()
		for i := 0; i < tenants; i++ {
			tenant := fmt.Sprintf("%snoise%03d", f.prefix, noise)
			noise++
			f.addOperations(t, tenant, "noise", 1, 1)
			// Decided history: every line's device reported revisions 1..n, all older than any waiting one.
			require.NoError(t, f.db.Exec(`INSERT INTO "device-management".device_configuration_reports (created_at, tenant_id, device_id, revision, digest, status, source)
 SELECT now() - interval '2 days', l.tenant_id, l.target_id, g, 'x', 'APPLIED', 'REPORT'
 FROM "device-management".fleet_operation_lines l CROSS JOIN generate_series(1, ?) g WHERE l.tenant_id = ?`, revisions, tenant).Error)
		}
		analyzeReports(t, f)
	}

	// The AMBIGUOUS backlog is six times the unsettled lines and is not read at all. The waiting
	// tenant's change is drivable; the newer release's lines have no verdict either, but its change
	// is filtered out before any report is probed.
	drivable := int64(costPostedPerOp / 2)
	awaiting := drivable + costPostedPerOp/2
	addHistory(4, 5)
	small := readLag(t, api, f, inserted)
	addHistory(16, 5)
	large := readLag(t, api, f, inserted)
	t.Logf("reconciler lag: %d awaiting lines (%d of drivable changes); history 4 -> 20 noise tenants: line rows %d -> %d, "+
		"report probes %d -> %d (%d -> %d buffers), statement buffers %d -> %d, %.1f -> %.1f ms",
		awaiting, drivable, small.lines, large.lines, small.reports.loops, large.reports.loops, small.reports.buffers, large.reports.buffers,
		small.buffers, large.buffers, small.ms, large.ms)

	// The waiting tenant's oldest report was 130 s old when it was written; the newer release's
	// hour-old one is not counted.
	require.InDelta(t, 130+small.since.Seconds(), small.lag.Seconds(), 3)
	require.InDelta(t, 130+large.since.Seconds(), large.lag.Seconds(), 3)
	for _, r := range []lagReading{small, large} {
		// The lines read are the lines with no verdict: the partial index's entries, once each, and
		// no row of the AMBIGUOUS backlog.
		require.Equal(t, awaiting, r.lines, "line rows read are the unsettled lines, not the AMBIGUOUS backlog")
		// One probe of the report log per unsettled line of a drivable change, reading only that
		// device's first report at or after its posted revision: nothing filtered away, a few buffers each.
		require.Equal(t, drivable, r.reports.loops, "one report probe per unsettled drivable line")
		require.Zero(t, r.reports.filtered, "a probe reads no report it then discards")
		require.LessOrEqual(t, r.reports.buffers, 5*drivable, "a probe is an index descent")
	}
	// Five times the decided history, the same probes.
	require.Equal(t, small.reports.loops, large.reports.loops, "report probes must not grow with decided history")
}

// UNDECIDED history: a change whose lines stay awaiting while every device keeps reporting newer
// revisions (settlement failing, say). Each line's range at or after its posted revision is then
// deepHistory reports long and grows with every report; the probe must still read about one, its
// decider. Measured alone, so EXPLAIN's per-loop average is these probes and nothing else.
func TestReconcilerLagProbeIsBoundedByUndecidedHistoryOnPostgres(t *testing.T) {
	api := NewApi(driverPGManager(t))
	f := newCostFixture(t, api)
	t.Cleanup(func() {
		require.NoError(t, f.db.Exec(`DELETE FROM "device-management".device_configuration_reports WHERE tenant_id LIKE ?`, f.prefix+"%").Error)
	})
	const deepHistory = 100
	deep := f.prefix + "deep"
	inserted := time.Now()
	f.addOperations(t, deep, "running", 1, 1)
	require.NoError(t, f.db.Exec(`INSERT INTO "device-management".device_configuration_reports (created_at, tenant_id, device_id, revision, digest, status, source)
 SELECT CASE WHEN g = 5 THEN now() - interval '200 seconds' ELSE now() - interval '50 seconds' END, l.tenant_id, l.target_id, g, 'x', 'APPLIED', 'REPORT'
 FROM "device-management".fleet_operation_lines l CROSS JOIN generate_series(5, ?) g WHERE l.tenant_id = ? AND l.posting = 'POSTED'`, 4+deepHistory, deep).Error)
	analyzeReports(t, f)
	undecided := readLag(t, api, f, inserted)
	lines := int64(costPostedPerOp / 2)
	t.Logf("reconciler lag, %d awaiting lines each with %d undecided reports at or after its posted revision: report probes %d, "+
		"%.1f report rows per probe, %d buffers, %.1f ms", lines, deepHistory, undecided.reports.loops, undecided.reports.perLoop,
		undecided.reports.buffers, undecided.ms)
	// Each line's decider (revision 5) was 200 s old when written; the newer revisions are younger.
	require.InDelta(t, 200+undecided.since.Seconds(), undecided.lag.Seconds(), 3)
	require.Equal(t, lines, undecided.lines)
	require.Equal(t, lines, undecided.reports.loops, "one report probe per awaiting line")
	require.LessOrEqual(t, undecided.reports.perLoop, 3.0, "a probe reads its decider, not the device's whole range of undecided reports")
}

// Two replicas whose passes coincide do not both run the instance-wide statement: the one that
// finds the measurement's singleton lock held skips, and publishes NaN rather than its own last
// value, which max() across replicas then passes over for the measuring replica's.
func TestReconcilerLagSkipsWhileAnotherReplicaMeasuresOnPostgres(t *testing.T) {
	freshBulkMetrics(t)
	api := NewApi(driverPGManager(t))
	ctx := context.Background()
	require.NoError(t, api.MeasureFleetReconcilerLag(ctx))
	require.Equal(t, 0.0, reconcilerLag(), "an empty instance measures 0")

	pool, err := api.RDB.Database.DB()
	require.NoError(t, err)
	conn, err := pool.Conn(ctx)
	require.NoError(t, err)
	defer conn.Close()
	key := rdb.AdvisoryLockKey(fleetReconcilerLagLockName)
	_, err = conn.ExecContext(ctx, "SELECT pg_advisory_lock($1)", key)
	require.NoError(t, err)
	require.ErrorIs(t, api.MeasureFleetReconcilerLag(ctx), core.ErrPassSkipped)
	require.True(t, math.IsNaN(reconcilerLag()), "a skipped pass publishes NaN, not its last value; got %v", reconcilerLag())

	_, err = conn.ExecContext(ctx, "SELECT pg_advisory_unlock($1)", key)
	require.NoError(t, err)
	require.NoError(t, api.MeasureFleetReconcilerLag(ctx))
	require.Equal(t, 0.0, reconcilerLag())
}

// A sharded pod whose pass finds the measurement's lock held by another replica never runs the
// measurement, so the refusal inside it (errFleetReconcilerLagSharded) is never reached; the pass
// still has to publish "not measurable" (0), or a pod that was measurable before sharding was
// turned on keeps reading 1 beside its NaN and stays eligible to raise the lag alert for as long as
// another replica keeps winning the lock. The first pass, unsharded, is the control that leaves 1.
func TestReconcilerLagSkippedShardedPassPublishesNotMeasurableOnPostgres(t *testing.T) {
	freshBulkMetrics(t)
	api := NewApi(driverPGManager(t))
	ctx := context.Background()
	require.NoError(t, api.MeasureFleetReconcilerLag(ctx))
	require.Equal(t, 1.0, lagMeasurable(), "an unsharded pass publishes measurable")
	require.Equal(t, 0.0, reconcilerLag())

	require.NoError(t, api.RDB.EnableSharding(everyTenantAtHome{}, map[int]*gorm.DB{1: sqlitetest.OpenDSN(t, sqlitetest.MemoryDSN(t), nil)}))
	pool, err := api.RDB.Database.DB()
	require.NoError(t, err)
	conn, err := pool.Conn(ctx)
	require.NoError(t, err)
	defer conn.Close()
	key := rdb.AdvisoryLockKey(fleetReconcilerLagLockName)
	_, err = conn.ExecContext(ctx, "SELECT pg_advisory_lock($1)", key)
	require.NoError(t, err)
	defer func() {
		_, err := conn.ExecContext(ctx, "SELECT pg_advisory_unlock($1)", key)
		require.NoError(t, err)
	}()

	require.ErrorIs(t, api.MeasureFleetReconcilerLag(ctx), core.ErrPassSkipped, "the pass skips: another replica holds the lock")
	require.True(t, math.IsNaN(reconcilerLag()), "a skipped pass publishes NaN; got %v", reconcilerLag())
	require.Equal(t, 0.0, lagMeasurable(), "a skipped sharded pass still publishes not measurable")
}

// The throughput run's lag bound, on the instance-wide measurement the gauge publishes. The run
// has its own instance database, so the measurement covers its tenants and nothing else.
func assertReconcilerLagBound(t *testing.T, api *Api) {
	t.Helper()
	lag, err := api.FleetReconcilerLag(context.Background())
	require.NoError(t, err)
	require.Less(t, lag, 15*time.Second, "reconciler lag at the end of the 10-tenant run")
	require.NoError(t, api.MeasureFleetReconcilerLag(context.Background()))
	require.False(t, math.IsNaN(reconcilerLag()))
	require.Less(t, reconcilerLag(), 15.0)
}
