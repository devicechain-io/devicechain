// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestSnapshotFrozenWaves(t *testing.T) {
	f := newSnapshotCopyFixture(t, 1003)
	f.req.ConfigSet = nil
	patch := snapshotPatchFixture()
	patch.Waves = []fleetSnapshotWave{
		{Name: "last", DeviceTokens: []string{"d1003"}},
		{Name: "half", Percentage: 50},
		{Name: "rest", Percentage: 100},
	}
	plan := func(h fleetSnapshotPlanHooks) (*FleetOperation, error) {
		return f.api.planFleetSnapshot(f.ctx, f.snap.ID, f.req, "creator", patch, h)
	}
	_, err := plan(fleetSnapshotPlanHooks{afterCommit: func() error { return errSnapshotTestInterrupted }})
	require.ErrorIs(t, err, errSnapshotTestInterrupted)
	op := f.op()
	var waves []FleetOperationWave
	require.NoError(t, f.db.Where("operation_id = ?", op.ID).Order("wave_no").Find(&waves).Error)
	require.Len(t, waves, 3)
	for i, size := range []int32{1, 501, 501} {
		require.EqualValues(t, i, waves[i].WaveNo)
		require.Equal(t, size, waves[i].FrozenSize)
		require.False(t, waves[i].OpenedAt.Valid)
	}
	op, err = plan(fleetSnapshotPlanHooks{})
	require.NoError(t, err)
	lines := f.lines(op)
	for i, l := range lines {
		want := 1
		if i == 1002 {
			want = 0
		} else if i >= 501 {
			want = 2
		}
		require.True(t, l.WaveNo.Valid)
		require.EqualValues(t, want, l.WaveNo.Int32, "ordinal %d", l.Ordinal)
	}
	require.NoError(t, f.api.expireFleetTargetSnapshot(f.ctx, f.snap.ID))
	require.NoError(t, f.api.purgeFleetTargetSnapshot(f.ctx, f.snap.ID))
	check := func() error {
		_, err := f.api.reviewFleetSnapshotPlan(f.ctx, op.ID, op.ContractDigest)
		return err
	}
	require.NoError(t, check())
	for _, column := range []string{"opened_at", "drained_at"} {
		require.NoError(t, f.db.Model(&waves[0]).Where("wave_no = 0").Update(column, time.Now().UTC()).Error)
		require.ErrorIs(t, check(), errFleetSnapshotReviewChanged, column)
		require.NoError(t, f.db.Model(&waves[0]).Where("wave_no = 0").Update(column, nil).Error)
	}
	require.NoError(t, check())
	require.NoError(t, f.db.Model(&waves[0]).Where("wave_no = 0").Update("frozen_size", 2).Error)
	require.ErrorIs(t, check(), errFleetSnapshotReviewChanged)
}

func TestSnapshotInvalidFrozenWaves(t *testing.T) {
	for _, canary := range [][]string{{"outside"}, {"d1", "d2"}} {
		f := newSnapshotCopyFixture(t, 2)
		f.req.ConfigSet = nil
		patch := snapshotPatchFixture()
		patch.Waves[0].DeviceTokens = canary
		_, err := f.api.planFleetSnapshot(f.ctx, f.snap.ID, f.req, "creator", patch, fleetSnapshotPlanHooks{})
		requireFleetCode(t, err, FleetCodeInvalidRequest)
		require.Equal(t, snapshotPlannerUsage{}, f.usage())
		require.Nil(t, f.op())
		patch.Waves[0].DeviceTokens = []string{"d1"}
		_, err = f.api.planFleetSnapshot(f.ctx, f.snap.ID, f.req, "creator", patch, fleetSnapshotPlanHooks{})
		require.NoError(t, err, "a corrected request can reuse the token")
	}
}

func TestSnapshotSealBindsWaveAndIntent(t *testing.T) {
	for _, change := range []string{"wave", "intent"} {
		t.Run(change, func(t *testing.T) {
			f := newSnapshotCopyFixture(t, 2)
			_, err := f.plan(fleetSnapshotPlanHooks{afterCommit: func() error { return errSnapshotTestInterrupted }})
			require.ErrorIs(t, err, errSnapshotTestInterrupted)
			op := f.op()
			line := f.lines(op)[0]
			require.True(t, line.WaveNo.Valid)
			require.Zero(t, line.WaveNo.Int32)
			if change == "wave" {
				require.NoError(t, f.db.Model(&line).Update("wave_no", nil).Error)
			} else {
				require.NoError(t, f.db.Model(op).Update("intent", "{}").Error)
			}
			_, err = f.plan(fleetSnapshotPlanHooks{})
			requireFleetCode(t, err, FleetCodeSnapshotIncomplete)
			require.Empty(t, f.op().ContractDigest)
		})
	}
}

func TestSnapshotVerificationRestart(t *testing.T) {
	for _, change := range []string{"none", "identity", "erasure", "source"} {
		t.Run(change, func(t *testing.T) {
			checkSnapshotVerificationRestart(t, newSnapshotCopyFixture(t, 1003), change, func(t *testing.T, assertion string, expected, observed any) {
				require.Equal(t, expected, observed, assertion)
			})
		})
	}
}

func checkSnapshotVerificationRestart(t *testing.T, f snapshotPlannerFixture, change string, judge snapshotPlannerJudge) {
	t.Helper()
	_, err := f.plan(fleetSnapshotPlanHooks{afterCommit: func() error {
		if f.op().PlanningCopied.Int32 == f.snap.DeviceCount {
			return errSnapshotTestInterrupted
		}
		return nil
	}})
	require.ErrorIs(t, err, errSnapshotTestInterrupted)
	op := f.op()
	var plan fleetSnapshotCopy
	require.NoError(t, json.Unmarshal([]byte(op.PlanningSpec.String), &plan.fleetSnapshotPlanRequest))
	tenant, _ := core.TenantFromContext(f.ctx)
	next, copied, err := f.api.fleetSnapshotPlanStep(f.ctx, tenant, op.ID, &plan, nil)
	require.NoError(t, err)
	require.False(t, copied)
	require.Equal(t, FleetDispatchPlanning, next.Dispatch)
	var runtime FleetOperationRuntime
	require.NoError(t, f.db.Where("operation_id = ?", op.ID).First(&runtime).Error)
	require.EqualValues(t, 1000, runtime.VerifiedCursor.Int32)
	require.NotEmpty(t, runtime.VerifiedDigest.String)
	switch change {
	case "source":
		require.NoError(t, f.db.Model(&FleetTargetSnapshotMember{}).Where("snapshot_id = ? AND ordinal = 1", f.snap.ID).
			Update("device_incarnation", 99999).Error)
	case "identity":
		require.NoError(t, f.db.Model(&FleetOperationLine{}).Where("operation_id = ? AND ordinal = 1", op.ID).
			Update("target_incarnation", 99999).Error)
	case "erasure":
		require.NoError(t, f.db.Transaction(func(tx *gorm.DB) error { return redactFleetDeviceOnTx(tx, 1000) }))
	}
	ready, err := f.plan(fleetSnapshotPlanHooks{})
	if change == "none" {
		require.NoError(t, err)
		require.Equal(t, FleetDispatchReady, ready.Dispatch)
		return
	}
	current := f.op()
	judge(t, "a changed verified prefix prevents sealing", FleetCodeSnapshotIncomplete+"/PLANNING/",
		snapshotPlanErrorCode(err)+"/"+current.Dispatch+"/"+current.ContractDigest)
}

func TestSnapshotCleanupRestart(t *testing.T) {
	for _, sealed := range []bool{false, true} {
		f := newSnapshotCopyFixture(t, 2003)
		_, err := f.plan(fleetSnapshotPlanHooks{afterCommit: func() error {
			if !sealed && f.op().PlanningCopied.Int32 == 2000 {
				return errSnapshotTestInterrupted
			}
			return nil
		}})
		if sealed {
			require.NoError(t, err)
		} else {
			require.ErrorIs(t, err, errSnapshotTestInterrupted)
		}
		op := f.op()
		require.NoError(t, f.db.Model(op).Update("expires_at", time.Now().Add(-time.Minute)).Error)
		require.NoError(t, f.api.expireFleetSnapshotPlan(f.ctx, op.ID))
		current := f.op()
		require.Equal(t, FleetDispatchPlanning, current.Dispatch)
		require.Len(t, f.lines(current), int(op.PlanningCopied.Int32)-1000)
		require.Equal(t, snapshotPlannerUsage{Reserved: 2003, Retained: 2003}, f.usage())
		var runtime FleetOperationRuntime
		require.NoError(t, f.db.Where("operation_id = ?", op.ID).First(&runtime).Error)
		require.True(t, runtime.CleanupPending)
		require.False(t, runtime.VerifiedCursor.Valid)
		require.NoError(t, f.api.SweepExpiredFleetOperations(f.ctx))
		require.Equal(t, FleetDispatchAborted, f.op().Dispatch)
		reason := FleetAbortPlanningDropped
		if sealed {
			reason = FleetAbortExpiredUnstarted
		}
		require.Equal(t, reason, f.op().PauseReason)
		require.Empty(t, f.lines(op))
		require.Equal(t, snapshotPlannerUsage{}, f.usage())
		require.NoError(t, f.db.Where("operation_id = ?", op.ID).First(&runtime).Error)
		require.False(t, runtime.CleanupPending)
		require.Equal(t, fleetTargetKindSnapshot, f.op().TargetKind)
		var events, waves int64
		require.NoError(t, f.db.Model(&FleetOperationEvent{}).Where("operation_id = ? AND kind = ?", op.ID, fleetEventExpire).Count(&events).Error)
		require.EqualValues(t, 1, events)
		require.NoError(t, f.db.Model(&FleetOperationWave{}).Where("operation_id = ?", op.ID).Count(&waves).Error)
		require.Zero(t, waves)
	}
}

func TestSnapshotCleanupExcludesPreviousWorker(t *testing.T) {
	f := newSnapshotCopyFixture(t, 2003)
	op, err := f.plan(fleetSnapshotPlanHooks{})
	require.NoError(t, err)
	now, err := fleetDBNow(f.db)
	require.NoError(t, err)
	require.NoError(t, f.db.Model(op).Update("expires_at", now.Add(-time.Minute)).Error)
	// Freeze both v1.16 predicates, including the recheck for a worker
	// which selected the operation before the new worker got the fence.
	for _, remaining := range []int{2003, 1003, 3} {
		current := f.op()
		require.Len(t, f.lines(current), remaining)
		var selected int64
		require.NoError(t, f.db.Model(&FleetOperation{}).Where(`kind = ? AND driver_protocol = 2 AND target_kind = 'SNAPSHOT'
			AND snapshot_id IS NOT NULL AND dispatch IN ('PLANNING','READY') AND expires_at IS NOT NULL AND expires_at <= ?`,
			FleetKindConfigSet, now.Add(time.Hour)).Count(&selected).Error)
		require.Equal(t, remaining == 2003, selected == 1)
		require.Equal(t, remaining == 2003, current.Kind == FleetKindConfigSet && current.DriverProtocol == 2 &&
			current.TargetKind == "SNAPSHOT" && current.SnapshotId.Valid)
		require.NoError(t, f.api.expireFleetSnapshotPlan(f.ctx, op.ID))
	}
	require.Equal(t, FleetAbortExpiredUnstarted, f.op().PauseReason)
}
