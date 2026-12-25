// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// SQLite has no statement trigger. Recount the tiny fixture after updates.
// The fleetpg test runs the same scenario with the migration's real deltas.
func installWaveRecount(t *testing.T, f snapshotPlannerFixture) {
	db := f.api.RDB.DB(core.WithSystemContext(f.ctx))
	const counts = ` SET (planned, posted, refused, skipped, cancelled, dispatching, posting_unknown,
post_time_refusals, awaiting_evidence, failures, ambiguities) = (
SELECT sum(posting='PLANNED'), sum(posting='POSTED'), sum(posting='REFUSED'), sum(posting='SKIPPED'),
sum(posting='CANCELLED'), sum(posting='DISPATCHING'), sum(posting='POSTING_UNKNOWN'),
sum(posting='REFUSED' AND NOT refused_at_plan),
sum(posting='POSTED' AND settlement IS NULL AND code <> 'TARGET_ERASED'),
count(*) FILTER (WHERE settlement='FAILED' OR (posting='REFUSED' AND NOT refused_at_plan)),
count(*) FILTER (WHERE settlement='AMBIGUOUS' AND code <> 'TARGET_ERASED')
FROM fleet_operation_lines WHERE tenant_id=NEW.tenant_id AND operation_id=NEW.operation_id`
	const match = `) WHERE tenant_id=NEW.tenant_id AND operation_id=NEW.operation_id`
	const trigger = `CREATE TRIGGER wave_recount AFTER UPDATE ON fleet_operation_lines
WHEN NOT EXISTS (SELECT 1 FROM fleet_operation_formats WHERE tenant_id=NEW.tenant_id AND operation_id=NEW.operation_id) BEGIN
UPDATE fleet_operation_counters` + counts + match + `;
UPDATE fleet_operation_waves` + counts + ` AND wave_no=NEW.wave_no` + match + ` AND wave_no=NEW.wave_no;
END`
	require.NoError(t, db.Exec(trigger).Error)
	const striped = `CREATE TRIGGER stripe_recount AFTER UPDATE ON fleet_operation_lines
WHEN EXISTS (SELECT 1 FROM fleet_operation_formats WHERE tenant_id=NEW.tenant_id AND operation_id=NEW.operation_id) BEGIN
UPDATE fleet_operation_stripes` + counts + ` AND id%16=NEW.id%16 AND (fleet_operation_stripes.wave_no=-1 OR wave_no=fleet_operation_stripes.wave_no)` +
		match + ` AND stripe=NEW.id%16 AND wave_no IN (-1,NEW.wave_no);
SELECT CASE WHEN changes()<>2 THEN RAISE(ABORT, 'missing accounting stripe') END;
END`
	require.NoError(t, db.Exec(striped).Error)
}

func startWaveFixture(t *testing.T, f snapshotPlannerFixture) *FleetOperation {
	t.Helper()
	armed(t)
	f.req.ConfigSet = nil
	patch := snapshotPatchFixture()
	patch.Waves = []fleetSnapshotWave{{Name: "one", Percentage: 33}, {Name: "two", Percentage: 66}, {Name: "three", Percentage: 100}}
	op, err := f.api.planFleetSnapshot(f.ctx, f.snap.ID, f.req, "creator", patch, fleetSnapshotPlanHooks{})
	require.NoError(t, err)
	if f.db.Dialector.Name() == "sqlite" {
		installWaveRecount(t, f)
		pool, err := f.db.DB()
		require.NoError(t, err)
		pool.SetMaxOpenConns(1)
	}
	_, err = f.api.StartFleetOperation(f.ctx, op.Token, op.ContractDigest, alice)
	requireFleetCode(t, err, FleetCodeNewerThanServer)
	require.False(t, f.op().ActiveWave.Valid)

	activateSnapshotFixture(t, f.api)
	op, err = f.api.StartFleetOperation(f.ctx, op.Token, op.ContractDigest, alice)
	require.NoError(t, err)
	require.Equal(t, sql.NullInt32{Valid: true}, op.ActiveWave)
	return op
}

func TestFleetWavePromotion(t *testing.T) {
	checkWavePromotion(t, newSnapshotCopyFixture(t, 6))
}

func checkWavePromotion(t *testing.T, f snapshotPlannerFixture) {
	op := startWaveFixture(t, f)
	lines := f.lines(op)
	// A post-time refusal counts. An erased target must not keep the wave
	// waiting or contribute an ambiguity. Future waves remain untouched.
	require.NoError(t, f.db.Model(&lines[0]).Update("posting", "REFUSED").Error)
	require.NoError(t, f.db.Model(&lines[1]).Update("posting", "POSTED").Error)
	require.NoError(t, f.db.Transaction(func(tx *gorm.DB) error {
		return redactFleetDeviceOnTx(tx, uint(lines[1].TargetId.Int64))
	}))
	require.NoError(t, f.db.Model(op).Update("eff_ambiguity_threshold", 1).Error)
	start, done := make(chan struct{}), make(chan error, 2)
	for range 2 {
		go func() {
			<-start
			_, err := f.api.finishDriven(f.ctx, &FleetDriveResult{}, op)
			done <- err
		}()
	}
	close(start)
	a, b := <-done, <-done
	require.NoError(t, a)
	require.NoError(t, b)
	cur := f.op()
	require.Equal(t, op.ExecutionEpoch+1, cur.ExecutionEpoch)
	require.EqualValues(t, 1, cur.ActiveWave.Int32)
	var waves []FleetOperationWave
	require.NoError(t, f.db.Where("operation_id = ?", op.ID).Order("wave_no").Find(&waves).Error)
	require.True(t, waves[0].OpenedAt.Valid)
	require.True(t, waves[0].DrainedAt.Valid)
	require.Equal(t, waves[0].DrainedAt, waves[1].OpenedAt)
	require.False(t, waves[2].OpenedAt.Valid)
	var events []FleetOperationEvent
	require.NoError(t, f.db.Where("operation_id = ? AND kind = ?", op.ID, "WAVE_OPENED").Find(&events).Error)
	require.Len(t, events, 1)
	require.Equal(t, sql.NullInt64{Int64: cur.ExecutionEpoch, Valid: true}, events[0].Epoch)
	require.Equal(t, "1", events[0].Reason)

	// Even when the next wave is already eligible, a stale promoter cannot
	// consume it. Then the current epoch reaches the cumulative limit exactly.
	require.NoError(t, f.db.Model(&lines[2]).Updates(map[string]any{"posting": "POSTED", "settlement": "FAILED"}).Error)
	require.NoError(t, f.db.Model(&lines[3]).Updates(map[string]any{"posting": "REFUSED", "refused_at_plan": true}).Error)
	_, err := f.api.finishDriven(f.ctx, &FleetDriveResult{}, op)
	require.NoError(t, err)
	require.Equal(t, cur.ExecutionEpoch, f.op().ExecutionEpoch)
	require.NoError(t, f.db.Model(op).Update("eff_failure_threshold", 2).Error)
	for _, tc := range []struct {
		count func(*gorm.DB, *FleetOperation) (int64, error)
		want  int64
	}{{fleetFailureCount, 2}, {fleetAmbiguityCount, 0}} {
		n, err := tc.count(f.db, op)
		require.NoError(t, err)
		require.Equal(t, tc.want, n)
		legacy := *op
		legacy.TargetKind = fleetTargetKindDeviceList
		recount, err := tc.count(f.db, &legacy)
		require.NoError(t, err)
		require.Equal(t, recount, n)
	}
	r, err := f.api.DriveFleetOperation(f.ctx, op.Token, DefaultFleetCaps)
	require.NoError(t, err)
	require.Equal(t, FleetPauseFailureThreshold, r.Paused)
	require.EqualValues(t, 1, f.op().ActiveWave.Int32)
	require.Equal(t, FleetDispatchPaused, f.op().Dispatch)
	require.NoError(t, f.db.Model(op).Update("dispatch", FleetDispatchAborted).Error)
}

func TestFleetWaveDueAndRetry(t *testing.T) {
	f := newSnapshotCopyFixture(t, 6)
	op := startWaveFixture(t, f)
	pg, queries := postgresProbeSQL(t)
	_, err := fleetDueLines(pg, op, 2)
	require.NoError(t, err)
	arms := strings.Split((*queries)[len(*queries)-1], " UNION ALL ")
	require.Len(t, arms, 2)
	for _, arm := range arms {
		require.Contains(t, arm, "wave_no = ")
	}
	lines := f.lines(op)
	require.NoError(t, f.db.Model(&lines[2]).Update("next_attempt_at", time.Now().Add(-time.Hour)).Error)
	due, err := fleetDueLines(f.db, op, 10)
	require.NoError(t, err)
	require.Len(t, due, 2)
	require.Equal(t, lines[0].ID, due[0].ID)
	require.NoError(t, f.db.Model(&FleetOperationLine{}).Where("operation_id = ? AND wave_no = 0", op.ID).
		Updates(map[string]any{"attempts": 1, "last_error_code": FleetHoldPostError, "next_attempt_at": time.Now().Add(time.Hour)}).Error)
	f.api.PrincipalStanding = &fakeStanding{answer: map[string]bool{alice.Name: true}}
	r, err := f.api.DriveFleetOperation(f.ctx, op.Token, DefaultFleetCaps)
	require.NoError(t, err)
	require.Equal(t, FleetHoldPostError, r.Hold)
	require.Equal(t, op.ExecutionEpoch, f.op().ExecutionEpoch)
	// Only a later wave has a dependency failure. Contention in the
	// active wave must clear the previous hold even during backoff.
	require.NoError(t, f.db.Model(&lines[2]).Updates(map[string]any{"attempts": 1, "last_error_code": FleetHoldPostError}).Error)
	require.NoError(t, f.db.Model(&FleetOperationLine{}).Where("operation_id = ? AND wave_no = 0", op.ID).
		Update("last_error_code", "DEVICE_BUSY").Error)
	r, err = f.api.DriveFleetOperation(f.ctx, op.Token, DefaultFleetCaps)
	require.NoError(t, err)
	require.Empty(t, r.Hold)
	rt, err := f.api.FleetOperationRuntimeOf(f.ctx, op)
	require.NoError(t, err)
	require.Empty(t, rt.HoldCode)
	require.Zero(t, rt.PaceIssued)
}

// A snapshot operation's 24-hour dependency pause needs a hold passes kept seeing: one left
// unobserved through a closed activation does not pause the first pass after it reopens, which
// restarts the clock instead; a hold seen within the stall window still pauses.
func TestFleetWaveDependencyPauseNeedsAFreshHold(t *testing.T) {
	for _, tc := range []struct {
		seenAgo time.Duration
		paused  string
	}{{2 * time.Hour, ""}, {time.Minute, FleetPauseDependency}} {
		t.Run(tc.seenAgo.String(), func(t *testing.T) {
			f := newSnapshotCopyFixture(t, 6)
			op := startWaveFixture(t, f)
			now := fleetClock()
			require.NoError(t, f.db.Model(&FleetOperationLine{}).Where("operation_id = ? AND wave_no = 0", op.ID).
				Updates(map[string]any{"attempts": 1, "last_error_code": FleetHoldPostError, "next_attempt_at": now.Add(time.Hour)}).Error)
			require.NoError(t, f.db.Model(&FleetOperation{}).Where("id = ?", op.ID).Update("state_changed_at", now.Add(-26*time.Hour)).Error)
			since := now.Add(-25 * time.Hour).Truncate(time.Second)
			require.NoError(t, f.db.Model(&FleetOperationRuntime{}).Where("operation_id = ?", op.ID).Updates(map[string]any{
				"hold_code": FleetHoldPostError, "hold_since": since, "hold_seen_at": now.Add(-tc.seenAgo)}).Error)
			f.api.PrincipalStanding = &fakeStanding{answer: map[string]bool{alice.Name: true}}
			r, err := f.api.DriveFleetOperation(f.ctx, op.Token, DefaultFleetCaps)
			require.NoError(t, err)
			require.Equal(t, tc.paused, r.Paused)
			if tc.paused != "" {
				return
			}
			require.Equal(t, FleetHoldPostError, r.Hold)
			rt, err := f.api.FleetOperationRuntimeOf(f.ctx, op)
			require.NoError(t, err)
			require.True(t, rt.HoldSince.Time.After(since.Add(24*time.Hour)), "the pass restarts the clock")
		})
	}
}

func TestFleetWaveBarriersAndDispatch(t *testing.T) {
	f := newSnapshotCopyFixture(t, 3)
	op := startWaveFixture(t, f)
	lines := f.lines(op)
	for _, state := range []string{"PLANNED", "DISPATCHING", "POSTING_UNKNOWN", "POSTED"} {
		require.NoError(t, f.db.Model(&lines[0]).Update("posting", state).Error)
		r, err := f.api.finishDriven(f.ctx, &FleetDriveResult{}, op)
		require.NoError(t, err)
		require.False(t, r.Dispatched)
		require.Equal(t, op.ExecutionEpoch, f.op().ExecutionEpoch, state)
	}

	require.NoError(t, f.db.Model(&lines[0]).Update("settlement", "CONFIRMED").Error)
	db := f.api.RDB.DB(core.WithSystemContext(f.ctx))
	require.NoError(t, db.Exec(`CREATE TRIGGER reject_wave BEFORE INSERT ON fleet_operation_events
WHEN NEW.kind='WAVE_OPENED' BEGIN SELECT RAISE(ABORT, 'reject promotion'); END`).Error)
	_, err := f.api.DriveFleetOperation(f.ctx, op.Token, DefaultFleetCaps)
	require.ErrorContains(t, err, "reject promotion")
	require.Equal(t, op.ExecutionEpoch, f.op().ExecutionEpoch)
	var waves []FleetOperationWave
	require.NoError(t, f.db.Where("operation_id = ?", op.ID).Order("wave_no").Find(&waves).Error)
	require.False(t, waves[0].DrainedAt.Valid)
	require.False(t, waves[1].OpenedAt.Valid)
	require.NoError(t, db.Exec("DROP TRIGGER reject_wave").Error)

	for i := 1; i < 3; i++ {
		r, err := f.api.DriveFleetOperation(f.ctx, op.Token, DefaultFleetCaps)
		require.NoError(t, err)
		require.False(t, r.Dispatched)
		require.EqualValues(t, i, f.op().ActiveWave.Int32)
		require.NoError(t, f.db.Model(&lines[i]).Update("posting", "POSTED").Error)
		if i == 1 {
			require.NoError(t, f.db.Model(&lines[i]).Update("settlement", "FAILED").Error)
		}
	}
	require.NoError(t, f.db.Model(op).Update("eff_failure_threshold", 1).Error)
	r, err := f.api.DriveFleetOperation(f.ctx, op.Token, DefaultFleetCaps)
	require.NoError(t, err)
	require.True(t, r.Dispatched)
	require.Equal(t, FleetEvidenceOpen, f.op().Evidence)
	require.False(t, f.op().ClosedAt.Valid)
}

func TestFleetWaveErasedSuccessors(t *testing.T) {
	f := newSnapshotCopyFixture(t, 6)
	op := startWaveFixture(t, f)
	lines := f.lines(op)
	require.NoError(t, f.db.Model(op).Update("eff_failure_threshold", 1).Error)
	require.NoError(t, f.db.Model(&lines[0]).Update("posting", "REFUSED").Error)
	require.NoError(t, f.db.Model(&lines[1]).Update("posting", "POSTED").Error)
	require.NoError(t, f.db.Transaction(func(tx *gorm.DB) error {
		for _, line := range lines[2:] {
			if err := redactFleetDeviceOnTx(tx, uint(line.TargetId.Int64)); err != nil {
				return err
			}
		}
		return nil
	}))

	// No posting remains, but wave zero still needs its evidence.
	r, err := f.api.DriveFleetOperation(f.ctx, op.Token, DefaultFleetCaps)
	require.NoError(t, err)
	require.Empty(t, r.Paused)
	require.Equal(t, op.ExecutionEpoch, f.op().ExecutionEpoch)
	require.NoError(t, f.db.Model(&lines[1]).Update("settlement", "CONFIRMED").Error)
	for wave := 1; wave <= 2; wave++ {
		r, err = f.api.DriveFleetOperation(f.ctx, op.Token, DefaultFleetCaps)
		require.NoError(t, err)
		require.Empty(t, r.Paused)
		require.EqualValues(t, wave, f.op().ActiveWave.Int32)
	}
	r, err = f.api.DriveFleetOperation(f.ctx, op.Token, DefaultFleetCaps)
	require.NoError(t, err)
	require.True(t, r.Dispatched)
	require.Equal(t, FleetDispatchDispatched, f.op().Dispatch)
}

func TestFleetWaveCounterMismatchBeforePosting(t *testing.T) {
	f := newSnapshotCopyFixture(t, 6)
	op := startWaveFixture(t, f)
	line := f.lines(op)[0]
	require.NoError(t, f.db.Model(&line).Updates(map[string]any{"posting": "POSTED", "settlement": "FAILED"}).Error)
	require.NoError(t, f.db.Model(op).Update("eff_failure_threshold", 1).Error)
	// Both levels still cover their targets, but the total hides the
	// failure while another line in the active wave remains eligible.
	require.NoError(t, f.db.Model(&FleetOperationCounter{}).Where("operation_id = ?", op.ID).Update("failures", 0).Error)
	_, err := f.api.DriveFleetOperation(f.ctx, op.Token, DefaultFleetCaps)
	require.ErrorIs(t, err, errFleetWaveState)
	require.Equal(t, op.ExecutionEpoch, f.op().ExecutionEpoch)
}

func TestFleetWaveEvidenceCounts(t *testing.T) {
	// One failure was a refusal at posting. Only the other consumes a posted line.
	b := FleetOperationCountBuckets{
		Posted: 3, Refused: 1, PostTimeRefusals: 1,
		AwaitingEvidence: 1, Ambiguities: 1, Failures: 2,
	}
	require.True(t, b.covers(4))
	b.Ambiguities++
	require.False(t, b.covers(4), "evidence outcomes exceed the posted count")
}

func TestFleetWaveCounterIntegrity(t *testing.T) {
	f := newSnapshotCopyFixture(t, 3)
	op := startWaveFixture(t, f)
	line := f.lines(op)[0]
	require.NoError(t, f.db.Model(&line).Updates(map[string]any{"posting": "POSTED", "settlement": "AMBIGUOUS"}).Error)
	require.NoError(t, f.db.Model(op).Update("eff_ambiguity_threshold", 1).Error)
	// A corrupt total still covers every target. A line recount sees the
	// ambiguity but the counter-backed helper must read the stored value.
	total := f.db.Model(&FleetOperationCounter{}).Where("operation_id = ?", op.ID).Session(&gorm.Session{})
	require.NoError(t, total.Update("ambiguities", 0).Error)
	n, err := fleetAmbiguityCount(f.db, op)
	require.NoError(t, err)
	require.Zero(t, n)
	_, err = f.api.DriveFleetOperation(f.ctx, op.Token, DefaultFleetCaps)
	require.ErrorIs(t, err, errFleetWaveState)
	require.Equal(t, op.ExecutionEpoch, f.op().ExecutionEpoch)
	require.NoError(t, total.Update("ambiguities", 1).Error)
	r, err := f.api.DriveFleetOperation(f.ctx, op.Token, DefaultFleetCaps)
	require.NoError(t, err)
	require.Equal(t, FleetPauseAmbiguity, r.Paused)
	require.NoError(t, total.Delete(&FleetOperationCounter{}).Error)
	_, err = fleetFailureCount(f.db, op)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, err = fleetAmbiguityCount(f.db, op)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, _, err = fleetDriveWork(f.db, op)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

func TestFleetAbortBoundedAndOrdered(t *testing.T) {
	armed(t)
	api, ctx := fleetFixture(t, 2)
	op := running(t, api, ctx, "large", FleetSafetyRequest{})
	db := api.RDB.DB(ctx)
	var posted FleetOperationLine
	require.NoError(t, db.Where("operation_id = ?", op.ID).First(&posted).Error)
	require.NoError(t, db.Model(&posted).Update("posting", "POSTED").Error)
	more := make([]FleetOperationLine, fleetAbortChunk*2)
	for i := range more {
		more[i] = FleetOperationLine{OperationId: int64(op.ID), Ordinal: int32(i + 3), Posting: FleetPostingPlanned}
	}
	require.NoError(t, db.CreateInBatches(&more, 200).Error)
	var planned []uint
	require.NoError(t, db.Model(&FleetOperationLine{}).Where("operation_id = ? AND posting = 'PLANNED'", op.ID).Pluck("id", &planned).Error)
	require.Len(t, planned, len(more)+1)
	unlocked := make(map[uint]bool, len(planned))
	for _, id := range planned {
		unlocked[id] = true
	}
	var sizes []int64
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:abort-pages", func(tx *gorm.DB) {
		if tx.Statement.Table == "fleet_operation_lines" && len(sizes) == 0 {
			require.Contains(t, tx.Statement.SQL.String(), "ORDER BY id LIMIT")
			require.Equal(t, clause.Locking{Strength: "UPDATE"}, tx.Statement.Clauses["FOR"].Expression)
			// Rereading page one must not count toward locking the last page.
			for _, id := range *tx.Statement.Dest.(*[]uint) {
				delete(unlocked, id)
			}
		}
	}))
	require.NoError(t, db.Callback().Update().After("gorm:update").Register("test:abort-updates", func(tx *gorm.DB) {
		if tx.Statement.Table == "fleet_operation_lines" {
			require.Empty(t, unlocked, "abort updated lines before locking all planned IDs")
			sizes = append(sizes, tx.RowsAffected)
		}
	}))
	aborted, err := api.AbortFleetOperation(ctx, op.Token, "operator")
	require.NoError(t, err)
	require.Equal(t, []int64{fleetAbortChunk, fleetAbortChunk, 1}, sizes)
	require.Equal(t, FleetEvidenceOpen, aborted.Evidence)
	var n int64
	require.NoError(t, db.Model(&FleetOperationLine{}).Where("operation_id = ? AND posting = 'CANCELLED'", op.ID).Count(&n).Error)
	require.EqualValues(t, len(more)+1, n)
}
