// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	cr "github.com/devicechain-io/dc-user-management/internal/claimreadiness"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

var errAbortCrash = errors.New("lost abort response")

type fakeAbortStore struct {
	stage                  *cj.ActivationBinding
	identity, before, gate string
	committed              bool
	tombstone              []byte
	abortedEpoch           int64
}

// Apply under the simulated exclusive lock. Assign the entire before-image
// restoration and tombstone together, including on a never-staged owner.
func (s *fakeAbortStore) apply(op cj.OwnerOperation) error {
	if !op.Valid() || op.Action != cj.ReceiptAborted || !time.Now().Before(op.Deadline) {
		return errActivationFenced
	}
	if s.abortedEpoch == op.Epoch {
		if !bytes.Equal(s.tombstone, op.Abort) || (s.stage != nil && s.stage.Epoch == op.Epoch) {
			return errActivationFenced
		}
		return nil
	}
	if s.committed || op.Epoch < s.abortedEpoch {
		return errActivationFenced
	}
	next := *s
	if s.stage != nil {
		got, err := op.ActivationBinding.Canonical()
		want, other := s.stage.Canonical()
		if err != nil || other != nil || !bytes.Equal(got, want) || s.identity != "prepared" || s.before == "" {
			return errActivationFenced
		}
		next.identity, next.stage = s.before, nil
	} else if s.identity == "prepared" {
		return errActivationFenced
	}
	next.tombstone, next.abortedEpoch = bytes.Clone(op.Abort), op.Epoch
	*s = next
	return nil
}

type fakeAbortOwners struct {
	lifts             []cj.DeliveryOperation
	hold              func(cj.DeliveryOperation) error
	coordinator       *Coordinator
	floors            map[string]int64
	responses         map[string][]byte
	db                *gorm.DB
	keys              cr.Keys
	stores            map[string]*fakeAbortStore
	process           map[string]ed25519.PrivateKey
	targets           map[string]cr.AbortTarget
	requests          map[string][][]byte
	unsupported, fail string
	boot              int
	missing           string
	skew              time.Duration
}

func (f *fakeAbortOwners) census(ctx context.Context, tenant, _ string) cr.Census {
	if tenant == "" {
		tenant = "acme"
	}
	v := currentCensus(ctx, f.coordinator.store, tenant)
	delete(v.Writers, f.missing)
	for area, writers := range v.Writers {
		for i := range writers {
			w := &v.Writers[area][i]
			w.Trusted = true
			w.ContainerID = fmt.Sprintf("%s-%d", w.UID, f.boot)
			if w.Name == "" {
				w.Name = w.UID
			}
		}
	}
	return v
}

func (f *fakeAbortOwners) Resolve(ctx context.Context, v cr.Census, p cj.ActivationProof, area string) (cr.AbortTarget, error) {
	if area == f.unsupported || len(v.Writers[area]) == 0 {
		return cr.AbortTarget{}, errOwnersNeeded
	}
	w := v.Writers[area][0]
	if prev, ok := f.targets[area]; ok && prev.Boot.ContainerID == w.ContainerID && prev.Boot.PodUID == w.UID {
		return prev, nil
	}
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return cr.AbortTarget{}, err
	}
	f.process[area] = private

	// Another replica endorsed this process, so not with this pod's clock.
	now, err := rdb.WallNow(f.db, time.Now)
	if err != nil {
		return cr.AbortTarget{}, err
	}
	now = now.UTC()
	b := cj.OwnerBoot{Instance: f.coordinator.store.db.Microservice.InstanceId, Namespace: "ns", ServiceAccount: area, AccountUID: "account", Area: area, PodUID: w.UID, PodName: w.Name, ContainerID: w.ContainerID,
		StartedAt: now.Add(-time.Hour), Release: "qualified", ImageDigest: "digest", KeyID: cj.ActivationKeyID(public)}
	statement, err := cj.EndorseOwner(b, public, now, now.Add(time.Minute))
	if err != nil {
		return cr.AbortTarget{}, err
	}
	endorsement, err := f.coordinator.keys.Sign(ctx, cj.PurposeKeyEndorsement, statement)
	if err != nil {
		return cr.AbortTarget{}, err
	}
	target := cr.AbortTarget{Boot: b, Endorsement: endorsement}

	f.targets[area] = target
	return target, nil
}

func (f *fakeAbortOwners) Probe(ctx context.Context, b cj.OwnerBoot, auth []byte) ([]byte, error) {
	area := b.Area
	if f.fail == "replay "+area {
		return f.responses[area], nil
	}
	now, err := rdb.WallNow(f.db, time.Now)
	if err != nil {
		return nil, err
	}
	floor := f.floors[area]
	if f.fail == "purged "+area {
		floor++
	}
	r := cj.FloorResponse{Challenge: sha256.Sum256(auth), Floor: floor, ObservedAt: now.UTC().Truncate(time.Microsecond), NoPurge: floor == 0, CatalogVerified: true, Undoable: true}
	if f.fail == "zero "+area {
		r.Floor = 0
	}
	if f.fail == "restart "+area {
		// Same inventory and container, new process key at re-resolution.
		delete(f.targets, area)
	}
	raw, err := json.Marshal(r)
	if err != nil {
		return nil, err
	}
	answer, err := cj.SignActivationEvidence(cj.PurposeFloorResponse, f.process[area], raw)
	f.responses[area] = answer
	return answer, err
}

func (f *fakeAbortOwners) Send(ctx context.Context, b cj.OwnerBoot, auth []byte) ([]byte, error) {
	area := b.Area
	f.requests[area] = append(f.requests[area], bytes.Clone(auth))
	raw, err := cj.VerifyActivationEvidence(cj.PurposeActivationBinding, auth, f.keys.CollectorKeys(f.db).Live)
	var op cj.OwnerOperation
	if err != nil || json.Unmarshal(raw, &op) != nil || op.Boot != b || b != f.targets[area].Boot {
		return nil, cj.ErrOwnerProof
	}
	// A separate connection must already see this exact decision.
	var decision journalReceipt
	if err := f.db.Where("tenant_id = ? AND epoch = ? AND kind = ?", op.TenantId, op.Epoch, cj.ReceiptAbort).Take(&decision).Error; err != nil {
		return nil, err
	}
	if !bytes.Equal(decision.Evidence, op.Abort) {
		return nil, cj.ErrOwnerProof
	}
	if f.fail == "before "+area {
		return nil, errAbortCrash
	}
	if err := f.stores[area].apply(op); err != nil {
		return nil, err
	}
	if f.fail == "after "+area {
		return nil, errAbortCrash
	}
	now, err := rdb.WallNow(f.db, time.Now)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(auth)
	answer, err := json.Marshal(cj.OwnerReceipt{Operation: sum[:], Endorsement: f.targets[area].Endorsement, ObservedAt: now.Add(f.skew).UTC().Truncate(time.Microsecond)})
	if err != nil {
		return nil, err
	}
	key := f.process[area]
	if f.fail == "forged "+area {
		key = ed25519.NewKeyFromSeed(make([]byte, 32))
	}
	return cj.SignActivationEvidence(cj.PurposeOwnerOperation, key, answer)
}

func newDiscoveryFixture(c *Coordinator, db *gorm.DB) *fakeAbortOwners {
	return &fakeAbortOwners{coordinator: c, floors: map[string]int64{}, responses: map[string][]byte{}, db: db, keys: c.keys, stores: map[string]*fakeAbortStore{
		cj.DeviceManagement: {identity: "released"}, cj.CommandDelivery: {identity: "pristine", gate: "prior"}},
		process: map[string]ed25519.PrivateKey{}, targets: map[string]cr.AbortTarget{}, requests: map[string][][]byte{}}
}
func installAbortOwners(c *Coordinator, db *gorm.DB) *fakeAbortOwners {
	f := newDiscoveryFixture(c, db)
	c.scan, c.abort, c.discovery = f.census, f, f
	c.owners = func(ctx context.Context, v cr.Census, p cj.ActivationProof, w cr.Requirement, d *cj.ActivationReceipt) (cj.ActivationReceipt, error) {
		s := f.stores[w.Owner]
		if s.abortedEpoch >= p.Epoch {
			return cj.ActivationReceipt{}, errActivationFenced
		}
		if key, ok := c.keys.(fixtureKeys); ok {
			if err := collectable(f.db, v, p, key); err != nil {
				return cj.ActivationReceipt{}, err
			}
		}
		r, err := ownerFixture(ctx, v, p, w, d)
		if err != nil {
			return r, err
		}
		*r.ErasureEpoch = f.floors[w.Owner]
		if w.Kind == cj.ReceiptStaged && s.stage == nil {
			s.stage, s.before, s.identity = &r.ActivationBinding, s.identity, "prepared"
		}
		if w.Kind == cj.ReceiptAck {
			s.committed = true
		}
		if w.Kind == cj.ReceiptReleased {
			s.stage, s.identity, s.committed = nil, "released", false
		}
		now, err := rdb.WallNow(db, time.Now)
		r.ObservedAt = now.Add(f.skew).UTC().Truncate(time.Microsecond)
		if r.ValidUntil != nil {
			*r.ValidUntil = now.UTC().Truncate(time.Microsecond).Add(time.Minute)
		}
		return r, err
	}
	return f
}

func abortFixture(t *testing.T, steps int) (*Coordinator, *fakeAbortOwners, ControlAbort) {
	t.Helper()
	c, in := placedCoordinatorFixture(t)
	f := installAbortOwners(c, c.store.sys(t.Context()))
	status, err := c.Request(t.Context(), in)
	require.NoError(t, err)
	require.Equal(t, prepareActivation, status.Phase)
	for range steps {
		require.NoError(t, c.Resume(t.Context()))
	}
	return c, f, ControlAbort{Tenant: in.Tenant, RequestID: in.RequestID, ExpectedEpoch: status.Epoch, ExpectedIncarnation: status.Incarnation, Actor: "second operator", Reason: "cancel change"}
}

func TestAbortOwnerRecovery(t *testing.T) {
	for _, area := range []string{cj.DeviceManagement, cj.CommandDelivery} {
		for _, point := range []string{"before ", "after ", "forged "} {
			t.Run(point+area, func(t *testing.T) {
				c, f, in := abortFixture(t, 2)
				ctx := t.Context()
				status, err := c.Abort(ctx, in)
				require.NoError(t, err)
				require.Equal(t, abortingActivation, status.Phase)
				require.Empty(t, f.requests)
				f.fail = point + area
				require.Error(t, c.Resume(ctx))
				require.Len(t, f.requests[area], 1)
				var n int64
				require.NoError(t, f.db.Model(&journalReceipt{}).Where("kind = ? AND owner = ?", cj.ReceiptAborted, area).Count(&n).Error)
				require.Zero(t, n)
				f.fail = ""
				f.boot++
				ExpireLeaseForTest(t, c.store)
				c.worker = "replacement"
				require.NoError(t, c.Resume(ctx))
				require.Len(t, f.requests[area], 2)
				require.NotEqual(t, f.requests[area][0], f.requests[area][1])
				if area == cj.CommandDelivery {
					require.Len(t, f.requests[cj.DeviceManagement], 1)
				}
				status, err = c.Abort(ctx, in)
				require.NoError(t, err)
				require.Equal(t, abortedActivation, status.Phase)
				require.False(t, status.Active)
				require.False(t, status.Fenced)
				require.Equal(t, "released", f.stores[cj.DeviceManagement].identity)
				require.Equal(t, "pristine", f.stores[cj.CommandDelivery].identity)
				require.Equal(t, "prior", f.stores[cj.CommandDelivery].gate)
				decision := StoredReceiptForTest(t, c.store, cj.UserManagement, cj.ReceiptAbort)
				for owner, s := range f.stores {
					require.Nil(t, s.stage)
					require.NotEmpty(t, s.tombstone)
					for _, kind := range []cj.ReceiptKind{cj.ReceiptStaged, cj.ReceiptAck} {
						_, err = c.owners(ctx, cleanCensus(), decision.ActivationProof, storeProof(owner, kind), nil)
						require.ErrorIs(t, err, errActivationFenced)
					}
				}
				in.Reason = "changed"
				_, err = c.Abort(ctx, in)
				require.ErrorIs(t, err, errActivationFenced)
			})
		}
	}
}

func TestAbortRefusals(t *testing.T) {
	for _, fault := range []string{"unsupported", "absent", "off", "epoch", "incarnation", "id", "reason", "commit event", "release", "already committed"} {
		t.Run(fault, func(t *testing.T) {
			c, f, in := abortFixture(t, 2)
			ctx := t.Context()
			var row journalRequest
			require.NoError(t, f.db.Take(&row).Error)
			switch fault {
			case "unsupported":
				f.unsupported = cj.CommandDelivery
			case "absent":
				c.abort = nil
			case "off":
				c.canEnforce = false
			case "incarnation":
				in.ExpectedIncarnation = 0
			case "epoch":
				in.ExpectedEpoch++
			case "id":
				in.RequestID = "other"
			case "reason":
				in.Reason = " "
			case "commit event":
				require.NoError(t, row.event(f.db, commitActivation, time.Now()))
			case "release":
				r := cj.ActivationReceipt{ActivationProof: row.proof(f.census(ctx, "", "").Hash()), Owner: cj.UserManagement, Kind: cj.ReceiptRelease, Subject: cj.StoreSubject, ObservedAt: time.Now().UTC().Truncate(time.Microsecond)}
				r.ProofRound++
				var err error
				r.Evidence, err = cr.Attest(ctx, c.keys, r)
				require.NoError(t, err)
				digest := sha256.Sum256(r.Evidence)
				require.NoError(t, f.db.Create(&journalReceipt{ActivationReceipt: r, EvidenceHash: digest[:]}).Error)
			case "already committed":
				require.NoError(t, c.Resume(ctx))
			}
			_, err := c.Abort(ctx, in)
			require.Error(t, err)
			var n int64
			require.NoError(t, f.db.Model(&journalReceipt{}).Where("kind = ?", cj.ReceiptAbort).Count(&n).Error)
			require.Zero(t, n)
			require.Empty(t, f.requests)
		})
	}
}

func TestAbortBlocksLateCommit(t *testing.T) {
	c, f, in := abortFixture(t, 2)
	ctx := t.Context()
	var row journalRequest
	require.NoError(t, f.db.Take(&row).Error)
	require.Equal(t, quiesceActivation, row.Phase)
	_, err := c.Abort(ctx, in)
	require.NoError(t, err)
	generation, err := claimJournalLease(f.db, row.key(), c.worker, 0, time.Minute)
	require.NoError(t, err)
	for _, restart := range []bool{false, true} {
		require.ErrorIs(t, c.advance(ctx, row, generation, f.census(ctx, "", ""), restart), errActivationFenced)
	}
	var count int64
	require.NoError(t, f.db.Model(&activationEvent{}).Where("step IN ?", []string{"COMMIT", "ABORT"}).Count(&count).Error)
	require.Zero(t, count)
	p, err := c.store.ControlAdmissionPolicy(ctx, in.Tenant)
	require.NoError(t, err)
	require.EqualValues(t, 1, p.Revision)
	require.NoError(t, row.key().request(f.db).UpdateColumn("proof_round", 2).Error)
	row.ProofRound++
	require.ErrorIs(t, c.advance(ctx, row, generation, f.census(ctx, "", ""), true), errActivationFenced)
}

// Stop on both sides of every write, including the lease writes, both
// attestations and all three writes that finish and promote the return.
// An injected error rolls back the current transaction. Earlier transactions
// remain visible to a replacement coordinator.
func TestAbortCrashAtEveryWrite(t *testing.T) {
	writes := []string{"operator lease", "decision", "release lease", "resume lease", "device readback", "command readback", "finish", "queued return", "prepare event"}
	for i, name := range writes {
		for _, side := range []string{"before", "after"} {
			t.Run(side+" "+name, func(t *testing.T) {
				c, f, in := abortFixture(t, 0)
				ctx := t.Context()
				back := requested(in.Tenant)
				back.Target, back.RequestID = control.ModeShadow, "back"
				status, err := c.Request(ctx, back)
				require.NoError(t, err)
				require.Equal(t, "QUEUED", status.Phase)
				seen := 0
				stop := func(tx *gorm.DB) {
					seen++
					if seen == i+1 {
						tx.AddError(errAbortCrash)
					}
				}
				callbacks := f.db.Callback()
				if side == "before" {
					require.NoError(t, callbacks.Create().Before("gorm:create").Register("abort:stop", stop))
					require.NoError(t, callbacks.Update().Before("gorm:update").Register("abort:stop", stop))
				} else {
					require.NoError(t, callbacks.Create().After("gorm:create").Register("abort:stop", stop))
					require.NoError(t, callbacks.Update().After("gorm:update").Register("abort:stop", stop))
				}
				_, err = c.Abort(ctx, in)
				if err == nil {
					err = c.Resume(ctx)
				}
				require.ErrorContains(t, err, errAbortCrash.Error())
				require.Equal(t, i+1, seen)
				require.NoError(t, callbacks.Create().Remove("abort:stop"))
				require.NoError(t, callbacks.Update().Remove("abort:stop"))
				var first journalRequest
				require.NoError(t, f.db.Where("epoch = 1").Take(&first).Error)
				require.Nil(t, first.FinishedAt)
				var n int64
				require.NoError(t, f.db.Model(&journalReceipt{}).Where("kind = ?", cj.ReceiptAbort).Count(&n).Error)
				require.Equal(t, i > 2, n == 1)
				if i <= 3 {
					require.Empty(t, f.requests)
				}
				ExpireLeaseForTest(t, c.store)
				next := testCoordinator(NewStore(c.store.db))
				next.worker, next.abort, next.scan, next.discovery = "replacement", f, f.census, f
				status, err = next.Abort(ctx, in)
				require.NoError(t, err)
				require.Equal(t, abortingActivation, status.Phase)
				require.NoError(t, next.Resume(ctx))
				status, err = next.Abort(ctx, in)
				require.NoError(t, err)
				require.Equal(t, abortedActivation, status.Phase)
				status, err = next.Request(ctx, back)
				require.NoError(t, err)
				require.Equal(t, prepareActivation, status.Phase)
				require.EqualValues(t, 2, status.Epoch)
				require.EqualValues(t, 2, status.Revision)
				for _, s := range f.stores {
					require.NotEmpty(t, s.tombstone, "never-staged owner")
				}
				require.NoError(t, f.db.Model(&journalReceipt{}).Count(&n).Error)
				require.EqualValues(t, 3, n)
			})
		}
	}
}

func TestAbortPolicyChangedReturnsOnActualRevisions(t *testing.T) {
	c, f, in := abortFixture(t, 1)
	ctx := t.Context()
	back := requested(in.Tenant)
	back.Target, back.RequestID = control.ModeShadow, "back"
	_, err := c.Request(ctx, back)
	require.NoError(t, err)
	for _, tenant := range []string{in.Tenant, ""} {
		current, err := newestControlAdmissionPolicy(f.db, tenant)
		require.NoError(t, err)
		_, err = appendControlAdmissionPolicy(f.db, current, control.ModeShadow, current.Revision, "old", "changed")
		require.NoError(t, err)
	}
	require.NoError(t, c.Resume(ctx))
	require.Empty(t, f.requests)
	r := StoredReceiptForTest(t, c.store, cj.UserManagement, cj.ReceiptAbort)
	decision, err := c.openAbort(f.db, r)
	require.NoError(t, err)
	require.Equal(t, "POLICY_CHANGED", decision.Reason)
	require.Equal(t, cj.UserManagement, decision.Actor)
	require.NoError(t, c.Resume(ctx))
	status, err := c.Request(ctx, requested(in.Tenant))
	require.NoError(t, err)
	require.Equal(t, abortedActivation, status.Phase)
	var next journalRequest
	require.NoError(t, f.db.Where("request_id = ?", back.RequestID).Take(&next).Error)
	require.EqualValues(t, 2, next.ExpectedRevision)
	require.EqualValues(t, 3, next.ExpectedEffectiveRevision)
	require.EqualValues(t, 4, next.Revision)
	for range 6 {
		require.NoError(t, c.Resume(ctx))
	}
	status, err = c.Request(ctx, back)
	require.NoError(t, err)
	require.Equal(t, completeActivation, status.Phase)
	require.Equal(t, control.ModeShadow, status.Effective)
	for owner := range f.stores {
		_, err = c.owners(ctx, cleanCensus(), decision.ActivationProof, storeProof(owner, cj.ReceiptStaged), nil)
		require.ErrorIs(t, err, errActivationFenced)
	}
}

func TestAbortRejectsChangedPurgeFloorAcrossRounds(t *testing.T) {
	c, f, in := abortFixture(t, 1)
	ctx := t.Context()
	f.boot++
	require.NoError(t, c.Resume(ctx))
	var row journalRequest
	require.NoError(t, f.db.Take(&row).Error)
	require.EqualValues(t, 2, row.ProofRound)
	f.fail = "purged " + cj.CommandDelivery
	_, err := c.Abort(ctx, in)
	require.ErrorIs(t, err, errActivationFenced)
	require.Empty(t, f.requests)
	var n int64
	require.NoError(t, f.db.Model(&journalReceipt{}).Where("kind = ?", cj.ReceiptAbort).Count(&n).Error)
	require.Zero(t, n)
}

func TestAbortWrongJournalPurpose(t *testing.T) {
	c, f, in := abortFixture(t, 1)
	_, err := c.Abort(t.Context(), in)
	require.NoError(t, err)
	r := StoredReceiptForTest(t, c.store, cj.UserManagement, cj.ReceiptAbort)
	raw, err := c.keys.Verify(f.db, cj.PurposeAbortAuthorization, r.Evidence)
	require.NoError(t, err)
	wrong, err := c.keys.Sign(t.Context(), cj.PurposeReleaseAuthorization, raw)
	require.NoError(t, err)
	ReplaceEvidenceForTest(t, c.store, cj.UserManagement, cj.ReceiptAbort, wrong)
	require.Error(t, c.Resume(t.Context()))
	require.Empty(t, f.requests)
}

// Exercise the real signer through its external test without importing identity.
func AbortOwnersForTest(ctx context.Context, c *Coordinator) {
	installAbortOwners(c, c.store.sys(ctx))
}

func TestAbortTenantPlacement(t *testing.T) {
	for _, change := range []string{"pin", "clear", "assignment", "peer", "finalize"} {
		t.Run(change, func(t *testing.T) {
			ctx := t.Context()
			c, in := coordinatorFixture(t)
			db := c.store.sys(ctx)
			require.NoError(t, db.AutoMigrate(&PartitionConfig{}, &VPartitionAssignment{}, &TenantVPartitionOverride{}, &TenantPurge{}, &TenantPurgeStore{}, &controlPlacementInterval{}))
			c.store.db.Microservice = &core.Microservice{InstanceId: "instance", FunctionalArea: "user-management"}
			require.NoError(t, db.Create(&Tenant{Token: "peer", Enabled: true}).Error)
			table, err := c.store.EnsurePlacement(ctx, 4)
			require.NoError(t, err)
			vp := (table.VPartition("instance", in.Tenant) + 1) % 4
			require.NoError(t, c.store.SetTenantOverride(ctx, in.Tenant, vp))
			f := installAbortOwners(c, db)
			status, err := c.Request(ctx, in)
			require.NoError(t, err)
			require.NoError(t, c.Resume(ctx))
			_, err = c.Abort(ctx, ControlAbort{Tenant: in.Tenant, RequestID: in.RequestID, ExpectedEpoch: status.Epoch, ExpectedIncarnation: status.Incarnation, Actor: "operator", Reason: "cancel"})
			require.NoError(t, err)
			other := (vp + 1) % 4
			switch change {
			case "pin":
				require.ErrorIs(t, c.store.SetTenantOverride(ctx, in.Tenant, other), errActivationFenced)
			case "clear":
				require.ErrorIs(t, c.store.ClearTenantOverride(ctx, in.Tenant), errActivationFenced)
			case "assignment":
				require.ErrorIs(t, c.store.AssignVPartition(ctx, vp, 1), errActivationFenced)
			case "finalize":
				stop := func(tx *gorm.DB) {
					if _, ok := tx.Statement.Model.(*journalRequest); ok && len(f.requests[cj.CommandDelivery]) == 1 {
						tx.AddError(errAbortCrash)
					}
				}
				require.NoError(t, db.Callback().Update().Before("gorm:update").Register("abort:stop", stop))
				require.ErrorContains(t, c.Resume(ctx), errAbortCrash.Error())
				require.NoError(t, db.Callback().Update().Remove("abort:stop"))
				ExpireLeaseForTest(t, c.store)
				f.unsupported = cj.DeviceManagement
			}
			require.NoError(t, c.store.SetTenantOverride(ctx, "peer", other))
			require.NoError(t, c.store.AssignVPartition(ctx, other, 1))
			if change == "finalize" {
				peer, epoch := beginPurge(t, c.store, "pinned")
				require.NoError(t, db.Create(&TenantVPartitionOverride{TenantToken: "pinned", VPartition: other}).Error)
				rec, err := c.store.EnsurePurgeRecord(ctx, peer.Token, epoch)
				require.NoError(t, err)
				require.NoError(t, c.store.CompleteTenantPurge(ctx, peer, rec, 1, time.Now().UTC()))
			}
			require.NoError(t, c.store.ClearTenantOverride(ctx, "peer"))
			require.NoError(t, c.Resume(ctx))
			status, err = c.Status(ctx, in.Tenant)
			require.NoError(t, err)
			require.Equal(t, abortedActivation, status.Phase)
			require.Len(t, f.requests[cj.DeviceManagement], 1)
			require.NoError(t, c.store.ClearTenantOverride(ctx, in.Tenant))
		})
	}
}

func TestAbortShadowDrift(t *testing.T) {
	for _, when := range []string{"manual", "automatic", "decided"} {
		t.Run(when, func(t *testing.T) {
			ctx := t.Context()
			c, f, in := abortFixture(t, 1)
			back := requested(in.Tenant)
			back.Target, back.RequestID = control.ModeShadow, "back"
			_, err := c.Request(ctx, back)
			require.NoError(t, err)
			_, err = c.Abort(ctx, in)
			require.NoError(t, err)
			require.NoError(t, c.Resume(ctx))
			require.NoError(t, c.Resume(ctx))
			in.RequestID, in.ExpectedEpoch = back.RequestID, 2
			if when == "decided" {
				_, err = c.Abort(ctx, in)
				require.NoError(t, err)
			}
			p, err := c.store.ControlAdmissionPolicy(ctx, in.Tenant)
			require.NoError(t, err)
			_, err = appendControlAdmissionPolicy(f.db, p, control.ModeShadow, p.Revision, "v118", "overlap")
			require.NoError(t, err)
			switch when {
			case "manual":
				_, err = c.Abort(ctx, in)
				require.NoError(t, err)
			case "automatic":
				require.NoError(t, c.Resume(ctx))
			}
			require.NoError(t, c.Resume(ctx))
			status, err := c.Status(ctx, in.Tenant)
			require.NoError(t, err)
			require.Equal(t, abortedActivation, status.Phase)
		})
	}
}

func TestAbortSurvivingOwner(t *testing.T) {
	c, f, in := abortFixture(t, 1)
	ctx := t.Context()
	_, err := c.Abort(ctx, in)
	require.NoError(t, err)
	f.fail = "before " + cj.CommandDelivery
	require.ErrorContains(t, c.Resume(ctx), errAbortCrash.Error())
	ExpireLeaseForTest(t, c.store)
	f.fail, f.missing = "", cj.DeviceManagement
	require.NoError(t, c.Resume(ctx))
	require.Len(t, f.requests[cj.DeviceManagement], 1)
	status, err := c.Status(ctx, in.Tenant)
	require.NoError(t, err)
	require.Equal(t, abortedActivation, status.Phase)
}

func TestAbortPartialInventory(t *testing.T) {
	for _, missing := range []string{cj.DeviceManagement, cj.CommandDelivery} {
		t.Run(missing, func(t *testing.T) {
			ctx := t.Context()
			c, f, in := abortFixture(t, 1)
			_, err := c.Abort(ctx, in)
			require.NoError(t, err)
			f.missing = missing
			require.Error(t, c.Resume(ctx))
			status, err := c.Status(ctx, in.Tenant)
			require.NoError(t, err)
			require.Equal(t, abortingActivation, status.Phase)
			require.Equal(t, []cj.ReadinessBlocker{{Area: missing, Code: "ABORT_READBACK_PENDING"}}, status.Blockers)
			require.Empty(t, f.requests[missing])
			other := cj.DeviceManagement
			if missing == other {
				other = cj.CommandDelivery
			}
			require.Len(t, f.requests[other], 1)
			ExpireLeaseForTest(t, c.store)
			f.missing = other
			require.NoError(t, c.Resume(ctx))
			status, err = c.Status(ctx, in.Tenant)
			require.NoError(t, err)
			require.Equal(t, abortedActivation, status.Phase)
			require.Len(t, f.requests[other], 1)
		})
	}
}

func TestAbortRecreatedTenant(t *testing.T) {
	c, f, in := abortFixture(t, 0)
	ctx := t.Context()
	old, err := c.store.TenantByToken(ctx, in.Tenant)
	require.NoError(t, err)
	require.Equal(t, old.ID, in.ExpectedIncarnation)
	require.NoError(t, f.db.Where("tenant_id = ?", in.Tenant).Delete(&activationEvent{}).Error)
	require.NoError(t, f.db.Where("tenant_id = ?", in.Tenant).Delete(&journalRequest{}).Error)
	require.NoError(t, f.db.Unscoped().Delete(old).Error)
	fresh := Tenant{Token: in.Tenant, Enabled: true}
	require.NoError(t, f.db.Create(&fresh).Error)
	require.NoError(t, f.db.Model(&fresh).UpdateColumn("control_creation_pending", false).Error)
	require.NotEqual(t, old.ID, fresh.ID)
	censusRows.Store(censusRowKey{c.store, in.Tenant}, fresh.ID)
	status, err := c.Request(ctx, requested(in.Tenant))
	require.NoError(t, err)
	require.Equal(t, in.ExpectedEpoch, status.Epoch)
	_, err = c.Abort(ctx, in)
	require.ErrorIs(t, err, errActivationFenced)
	var row journalRequest
	require.NoError(t, f.db.Take(&row).Error)
	require.Zero(t, row.LeaseGeneration)
	require.Empty(t, f.targets)
}

func TestAbortDatabaseSkew(t *testing.T) {
	for _, skew := range []time.Duration{time.Second, -time.Second, 10 * time.Second, -10 * time.Second} {
		for _, phase := range []string{"stage", "abort"} {
			t.Run(phase+skew.String(), func(t *testing.T) {
				c, f, in := abortFixture(t, 0)
				ctx := t.Context()
				if phase == "abort" {
					_, err := c.Abort(ctx, in)
					require.NoError(t, err)
				}
				f.skew = skew
				err := c.Resume(ctx)
				if skew.Abs() == time.Second {
					require.NoError(t, err)
				} else {
					require.Error(t, err)
				}
			})
		}
	}
}

func TestAbortRestoresEnforce(t *testing.T) {
	ctx := t.Context()
	c, _, in := abortFixture(t, 6)
	back := requested(in.Tenant)
	back.Target, back.RequestID = control.ModeShadow, "return"
	back.ExpectedRevision, back.ExpectedEffectiveRevision = 2, 2
	_, err := c.Request(ctx, back)
	require.NoError(t, err)
	require.NoError(t, c.Resume(ctx))
	in.RequestID, in.ExpectedEpoch = back.RequestID, 2
	_, err = c.Abort(ctx, in)
	require.NoError(t, err)
	require.NoError(t, c.Resume(ctx))
	got, err := c.Status(ctx, in.Tenant)
	require.NoError(t, err)
	require.Equal(t, abortedActivation, got.Phase)
	require.Equal(t, control.ModeEnforce, got.Effective)
	require.True(t, got.Active)
	require.False(t, got.Fenced)
	// The release from before the cancelled return is the one in force, so it is renewed.
	pass := renewOnce(t, c)
	require.Len(t, pass.sent, 1)
	single, err := c.ReleasedContinuity(ctx, in.Tenant)
	require.NoError(t, err)
	for _, raw := range [][]byte{pass.sent[0], single} {
		data, err := c.keys.Verify(c.store.sys(ctx), cj.PurposeReleasedContinuity, raw)
		require.NoError(t, err)
		var s cj.Continuity
		require.NoError(t, json.Unmarshal(data, &s))
		require.EqualValues(t, 1, s.Epoch)
	}
	_, err = c.releasedStatement(ctx, releasedTenant{in.Tenant, got.Incarnation, got.Epoch})
	require.ErrorIs(t, err, errActivationFenced, "the cancelled epoch is no release")
	replayed, err := c.Request(ctx, requested(in.Tenant))
	require.NoError(t, err)
	require.True(t, replayed.Active)
	require.NoError(t, c.store.sys(ctx).Where("epoch = ? AND kind = ? AND owner = ?", 2, cj.ReceiptAborted, cj.DeviceManagement).Delete(&journalReceipt{}).Error)
	_, err = c.Request(ctx, requested(in.Tenant))
	require.ErrorIs(t, err, errActivationFenced)
}

func TestAbortQueuedRevision(t *testing.T) {
	ctx := t.Context()
	c, _, in := abortFixture(t, 1)
	back := requested(in.Tenant)
	back.Target, back.RequestID = control.ModeShadow, "return"
	queued, err := c.Request(ctx, back)
	require.NoError(t, err)
	require.True(t, queued.RevisionProvisional)
	_, err = c.Abort(ctx, in)
	require.NoError(t, err)
	got, err := c.Status(ctx, in.Tenant)
	require.NoError(t, err)
	require.Equal(t, abortingActivation, got.Phase)
	queued, err = c.Request(ctx, back)
	require.NoError(t, err)
	require.EqualValues(t, 2, queued.Revision)
	// A v1.18 policy write can still move it until promotion inserts the successor.
	require.True(t, queued.RevisionProvisional)
	require.Equal(t, "QUEUED", queued.Phase)
	require.NoError(t, c.Resume(ctx))
	got, err = c.Request(ctx, back)
	require.NoError(t, err)
	require.Equal(t, queued.Revision, got.Revision)
	require.False(t, got.RevisionProvisional, "the promoted request has its revision")
}

func TestDiscoveryRejectsSubstitutedFloor(t *testing.T) {
	for _, fault := range []string{"replay ", "zero ", "restart "} {
		t.Run(fault, func(t *testing.T) {
			c, f, in := abortFixture(t, 0)
			ctx := t.Context()
			area := cj.CommandDelivery
			f.floors[area] = time.Now().Add(-time.Hour).UnixMicro()
			if fault == "replay " {
				// Keep the boot fixed. Only the outstanding challenge changes.
				f.unsupported = cj.CommandDelivery
				area = cj.DeviceManagement
				_, err := c.Abort(ctx, in)
				require.Error(t, err)
				require.NotEmpty(t, f.responses[area])
				ExpireLeaseForTest(t, c.store)
				f.unsupported = ""
			}
			f.fail = fault + area
			_, err := c.Abort(ctx, in)
			var decisions int64
			require.NoError(t, f.db.Model(&journalReceipt{}).Where("kind = ?", cj.ReceiptAbort).Count(&decisions).Error)
			require.Zero(t, decisions, "a substituted primary observation authorized ABORT")
			require.Error(t, err)
			require.Empty(t, f.requests)
		})
	}
}

func TestDiscoveryPinsBothBeforeStage(t *testing.T) {
	c, f, in := abortFixture(t, 0)
	ctx := t.Context()
	f.floors[cj.DeviceManagement], f.floors[cj.CommandDelivery] = 111, 222
	calls := 0
	collect := c.owners
	c.owners = func(ctx context.Context, v cr.Census, p cj.ActivationProof, w cr.Requirement, d *cj.ActivationReceipt) (cj.ActivationReceipt, error) {
		calls++
		pin := StoredReceiptForTest(t, c.store, cj.UserManagement, cj.ReceiptCensus)
		pair, err := c.pinnedFloors(f.db, pin)
		require.NoError(t, err)
		require.Equal(t, cj.ErasureFloors{Device: 111, Command: 222}, pair)
		require.Equal(t, pair, v.Floors)
		require.NotEmpty(t, v.Continuity)
		if calls == 1 {
			return cj.ActivationReceipt{}, errAbortCrash
		}
		return collect(ctx, v, p, w, d)
	}
	require.ErrorContains(t, c.Resume(ctx), errAbortCrash.Error())
	require.Equal(t, 1, calls)
	ExpireLeaseForTest(t, c.store)
	f.floors[cj.DeviceManagement]++
	_, err := c.Abort(ctx, in)
	require.ErrorIs(t, err, errActivationFenced)
	ExpireLeaseForTest(t, c.store)
	f.floors[cj.DeviceManagement]--
	require.NoError(t, c.Resume(ctx))
	_, err = c.Abort(ctx, in)
	require.NoError(t, err)
	require.NoError(t, c.Resume(ctx))
}

type countSigning struct {
	cr.Keys
	calls int
}

func (k *countSigning) Sign(ctx context.Context, p cj.ActivationPurpose, b []byte) ([]byte, error) {
	k.calls++
	return k.Keys.Sign(ctx, p, b)
}

func TestDiscoveryDormant(t *testing.T) {
	c, f, in := abortFixture(t, 0)
	c.canEnforce = control.Enforced
	signer := &countSigning{Keys: c.keys}
	c.keys = signer
	_, err := c.Abort(t.Context(), in)
	require.Error(t, err)
	require.Error(t, c.Resume(t.Context()))
	require.Empty(t, f.targets)
	_, err = c.ReleasedContinuity(t.Context(), in.Tenant)
	require.Error(t, err)
	require.Empty(t, f.responses)
	require.Empty(t, f.requests)
	require.Zero(t, signer.calls)
}

func TestReleasedContinuityUsesProtectedInterval(t *testing.T) {
	ctx := t.Context()
	c, f, in := abortFixture(t, 6)
	require.NoError(t, f.db.Create(&Tenant{Token: "peer", Enabled: true}).Error)
	require.NoError(t, c.store.SetTenantOverride(ctx, "peer", 1))
	raw, err := c.ReleasedContinuity(ctx, in.Tenant)
	require.NoError(t, err)
	_, err = c.keys.Verify(f.db, cj.PurposeContinuity, raw)
	require.Error(t, err)
	data, err := c.keys.Verify(f.db, cj.PurposeReleasedContinuity, raw)
	require.NoError(t, err)
	var got cj.Continuity
	require.NoError(t, json.Unmarshal(data, &got))
	require.Equal(t, in.RequestID, got.RequestID)
	require.Equal(t, in.ExpectedEpoch, got.FirstEpoch)
	require.Greater(t, got.Generation, uint64(got.PlacementEpoch))
	require.Equal(t, &cj.ErasureFloors{}, got.Floors)
	// Simulate a writer bypassing the interlock. SQLite lacks the PG
	// trigger that closes the interval at the first move.
	require.NoError(t, c.store.AssignVPartition(ctx, got.VPartition, 1))
	away, err := c.store.Placement(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, away.ShardGroup(got.VPartition))
	require.NoError(t, f.db.Model(&controlPlacementInterval{}).Where("tenant_id = ?", in.Tenant).UpdateColumn("broken_generation", away.Generation).Error)
	require.NoError(t, c.store.AssignVPartition(ctx, got.VPartition, 0))
	back, err := c.store.Placement(ctx)
	require.NoError(t, err)
	require.Equal(t, 0, back.ShardGroup(got.VPartition))
	require.Greater(t, back.Generation, away.Generation)
	_, err = c.ReleasedContinuity(ctx, in.Tenant)
	require.Error(t, err, "a return home cannot restore the broken placement interval")
}

func (f *fakeAbortOwners) Deliver(_ context.Context, b cj.OwnerBoot, request []byte) ([]byte, error) {
	data, err := f.coordinator.keys.Verify(f.db, cj.PurposeActivationBinding, request)
	var op cj.DeliveryOperation
	if err != nil || json.Unmarshal(data, &op) != nil || op.Boot != b || b != f.targets[b.Area].Boot {
		return nil, cj.ErrOwnerProof
	}
	if op.Return == nil {
		if f.hold == nil || op.Release != nil {
			return nil, cj.ErrOwnerProof
		}
		if err := f.hold(op); err != nil {
			return nil, err
		}
	} else {
		f.lifts = append(f.lifts, op)
	}
	if f.fail == "lost "+b.Area {
		return nil, errAbortCrash
	}
	at, err := rdb.WallNow(f.db, time.Now)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(request)
	if f.fail == "wrong request "+b.Area {
		digest[0] ^= 1
	}
	answer, err := json.Marshal(struct {
		Delivery, Endorsement []byte
		ObservedAt            time.Time
	}{digest[:], f.targets[b.Area].Endorsement, at.UTC().Truncate(time.Microsecond)})
	if err != nil {
		return nil, err
	}
	if f.fail == "forged "+b.Area {
		return answer, nil
	}
	if f.fail == "replaced key "+b.Area {
		// Registry turnover without any change to the pod inventory.
		delete(f.targets, b.Area)
	}
	return cj.SignActivationEvidence(cj.PurposeOwnerOperation, f.process[b.Area], answer)
}

// Simulate expiry during the round trip without a thirty-second sleep.
type expiredReturnKeys struct{ cr.Keys }

func (k expiredReturnKeys) Sign(ctx context.Context, purpose cj.ActivationPurpose, raw []byte) ([]byte, error) {
	if purpose == cj.PurposeContinuity {
		var s cj.Continuity
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, err
		}
		s.Deadline = time.Now().UTC().Truncate(time.Microsecond).Add(-time.Second)
		s.IssuedAt = s.Deadline.Add(-cj.ContinuityLifetime)
		var err error
		raw, err = s.Encode()
		if err != nil {
			return nil, err
		}
	}
	return k.Keys.Sign(ctx, purpose, raw)
}

func TestDeliveryReturnResumesAcrossGenerationExpiryAndRestart(t *testing.T) {
	ctx := t.Context()
	c, f, in := abortFixture(t, 6)
	require.NoError(t, f.db.Create(&Tenant{Token: "peer", Enabled: true}).Error)
	require.NoError(t, c.store.SetTenantOverride(ctx, "peer", 1))
	back := requested(in.Tenant)
	back.Target, back.RequestID = control.ModeShadow, "back"
	back.ExpectedRevision, back.ExpectedEffectiveRevision = 2, 2
	_, err := c.Request(ctx, back)
	require.NoError(t, err)
	for range 5 {
		require.NoError(t, c.Resume(ctx))
	}
	keys := c.keys
	for _, fault := range []string{"lost " + cj.CommandDelivery, "forged " + cj.DeviceManagement, "expired"} {
		f.fail = fault
		if fault == "expired" {
			c.keys = expiredReturnKeys{keys}
		}
		require.Error(t, c.Resume(ctx), fault)
		c.keys = keys
		status, err := c.Status(ctx, in.Tenant)
		require.NoError(t, err)
		require.Equal(t, releaseActivation, status.Phase)
		require.True(t, status.Fenced)
		var interval controlPlacementInterval
		require.NoError(t, f.db.Take(&interval).Error)
		require.True(t, interval.Protected)
		ExpireLeaseForTest(t, c.store)
	}
	require.Len(t, f.lifts, 6)
	first := f.lifts[0]
	require.Greater(t, first.Return.PlacementEpoch, first.Held.PlacementEpoch)
	require.NoError(t, c.store.ClearTenantOverride(ctx, "peer"))
	next := testCoordinator(c.store)
	next.worker = "new worker"
	replacement := installAbortOwners(next, f.db)
	replacement.boot++
	require.NoError(t, next.Resume(ctx))
	require.Len(t, replacement.lifts, 2)
	for i, lift := range replacement.lifts {
		require.NotEqual(t, f.lifts[i].Boot, lift.Boot)
		require.NotEqual(t, f.lifts[i].Continuity, lift.Continuity)
		require.Equal(t, f.lifts[i].Held, lift.Held)
		require.Equal(t, f.lifts[i].Return, lift.Return)
		require.Equal(t, f.lifts[i].Release, lift.Release)
	}
	status, err := next.Status(ctx, in.Tenant)
	require.NoError(t, err)
	require.Equal(t, completeActivation, status.Phase)
	require.False(t, status.Fenced)
}
