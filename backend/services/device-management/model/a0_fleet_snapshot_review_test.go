// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/stretchr/testify/require"
)

func newSnapshotReviewFixture(t *testing.T, n int) snapshotPlannerFixture {
	t.Helper()
	api, ctx := fleetFixture(t, n)
	require.NoError(t, api.RDB.DB(core.WithSystemContext(ctx)).AutoMigrate(&FleetTargetSnapshot{}, &FleetTargetSnapshotMember{}))
	return seedSnapshotPlanner(t, api, ctx, n, true)
}

func TestSnapshotReviewAfterRestart(t *testing.T) {
	f := newSnapshotReviewFixture(t, fleetSnapshotPlanChunk+3)
	require.NoError(t, f.db.Model(&f.snap).Update("group_version", 7).Error)
	_, err := f.plan(fleetSnapshotPlanHooks{afterCommit: func() error { return errSnapshotTestInterrupted }})
	require.ErrorIs(t, err, errSnapshotTestInterrupted)
	prefix := f.op()
	_, err = f.api.reviewFleetSnapshotPlan(f.ctx, prefix.ID, prefix.PlanningDigest.String)
	require.ErrorIs(t, err, errFleetSnapshotReviewChanged)
	require.Len(t, f.lines(prefix), fleetSnapshotPlanChunk)

	op, err := f.plan(fleetSnapshotPlanHooks{})
	require.NoError(t, err)
	require.Equal(t, prefix.ID, op.ID)
	require.NoError(t, f.api.expireFleetTargetSnapshot(f.ctx, f.snap.ID))
	require.NoError(t, f.api.purgeFleetTargetSnapshot(f.ctx, f.snap.ID))
	review, err := NewApi(f.api.RDB).reviewFleetSnapshotPlan(f.ctx, op.ID, op.ContractDigest)
	require.NoError(t, err)
	require.Equal(t, op.ID, review.OperationID)
	require.Equal(t, f.snap.ID, review.SnapshotID)
	require.Equal(t, f.snap.Token, review.SnapshotToken)
	require.Equal(t, f.snap.GroupToken, review.GroupToken)
	require.Equal(t, ptr32(7), review.GroupVersion)
	require.True(t, f.snap.CreatedAt.Equal(review.CaptureStartedAt))
	require.True(t, f.snap.CompletedAt.Time.Equal(review.CaptureCompletedAt))
	require.True(t, f.snap.ExpiresAt.Equal(review.SnapshotExpiresAt))
	require.Equal(t, f.snap.DeviceCount, review.Count)
	require.Zero(t, review.Refused)
	require.Equal(t, op.PlanDigest, review.PlanDigest)
	require.Equal(t, f.req.ConfigSet, review.Intent)
	require.EqualValues(t, 1, op.ContractVersion)
	require.Nil(t, review.Patch)
	require.True(t, op.ExpiresAt.Time.Equal(review.ReviewExpiresAt))
	replayed, err := f.plan(fleetSnapshotPlanHooks{})
	require.NoError(t, err)
	require.Equal(t, op.ContractDigest, replayed.ContractDigest)
}

func TestSnapshotReviewRefusesChanges(t *testing.T) {
	f := newSnapshotReviewFixture(t, 2)
	op, err := f.plan(fleetSnapshotPlanHooks{})
	require.NoError(t, err)
	other := core.WithTenant(f.ctx, "globex")
	_, err = f.api.reviewFleetSnapshotPlan(other, op.ID, op.ContractDigest)
	require.Error(t, err)
	scoped := auth.WithClaims(f.ctx, &auth.Claims{ScopeAnchors: []string{"group:group"}})
	_, err = f.api.reviewFleetSnapshotPlan(scoped, op.ID, op.ContractDigest)
	requireFleetCode(t, err, FleetCodeSnapshotNotFound)
	_, err = f.api.reviewFleetSnapshotPlan(f.ctx, op.ID, op.PlanDigest)
	require.ErrorIs(t, err, errFleetSnapshotReviewChanged)

	var contract FleetOperationContract
	require.NoError(t, f.db.Where("operation_id = ?", op.ID).First(&contract).Error)
	original := contract.Body
	changed := strings.Replace(original, `"groupToken":"group"`, `"groupToken":"other"`, 1)
	require.NotEqual(t, original, changed)
	require.NoError(t, f.db.Model(&contract).Update("body", changed).Error)
	_, err = f.api.reviewFleetSnapshotPlan(f.ctx, op.ID, op.ContractDigest)
	require.ErrorIs(t, err, errFleetSnapshotReviewChanged)
	require.NoError(t, f.db.Model(&contract).Update("body", original).Error)

	line := f.lines(op)[0]
	require.NoError(t, f.db.Model(&line).Update("target_incarnation", line.TargetIncarnation.Int64+1).Error)
	_, err = f.api.reviewFleetSnapshotPlan(f.ctx, op.ID, op.ContractDigest)
	require.ErrorIs(t, err, errFleetSnapshotReviewChanged)
}

func TestSnapshotReviewRefusesExpiredSeal(t *testing.T) {
	f := newSnapshotReviewFixture(t, 1)
	op, err := f.plan(fleetSnapshotPlanHooks{})
	require.NoError(t, err)
	var contract FleetOperationContract
	require.NoError(t, f.db.Where("operation_id = ?", op.ID).First(&contract).Error)
	var body fleetSnapshotReview
	require.NoError(t, json.Unmarshal([]byte(contract.Body), &body))
	now, err := fleetDBNow(f.db)
	require.NoError(t, err)
	// Install a coherent but lapsed seal, as if the DB clock had advanced.
	body.ReviewExpiresAt = now.Add(-time.Minute).UTC()
	canonical, err := ledger.Canonical(body)
	require.NoError(t, err)
	digest, err := ledger.Digest(body)
	require.NoError(t, err)
	require.NoError(t, f.db.Model(op).Updates(map[string]any{
		"expires_at": body.ReviewExpiresAt, "contract_digest": digest,
	}).Error)
	require.NoError(t, f.db.Model(&contract).Updates(map[string]any{
		"expires_at": body.ReviewExpiresAt, "digest": digest, "body": string(canonical),
	}).Error)
	_, err = f.api.reviewFleetSnapshotPlan(f.ctx, op.ID, digest)
	require.ErrorIs(t, err, errFleetSnapshotPlanExpired)
	_, err = f.plan(fleetSnapshotPlanHooks{})
	require.ErrorIs(t, err, errFleetSnapshotPlanExpired)
}

func TestSnapshotReviewRefusesEffectivePostingRateDrift(t *testing.T) {
	f := newSnapshotReviewFixture(t, 2)
	op, err := f.plan(fleetSnapshotPlanHooks{})
	require.NoError(t, err)
	_, err = f.api.reviewFleetSnapshotPlan(f.ctx, op.ID, op.ContractDigest)
	require.NoError(t, err)

	require.NoError(t, f.db.Model(op).Update("eff_posts_per_second", op.EffPostsPerSecond+1).Error)
	_, err = f.api.reviewFleetSnapshotPlan(f.ctx, op.ID, op.ContractDigest)
	require.ErrorIs(t, err, errFleetSnapshotReviewChanged)
}

func TestSnapshotReviewLeavesAllEffectsBehindStart(t *testing.T) {
	e := postFixture(t, "v1", false)
	require.NoError(t, e.api.RDB.DB(core.WithSystemContext(e.ctx)).AutoMigrate(&FleetTargetSnapshot{}, &FleetTargetSnapshotMember{}))
	f := seedSnapshotPlanner(t, e.api, e.ctx, 1, true)
	f.req.ConfigSet.Key = "k"
	require.NoError(t, f.db.Model(&FleetTargetSnapshotMember{}).Where("snapshot_id = ?", f.snap.ID).Updates(map[string]any{
		"device_id": e.dev.ID, "device_incarnation": deviceIncarnationOf(e.dev.ID), "device_token": e.dev.Token,
	}).Error)
	op, err := f.plan(fleetSnapshotPlanHooks{})
	require.NoError(t, err)
	_, err = e.api.reviewFleetSnapshotPlan(e.ctx, op.ID, op.ContractDigest)
	require.NoError(t, err)
	_, err = e.api.StartFleetOperation(e.ctx, op.Token, op.ContractDigest, alice)
	requireFleetCode(t, err, FleetCodeNewerThanServer)
	line := f.lines(op)[0]
	result, err := e.api.PostFleetLine(e.ctx, op.ID, line.ID, FleetLease{
		Epoch: op.ExecutionEpoch, Grantee: op.Grantee, Deadline: time.Now().Add(time.Minute),
	})
	require.NoError(t, err)
	require.Equal(t, FleetPostFenceRefused, result.Outcome)
	require.Equal(t, FleetPostingPlanned, f.lines(op)[0].Posting)
	require.Equal(t, FleetDispatchReady, f.op().Dispatch)
	var contract FleetOperationContract
	require.NoError(t, f.db.Where("operation_id = ?", op.ID).First(&contract).Error)
	require.Equal(t, sql.NullTime{}, contract.ApprovedAt)
	require.Equal(t, sql.NullTime{}, contract.ActivatedAt)
	for _, table := range []any{&EntityAttribute{}, &AttributeGeneration{}, &DeviceConfigurationState{}} {
		var count int64
		require.NoError(t, f.db.Model(table).Count(&count).Error)
		require.Zero(t, count)
	}

	// A protocol-1 row bypasses the protocol check, so the READY dispatch
	// fence must independently prevent a direct post before start.
	require.NoError(t, f.db.Model(e.op).Update("dispatch", FleetDispatchReady).Error)
	require.Equal(t, FleetPostFenceRefused, e.post(t).Outcome)
	_, present := attrOf(t, e)
	require.False(t, present)
}
