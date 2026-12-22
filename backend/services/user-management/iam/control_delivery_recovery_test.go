// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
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

// Rotation retires the old key for live traffic, retaining it for the journal.
type rotatedHoldKeys struct {
	fixtureKeys
	old cr.Keys
}

func (k rotatedHoldKeys) Verify(db *gorm.DB, purpose cj.ActivationPurpose, evidence []byte) ([]byte, error) {
	if data, err := k.fixtureKeys.Verify(db, purpose, evidence); err == nil {
		return data, nil
	}
	return k.old.Verify(db, purpose, evidence)
}

func TestDeliveryHoldRecovery(t *testing.T) {
	c, in := placedCoordinatorFixture(t)
	checkDeliveryHoldRecovery(t, c, in)
}

func checkDeliveryHoldRecovery(t *testing.T, c *Coordinator, in ControlRequest) {
	t.Helper()
	ctx := t.Context()
	db := c.store.sys(ctx)
	f := installAbortOwners(c, db)
	const dm, cd = cj.DeviceManagement, cj.CommandDelivery
	f.floors[dm], f.floors[cd] = 17, 41
	_, err := c.Request(ctx, in)
	require.NoError(t, err)
	for range 3 {
		require.NoError(t, c.Resume(ctx))
	}
	// Model divergent local progress for the same globally committed epoch.
	// Neither owner can be recovered by asking whether PREPARE can be undone.
	original := map[string]cj.ActivationBinding{dm: *f.stores[dm].stage, cd: *f.stores[cd].stage}
	f.stores[cd].stage, f.stores[cd].identity = nil, "released"
	require.Equal(t, "prepared", f.stores[dm].identity)
	f.missing = cd
	require.ErrorContains(t, c.Resume(ctx), errActivationFenced.Error())
	var decision deliveryRecovery
	require.NoError(t, db.Take(&decision).Error)
	f.missing = ""
	stores := map[string]*gorm.DB{}
	for _, area := range []string{dm, cd} {
		stores[area] = newTestStore(t).sys(ctx)
		require.NoError(t, stores[area].AutoMigrate(&cj.DeliveryHold{}))
	}
	var calls []cj.DeliveryOperation
	f.hold = func(op cj.DeliveryOperation) error {
		area := op.Boot.Area
		if area == dm {
			require.Equal(t, "prepared", f.stores[dm].identity)
			require.Equal(t, f.stores[dm].stage, &op.Held)
		} else {
			require.Equal(t, "released", f.stores[cd].identity)
			require.Nil(t, f.stores[cd].stage)
		}
		require.Equal(t, original[area], op.Held)
		data, err := f.coordinator.keys.Verify(db, cj.PurposeContinuity, op.Continuity)
		require.NoError(t, err)
		var statement cj.Continuity
		require.NoError(t, json.Unmarshal(data, &statement))
		require.Equal(t, decision.CensusHash, statement.CensusHash)
		require.Equal(t, decision.ProofRound, statement.ProofRound)
		require.Equal(t, statement.Deadline, op.Deadline, "both deadlines come from one database reading")
		require.Equal(t, &cj.ErasureFloors{Device: 17, Command: 41}, statement.Floors)
		calls = append(calls, op)
		return stores[area].Transaction(func(tx *gorm.DB) error { return cj.ApplyDelivery(tx, op) })
	}
	f.fail = "lost " + dm
	require.Error(t, c.Resume(ctx))
	require.Len(t, calls, 2, "the first lost answer must not prevent the other hold")
	for _, store := range stores {
		require.ErrorIs(t, cj.RequireDeliveryOpen(store, in.Tenant), cj.ErrOwnerProof)
	}
	var partial deliveryRecovery
	require.NoError(t, db.Take(&partial).Error)
	require.Nil(t, partial.DeviceHoldAck)
	require.NotEmpty(t, partial.CommandHoldAck)
	var before journalRequest
	require.NoError(t, db.Take(&before).Error)
	ExpireLeaseForTest(t, c.store)
	next := testCoordinator(NewStore(c.store.db))
	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	next.keys = rotatedHoldKeys{fixtureKeys(key), c.keys}
	next.worker, next.discovery, next.scan = "replacement", f, f.census
	f.coordinator, f.fail, f.missing = next, "", cd
	f.boot++
	OnOwnerCallForTest(next, func() { t.Fatal("ordinary activation while fenced") })
	require.ErrorContains(t, next.Resume(ctx), errActivationFenced.Error())
	require.Len(t, calls, 3)
	require.NotEqual(t, calls[0].Boot, calls[2].Boot)
	require.NotEqual(t, calls[0].Continuity, calls[2].Continuity)
	require.Equal(t, calls[0].Held, calls[2].Held)
	var recovered deliveryRecovery
	require.NoError(t, db.Take(&recovered).Error)
	require.NotEmpty(t, recovered.DeviceHoldAck)
	require.Equal(t, partial.CommandHoldAck, recovered.CommandHoldAck)
	var after journalRequest
	require.NoError(t, db.Take(&after).Error)
	require.Greater(t, after.LeaseGeneration, before.LeaseGeneration)
	require.Equal(t, commitActivation, after.Phase)
	require.Nil(t, after.FinishedAt)
	ExpireLeaseForTest(t, next.store)
	require.ErrorContains(t, next.Resume(ctx), errActivationFenced.Error())
	require.Len(t, calls, 3)
}

func TestDeliveryHoldRefusals(t *testing.T) {
	const dm, cd = cj.DeviceManagement, cj.CommandDelivery
	for _, fault := range []string{
		"wrong floor", "conflicting binding", "missing commit", "old issuer",
		"missing owner", "old replica", "old protocol", "unarmed",
		"stale boot", "replaced key", "wrong request", "forged", "lease lost", "changed binding",
	} {
		t.Run(fault, func(t *testing.T) {
			ctx := t.Context()
			c, f, in := abortFixture(t, 3)
			f.missing = cd
			require.ErrorContains(t, c.Resume(ctx), errActivationFenced.Error())
			f.missing = ""
			var d deliveryRecovery
			require.NoError(t, f.db.Take(&d).Error)
			switch fault {
			case "wrong floor":
				require.NoError(t, f.db.Model(&d).UpdateColumn("device_floor", 100).Error)
			case "conflicting binding":
				require.NoError(t, f.db.Model(&d).UpdateColumn("request_id", "different").Error)
			case "missing commit":
				require.NoError(t, f.db.Where("step = ?", commitActivation).Delete(&activationEvent{}).Error)
			case "missing owner":
				f.missing = dm
			case "forged", "wrong request", "replaced key":
				f.fail = fault + " " + dm
			}
			c.scan = func(ctx context.Context, tenant, revision string) cr.Census {
				v := f.census(ctx, tenant, revision)
				e := v.Evidence[dm]
				switch fault {
				case "old issuer":
					v.Writers[cj.UserManagement][0].Trusted = false
				case "old replica":
					v.Blockers = []cj.ReadinessBlocker{{Area: dm, Code: "LIVE_OLD_WRITER"}}
				case "old protocol":
					e.WriterProtocol = 2
				case "unarmed":
					e.Guard = cj.GuardDormant
				}
				v.Evidence[dm] = e
				return v
			}
			var calls []string
			f.hold = func(op cj.DeliveryOperation) error {
				calls = append(calls, op.Boot.Area)
				if op.Boot.Area == dm {
					switch fault {
					case "stale boot":
						f.boot++
					case "lease lost":
						ExpireLeaseForTest(t, c.store)
					case "changed binding":
						require.NoError(t, f.db.Model(&d).UpdateColumn("revision", 99).Error)
					}
				}
				return nil
			}
			require.Error(t, c.Resume(ctx))
			var after deliveryRecovery
			require.NoError(t, f.db.Take(&after).Error)
			require.Nil(t, after.DeviceHoldAck)
			switch fault {
			case "missing owner", "old replica", "old protocol", "unarmed":
				require.Equal(t, []string{cd}, calls)
				require.NotEmpty(t, after.CommandHoldAck)
			case "stale boot", "replaced key", "wrong request", "forged":
				require.Contains(t, calls, dm)
				require.NotEmpty(t, after.CommandHoldAck)
			case "lease lost", "changed binding":
				require.Equal(t, []string{dm}, calls)
				require.Nil(t, after.CommandHoldAck)
			default:
				require.Empty(t, calls, in.Tenant)
				require.Nil(t, after.CommandHoldAck)
			}
		})
	}
}
