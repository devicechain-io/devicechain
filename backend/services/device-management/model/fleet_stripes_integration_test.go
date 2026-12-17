// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/stretchr/testify/require"
)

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
