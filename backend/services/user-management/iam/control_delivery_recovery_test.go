// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	cr "github.com/devicechain-io/dc-user-management/internal/claimreadiness"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func lostParticipation(context.Context, string, string) cr.Census {
	v := cleanCensus()
	delete(v.Writers, cj.CommandDelivery)
	return v
}

func TestPostCommitDeliveryRecovery(t *testing.T) {
	c, in := placedCoordinatorFixture(t)
	checkPostCommitRecovery(t, c, in)
}

func checkPostCommitRecovery(t *testing.T, c *Coordinator, in ControlRequest) {
	t.Helper()
	ctx := t.Context()
	_, err := c.Request(ctx, in)
	require.NoError(t, err)
	for range 3 {
		require.NoError(t, c.Resume(ctx))
	}
	db := c.store.sys(ctx)
	var committed journalRequest
	require.NoError(t, db.Take(&committed).Error)
	require.Equal(t, commitActivation, committed.Phase)
	_, hash, err := c.proofs(db, committed)
	require.NoError(t, err)
	c.scan = lostParticipation
	OnOwnerCallForTest(c, func() { t.Fatal("called an owner after losing participation") })
	require.ErrorContains(t, c.Resume(ctx), errActivationFenced.Error())

	var decision deliveryRecovery
	require.NoError(t, db.Take(&decision).Error)
	require.Equal(t, committed.Epoch, decision.Epoch)
	require.Equal(t, committed.RequestID, decision.RequestID)
	require.Equal(t, committed.ProofRound, decision.ProofRound)
	require.Equal(t, hash, decision.CensusHash)
	require.Equal(t, "PARTICIPATION_LOST", decision.Reason)
	require.Nil(t, decision.DeviceHoldAck)
	require.Nil(t, decision.CommandHoldAck)

	// The decision released the lease, so a replacement need not wait.
	var released journalRequest
	require.NoError(t, db.Take(&released).Error)
	require.Empty(t, released.LeaseOwner)
	require.Nil(t, released.LeaseUntil)
	c = testCoordinator(NewStore(c.store.db))
	c.worker = "replacement"
	c.scan = lostParticipation
	status, err := c.Status(ctx, in.Tenant)
	require.NoError(t, err)
	require.Contains(t, status.Blockers, deliveryRecoveryBlocker)
	back := in
	back.Target, back.RequestID, back.Reason = control.ModeShadow, "return", "stop delivery"
	back.ExpectedRevision, back.ExpectedEffectiveRevision = 2, 2
	for range 2 {
		got, err := c.Request(ctx, back)
		require.NoError(t, err)
		require.Equal(t, "QUEUED", got.Phase)
		require.True(t, got.Fenced && !got.Active)
	}
	changed := back
	changed.Reason = "replace audit"
	_, err = c.Request(ctx, changed)
	require.ErrorIs(t, err, errActivationFenced)
	changed.RequestID = "another"
	_, err = c.Request(ctx, changed)
	require.ErrorIs(t, err, ErrControlReturnPending)
	var queue []pendingReturn
	require.NoError(t, db.Find(&queue).Error)
	require.Len(t, queue, 1)
	require.Equal(t, back.Actor, queue[0].Actor)
	require.Equal(t, back.Reason, queue[0].Reason)
	require.Equal(t, committed.Epoch, queue[0].AfterEpoch)
	c = testCoordinator(NewStore(c.store.db))
	OnOwnerCallForTest(c, func() { t.Fatal("ordinary owner operation after recovery decision") })
	require.ErrorContains(t, c.Resume(ctx), errActivationFenced.Error())
	var requests []journalRequest
	require.NoError(t, db.Find(&requests).Error)
	require.Len(t, requests, 1)
	row := requests[0]
	require.Equal(t, commitActivation, row.Phase)
	require.Nil(t, row.FinishedAt)
	set, after, err := c.proofs(db, row)
	require.NoError(t, err)
	require.Equal(t, committed.proof(hash), row.proof(after))
	require.False(t, set.has(cj.UserManagement, cj.ReceiptAbort))
	require.False(t, set.has(cj.DeviceManagement, cj.ReceiptAck) || set.has(cj.CommandDelivery, cj.ReceiptAck))
	p, err := c.store.ControlAdmissionPolicy(ctx, in.Tenant)
	require.NoError(t, err)
	require.EqualValues(t, 2, p.Revision)
	require.Equal(t, control.ModeEnforce, p.Requested)
}

// A return can find the loss while a worker is still collecting. Recording the
// decision takes that worker's live lease away.
func TestDeliveryRecoveryRevokesTheLease(t *testing.T) {
	c, in := placedCoordinatorFixture(t)
	ctx := t.Context()
	_, err := c.Request(ctx, in)
	require.NoError(t, err)
	for range 3 {
		require.NoError(t, c.Resume(ctx))
	}
	db := c.store.sys(ctx)
	var row journalRequest
	require.NoError(t, db.Take(&row).Error)
	generation, err := claimJournalLease(db, row.key(), c.worker, 0, time.Minute)
	require.NoError(t, err)
	leased := func() error {
		return c.withLeasedRequest(ctx, row, generation, func(*gorm.DB, ControlAdmissionPolicyRevision, time.Time) error { return nil })
	}
	require.NoError(t, leased())

	other := testCoordinator(NewStore(c.store.db))
	other.worker, other.scan = "other", lostParticipation
	back := in
	back.Target, back.RequestID = control.ModeShadow, "return"
	back.ExpectedRevision, back.ExpectedEffectiveRevision = 2, 2
	queued, err := other.Request(ctx, back)
	require.NoError(t, err)
	require.Equal(t, "QUEUED", queued.Phase)

	require.ErrorIs(t, leased(), gorm.ErrRecordNotFound)
	require.NoError(t, db.Take(&row).Error)
	require.Empty(t, row.LeaseOwner)
	require.Nil(t, row.LeaseUntil)
}

func TestCompletedDeliveryRecovery(t *testing.T) {
	c, in := placedCoordinatorFixture(t)
	ctx := t.Context()
	_, err := c.Request(ctx, in)
	require.NoError(t, err)
	for range 6 {
		require.NoError(t, c.Resume(ctx))
	}
	_, err = c.ReleasedContinuity(ctx, in.Tenant)
	require.NoError(t, err)
	c.scan = lostParticipation
	status, err := c.Status(ctx, in.Tenant)
	require.NoError(t, err)
	require.False(t, status.Active)
	require.True(t, status.Fenced)
	c = testCoordinator(NewStore(c.store.db))
	_, err = c.ReleasedContinuity(ctx, in.Tenant)
	require.ErrorIs(t, err, errActivationFenced)
	status, err = c.Request(ctx, in)
	require.NoError(t, err)
	require.True(t, status.Fenced && !status.Active)
	in.Target, in.RequestID = control.ModeShadow, "return"
	in.ExpectedRevision, in.ExpectedEffectiveRevision = 2, 2
	for range 2 {
		status, err = c.Request(ctx, in)
		require.NoError(t, err)
		require.Equal(t, "QUEUED", status.Phase)
		require.True(t, status.Fenced && !status.Active)
	}
	var n int64
	require.NoError(t, c.store.sys(ctx).Model(&journalRequest{}).Count(&n).Error)
	require.EqualValues(t, 1, n)
}

func TestReturnRecordsLossEvenWhenStale(t *testing.T) {
	c, f, in := abortFixture(t, 3)
	ctx := t.Context()
	c.scan = lostParticipation
	back := requested(in.Tenant)
	back.Target, back.RequestID = control.ModeShadow, "stale"
	_, err := c.Request(ctx, back)
	require.ErrorIs(t, err, ErrControlAdmissionPolicyRevision)
	var n int64
	require.NoError(t, f.db.Model(&pendingReturn{}).Count(&n).Error)
	require.Zero(t, n)
	_, err = c.Abort(ctx, in)
	require.ErrorIs(t, err, errActivationFenced)
	c.scan = f.census
	require.ErrorContains(t, c.Resume(ctx), errActivationFenced.Error())
	status, err := c.Status(ctx, in.Tenant)
	require.NoError(t, err)
	require.Contains(t, status.Blockers, deliveryRecoveryBlocker)
}

func TestReleasedContinuityFencesRestoredEnforce(t *testing.T) {
	c, f, in := abortFixture(t, 6)
	ctx := t.Context()
	back := requested(in.Tenant)
	back.Target, back.RequestID = control.ModeShadow, "return"
	back.ExpectedRevision, back.ExpectedEffectiveRevision = 2, 2
	_, err := c.Request(ctx, back)
	require.NoError(t, err)
	in.RequestID, in.ExpectedEpoch = back.RequestID, 2
	_, err = c.Abort(ctx, in)
	require.NoError(t, err)
	require.NoError(t, c.Resume(ctx))
	c.scan = func(context.Context, string, string) cr.Census {
		v := cleanCensus()
		v.Evidence[cj.DeviceManagement].Routes[0].Excluded = false
		return v
	}
	_, err = c.ReleasedContinuity(ctx, in.Tenant)
	require.ErrorIs(t, err, errActivationFenced)
	var d deliveryRecovery
	require.NoError(t, f.db.Take(&d).Error)
	require.EqualValues(t, 1, d.Epoch)
	require.Equal(t, "EXCLUSION_LOST", d.Reason)
	c = testCoordinator(NewStore(c.store.db))
	back.RequestID = "retry"
	queued, err := c.Request(ctx, back)
	require.NoError(t, err)
	require.Equal(t, "QUEUED", queued.Phase)
	require.Contains(t, queued.Blockers, deliveryRecoveryBlocker)
	status, err := c.Status(ctx, in.Tenant)
	require.NoError(t, err)
	require.Equal(t, queued, status)
}
