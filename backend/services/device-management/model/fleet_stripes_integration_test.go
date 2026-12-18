// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestFleetExecutionV2PostgresStripedPostersCommitIndependently(t *testing.T) {
	openTheEngine(t)
	ctx, cancel := context.WithTimeout(core.WithTenant(t.Context(), "striped-posters"), time.Minute)
	defer cancel()
	f := seedSnapshotPlanner(t, NewApi(driverPGManager(t)), ctx, 2, true)
	activateStripedFixture(t, f.api)
	firstDevice := seedConfiguredDevice(t, f.api, ctx, []ConfigurationKey{{Key: "k", ValueType: "STRING"}})
	secondDevice, err := f.api.CreateDevice(ctx, &DeviceCreateRequest{Token: "dev2", DeviceTypeToken: "sensor"})
	require.NoError(t, err)
	for i, dev := range []*Device{firstDevice, secondDevice} {
		require.NoError(t, f.db.Model(&FleetTargetSnapshotMember{}).Where("snapshot_id = ? AND ordinal = ?", f.snap.ID, i+1).
			Updates(map[string]any{"device_id": dev.ID, "device_incarnation": deviceIncarnationOf(dev.ID), "device_token": dev.Token}).Error)
	}
	f.req.ConfigSet = nil
	patch := &fleetSnapshotPatch{V: 2, Keys: []FleetConfigSetIntent{{Key: "k", ValueType: "STRING", Value: sptr("v1")}}}
	op, err := f.api.planFleetSnapshot(ctx, f.snap.ID, f.req, "creator", patch, fleetSnapshotPlanHooks{})
	require.NoError(t, err)
	cleanupFleetTestOperation(t, f.api, ctx, op.Token)
	requireStripedFormat(t, f, op, true)
	op, err = f.api.StartFleetOperation(ctx, op.Token, op.ContractDigest, alice)
	require.NoError(t, err)
	lines := f.lines(op)
	require.Len(t, lines, 2)
	require.Equal(t, op.ActiveWave, lines[0].WaveNo)
	require.Equal(t, op.ActiveWave, lines[1].WaveNo)
	require.NotEqual(t, lines[0].ID%16, lines[1].ID%16)

	// Park the first poster after its CAS has taken both accounting locks.
	claimed, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	var firstClaim atomic.Bool
	fleetPostHook = func(stage string, _ *gorm.DB) {
		if stage == "claimed" && firstClaim.CompareAndSwap(false, true) {
			close(claimed)
			<-release
		}
	}
	defer func() {
		unblock()
		<-done
		fleetPostHook = nil
	}()
	lease := FleetLease{Epoch: op.ExecutionEpoch, Grantee: alice.Name, Deadline: time.Now().Add(time.Minute)}
	var first FleetPostResult
	var firstErr error
	go func() {
		defer close(done)
		first, firstErr = f.api.PostFleetLine(ctx, op.ID, lines[0].ID, lease)
	}()
	select {
	case <-claimed:
	case <-done:
		t.Fatalf("first poster exited before its claim: %+v, %v", first, firstErr)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	second, err := f.api.PostFleetLine(ctx, op.ID, lines[1].ID, lease)
	require.NoError(t, err)
	require.Equal(t, FleetPosted, second.Outcome)
	waves, total, err := fleetCheckedWaves(f.db, op, false)
	require.NoError(t, err)
	require.Len(t, waves, 1)
	require.Equal(t, FleetOperationCountBuckets{Planned: 1, Posted: 1, AwaitingEvidence: 1}, total)
	require.Equal(t, total, waves[0].FleetOperationCountBuckets)

	unblock()
	<-done
	require.NoError(t, firstErr)
	require.Equal(t, FleetPosted, first.Outcome)
	waves, total, err = fleetCheckedWaves(f.db, op, false)
	require.NoError(t, err)
	require.Len(t, waves, 1)
	require.Equal(t, FleetOperationCountBuckets{Posted: 2, AwaitingEvidence: 2}, total)
	require.Equal(t, total, waves[0].FleetOperationCountBuckets)
}

func TestFleetExecutionV2PostgresStripedPromotion(t *testing.T) {
	for _, tc := range []struct {
		name     string
		result   ledger.Settlement
		rollback bool
	}{
		{"success", ledger.SettlementConfirmed, false},
		{"failure", ledger.SettlementFailed, false},
		{"rollback", ledger.SettlementFailed, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(core.WithTenant(context.Background(), "promotion"), time.Minute)
			defer cancel()
			f := seedSnapshotPlanner(t, NewApi(driverPGManager(t)), ctx, 2, true)
			op := startStripedWaves(t, f)
			line := f.lines(op)[0]
			require.NoError(t, f.db.Model(&line).Updates(map[string]any{
				"posting": "POSTED", "image_version": 2, "posted_revision": 5,
			}).Error)
			rows, err := fleetSettlementRead(f.db, op.TenantId, 0, 2, false, false)
			require.NoError(t, err)
			require.Len(t, rows, 1)
			require.EqualValues(t, 1, rows[0].AccountingFormat)
			writer := f.db.Begin()
			require.NoError(t, writer.Error)
			defer writer.Rollback()
			n, err := applyFleetSettlement(writer, &rows[0], ledger.Verdict{
				Decided: true, Settlement: tc.result, Revision: 5, Basis: "REPORT",
			}, false)
			require.NoError(t, err)
			require.EqualValues(t, 1, n)

			// Only the settlement's stripe locks can block this promoter.
			done := make(chan error, 1)
			go func() {
				_, err := f.api.finishDriven(ctx, &FleetDriveResult{}, op)
				done <- err
			}()
			require.Eventually(t, func() bool {
				var blocked bool
				return writer.Raw(`SELECT EXISTS (SELECT FROM pg_locks
WHERE NOT granted AND pg_backend_pid() = ANY(pg_blocking_pids(pid)))`).Scan(&blocked).Error == nil && blocked
			}, 5*time.Second, 10*time.Millisecond)
			if tc.rollback {
				require.NoError(t, writer.Rollback().Error)
			} else {
				require.NoError(t, writer.Commit().Error)
			}
			require.NoError(t, <-done)
			cur := f.op()
			waves, total, err := fleetCheckedWaves(f.db, cur, false)
			require.NoError(t, err)
			require.Len(t, waves, 2)
			promoted := tc.result == ledger.SettlementConfirmed
			require.Equal(t, promoted, waves[0].DrainedAt.Valid)
			require.Equal(t, promoted, waves[1].OpenedAt.Valid)
			require.Equal(t, promoted, cur.ActiveWave.Int32 == 1)
			switch {
			case tc.rollback:
				require.EqualValues(t, 1, total.AwaitingEvidence)
				require.Equal(t, op.ExecutionEpoch, cur.ExecutionEpoch)
				require.Equal(t, FleetDispatchRunning, cur.Dispatch)
			case promoted:
				require.Equal(t, op.ExecutionEpoch+1, cur.ExecutionEpoch)
				require.Equal(t, FleetDispatchRunning, cur.Dispatch)
			default:
				require.EqualValues(t, 1, total.Failures)
				require.Equal(t, op.ExecutionEpoch+1, cur.ExecutionEpoch)
				require.Equal(t, FleetDispatchPaused, cur.Dispatch)
				require.Equal(t, FleetPauseFailureThreshold, cur.PauseReason)
			}
		})
	}
}
