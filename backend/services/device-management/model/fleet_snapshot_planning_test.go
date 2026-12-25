// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Private planner fixtures also exercise the previous release's v1 writes.
func allowPlannerFixture() bool { return true }

func (api *Api) planFleetSnapshot(ctx context.Context, snapshotID uint, req *FleetOperationCreateRequest, actor string, patch *fleetSnapshotPatch, hooks fleetSnapshotPlanHooks) (*FleetOperation, error) {
	return api.planSnapshot(ctx, allowPlannerFixture, snapshotID, req, actor, patch, hooks)
}

type snapshotPlannerFixture struct {
	t    *testing.T
	api  *Api
	ctx  context.Context
	db   *gorm.DB
	req  *FleetOperationCreateRequest
	snap FleetTargetSnapshot
}

func seedSnapshotPlanner(t *testing.T, api *Api, ctx context.Context, n int, complete bool) snapshotPlannerFixture {
	t.Helper()
	api.FleetCeiling = snapshotTier(t, "{}")
	db := api.RDB.DB(ctx)
	sqlite := db.Dialector.Name() == "sqlite"
	if sqlite {
		// Mirror the counter write of the PostgreSQL statement trigger for
		// this fixture. The generation trigger itself comes from the migration.
		setup := api.RDB.DB(core.WithSystemContext(ctx))
		require.NoError(t, setup.AutoMigrate(&FleetOperationCounter{}, &FleetOperationWave{}, &FleetOperationStripe{}, &FleetOperationFormat{}))
		for range 2 {
			require.NoError(t, schema.NewFleetPlanGenerationSchema().Migrate(setup))
		}
		require.NoError(t, setup.Exec(`CREATE TRIGGER test_snapshot_counter AFTER INSERT ON fleet_operation_lines
WHEN NOT EXISTS (SELECT 1 FROM fleet_operation_formats WHERE tenant_id=NEW.tenant_id AND operation_id=NEW.operation_id)
BEGIN
  INSERT INTO fleet_operation_counters (tenant_id, operation_id, planned) VALUES (NEW.tenant_id, NEW.operation_id, 1)
  ON CONFLICT (tenant_id, operation_id) DO UPDATE SET planned = planned + 1;
  UPDATE fleet_operation_waves SET planned = planned + 1
    WHERE tenant_id = NEW.tenant_id AND operation_id = NEW.operation_id AND wave_no = NEW.wave_no;
END`).Error)
		require.NoError(t, setup.Exec(`CREATE TRIGGER test_stripe_copy AFTER INSERT ON fleet_operation_lines
WHEN EXISTS (SELECT 1 FROM fleet_operation_formats WHERE tenant_id=NEW.tenant_id AND operation_id=NEW.operation_id)
BEGIN
  UPDATE fleet_operation_stripes SET planned=planned+1
    WHERE tenant_id=NEW.tenant_id AND operation_id=NEW.operation_id AND stripe=NEW.id%16 AND wave_no IN (-1,NEW.wave_no);
  SELECT CASE WHEN changes()<>2 THEN RAISE(ABORT, 'missing accounting stripe') END;
END`).Error)
		for _, action := range []string{"UPDATE", "DELETE"} {
			require.NoError(t, setup.Exec(fmt.Sprintf(`CREATE TRIGGER test_snapshot_%s AFTER %s ON fleet_operation_lines
BEGIN
  UPDATE fleet_operation_counters SET planned = planned WHERE tenant_id = OLD.tenant_id AND operation_id = OLD.operation_id
    AND EXISTS (SELECT 1 FROM fleet_operations WHERE id=OLD.operation_id AND (NOT EXISTS (SELECT 1 FROM fleet_operation_formats
      WHERE tenant_id=OLD.tenant_id AND operation_id=OLD.operation_id) OR dispatch IN ('PLANNING','READY')));
END`, action, action)).Error)
		}
	}
	now, err := fleetDBNow(db)
	require.NoError(t, err)
	snap := FleetTargetSnapshot{Token: "snapshot", GroupId: 1, GroupToken: "group",
		DeviceCount: int32(n), CompletedAt: sql.NullTime{Time: now, Valid: complete}, ExpiresAt: now.Add(time.Hour)}
	require.NoError(t, db.Create(&snap).Error)
	// These rows deliberately have no corresponding devices. The planner must
	// preserve the stored IDs and incarnations even when a token is reused.
	if n > 0 && sqlite {
		seed := db.Exec(`WITH RECURSIVE ordinals(n) AS (
			SELECT 1 UNION ALL SELECT n + 1 FROM ordinals WHERE n < ?
		)
		INSERT INTO fleet_target_snapshot_members (tenant_id, snapshot_id, ordinal, device_id, device_incarnation, device_token)
		SELECT ?, ?, n, 999 + n, 1999 + n, printf('d%d', n) FROM ordinals`, n, snap.TenantId, snap.ID)
		require.NoError(t, seed.Error)
		require.EqualValues(t, n, seed.RowsAffected)
	} else if n > 0 {
		members := make([]FleetTargetSnapshotMember, n)
		for i := range members {
			members[i] = FleetTargetSnapshotMember{SnapshotId: int64(snap.ID), Ordinal: int32(i + 1),
				DeviceId: int64(1000 + i), DeviceIncarnation: int64(2000 + i), DeviceToken: fmt.Sprintf("d%d", 1+i)}
		}
		require.NoError(t, db.CreateInBatches(&members, 1000).Error)
	}
	return snapshotPlannerFixture{t, api, ctx, db, setReq("plan"), snap}
}

func (f snapshotPlannerFixture) plan(hooks fleetSnapshotPlanHooks) (*FleetOperation, error) {
	// Each call is a fresh API instance with the same durable store.
	api := NewApi(f.api.RDB)
	api.FleetCeiling = f.api.FleetCeiling
	return api.planFleetSnapshot(f.ctx, f.snap.ID, f.req, "creator", nil, hooks)
}

func (f snapshotPlannerFixture) op() *FleetOperation {
	f.t.Helper()
	op, err := f.api.fleetOperationByToken(f.ctx, f.req.Token)
	require.NoError(f.t, err)
	return op
}

func (f snapshotPlannerFixture) lines(op *FleetOperation) []FleetOperationLine {
	f.t.Helper()
	var lines []FleetOperationLine
	require.NoError(f.t, f.db.Where("operation_id = ?", op.ID).Order("ordinal").Find(&lines).Error)
	return lines
}

type snapshotPlannerUsage struct{ Reserved, Actual, Retained int64 }

func (f snapshotPlannerFixture) usage() snapshotPlannerUsage {
	f.t.Helper()
	var u snapshotPlannerUsage
	var err error
	require.NoError(f.t, f.db.Model(&FleetOperation{}).Select("COALESCE(SUM(target_count), 0)").
		Where("dispatch = ?", FleetDispatchPlanning).Scan(&u.Reserved).Error)
	u.Actual, err = fleetUnpostedLines(f.db)
	require.NoError(f.t, err)
	u.Retained, err = fleetRetainedLines(f.db)
	require.NoError(f.t, err)
	return u
}

type snapshotPlannerJudge func(t *testing.T, assertion string, expected, observed any)

func snapshotPlanErrorCode(err error) string {
	var fe *FleetOperationError
	if errors.As(err, &fe) {
		return fe.Code
	}
	if err != nil {
		return err.Error()
	}
	return ""
}

var errSnapshotTestInterrupted = errors.New("connection lost during planning")

func snapshotPlannerReplay(f snapshotPlannerFixture, judge snapshotPlannerJudge) {
	op, err := f.plan(fleetSnapshotPlanHooks{})
	require.NoError(f.t, err)
	require.Equal(f.t, int32(2), op.DriverProtocol)
	require.NoError(f.t, f.api.expireFleetTargetSnapshot(f.ctx, f.snap.ID))
	require.NoError(f.t, f.api.purgeFleetTargetSnapshot(f.ctx, f.snap.ID))
	replay, err := f.plan(fleetSnapshotPlanHooks{})
	require.NoError(f.t, err)
	f.req.ConfigSet.Key = "changed"
	_, intentChange := f.plan(fleetSnapshotPlanHooks{})
	f.req.ConfigSet.Key = "site"
	f.snap.ID++
	_, sourceChange := f.plan(fleetSnapshotPlanHooks{})
	type verdict struct {
		SameID, SameDigest             bool
		IntentConflict, SourceConflict string
		Usage                          snapshotPlannerUsage
	}
	n := int64(f.snap.DeviceCount)
	judge(f.t, "snapshot-bound replay", verdict{true, true, FleetCodeConflict, FleetCodeConflict, snapshotPlannerUsage{0, n, n}},
		verdict{op.ID == replay.ID, op.ContractDigest == replay.ContractDigest, snapshotPlanErrorCode(intentChange), snapshotPlanErrorCode(sourceChange), f.usage()})
}

func snapshotPlannerAfterCommit(f snapshotPlannerFixture, judge snapshotPlannerJudge) {
	_, err := f.plan(fleetSnapshotPlanHooks{afterCommit: func() error { return errSnapshotTestInterrupted }})
	require.ErrorIs(f.t, err, errSnapshotTestInterrupted)
	prefix := f.op()
	require.NotNil(f.t, prefix)
	lines := f.lines(prefix)
	charged := f.usage()
	ready, resumeErr := f.plan(fleetSnapshotPlanHooks{})
	total := int64(f.snap.DeviceCount)
	ordered := false
	if ready != nil {
		all := f.lines(ready)
		ordered = len(all) == int(total)
		for i, l := range all {
			ordered = ordered && l.Ordinal == int32(i+1) && l.TargetId.Valid && l.TargetId.Int64 == int64(1000+i) &&
				l.TargetIncarnation.Valid && l.TargetIncarnation.Int64 == int64(2000+i) && l.TargetKey == fmt.Sprintf("d%d", i+1)
		}
	}
	type verdict struct {
		Cursor, Copied   int32
		Prefix           int
		Pending, Sealed  snapshotPlannerUsage
		Resumed, Ordered bool
	}
	judge(f.t, "restart preserves checkpoint, frozen identities and charge",
		verdict{fleetSnapshotPlanChunk, fleetSnapshotPlanChunk, fleetSnapshotPlanChunk, snapshotPlannerUsage{total, 0, total},
			snapshotPlannerUsage{0, total, total}, true, true},
		verdict{prefix.PlanningCursor.Int32, prefix.PlanningCopied.Int32, len(lines), charged, f.usage(),
			resumeErr == nil && ready != nil && ready.ID == prefix.ID && ready.Dispatch == FleetDispatchReady && ready.ContractDigest != "", ordered})
}

func snapshotPlannerRollback(f snapshotPlannerFixture, judge snapshotPlannerJudge) {
	_, interrupted := f.plan(fleetSnapshotPlanHooks{beforeCommit: func(*gorm.DB) error { return errSnapshotTestInterrupted }})
	op := f.op()
	require.NotNil(f.t, op)
	lines, pending := f.lines(op), f.usage()
	replayed, retryErr := f.plan(fleetSnapshotPlanHooks{})
	type verdict struct {
		RolledBack, DigestStillSeed bool
		Cursor, Copied              int32
		Lines                       int
		Dispatch                    string
		Pending, Sealed             snapshotPlannerUsage
		Recovered                   bool
	}
	n := int64(f.snap.DeviceCount)
	judge(f.t, "range and checkpoint roll back together",
		verdict{true, true, 0, 0, 0, FleetDispatchPlanning, snapshotPlannerUsage{n, 0, n}, snapshotPlannerUsage{0, n, n}, true},
		verdict{errors.Is(interrupted, errSnapshotTestInterrupted), op.PlanningDigest.String == op.RequestDigest,
			op.PlanningCursor.Int32, op.PlanningCopied.Int32, len(lines), op.Dispatch, pending, f.usage(),
			retryErr == nil && replayed != nil && replayed.ID == op.ID && replayed.Dispatch == FleetDispatchReady})
}

func snapshotPlannerDuplicate(f snapshotPlannerFixture, judge snapshotPlannerJudge) {
	_, err := f.plan(fleetSnapshotPlanHooks{afterCommit: func() error { return errSnapshotTestInterrupted }})
	require.ErrorIs(f.t, err, errSnapshotTestInterrupted)
	op := f.op()
	require.NotNil(f.t, op)
	duplicate := FleetOperationLine{OperationId: int64(op.ID), Ordinal: fleetSnapshotPlanChunk + 1, Posting: FleetPostingPlanned,
		TargetId: sql.NullInt64{Int64: 9999, Valid: true}, TargetIncarnation: sql.NullInt64{Int64: 9999, Valid: true}}
	require.NoError(f.t, f.db.Create(&duplicate).Error)
	_, err = f.plan(fleetSnapshotPlanHooks{})
	current := f.op()
	require.NotNil(f.t, current)
	type verdict struct {
		Refused, SameCheckpoint bool
		Lines                   int
	}
	judge(f.t, "duplicate ordinal refuses the whole range", verdict{true, true, fleetSnapshotPlanChunk + 1},
		verdict{err != nil, op.PlanningDigest == current.PlanningDigest && op.PlanningCursor == current.PlanningCursor &&
			op.PlanningCopied == current.PlanningCopied && op.Dispatch == current.Dispatch, len(f.lines(current))})
}

func snapshotPlannerIncomplete(f snapshotPlannerFixture, judge snapshotPlannerJudge) {
	_, err := f.plan(fleetSnapshotPlanHooks{})
	type verdict struct {
		Code     string
		NoHeader bool
		Usage    snapshotPlannerUsage
	}
	judge(f.t, "incomplete snapshot leaves no reservation", verdict{FleetCodeSnapshotIncomplete, true, snapshotPlannerUsage{}},
		verdict{snapshotPlanErrorCode(err), f.op() == nil, f.usage()})
}

func snapshotPlannerVerification(f snapshotPlannerFixture, judge snapshotPlannerJudge, changeSource bool) {
	_, err := f.plan(fleetSnapshotPlanHooks{afterCommit: func() error { return errSnapshotTestInterrupted }})
	require.ErrorIs(f.t, err, errSnapshotTestInterrupted)
	op := f.op()
	require.NotNil(f.t, op)
	if changeSource {
		require.NoError(f.t, f.db.Model(&FleetTargetSnapshotMember{}).Where("snapshot_id = ? AND ordinal = 1", f.snap.ID).
			Update("device_incarnation", 9999).Error)
	} else {
		require.NoError(f.t, f.db.Model(&FleetOperationLine{}).Where("operation_id = ? AND ordinal = 1", op.ID).
			Update("target_incarnation", 9999).Error)
	}
	_, err = f.plan(fleetSnapshotPlanHooks{})
	current := f.op()
	require.NotNil(f.t, current)
	source := "durable copy"
	if changeSource {
		source = "snapshot source"
	}
	judge(f.t, "seal independently verifies the "+source, FleetCodeSnapshotIncomplete+"/PLANNING/",
		snapshotPlanErrorCode(err)+"/"+current.Dispatch+"/"+current.ContractDigest)
}

func snapshotPlannerRefusals(f snapshotPlannerFixture, judge snapshotPlannerJudge) {
	f.api.FleetCeiling = snapshotTier(f.t, `{"fleetTargetsPerOperation":100000,"fleetUnpostedLines":100000}`)
	oversized, err := f.plan(fleetSnapshotPlanHooks{})
	// The resolver itself tops out at 100,000. Inject a higher tenant limit
	// at reservation so the tenant check alone cannot satisfy this assertion.
	tenant, _ := core.TenantFromContext(f.ctx)
	limits, resolveErr := f.api.FleetCeiling.Resolve(f.ctx, tenant)
	require.NoError(f.t, resolveErr)
	limits.TargetsPerOperation = 100_001
	input := fleetSnapshotPlanRequest{Tenant: tenant, SnapshotID: f.snap.ID, Kind: f.req.Kind, Intent: f.req.ConfigSet}
	_, capErr := f.api.reserveFleetSnapshotPlan(f.ctx, f.req.Token, input, "{}", "oversize", limits, allowPlannerFixture)
	requireFleetCode(f.t, capErr, FleetCodeOperationTooLarge)

	foreign := core.WithTenant(f.ctx, "foreign")
	_, foreignErr := f.api.planFleetSnapshot(foreign, f.snap.ID, f.req, "creator", nil, fleetSnapshotPlanHooks{})
	scoped := auth.WithClaims(f.ctx, &auth.Claims{ScopeAnchors: []string{"group:group"}})
	_, scopedErr := f.api.planFleetSnapshot(scoped, f.snap.ID, f.req, "creator", nil, fleetSnapshotPlanHooks{})
	require.NoError(f.t, f.api.expireFleetTargetSnapshot(f.ctx, f.snap.ID))
	_, expiredErr := f.plan(fleetSnapshotPlanHooks{})
	foreignOp, errScope := f.api.fleetOperationByToken(foreign, f.req.Token)
	require.NoError(f.t, errScope)
	type verdict struct {
		TooLarge, Foreign, Scoped, Expired string
		NoHeader                           bool
	}
	judge(f.t, "oversized, out-of-scope and expired snapshots never reserve",
		verdict{FleetCodeOperationTooLarge, FleetCodeSnapshotNotFound, FleetCodeSnapshotNotFound, FleetCodeSnapshotNotFound, true},
		verdict{snapshotPlanErrorCode(err), snapshotPlanErrorCode(foreignErr), snapshotPlanErrorCode(scopedErr),
			snapshotPlanErrorCode(expiredErr), oversized == nil && f.op() == nil && foreignOp == nil})
}

func snapshotPlannerCheckExpiry(f snapshotPlannerFixture, judge snapshotPlannerJudge, racingErr error, baseline snapshotPlannerUsage) {
	op := f.op()
	require.NotNil(f.t, op)
	require.NoError(f.t, f.api.expireFleetSnapshotPlan(f.ctx, op.ID))
	_, againErr := f.plan(fleetSnapshotPlanHooks{})
	var events int64
	require.NoError(f.t, f.db.Model(&FleetOperationEvent{}).Where("operation_id = ? AND kind = ?", op.ID, fleetEventExpire).Count(&events).Error)
	type verdict struct {
		Dispatch              string
		Prefix                int
		Events                int64
		Expired, RetryExpired bool
		Usage                 snapshotPlannerUsage
	}
	judge(f.t, "expiry releases the exact charge once and fences resume",
		verdict{FleetDispatchAborted, 0, 1, true, true, baseline},
		verdict{op.Dispatch, len(f.lines(op)), events, errors.Is(racingErr, errFleetSnapshotPlanExpired),
			errors.Is(againErr, errFleetSnapshotPlanExpired), f.usage()})
}

// snapshotPlannerBackgroundRecovery strands a plan the way a crash does (after a chunk
// commit, or sealed READY with nobody to start it), lets its deadline pass, and recovers it
// through the real expiry worker, never through a planner call. The charge returns to the
// baseline exactly, the partial or sealed copy is gone, and a second pass finds nothing.
func snapshotPlannerBackgroundRecovery(f snapshotPlannerFixture, judge snapshotPlannerJudge, sealed bool) {
	baseline := f.usage()
	hooks := fleetSnapshotPlanHooks{afterCommit: func() error { return errSnapshotTestInterrupted }}
	if sealed {
		hooks = fleetSnapshotPlanHooks{}
	}
	_, err := f.plan(hooks)
	if sealed {
		require.NoError(f.t, err)
	} else {
		require.ErrorIs(f.t, err, errSnapshotTestInterrupted)
	}
	snapshotPlannerRecover(f, judge, sealed, baseline)
}

func snapshotPlannerRecover(f snapshotPlannerFixture, judge snapshotPlannerJudge, sealed bool, baseline snapshotPlannerUsage) {
	f.t.Helper()
	op := f.op()
	require.NotNil(f.t, op)
	held := f.usage()
	require.NotEqual(f.t, baseline, held, "the stranded plan must hold a charge")
	now, err := fleetDBNow(f.db)
	require.NoError(f.t, err)
	require.NoError(f.t, f.db.Model(op).Update("expires_at", now.Add(-time.Minute)).Error)
	// Allow one pass per committed page, then replay expiry to check idempotence.
	for left := op.PlanningCopied.Int32; left > 0; left -= fleetSnapshotPlanChunk {
		require.NoError(f.t, f.api.SweepExpiredFleetOperations(f.ctx))
		if f.op().Dispatch == FleetDispatchAborted {
			break
		}
	}
	require.NoError(f.t, f.api.SweepExpiredFleetOperations(f.ctx))
	after := f.op()
	var events int64
	require.NoError(f.t, f.db.Model(&FleetOperationEvent{}).Where("operation_id = ? AND kind = ?", op.ID, fleetEventExpire).Count(&events).Error)
	reason := FleetAbortPlanningDropped
	if sealed {
		reason = FleetAbortExpiredUnstarted
	}
	from := FleetDispatchPlanning
	if sealed {
		from = FleetDispatchReady
	}
	observed := snapshotPlannerRecovery{From: op.Dispatch, Dispatch: after.Dispatch, Reason: after.PauseReason,
		Lines: len(f.lines(after)), Events: events, Usage: f.usage()}
	// The tombstone then ages out through retention like any closed operation's, and not before.
	for i, at := range []time.Duration{0, fleetTombstoneRetention + time.Hour} {
		require.NoError(f.t, f.api.RetainFleetOperations(f.ctx, now.Add(at)))
		require.NoError(f.t, f.db.Model(&FleetOperation{}).Where("id = ?", op.ID).Count(&observed.Retained[i]).Error)
	}
	judge(f.t, "the expiry worker recovers a stranded plan's charge and retention ages out its tombstone",
		snapshotPlannerRecovery{From: from, Dispatch: FleetDispatchAborted, Reason: reason, Lines: 0, Events: 1,
			Usage: baseline, Retained: [2]int64{1, 0}}, observed)
}

// snapshotPlannerRecovery is one judged verdict: the controls harness reads exactly one per test.
type snapshotPlannerRecovery struct {
	From, Dispatch, Reason string
	Lines                  int
	Events                 int64
	Usage                  snapshotPlannerUsage
	Retained               [2]int64
}

func TestSnapshotPlannerTransactions(t *testing.T) {
	for _, tc := range []struct {
		name     string
		count    int
		complete bool
		check    func(snapshotPlannerFixture, snapshotPlannerJudge)
	}{
		{"replay", 2, true, snapshotPlannerReplay},
		{"after-commit", fleetSnapshotPlanChunk + 3, true, snapshotPlannerAfterCommit},
		{"rollback", fleetSnapshotPlanChunk + 3, true, snapshotPlannerRollback},
		{"duplicate", fleetSnapshotPlanChunk + 3, true, snapshotPlannerDuplicate},
		{"incomplete", 2, false, snapshotPlannerIncomplete},
		{"source-verification", 2, true, func(f snapshotPlannerFixture, j snapshotPlannerJudge) { snapshotPlannerVerification(f, j, true) }},
		{"durable-verification", 2, true, func(f snapshotPlannerFixture, j snapshotPlannerJudge) { snapshotPlannerVerification(f, j, false) }},
		{"refusals", 100_001, true, snapshotPlannerRefusals},
		{"abandoned-recovery", fleetSnapshotPlanChunk + 3, true, func(f snapshotPlannerFixture, j snapshotPlannerJudge) {
			snapshotPlannerBackgroundRecovery(f, j, false)
		}},
		{"sealed-recovery", 2, true, func(f snapshotPlannerFixture, j snapshotPlannerJudge) {
			snapshotPlannerBackgroundRecovery(f, j, true)
		}},
		{"expiry", fleetSnapshotPlanChunk + 3, true, func(f snapshotPlannerFixture, j snapshotPlannerJudge) {
			_, err := f.plan(fleetSnapshotPlanHooks{afterCommit: func() error { return f.api.expireFleetTargetSnapshot(f.ctx, f.snap.ID) }})
			snapshotPlannerCheckExpiry(f, j, err, snapshotPlannerUsage{})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api, ctx := fleetFixture(t, 1)
			require.NoError(t, api.RDB.DB(core.WithSystemContext(ctx)).AutoMigrate(&FleetTargetSnapshot{}, &FleetTargetSnapshotMember{}))
			tc.check(seedSnapshotPlanner(t, api, ctx, tc.count, tc.complete), func(t *testing.T, assertion string, expected, observed any) {
				t.Helper()
				require.Equal(t, expected, observed, assertion)
			})
		})
	}
}

func TestSnapshotPlanRequiresProtocolTwoAndStaysDormant(t *testing.T) {
	require.Equal(t, ledger.DriverProtocol(2), ledger.SupportedDriverProtocol)
	require.Equal(t, ledger.DriverProtocol(2), ledger.RequiredProtocol(ledger.ProtocolFeatures{Snapshot: true}))
	require.False(t, fleetCanDrive(FleetKindConfigSet, 2, fleetTargetKindSnapshot))
}

func TestSnapshotPlanPostingFences(t *testing.T) {
	t.Run("before-start", func(t *testing.T) {
		e := postFixture(t, "v1", false)
		require.NoError(t, e.api.RDB.DB(e.ctx).Model(e.op).Update("dispatch", FleetDispatchReady).Error)
		require.Equal(t, FleetPostFenceRefused, e.post(t).Outcome)
		require.Equal(t, FleetPostingPlanned, e.reload(t).Posting)
		_, present := attrOf(t, e)
		require.False(t, present)
	})
	t.Run("foreground-erasure", func(t *testing.T) {
		e := postFixture(t, "v1", false)
		db := e.api.RDB.DB(e.ctx)
		require.NoError(t, db.Model(e.op).Update("driver_protocol", 2).Error)
		require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
			return redactFleetDeviceOnTx(tx, e.dev.ID)
		}))
		line := e.reload(t)
		require.True(t, line.RedactedAt.Valid)
		require.Empty(t, line.TargetKey)
		require.Equal(t, "TARGET_ERASED", line.Code)
	})
}
