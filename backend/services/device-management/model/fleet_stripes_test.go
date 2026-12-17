// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func convergeStripedFixture(t *testing.T, api *Api) {
	t.Helper()
	activateSnapshotFixture(t, api)
	c, clock := newScaleCensus()
	api.snapshotScale = c
	pods := []SnapshotScalePod{scalePod("self")}
	c.inventory = func(context.Context) ([]SnapshotScalePod, error) { return pods, nil }
	settle(t, c, clock, pods)
}

func activateStripedFixture(t *testing.T, api *Api) {
	t.Helper()
	convergeStripedFixture(t, api)
	require.NoError(t, api.ConfigureFleetStriping(func(string) string { return "true" }))
}

func newStripedPlan(t *testing.T, n int) (snapshotPlannerFixture, *FleetOperation) {
	t.Helper()
	armed(t)
	f := newSnapshotCopyFixture(t, n)
	activateStripedFixture(t, f.api)
	op, err := f.api.CreateFleetSnapshotOperation(f.ctx, &f.snap.Token, f.req, nil, nil, "creator")
	require.NoError(t, err)
	requireStripedFormat(t, f, op, true)
	installWaveRecount(t, f)
	return f, op
}

func TestFleetStripingNeedsTheDigestCensus(t *testing.T) {
	armed(t)
	f := newSnapshotCopyFixture(t, 2)
	activateSnapshotFixture(t, f.api)
	require.NoError(t, f.api.ConfigureFleetStriping(func(string) string { return "true" }))
	op, err := f.api.CreateFleetSnapshotOperation(f.ctx, &f.snap.Token, f.req, nil, nil, "creator")
	require.NoError(t, err)
	requireStripedFormat(t, f, op, false)
	var n int64
	require.NoError(t, f.db.Model(&FleetOperationStripe{}).Count(&n).Error)
	require.Zero(t, n)
}

func TestFleetStripingDefaultOffAfterConvergence(t *testing.T) {
	armed(t)
	f := newSnapshotCopyFixture(t, 2)
	convergeStripedFixture(t, f.api)
	require.Error(t, f.api.ConfigureFleetStriping(func(string) string { return "yes" }))
	require.NoError(t, f.api.ConfigureFleetStriping(func(string) string { return "" }))
	op, err := f.api.CreateFleetSnapshotOperation(f.ctx, &f.snap.Token, f.req, nil, nil, "creator")
	require.NoError(t, err)
	var n int64
	require.NoError(t, f.db.Model(&FleetOperationStripe{}).Where("operation_id = ?", op.ID).Count(&n).Error)
	require.Zero(t, n)
}

// The lease is open throughout: only the read made inside the reservation can tell.
func TestFleetStripingReadsTheInventoryInsideTheReservation(t *testing.T) {
	old := scalePod("old")
	old.ImageID = "registry/device-management@sha256:old"
	for name, tc := range map[string]struct {
		pods      []SnapshotScalePod
		err       error
		slow      time.Duration
		activated bool
	}{
		"predecessor":       {pods: []SnapshotScalePod{scalePod("self"), old}},
		"failed read":       {err: errors.New("unreachable"), activated: true},
		"slow clean answer": {pods: []SnapshotScalePod{scalePod("self")}, slow: snapshotScaleReadBound + 1, activated: true},
	} {
		t.Run(name, func(t *testing.T) {
			armed(t)
			f := newSnapshotCopyFixture(t, 2)
			activateStripedFixture(t, f.api)
			c := f.api.snapshotScale
			reads, now := 0, c.now()
			c.now = func() time.Time { return now }
			c.inventory = func(context.Context) ([]SnapshotScalePod, error) {
				reads++
				now = now.Add(tc.slow)
				return tc.pods, tc.err
			}
			_, err := f.api.CreateFleetSnapshotOperation(f.ctx, &f.snap.Token, f.req, nil, nil, "creator")
			require.ErrorIs(t, err, errSnapshotInactive)
			require.Equal(t, 1, reads)
			require.Equal(t, tc.activated, c.activated())
			for _, model := range []any{&FleetOperation{}, &FleetOperationFormat{}, &FleetOperationRuntime{}} {
				var n int64
				require.NoError(t, f.db.Model(model).Count(&n).Error)
				require.Zero(t, n, "%T", model)
			}
		})
	}
}

func requireStripedFormat(t *testing.T, f snapshotPlannerFixture, op *FleetOperation, want bool) {
	t.Helper()
	striped, err := fleetStriped(f.db, op)
	require.NoError(t, err)
	require.Equal(t, want, striped)
}

func startStripedWaves(t *testing.T, f snapshotPlannerFixture) *FleetOperation {
	t.Helper()
	armed(t)
	activateStripedFixture(t, f.api)
	f.req.ConfigSet = nil
	patch := snapshotPatchFixture()
	patch.Waves = []fleetSnapshotWave{{Name: "first", Percentage: 50}, {Name: "last", Percentage: 100}}
	op, err := f.api.planFleetSnapshot(f.ctx, f.snap.ID, f.req, "creator", patch, fleetSnapshotPlanHooks{})
	require.NoError(t, err)
	requireStripedFormat(t, f, op, true)
	if f.db.Dialector.Name() == "sqlite" {
		installWaveRecount(t, f)
	} else {
		cleanupFleetTestOperation(t, f.api, f.ctx, op.Token)
	}
	// A reader on a replica with creation disabled must still honor the selector.
	require.NoError(t, f.api.ConfigureFleetStriping(func(string) string { return "false" }))
	op, err = f.api.StartFleetOperation(f.ctx, op.Token, op.ContractDigest, alice)
	require.NoError(t, err)
	require.NoError(t, f.db.Model(op).Update("eff_failure_threshold", 1).Error)
	return op
}

func TestFleetStripedPromotionLocksThresholdTotal(t *testing.T) {
	f := newSnapshotCopyFixture(t, 2)
	op := startStripedWaves(t, f)
	line := f.lines(op)[0]
	require.NoError(t, f.db.Model(&line).Updates(map[string]any{"posting": "POSTED", "settlement": "FAILED"}).Error)
	locked := false
	require.NoError(t, f.db.Callback().Query().Before("gorm:query").Register("test:promotion-lock", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*[]FleetOperationStripe); ok {
			lock, _ := tx.Statement.Clauses["FOR"].Expression.(clause.Locking)
			locked = lock.Strength == "UPDATE"
		}
	}))
	_, err := f.api.finishDriven(f.ctx, &FleetDriveResult{}, op)
	require.NoError(t, err)
	require.True(t, locked)
	cur := f.op()
	require.Equal(t, FleetDispatchPaused, cur.Dispatch)
	require.Equal(t, FleetPauseFailureThreshold, cur.PauseReason)
	require.Zero(t, cur.ActiveWave.Int32)
}

func TestFleetStripedReadersAndRecount(t *testing.T) {
	f, op := newStripedPlan(t, 33)
	lines := f.lines(op)
	var rows []FleetOperationStripe
	require.NoError(t, f.db.Order("stripe, wave_no").Find(&rows).Error)
	require.Len(t, rows, 32)
	for i, row := range rows {
		require.EqualValues(t, i/2, row.Stripe)
		require.EqualValues(t, i%2-1, row.WaveNo)
		var planned int64
		for _, line := range lines {
			if line.ID%16 == uint(row.Stripe) {
				planned++
			}
		}
		require.Equal(t, FleetOperationCountBuckets{Planned: planned}, row.FleetOperationCountBuckets)
	}
	op, err := f.api.StartFleetOperation(f.ctx, op.Token, op.ContractDigest, alice)
	require.NoError(t, err)
	for i, changes := range []map[string]any{
		{"posting": "POSTED", "settlement": "FAILED"},
		{"posting": "POSTED", "settlement": "AMBIGUOUS"},
		{"posting": "POSTED"},
		{"posting": "REFUSED"},
		{"posting": "REFUSED", "refused_at_plan": true},
		{"posting": "SKIPPED"},
		{"posting": "CANCELLED"},
		{"posting": "DISPATCHING"},
		{"posting": "POSTING_UNKNOWN"},
	} {
		require.NoError(t, f.db.Model(&lines[i]).Updates(changes).Error)
	}
	want := FleetOperationCountBuckets{Planned: 24, Posted: 3, Refused: 2, Skipped: 1, Cancelled: 1,
		Dispatching: 1, PostingUnknown: 1, PostTimeRefusals: 1, AwaitingEvidence: 1, Failures: 2, Ambiguities: 1}
	waves, total, err := fleetCheckedWaves(f.db, op, false)
	require.NoError(t, err)
	require.Equal(t, want, total)
	require.Equal(t, want, waves[0].FleetOperationCountBuckets)
	var gen FleetOperationCounter
	require.NoError(t, f.db.Take(&gen).Error)
	require.EqualValues(t, 1, gen.PlanGeneration)
	require.Zero(t, gen.FleetOperationCountBuckets)
	for _, fenced := range []bool{false, true} {
		failures, ambiguities, err := fleetResumeCounts(f.db, op, fenced)
		require.NoError(t, err)
		require.EqualValues(t, 2, failures)
		require.EqualValues(t, 1, ambiguities)
	}
	// Hide an ambiguity on one level only, without changing population.
	require.NoError(t, f.db.Model(&FleetOperationStripe{}).Where("wave_no = -1").Update("ambiguities", 0).Error)
	_, _, err = fleetDriveWork(f.db, op)
	require.ErrorIs(t, err, errFleetWaveState)
}

func TestFleetStripedMissingRow(t *testing.T) {
	for _, wave := range []int{-1, 0} {
		f, op := newStripedPlan(t, 1)
		line := f.lines(op)[0]
		empty := 15 // Last row in the rectangle, so no later key exposes the omission.
		require.NotEqualValues(t, empty, line.ID%16)
		require.NoError(t, f.db.Where("stripe = ? AND wave_no = ?", empty, wave).Delete(&FleetOperationStripe{}).Error)
		_, _, err := fleetCheckedWaves(f.db, op, true)
		require.ErrorIs(t, err, errFleetWaveState)
		require.NoError(t, f.db.Where("stripe = ? AND wave_no = ?", line.ID%16, wave).Delete(&FleetOperationStripe{}).Error)
		require.Error(t, f.db.Model(&line).Update("posting", "POSTED").Error)
		require.Equal(t, FleetPostingPlanned, f.lines(op)[0].Posting)
	}
}

func TestFleetStripedLockOrder(t *testing.T) {
	f, op := newStripedPlan(t, 17)
	var observed []string
	require.NoError(t, f.db.Callback().Query().Before("gorm:query").Register("test:stripe-lock", func(tx *gorm.DB) {
		lock, ok := tx.Statement.Clauses["FOR"].Expression.(clause.Locking)
		if !ok || tx.Statement.Schema == nil {
			return
		}
		switch tx.Statement.Schema.Name {
		case "FleetOperation":
			if lock.Strength == "UPDATE" {
				observed = nil // Start a fresh trace after the separate review transaction.
			}
		case "FleetOperationCounter":
			observed = append(observed, "generation")
		case "FleetOperationLine":
			observed = append(observed, "lines")
		case "FleetOperationStripe":
			require.Equal(t, "UPDATE", lock.Strength)
			order := tx.Statement.Clauses["ORDER BY"].Expression.(clause.OrderBy)
			require.Equal(t, "stripe, wave_no", order.Columns[0].Column.Name)
			observed = append(observed, "stripes")
		}
	}))
	require.NoError(t, f.db.Callback().Create().Before("gorm:create").Register("test:stripe-event", func(tx *gorm.DB) {
		if tx.Statement.Schema != nil && tx.Statement.Schema.Name == "FleetOperationEvent" {
			observed = append(observed, "event")
		}
	}))
	require.NoError(t, f.db.Callback().Update().Before("gorm:update").Register("test:stripe-cancel", func(tx *gorm.DB) {
		if tx.Statement.Schema != nil && tx.Statement.Schema.Name == "FleetOperationLine" {
			observed = append(observed, "cancel")
		}
	}))
	op, err := f.api.StartFleetOperation(f.ctx, op.Token, op.ContractDigest, alice)
	require.NoError(t, err)
	require.Equal(t, []string{"generation", "stripes", "generation", "event"}, observed)
	observed = nil
	lines := f.lines(op)
	id := int64(op.ID)
	headers := map[int64]*fleetSettlementRow{id: {DriverProtocol: 2, AccountingFormat: 1}}
	// The same stripe appears twice. Lock exactly the distinct operation
	// and wave keys, even if line order wraps around the stripe space.
	require.NoError(t, fleetLockSettlementCounts(f.db, headers, lines))
	require.Equal(t, []string{"stripes"}, observed)
	observed = nil
	op, err = f.api.AbortFleetOperation(f.ctx, op.Token, "admin")
	require.NoError(t, err)
	require.Equal(t, []string{"lines", "stripes", "cancel", "stripes", "event"}, observed)
	require.Equal(t, fleetEvidenceClosedText, op.Evidence)
	want := FleetOperationCountBuckets{Cancelled: 17}
	got, err := fleetSnapshotCounts(f.db, op)
	require.NoError(t, err)
	require.Equal(t, want, got)
	require.NoError(t, f.db.Where("wave_no = -1 AND stripe = 0").Delete(&FleetOperationStripe{}).Error)
	require.ErrorIs(t, fleetLockSettlementCounts(f.db, headers, lines), errFleetWaveState)
}

func TestFleetStripedGenerationAndLegacyReplay(t *testing.T) {
	f, op := newStripedPlan(t, 2)
	line := f.lines(op)[0]
	require.NoError(t, f.db.Model(&line).Update("target_key", "changed").Error)
	_, err := f.api.StartFleetOperation(f.ctx, op.Token, op.ContractDigest, alice)
	require.Error(t, err)
	require.Equal(t, FleetDispatchReady, f.op().Dispatch)

	legacy := newSnapshotCopyFixture(t, 2)
	legacy.req.ConfigSet = nil
	old, err := legacy.api.planFleetSnapshot(legacy.ctx, legacy.snap.ID, legacy.req, "creator", snapshotPatchFixture(), fleetSnapshotPlanHooks{})
	require.NoError(t, err)
	requireStripedFormat(t, legacy, old, false)
	activateStripedFixture(t, legacy.api)
	replayed, err := legacy.api.planSnapshot(legacy.ctx, legacy.api.snapshotActivated, legacy.snap.ID, legacy.req, "creator", snapshotPatchFixture(), fleetSnapshotPlanHooks{})
	require.NoError(t, err)
	require.Equal(t, old.ID, replayed.ID)
	requireStripedFormat(t, legacy, replayed, false)
	var n int64
	require.NoError(t, legacy.db.Model(&FleetOperationStripe{}).Count(&n).Error)
	require.Zero(t, n)
}

func TestFleetStripedSettlementPage(t *testing.T) {
	f := newSnapshotReviewFixture(t, 17)
	require.NoError(t, f.api.RDB.DB(core.WithSystemContext(f.ctx)).AutoMigrate(&DeviceConfigurationState{}, &DeviceConfigurationRevision{}))
	for i := range 17 {
		require.NoError(t, f.db.Model(&FleetTargetSnapshotMember{}).Where("snapshot_id = ? AND ordinal = ?", f.snap.ID, i+1).
			Update("device_incarnation", deviceIncarnationOf(uint(1000+i))).Error)
	}
	activateStripedFixture(t, f.api)
	f.req.ConfigSet = nil
	patch := snapshotPatchFixture()
	patch.Waves = nil
	op, err := f.api.planFleetSnapshot(f.ctx, f.snap.ID, f.req, "creator", patch, fleetSnapshotPlanHooks{})
	require.NoError(t, err)
	installWaveRecount(t, f)
	now := time.Now().UTC()
	require.NoError(t, f.db.Model(&FleetOperationContract{}).Where("operation_id = ?", op.ID).
		Updates(map[string]any{"approved_at": now, "activated_at": now}).Error)
	require.NoError(t, f.db.Model(op).Updates(map[string]any{"claims_required": false, "dispatch": "ABORTED"}).Error)
	require.NoError(t, f.db.Model(&FleetOperationLine{}).Where("operation_id = ?", op.ID).Updates(map[string]any{
		"posting": "POSTED", "image_version": 2, "posted_value": settlementPatchImage, "posted_revision": 5,
		"claim_verdict": settlementStampJSON(t, op.TenantId, false), "settle_by": time.Now().UTC().Add(-time.Minute),
	}).Error)

	// One ordered lock pass, including the wrapped stripe and both
	// levels, before the first of seventeen independent CAS statements.
	var locked []FleetOperationStripe
	require.NoError(t, f.db.Callback().Query().After("gorm:query").Register("test:stripe-union", func(tx *gorm.DB) {
		if rows, ok := tx.Statement.Dest.(*[]FleetOperationStripe); ok {
			require.Empty(t, locked)
			lock := tx.Statement.Clauses["FOR"].Expression.(clause.Locking)
			require.Equal(t, "UPDATE", lock.Strength)
			locked = *rows
		}
	}))
	require.NoError(t, f.db.Callback().Update().Before("gorm:update").Register("test:stripe-page", func(tx *gorm.DB) {
		if tx.Statement.Schema != nil && tx.Statement.Schema.Name == "FleetOperationLine" {
			require.Len(t, locked, 32)
		}
	}))
	n, err := f.api.DeadlineFleetLines(f.ctx)
	require.NoError(t, err)
	require.EqualValues(t, 17, n)
	require.Len(t, locked, 32)
	for i, row := range locked {
		require.EqualValues(t, i/2, row.Stripe)
		require.EqualValues(t, i%2-1, row.WaveNo)
	}
	require.Equal(t, FleetEvidenceOpen, f.op().Evidence)
}
