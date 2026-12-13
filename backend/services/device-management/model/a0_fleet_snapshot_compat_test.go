// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestSnapshotCapabilitiesMatchPlanner(t *testing.T) {
	capabilities := FleetSnapshotCapabilities()
	require.EqualValues(t, 2, capabilities.ContractVersion)
	require.Equal(t, ledger.DriverProtocol(2), capabilities.DriverProtocol)
	require.Equal(t, []string{FleetKindConfigSet}, capabilities.SupportedKinds)
	require.EqualValues(t, fleetSnapshotPlanCap, capabilities.MaxTargets)
	require.EqualValues(t, 16, capabilities.MaxKeys)
	require.EqualValues(t, ledger.MaxIntentBytes, capabilities.MaxIntentBytes)
	require.False(t, capabilities.StartActivated)
	require.False(t, capabilities.CanStart(FleetKindConfigSet))
}

func TestSnapshotContractPreservesProtocolOne(t *testing.T) {
	f := newSnapshotReviewFixture(t, 3)
	openTheEngine(t)
	// These vectors use v1.15.0's default safety, device IDs 2, 1, 3 in
	// request order, and the predecessor's request, plan and approval envelopes.
	const requestDigest = "sha256:2448621e11f99b433c3e8418c238911cdf7bea80ff56c6aae939b269e4ce1b1e"
	const planDigest = "sha256:b20335538e56cefafd362b260e39021cb0744ff20be6a3e6b1a3246da9bb2531"
	const contractDigest = "sha256:ee5cbcedfbadec14c12b359b18e55ab3d1489f4f7dcd9c029917b316f0596da6"
	req := setReq("legacy", "d2", "d1", "d3")
	legacy, err := f.api.CreateFleetOperation(f.ctx, req, "creator")
	require.NoError(t, err)
	require.Equal(t, int32(1), legacy.DriverProtocol)
	require.Equal(t, requestDigest, legacy.RequestDigest)
	require.Equal(t, planDigest, legacy.PlanDigest)
	require.Equal(t, contractDigest, legacy.ContractDigest)

	// v1.15 grouped progress for this persisted mix is one planned, one
	// confirmed and one posted still awaiting evidence.
	lines := f.lines(legacy)
	require.Len(t, lines, 3)
	require.NoError(t, f.db.Model(&lines[0]).Updates(map[string]any{
		"posting": FleetPostingPosted, "settlement": ledger.SettlementConfirmed,
	}).Error)
	require.NoError(t, f.db.Model(&lines[1]).Update("posting", FleetPostingPosted).Error)
	_, err = f.plan(fleetSnapshotPlanHooks{})
	require.NoError(t, err)
	replayed, err := f.api.CreateFleetOperation(f.ctx, req, "creator")
	require.NoError(t, err)
	require.Equal(t, legacy.ID, replayed.ID)
	require.Equal(t, requestDigest, replayed.RequestDigest)
	require.Equal(t, planDigest, replayed.PlanDigest)
	require.Equal(t, contractDigest, replayed.ContractDigest)
	progress, err := f.api.FleetOperationProgressOf(f.ctx, replayed)
	require.NoError(t, err)
	require.Equal(t, &FleetOperationProgress{Planned: 1, Posted: 2, Confirmed: 1, AwaitingEvidence: 1}, progress)
}

// The v1.15.0 worker queries use its literal protocol ceiling. Using the
// live scope here would quietly change the predecessor when the ceiling moves.
func prevReleaseFleetSelections(db *gorm.DB, token string, now time.Time) (expiry, driver, drive []int64, err error) {
	ops := func() *gorm.DB {
		return db.Model(&FleetOperation{}).Where("driver_protocol >= 1 AND driver_protocol <= 1")
	}
	if err = ops().Where("(dispatch = ? AND expires_at IS NOT NULL AND expires_at <= ?) OR (dispatch = ? AND created_at <= ?)",
		FleetDispatchReady, now, FleetDispatchPlanning, now.Add(-ledger.PlanningAbandonedAfter)).
		Where("token = ?", token).Pluck("id", &expiry).Error; err != nil {
		return
	}
	if err = ops().Where("dispatch = ?", FleetDispatchRunning).Where("token = ?", token).Pluck("id", &driver).Error; err != nil {
		return
	}
	err = ops().Where("token = ? AND dispatch = ?", token, FleetDispatchRunning).Pluck("id", &drive).Error
	return
}

func TestSnapshotContractKeepsProtocolTwoOutOfOldWorker(t *testing.T) {
	f := newSnapshotReviewFixture(t, 1)
	openTheEngine(t)
	legacy, err := f.api.CreateFleetOperation(f.ctx, setReq("legacy", "d1"), "creator")
	require.NoError(t, err)
	snapshot, err := f.plan(fleetSnapshotPlanHooks{})
	require.NoError(t, err)
	for _, op := range []*FleetOperation{legacy, snapshot} {
		require.NoError(t, f.db.Model(op).Update("dispatch", FleetDispatchRunning).Error)
	}
	now, err := fleetDBNow(f.db)
	require.NoError(t, err)
	_, listed, selected, err := prevReleaseFleetSelections(f.db, legacy.Token, now)
	require.NoError(t, err)
	require.Equal(t, []int64{int64(legacy.ID)}, listed)
	require.Equal(t, listed, selected)
	_, listed, selected, err = prevReleaseFleetSelections(f.db, snapshot.Token, now)
	require.NoError(t, err)
	require.Empty(t, listed, "the predecessor must skip a protocol-2 row even when RUNNING")
	require.Empty(t, selected)
	var current []uint
	require.NoError(t, f.db.Model(&FleetOperation{}).Scopes(fleetDrivableScope).Pluck("id", &current).Error)
	require.Equal(t, []uint{legacy.ID}, current, "the current protocol-1 scope also excludes the snapshot")
}
