// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/stretchr/testify/require"
)

func TestUpdateControlRequiresVerifiedPolicy(t *testing.T) {
	api := &Api{issuerEnabledForTest: true}
	ctx := tenantCtx("acme")
	require.ErrorIs(t, api.admitUpdate(ctx, "dev-1", "fw-1"), errUpdateDeferred)
	policy := cj.Policy{TenantId: "acme", Requested: control.ModeInherit, Effective: control.ModeShadow}
	var readErr error
	api.SetControlPolicySource(func(context.Context, string) (cj.Policy, error) { return policy, readErr })
	require.NoError(t, api.admitUpdate(ctx, "dev-1", "fw-1"))
	readErr = context.DeadlineExceeded
	require.ErrorIs(t, api.admitUpdate(ctx, "dev-1", "fw-1"), errUpdateDeferred)
	readErr = nil
	policy.Requested = control.ModeEnforce
	require.ErrorIs(t, api.admitUpdate(ctx, "dev-1", "fw-1"), errUpdateDeferred)
}

func TestUpdateControlGrantDrain(t *testing.T) {
	e := newUpdateEnv(t)
	ctx := tenantCtx("acme")
	e.availableArtifact(t, "acme", "fw-1", "1.0.0", []byte("firmware"))
	now := e.api.now()
	until := now.Add(time.Minute)
	stamp := control.PolicyStamp{Tenant: "acme", Epoch: 17, Revision: 3}
	a := updateAdmission{
		active:   control.Activation{Mode: control.ModeEnforce, Verified: true, PolicyStamp: stamp},
		evidence: stamp, quiesced: now.Add(-MaxCapabilityTTL), committed: now,
		decision: control.Decision{Result: control.OutcomeAdmitted, Reason: control.ReasonNone, ObservedAt: &now, ValidUntil: &until},
	}
	e.api.updateControl = func(_ context.Context, tenant, device, target string) (updateAdmission, error) {
		require.Equal(t, "acme", tenant)
		require.Equal(t, "dev-1", device)
		require.NotEmpty(t, target)
		return a, nil
	}
	e.api.CapabilityTTL = time.Second
	a.quiesced = a.quiesced.Add(time.Nanosecond)
	require.False(t, a.grantsDrained(now))
	_, err := e.api.AssignArtifact(ctx, "dev-1", "fw-1")
	require.ErrorIs(t, err, errUpdateDeferred)
	a.quiesced = now.Add(-MaxCapabilityTTL)
	// Evidence remains fresh after the drain deadline. An early commit
	// must still defer even once every pre-quiescence grant has expired.
	e.advance(time.Second)
	a.committed = now.Add(-time.Nanosecond)
	_, err = e.api.AssignArtifact(ctx, "dev-1", "fw-1")
	require.ErrorIs(t, err, errUpdateDeferred)
	require.Empty(t, e.desired.sent)
	for _, row := range []any{&UpdateAssignment{}, &UpdateAttempt{}} {
		var n int64
		require.NoError(t, e.api.RDB.DB(ctx).Model(row).Count(&n).Error)
		require.Zero(t, n, "%T", row)
	}
	a.committed = now
	a.evidence.Revision--
	_, err = e.api.AssignArtifact(ctx, "dev-1", "fw-1")
	require.ErrorIs(t, err, errUpdateDeferred)
	a.evidence = stamp
	require.True(t, a.grantsDrained(e.api.now()))
	_, err = e.api.AssignArtifact(ctx, "dev-1", "fw-1")
	require.ErrorIs(t, err, errUpdateDeferred)
	require.Empty(t, e.desired.sent)
	enforcing := a.active
	a.active = control.Activation{Mode: control.ModeShadow, Verified: true, PolicyStamp: control.PolicyStamp{Tenant: "acme"}}
	v, err := e.api.AssignArtifact(ctx, "dev-1", "fw-1")
	require.NoError(t, err)
	require.Len(t, e.desired.sent, 1)
	grant, err := e.api.GrantDownload(ctx, "dev-1", v.Assignment.Token)
	require.NoError(t, err)
	capability := &Capability{Tenant: "acme", DeviceToken: "dev-1", AssignmentID: v.Assignment.Token,
		Digest: v.Attempt.TargetDigest, ArtifactTok: v.Artifact.Token, Expires: grant.ExpiresAt}
	_, err = e.api.ResolveDownload(ctx, capability)
	require.NoError(t, err)

	a.active = enforcing
	_, err = e.api.GrantDownload(ctx, "dev-1", v.Assignment.Token)
	require.ErrorIs(t, err, errUpdateDeferred)
	require.ErrorIs(t, e.api.PublishGrant(ctx, "dev-1", v.Assignment.Token, grant), errUpdateDeferred)
	_, err = e.api.ResolveDownload(ctx, capability)
	require.ErrorIs(t, err, errUpdateDeferred)
	e.api.PublishSyncAnswer(ctx, "dev-1", []UpdateAssignmentView{*v})
	require.Len(t, e.desired.sent, 1)
	a.active.Verified = false
	_, err = e.api.ResolveDownload(ctx, capability)
	require.ErrorIs(t, err, errUpdateDeferred)
	v.Attempt.CancelRequested = true
	e.api.PublishSyncAnswer(ctx, "dev-1", []UpdateAssignmentView{*v})
	require.Len(t, e.desired.sent, 2, "a control fence must not suppress cancellation")
}

func TestUpdateControlRechecksPublicationAndRolloutAdoption(t *testing.T) {
	e := newRolloutEnv(t, 2)
	ctx := tenantCtx("acme")
	calls := 0
	e.api.updateControl = func(_ context.Context, tenant, device, target string) (updateAdmission, error) {
		calls++
		return updateAdmission{active: control.Activation{Verified: calls == 1, Mode: control.ModeShadow,
			PolicyStamp: control.PolicyStamp{Tenant: tenant}}}, nil
	}
	_, err := e.api.AssignArtifact(ctx, "dev-0", "fw-2")
	require.NoError(t, err)
	require.Empty(t, e.desired.sent, "activation changed between commit and publication")
	require.Equal(t, 2, calls)
	e.create(t, "r1", 2, nil)
	_, err = e.api.StartRollout(ctx, "r1")
	require.NoError(t, err)
	r := e.rollout(t, "r1")
	_, err = e.api.StepRollout(ctx, r.Rollout.ID)
	require.ErrorIs(t, err, errUpdateDeferred)
	require.Equal(t, 2, e.rollout(t, "r1").Progress.Pending)
	require.Zero(t, e.assignmentCount(t, "dev-1"))
	require.Empty(t, e.desired.sent)
}
