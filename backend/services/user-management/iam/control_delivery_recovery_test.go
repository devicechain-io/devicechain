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
	v.Writers[cj.CommandDelivery][0].Trusted = false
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
	in.Target, in.RequestID = control.ModeShadow, "return"
	in.ExpectedRevision, in.ExpectedEffectiveRevision = 2, 2
	status, err = c.Request(ctx, in)
	require.NoError(t, err)
	require.Equal(t, "QUEUED", status.Phase)
	c = testCoordinator(NewStore(c.store.db))
	_, err = c.ReleasedContinuity(ctx, in.Tenant)
	require.ErrorIs(t, err, errActivationFenced)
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

func TestStaleReturnCannotDecideCommittedLoss(t *testing.T) {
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
	require.NoError(t, f.db.Model(&deliveryRecovery{}).Count(&n).Error)
	require.Zero(t, n)
	_, err = c.Abort(ctx, in)
	require.ErrorIs(t, err, errActivationFenced)
	require.ErrorContains(t, c.Resume(ctx), errActivationFenced.Error())
	c.scan = f.census
	status, err := c.Status(ctx, in.Tenant)
	require.NoError(t, err)
	require.Contains(t, status.Blockers, deliveryRecoveryBlocker)
}

func TestReturnFencesRestoredEnforce(t *testing.T) {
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
	back.RequestID = "retry"
	queued, err := c.Request(ctx, back)
	require.NoError(t, err)
	require.Equal(t, "QUEUED", queued.Phase)
	var d deliveryRecovery
	require.NoError(t, f.db.Take(&d).Error)
	require.EqualValues(t, 1, d.Epoch)
	require.Equal(t, "EXCLUSION_LOST", d.Reason)
	c = testCoordinator(NewStore(c.store.db))
	queued, err = c.Request(ctx, back)
	require.NoError(t, err)
	require.Equal(t, "QUEUED", queued.Phase)
	require.Contains(t, queued.Blockers, deliveryRecoveryBlocker)
	status, err := c.Status(ctx, in.Tenant)
	require.NoError(t, err)
	require.Equal(t, queued, status)

	// The held release precedes the cancelled return. Its immutable
	// binding is from epoch 1, but promotion must allocate epoch 3.
	f = installAbortOwners(c, f.db)
	c.scan = withoutRoute(f.census)
	var holds []string
	f.hold = func(op cj.DeliveryOperation) error {
		require.EqualValues(t, 1, op.Held.Epoch)
		holds = append(holds, op.Boot.Area)
		return nil
	}
	require.NoError(t, c.Resume(ctx))
	require.Len(t, holds, 2)
	promoted, err := c.Request(ctx, back)
	require.NoError(t, err)
	require.Equal(t, prepareActivation, promoted.Phase)
	require.EqualValues(t, 3, promoted.Epoch)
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
	c.scan = lostParticipation
	require.ErrorContains(t, c.Resume(ctx), errActivationFenced.Error())
	var decision deliveryRecovery
	require.NoError(t, db.Take(&decision).Error)
	c.scan = f.census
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
			c.scan = lostParticipation
			require.ErrorContains(t, c.Resume(ctx), errActivationFenced.Error())
			c.scan = f.census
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
				}
				v.Evidence[dm] = e
				return v
			}
			var calls []string
			f.hold = func(op cj.DeliveryOperation) error {
				calls = append(calls, op.Boot.Area)
				if op.Boot.Area == dm {
					switch fault {
					case "unarmed":
						// The owner's own transaction checks its guard.
						return cj.ErrOwnerProof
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
			case "missing owner", "old replica", "old protocol":
				require.Equal(t, []string{cd}, calls)
				require.NotEmpty(t, after.CommandHoldAck)
			case "unarmed", "stale boot", "replaced key", "wrong request", "forged":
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

func withoutRoute(scan cr.Scanner) cr.Scanner {
	return func(ctx context.Context, tenant, revision string) cr.Census {
		v := scan(ctx, tenant, revision)
		v.Evidence[cj.DeviceManagement].Routes[0].Excluded = false
		return v
	}
}

func checkRestrictedRecovery(t *testing.T, c *Coordinator, in ControlRequest, steps int, partial bool) {
	t.Helper()
	ctx := t.Context()
	db := c.store.sys(ctx)
	f := installAbortOwners(c, db)
	const dm, cd = cj.DeviceManagement, cj.CommandDelivery
	f.floors[dm], f.floors[cd] = 17, 41
	_, err := c.Request(ctx, in)
	require.NoError(t, err)
	for range steps {
		require.NoError(t, c.Resume(ctx))
	}
	collect := c.owners
	if partial {
		c.owners = func(ctx context.Context, v cr.Census, p cj.ActivationProof, w cr.Requirement, d *cj.ActivationReceipt) (cj.ActivationReceipt, error) {
			if w.Owner == cd {
				return cj.ActivationReceipt{}, errAbortCrash
			}
			return collect(ctx, v, p, w, d)
		}
		require.ErrorContains(t, c.Resume(ctx), errAbortCrash.Error())
		ExpireLeaseForTest(t, c.store)
	}
	var original journalRequest
	require.NoError(t, db.Take(&original).Error)
	set, hash, err := c.proofs(db, original)
	require.NoError(t, err)
	release := set[storeProof(cj.UserManagement, cj.ReceiptRelease)].Evidence
	if partial {
		kind := cj.ReceiptAck
		if steps == 5 {
			kind = cj.ReceiptReleased
		}
		require.True(t, set.has(dm, kind) && !set.has(cd, kind))
	}

	c = testCoordinator(NewStore(c.store.db))
	c.worker, c.discovery, c.scan = "replacement", f, withoutRoute(f.census)
	f.coordinator = c
	f.boot++
	require.NotEqual(t, hash, c.scan(ctx, in.Tenant, "2").Hash())
	var holds []string
	f.hold = func(op cj.DeliveryOperation) error {
		holds = append(holds, op.Boot.Area)
		require.Equal(t, set[storeProof(op.Boot.Area, cj.ReceiptStaged)].ActivationBinding, op.Held)
		return nil
	}
	c.owners = func(ctx context.Context, v cr.Census, p cj.ActivationProof, w cr.Requirement, d *cj.ActivationReceipt) (cj.ActivationReceipt, error) {
		var saved deliveryRecovery
		require.NoError(t, db.Take(&saved).Error)
		require.NotEmpty(t, saved.DeviceHoldAck)
		require.NotEmpty(t, saved.CommandHoldAck)
		require.Equal(t, p.Target == control.ModeEnforce, v.Held)
		if p.Target == control.ModeEnforce {
			require.Equal(t, original.proof(hash), p)
			require.Contains(t, []cj.ReceiptKind{cj.ReceiptAck, cj.ReceiptReleased}, w.Kind)
			require.False(t, set.has(w.Owner, w.Kind))
			if w.Kind == cj.ReceiptReleased && release != nil {
				require.Equal(t, release, d.Evidence)
			}
		}
		return collect(ctx, v, p, w, d)
	}
	if steps < 6 {
		require.ErrorContains(t, c.Resume(ctx), errActivationFenced.Error())
	} else {
		_, err = c.ReleasedContinuity(ctx, in.Tenant)
		require.ErrorIs(t, err, errActivationFenced)
	}
	require.Empty(t, holds)
	back := in
	back.RequestID, back.Target, back.Reason = "back", control.ModeShadow, "recover delivery"
	back.ExpectedRevision, back.ExpectedEffectiveRevision = 2, 2
	status, err := c.Request(ctx, back)
	require.NoError(t, err)
	require.Equal(t, "QUEUED", status.Phase)
	for range max(1, 6-steps) {
		require.NoError(t, c.Resume(ctx))
		status, err = c.Status(ctx, in.Tenant)
		require.NoError(t, err)
		require.True(t, status.Fenced && !status.Active)
		_, err = c.ReleasedContinuity(ctx, in.Tenant)
		require.ErrorIs(t, err, errActivationFenced)
	}
	require.Equal(t, []string{dm, cd}, holds)
	var rows []journalRequest
	require.NoError(t, db.Order("epoch").Find(&rows).Error)
	require.Len(t, rows, 2)
	require.Equal(t, completeActivation, rows[0].Phase)
	require.Equal(t, prepareActivation, rows[1].Phase)
	require.Equal(t, back.RequestID, rows[1].RequestID)
	require.Equal(t, back.Reason, rows[1].Reason)
	require.Equal(t, original.PlacementEpoch, rows[1].PlacementEpoch)
	final, frozen, err := c.proofs(db, rows[0])
	require.NoError(t, err)
	require.Equal(t, original.proof(hash), rows[0].proof(frozen))
	require.False(t, final.has(cj.UserManagement, cj.ReceiptAbort))
	if release != nil {
		require.Equal(t, release, final[storeProof(cj.UserManagement, cj.ReceiptRelease)].Evidence)
	}
	for range 5 {
		require.NoError(t, c.Resume(ctx))
	}
	require.Empty(t, f.lifts)
	f.fail = "forged " + cd
	require.Error(t, c.Resume(ctx))
	require.Len(t, f.lifts, 2)
	status, err = c.Status(ctx, in.Tenant)
	require.NoError(t, err)
	require.Equal(t, releaseActivation, status.Phase)
	require.True(t, status.Fenced && !status.Active)
	var interval controlPlacementInterval
	require.NoError(t, db.Take(&interval).Error)
	require.True(t, interval.Protected)
	f.fail = ""
	ExpireLeaseForTest(t, c.store)
	require.NoError(t, c.Resume(ctx))
	require.Len(t, f.lifts, 4)
	status, err = c.Request(ctx, back)
	require.NoError(t, err)
	require.Equal(t, completeActivation, status.Phase)
	require.False(t, status.Fenced || status.Active)
	require.Equal(t, control.ModeShadow, status.Effective)
	if db.Dialector.Name() == "postgres" {
		require.NoError(t, db.Take(&interval).Error)
		require.False(t, interval.Protected)
	}
	require.NoError(t, c.Resume(ctx))
	require.Len(t, holds, 2)
}

func TestRestrictedRecoveryRefusals(t *testing.T) {
	for _, fault := range []string{"missing hold", "wrong hold", "missing commit", "old writer", "unarmed", "wrong tenant", "lost interval"} {
		t.Run(fault, func(t *testing.T) {
			ctx := t.Context()
			c, f, _ := abortFixture(t, 3)
			c.scan = withoutRoute(f.census)
			require.ErrorContains(t, c.Resume(ctx), errActivationFenced.Error())
			OnOwnerCallForTest(c, func() { t.Fatal("advanced without both holds and qualified writers") })
			f.hold = func(op cj.DeliveryOperation) error { return nil }
			f.missing = cj.CommandDelivery
			require.Error(t, c.Resume(ctx))
			ExpireLeaseForTest(t, c.store)
			f.missing = ""
			var d deliveryRecovery
			require.NoError(t, f.db.Take(&d).Error)
			require.NotEmpty(t, d.DeviceHoldAck)
			require.Nil(t, d.CommandHoldAck)
			switch fault {
			case "missing hold":
				f.fail = "lost " + cj.CommandDelivery
			case "wrong hold":
				require.NoError(t, f.db.Model(&d).UpdateColumn("command_hold_ack", d.DeviceHoldAck).Error)
			case "missing commit":
				require.NoError(t, f.db.Where("step = ?", commitActivation).Delete(&activationEvent{}).Error)
			case "lost interval":
				require.NoError(t, f.db.Model(&controlPlacementInterval{}).Where("tenant_id = ?", d.TenantId).UpdateColumn("protected", false).Error)
			default:
				c.scan = func(ctx context.Context, tenant, revision string) cr.Census {
					v := withoutRoute(f.census)(ctx, tenant, revision)
					e := v.Evidence[cj.DeviceManagement]
					switch fault {
					case "old writer":
						e.WriterProtocol = 2
					case "unarmed":
						e.Guard = cj.GuardDormant
					case "wrong tenant":
						e.Tenant = "peer"
					}
					v.Evidence[cj.DeviceManagement] = e
					return v
				}
			}
			require.Error(t, c.Resume(ctx))
			var r journalRequest
			require.NoError(t, f.db.Take(&r).Error)
			require.Equal(t, commitActivation, r.Phase)
		})
	}
}

// A route that opened and closed again reads excluded, but it is not the closure this activation
// stands on. An owner refuses its next step over that, so user-management has to notice it.
func TestAReplacedPartIsALossThoughItsRouteReadsExcluded(t *testing.T) {
	type change func(*cj.RouteComponentEvidence)
	generation := func(p *cj.RouteComponentEvidence) { p.Generation++ }
	digest := func(p *cj.RouteComponentEvidence) { p.Digest = make([]byte, 32) }
	admission := func(p *cj.RouteComponentEvidence) { p.AdmissionGeneration++ }
	gone := func(p *cj.RouteComponentEvidence) { p.Part = "" }
	for name, tc := range map[string]struct {
		steps  int
		change change
		lost   bool
	}{
		"closed again, committed":    {3, generation, true},
		"closed again, acknowledged": {4, generation, true},
		"closed again, released":     {5, generation, true},
		"closed again, complete":     {6, generation, true},
		"other evidence, complete":   {6, digest, true},
		"part gone, complete":        {6, gone, true},
		"new admission, committed":   {3, admission, true},
		"new admission, complete":    {6, admission, false}, // an upgrade raised the writer floor
	} {
		for _, owner := range []string{cj.DeviceManagement, cj.CommandDelivery} {
			t.Run(name+" "+owner, func(t *testing.T) {
				ctx := t.Context()
				c, f, in := abortFixture(t, tc.steps)
				c.scan = func(ctx context.Context, tenant, revision string) cr.Census {
					v := f.census(ctx, tenant, revision)
					tc.change(&v.Evidence[owner].RouteComponents[0])
					require.Empty(t, v.RouteBlockers(tenant), "every route still reads excluded")
					return v
				}
				status, err := c.Status(ctx, in.Tenant)
				require.NoError(t, err)
				require.Equal(t, tc.steps == 6 && !tc.lost, status.Active)
				if tc.steps == 6 {
					err = c.ReviewReleased(ctx)
				} else {
					err = c.Resume(ctx)
				}
				require.Equal(t, tc.lost, err != nil, "%v", err)
				var d deliveryRecovery
				require.NoError(t, f.db.Limit(1).Find(&d).Error)
				require.Equal(t, tc.lost, d.Reason == "EXCLUSION_LOST")
				if !tc.lost {
					return
				}
				f.hold = func(cj.DeliveryOperation) error { return nil }
				back := requested(in.Tenant)
				back.RequestID, back.Target = "back", control.ModeShadow
				back.ExpectedRevision, back.ExpectedEffectiveRevision = 2, 2
				_, err = c.Request(ctx, back)
				require.NoError(t, err)
				for range max(1, 6-tc.steps) + 6 {
					require.NoError(t, c.Resume(ctx))
				}
				status, err = c.Status(ctx, in.Tenant)
				require.NoError(t, err)
				require.Equal(t, completeActivation, status.Phase)
				require.False(t, status.Fenced || status.Active)
				require.Equal(t, control.ModeShadow, status.Effective)
			})
		}
	}
}

// An operator who asks for the return first records the same loss.
func TestAReturnRecordsAReplacedPart(t *testing.T) {
	ctx := t.Context()
	c, f, in := abortFixture(t, 6)
	c.scan = func(ctx context.Context, tenant, revision string) cr.Census {
		v := f.census(ctx, tenant, revision)
		v.Evidence[cj.CommandDelivery].RouteComponents[0].Generation++
		return v
	}
	back := requested(in.Tenant)
	back.RequestID, back.Target = "back", control.ModeShadow
	back.ExpectedRevision, back.ExpectedEffectiveRevision = 2, 2
	status, err := c.Request(ctx, back)
	require.NoError(t, err)
	require.Equal(t, "QUEUED", status.Phase)
	var d deliveryRecovery
	require.NoError(t, f.db.Take(&d).Error)
	require.Equal(t, "EXCLUSION_LOST", d.Reason)
}

func TestCompletedRecoveryWaitsForAuditedReturn(t *testing.T) {
	ctx := t.Context()
	c, f, back, _ := lostRoute(t, 6)
	var calls []string
	f.hold = func(op cj.DeliveryOperation) error {
		calls = append(calls, op.Boot.Area)
		return nil
	}
	f.missing = cj.CommandDelivery
	require.Error(t, c.Resume(ctx))
	require.Equal(t, []string{cj.DeviceManagement}, calls)
	f.missing = ""
	require.NoError(t, c.Resume(ctx))
	require.Equal(t, []string{cj.DeviceManagement, cj.CommandDelivery}, calls)
	var rows []journalRequest
	require.NoError(t, f.db.Find(&rows).Error)
	require.Len(t, rows, 1)
	require.Equal(t, completeActivation, rows[0].Phase)
	require.Nil(t, rows[0].LeaseUntil)
	c.scan = f.census
	_, err := c.ReleasedContinuity(ctx, back.Tenant)
	require.ErrorIs(t, err, errActivationFenced)
	back.RequestID = "late"
	_, err = c.Request(ctx, back)
	require.NoError(t, err)
	f.missing = cj.DeviceManagement
	require.Error(t, c.Resume(ctx))
	status, err := c.Status(ctx, back.Tenant)
	require.NoError(t, err)
	require.Equal(t, "QUEUED", status.Phase)
	f.missing = ""
	interval := f.db.Model(&controlPlacementInterval{}).Where("tenant_id = ?", back.Tenant)
	require.NoError(t, interval.UpdateColumn("protected", false).Error)
	require.Error(t, c.Resume(ctx))
	status, err = c.Status(ctx, back.Tenant)
	require.NoError(t, err)
	require.Equal(t, "QUEUED", status.Phase)
	require.NoError(t, interval.UpdateColumn("protected", true).Error)
	require.NoError(t, c.Resume(ctx))
	status, err = c.Request(ctx, back)
	require.NoError(t, err)
	require.Equal(t, prepareActivation, status.Phase)
	require.Len(t, calls, 2)
}

func TestHeldCompletionRollsBackWithPromotion(t *testing.T) {
	ctx := t.Context()
	c, f, in := abortFixture(t, 5)
	c.scan = withoutRoute(f.census)
	f.hold = func(cj.DeliveryOperation) error { return nil }
	back := requested(in.Tenant)
	back.RequestID, back.Target = "back", control.ModeShadow
	back.ExpectedRevision, back.ExpectedEffectiveRevision = 2, 2
	queued, err := c.Request(ctx, back)
	require.NoError(t, err)
	require.Equal(t, "QUEUED", queued.Phase)
	// Fail the last write of promotion, after inserting the successor.
	require.NoError(t, f.db.Exec(`CREATE TRIGGER stop_promotion BEFORE INSERT ON iam_control_activation_events
		WHEN NEW.epoch = 2 BEGIN SELECT RAISE(ABORT, 'promotion interrupted'); END`).Error)
	require.ErrorContains(t, c.Resume(ctx), "promotion interrupted")
	var rows []journalRequest
	require.NoError(t, f.db.Find(&rows).Error)
	require.Len(t, rows, 1)
	require.Equal(t, releaseActivation, rows[0].Phase)
	require.Nil(t, rows[0].FinishedAt)
	set, _, err := c.proofs(f.db, rows[0])
	require.NoError(t, err)
	require.True(t, set.complete(releaseActivation, cr.Census{}))

	require.NoError(t, f.db.Exec("DROP TRIGGER stop_promotion").Error)
	ExpireLeaseForTest(t, c.store)
	OnOwnerCallForTest(c, func() { t.Fatal("repeated a durable RELEASED") })
	require.NoError(t, c.Resume(ctx))
	status, err := c.Request(ctx, back)
	require.NoError(t, err)
	require.Equal(t, prepareActivation, status.Phase)
	require.EqualValues(t, 2, status.Epoch)
}
