// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestSnapshotWaveOrderCorrection(t *testing.T) {
	f := newSnapshotCopyFixture(t, 2)
	f.req.ConfigSet = nil
	patch := snapshotPatchFixture()
	patch.Waves = []fleetSnapshotWave{{Name: "half", Percentage: 50}, {Name: "rest", Percentage: 100}}
	// Swap tokens after the token projection but before copying.
	_, err := f.api.planFleetSnapshot(f.ctx, f.snap.ID, f.req, "creator", patch,
		fleetSnapshotPlanHooks{beforeCommit: func(*gorm.DB) error { return errSnapshotTestInterrupted }})
	require.ErrorIs(t, err, errSnapshotTestInterrupted)
	op := f.op()
	var plan fleetSnapshotCopy
	require.NoError(t, json.Unmarshal([]byte(op.PlanningSpec.String), &plan.fleetSnapshotPlanRequest))
	require.NoError(t, plan.assign(f.db, op.TargetCount))
	for i, token := range []string{"temp", "d1", "d2"} {
		require.NoError(t, f.db.Model(&FleetTargetSnapshotMember{}).Where("snapshot_id = ? AND ordinal = ?", f.snap.ID, 1+i%2).
			Update("device_token", token).Error)
	}
	tenant, _ := core.TenantFromContext(f.ctx)
	_, _, err = f.api.fleetSnapshotPlanStep(f.ctx, tenant, op.ID, &plan, nil)
	requireFleetCode(t, err, FleetCodeSnapshotIncomplete)
	require.Empty(t, f.lines(op))
	ready, err := f.api.planFleetSnapshot(f.ctx, f.snap.ID, f.req, "creator", patch, fleetSnapshotPlanHooks{})
	require.NoError(t, err)
	for i, line := range f.lines(ready) {
		require.EqualValues(t, i, line.WaveNo.Int32)
	}
}

// The merge parent persisted planning_spec and chained individual identities,
// but wrote neither wave headers nor line wave numbers.
func predecessorSnapshotCopy(t *testing.T, f snapshotPlannerFixture, patch *fleetSnapshotPatch, copied int) *FleetOperation {
	t.Helper()
	if patch != nil {
		f.req.ConfigSet = nil
	}
	_, err := f.api.planFleetSnapshot(f.ctx, f.snap.ID, f.req, "creator", patch,
		fleetSnapshotPlanHooks{beforeCommit: func(*gorm.DB) error { return errSnapshotTestInterrupted }})
	require.ErrorIs(t, err, errSnapshotTestInterrupted)
	op := f.op()
	digest := op.RequestDigest
	lines := make([]FleetOperationLine, copied)
	for i := range lines {
		token := fmt.Sprintf("d%d", i+1)
		lines[i] = FleetOperationLine{OperationId: int64(op.ID), Ordinal: int32(i + 1), Posting: FleetPostingPlanned,
			TargetId: sql.NullInt64{Int64: int64(1000 + i), Valid: true}, TargetKey: token,
			TargetIncarnation: sql.NullInt64{Int64: int64(2000 + i), Valid: true}}
		digest, err = ledger.Digest(map[string]any{"previous": digest, "members": []map[string]any{
			{"ordinal": i + 1, "deviceId": 1000 + i, "incarnation": 2000 + i, "token": token},
		}})
		require.NoError(t, err)
	}
	require.NoError(t, f.db.CreateInBatches(&lines, 250).Error)
	require.NoError(t, f.db.Model(op).Updates(map[string]any{
		"planning_cursor": copied, "planning_copied": copied, "planning_digest": digest,
	}).Error)
	return f.op()
}

func TestSnapshotPredecessorResume(t *testing.T) {
	for _, copied := range []int{1000, 1003} {
		t.Run(fmt.Sprint(copied), func(t *testing.T) {
			f := newSnapshotCopyFixture(t, 1003)
			patch := snapshotPatchFixture()
			old := predecessorSnapshotCopy(t, f, patch, copied)
			if copied > fleetSnapshotPlanChunk {
				// Restart after upgrading just the first page.
				var plan fleetSnapshotCopy
				require.NoError(t, json.Unmarshal([]byte(old.PlanningSpec.String), &plan.fleetSnapshotPlanRequest))
				require.NoError(t, plan.assign(f.db, old.TargetCount))
				tenant, _ := core.TenantFromContext(f.ctx)
				_, _, err := f.api.fleetSnapshotPlanStep(f.ctx, tenant, old.ID, &plan, nil)
				require.NoError(t, err)
				lines := f.lines(old)
				require.True(t, lines[999].WaveNo.Valid)
				require.False(t, lines[1000].WaveNo.Valid)
				require.Equal(t, old.PlanningDigest, f.op().PlanningDigest)
			}
			op, err := f.api.planFleetSnapshot(f.ctx, f.snap.ID, f.req, "creator", patch, fleetSnapshotPlanHooks{})
			require.NoError(t, err)
			require.Equal(t, old.ID, op.ID)
			body, err := f.api.reviewFleetSnapshotPlan(f.ctx, op.ID, op.ContractDigest)
			require.NoError(t, err)
			require.Equal(t, []int32{1, 1002}, body.WaveSizes)
			require.Len(t, f.lines(op), 1003)
		})
	}
}

func TestSnapshotPredecessorDigest(t *testing.T) {
	f := newSnapshotCopyFixture(t, 1003)
	old := predecessorSnapshotCopy(t, f, nil, 1000)
	require.NoError(t, f.db.Model(old).Update("planning_digest", old.RequestDigest).Error)
	_, err := f.plan(fleetSnapshotPlanHooks{})
	requireFleetCode(t, err, FleetCodeSnapshotIncomplete)
	require.Empty(t, f.op().ContractDigest)
}

func TestSnapshotPredecessorReview(t *testing.T) {
	for _, n := range []int{2, 1003} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			f := newSnapshotCopyFixture(t, n)
			var patch *fleetSnapshotPatch
			if n == 2 {
				patch = snapshotPatchFixture()
			}
			op := predecessorSnapshotCopy(t, f, patch, n)
			expiry := time.Now().UTC().Truncate(time.Second).Add(time.Hour)
			body := fleetSnapshotReview{OperationID: op.ID, Token: op.Token, SnapshotToken: f.snap.Token,
				GroupToken: f.snap.GroupToken, CaptureStartedAt: f.snap.CreatedAt.UTC(), CaptureCompletedAt: f.snap.CompletedAt.Time.UTC(),
				SnapshotExpiresAt: f.snap.ExpiresAt.UTC(), ReviewExpiresAt: expiry, PlanDigest: op.PlanningDigest.String,
				Count: op.TargetCount, Approval: ledger.Approval{Kind: FleetApprovalHumanDirect, PolicyVersion: 1}}
			require.NoError(t, json.Unmarshal([]byte(op.PlanningSpec.String), &body.fleetSnapshotPlanRequest))
			canonical, err := ledger.Canonical(body)
			require.NoError(t, err)
			digest, err := ledger.Digest(body)
			require.NoError(t, err)
			require.NoError(t, f.db.Create(&FleetOperationContract{
				OperationId: int64(op.ID), Version: op.ContractVersion, Digest: digest, Body: string(canonical),
				ApprovalKind: FleetApprovalHumanDirect, PolicyVersion: 1, ProposedBy: "creator", ExpiresAt: sql.NullTime{Time: expiry, Valid: true},
			}).Error)
			require.NoError(t, f.db.Model(op).Updates(map[string]any{"dispatch": FleetDispatchReady,
				"plan_digest": body.PlanDigest, "contract_digest": digest, "expires_at": expiry}).Error)
			_, err = f.api.reviewFleetSnapshotPlan(f.ctx, op.ID, digest)
			require.ErrorIs(t, err, errFleetSnapshotReviewChanged)
		})
	}
}
