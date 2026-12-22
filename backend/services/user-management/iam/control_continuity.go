// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"time"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/rdb"
	cr "github.com/devicechain-io/dc-user-management/internal/claimreadiness"
	"gorm.io/gorm"
)

// Read the protected interval under the same locks as the transition.
// Release every lock before using the signing registry or calling a peer.
func (c *Coordinator) continuity(ctx context.Context, row journalRequest, lease int64, proof cj.ActivationProof, floors *cj.ErasureFloors) ([]byte, error) {
	if !c.armed() || proof.ActivationBinding != row.proof(nil).ActivationBinding || proof.ProofRound != row.ProofRound {
		return nil, errActivationFenced
	}
	var payload []byte
	err := c.withLeasedPlacement(ctx, row, lease, func(tx *gorm.DB, _ ControlAdmissionPolicyRevision, now time.Time, place activationPlace) error {
		var err error
		payload, err = c.continuityPayload(tx, place, proof, floors, now)
		return err
	})
	if err != nil {
		return nil, err
	}
	return c.keys.Sign(ctx, cj.PurposeContinuity, payload)
}

func (c *Coordinator) continuityPayload(tx *gorm.DB, place activationPlace, proof cj.ActivationProof, floors *cj.ErasureFloors, now time.Time) ([]byte, error) {
	if !place.Routed || place.Group != 0 {
		return nil, errActivationFenced
	}
	var i controlPlacementInterval
	if err := tx.Where("tenant_id = ? AND incarnation = ? AND broken_generation IS NULL AND protected", proof.TenantId, proof.Incarnation).Take(&i).Error; err != nil {
		return nil, err
	}
	at := now.UTC().Truncate(time.Microsecond)
	s := cj.Continuity{ActivationProof: proof, Instance: c.store.db.Microservice.InstanceId, FirstEpoch: i.FirstEpoch, FromGeneration: i.FromGeneration,
		VPartition: place.VPartition, Generation: place.Generation, IssuedAt: at, Deadline: at.Add(cj.ContinuityLifetime), Floors: floors}
	return s.Encode()
}

// ReleasedContinuity renews delivery evidence outside the lease protocol.
// Use the same snapshot as status, including any intervening ABORTED returns.
// No caller can supply either a route or a floor.
func (c *Coordinator) ReleasedContinuity(ctx context.Context, tenant string) ([]byte, error) {
	if !c.armed() || InSnapshot(ctx) {
		return nil, errOwnersNeeded
	}
	// Qualify outside the snapshot. Recheck that exact release and the
	// durable fence in the snapshot that supplies the route and floors.
	qualified, err := c.Status(ctx, tenant)
	if err != nil {
		return nil, err
	}
	if qualified == nil || !qualified.Active {
		return nil, errActivationFenced
	}
	var payload []byte
	err = c.store.ReadSnapshot(ctx, func(ctx context.Context) error {
		var row journalRequest
		status, err := c.storedStatus(ctx, journalKey{tenant: tenant}, &row)
		if err != nil {
			return err
		}
		if status == nil || !status.Active || status.Incarnation != qualified.Incarnation || status.Epoch != qualified.Epoch {
			return errActivationFenced
		}
		db := c.store.sys(ctx)
		set, hash, err := c.proofs(db, row)
		if err != nil {
			return err
		}
		floors, err := cr.PinnedFloors(db, c.keys, set[storeProof(cj.UserManagement, cj.ReceiptCensus)])
		if err != nil {
			return err
		}
		place, err := c.store.activationPlacement(ctx, db, tenant)
		if err != nil {
			return err
		}
		now, err := rdb.WallNow(db, time.Now)
		if err != nil {
			return err
		}
		payload, err = c.continuityPayload(db, place, row.proof(hash), &floors, now)
		return err
	})
	if err != nil {
		return nil, err
	}
	// Only this domain attests to the durable RELEASE and both RELEASED
	// receipts verified by storedStatus in the same snapshot as the floors.
	return c.keys.Sign(ctx, cj.PurposeReleasedContinuity, payload)
}

// A request to an owner expires with the continuity it carries, which was
// dated by the database. This pod's clock may be slow enough to send an
// expired request.
func (c *Coordinator) continuityDeadline(ctx context.Context, signed []byte) (time.Time, error) {
	payload, err := c.keys.Verify(c.store.sys(ctx), cj.PurposeContinuity, signed)
	if err != nil {
		return time.Time{}, err
	}
	var s cj.Continuity
	err = json.Unmarshal(payload, &s)
	return s.Deadline, err
}

type observation struct {
	cr.AbortTarget
	challenge, response []byte
	floor               int64
}

func (o observation) verify(db *gorm.DB, keys cr.Keys, p cj.ActivationProof, now time.Time) (int64, error) {
	return cj.VerifyFloor(o.Boot, o.Endorsement, o.challenge, o.response, p, keys.CollectorKeys(db).Live, now)
}

func (c *Coordinator) resolveOwner(ctx context.Context, v cr.Census, p cj.ActivationProof, area string) (observation, error) {
	var o observation
	if !c.armed() || !v.HasOwnerInventory(area) {
		return o, errOwnersNeeded
	}
	target, err := c.discovery.Resolve(ctx, v, p, area)
	if err != nil {
		return o, err
	}
	b := target.Boot
	found := false
	for _, w := range v.Writers[area] {
		if w.Name == b.PodName && w.UID == b.PodUID && w.ContainerID == b.ContainerID {
			found = true
		}
	}
	if !found || b.Area != area || b.Instance != c.store.db.Microservice.InstanceId {
		return o, errActivationFenced
	}
	db := c.store.sys(ctx)
	// Every later check of this endorsement uses the database clock too.
	now, err := rdb.WallNow(db, time.Now)
	if err != nil {
		return o, err
	}
	if _, err := cj.VerifyOwnerEndorsement(b, target.Endorsement, c.keys.CollectorKeys(db).Live, now); err != nil {
		return o, err
	}
	o.AbortTarget = target
	return o, nil
}

func (c *Coordinator) discover(ctx context.Context, v cr.Census, p cj.ActivationProof, area string, statement, abort []byte) (observation, error) {
	o, err := c.resolveOwner(ctx, v, p, area)
	if err != nil {
		return o, err
	}
	b := o.Boot
	db := c.store.sys(ctx)
	q, err := cj.NewFloorChallenge(b, statement, abort)
	if err != nil {
		return o, err
	}
	o.challenge, err = c.keys.Sign(ctx, cj.PurposeFloorChallenge, q)
	if err != nil {
		return o, err
	}
	o.response, err = c.discovery.Probe(ctx, b, bytes.Clone(o.challenge))
	if err != nil {
		return o, err
	}
	now, err := rdb.WallNow(db, time.Now)
	if err != nil {
		return o, err
	}
	o.floor, err = o.verify(db, c.keys, p, now)
	return o, err
}

// Re-enumerate after the last answer. A decided ABORT qualifies only
// the missing area. The other store may still be down.
func (c *Coordinator) recheck(ctx context.Context, v cr.Census, p cj.ActivationProof, answers ...observation) error {
	// Only the inventory is compared. A second store read this soon after the
	// first is refused by the owner.
	var areas []string
	for _, o := range answers {
		areas = append(areas, o.Boot.Area)
	}
	fresh := c.capable(ctx, p.TenantId, areas...)
	if len(answers) == 2 && !bytes.Equal(v.Hash(), fresh.Hash()) {
		return errActivationFenced
	}
	for _, o := range answers {
		area := o.Boot.Area
		if !v.SameInventory(fresh, area) {
			return errActivationFenced
		}
		live, err := c.discovery.Resolve(ctx, fresh, p, area)
		if err != nil {
			return err
		}
		if live.Boot != o.Boot {
			return errActivationFenced
		}
	}
	return nil
}

type floorPair struct{ dm, cd observation }

func (pair floorPair) floors() cj.ErasureFloors {
	return cj.ErasureFloors{Device: pair.dm.floor, Command: pair.cd.floor}
}

func (c *Coordinator) discoverPair(ctx context.Context, row journalRequest, lease int64, v cr.Census, p cj.ActivationProof) (floorPair, error) {
	var pair floorPair
	statement, err := c.continuity(ctx, row, lease, p, nil)
	if err != nil {
		return pair, err
	}
	pair.dm, err = c.discover(ctx, v, p, cj.DeviceManagement, statement, nil)
	if err != nil {
		return pair, err
	}
	pair.cd, err = c.discover(ctx, v, p, cj.CommandDelivery, statement, nil)
	if err != nil {
		return pair, err
	}
	return pair, c.recheck(ctx, v, p, pair.dm, pair.cd)
}

// Check the oldest observations too, including a round that pinned both
// floors but lost the first STAGED reply.
func (c *Coordinator) checkPair(tx *gorm.DB, p cj.ActivationProof, pair floorPair, now time.Time) error {
	for _, o := range []observation{pair.dm, pair.cd} {
		if floor, err := o.verify(tx, c.keys, p, now); err != nil || floor != o.floor {
			return errActivationFenced
		}
	}
	var prior []journalReceipt
	if err := tx.Where("tenant_id = ? AND incarnation = ? AND epoch = ?", p.TenantId, p.Incarnation, p.Epoch).Find(&prior).Error; err != nil {
		return err
	}
	for _, r := range prior {
		if r.Kind == cj.ReceiptCensus {
			floors, err := cr.PinnedFloors(tx, c.keys, r.ActivationReceipt)
			if err != nil || floors != pair.floors() {
				return errActivationFenced
			}
		} else if r.ErasureEpoch != nil && !pair.floors().Matches(r.Owner, *r.ErasureEpoch) {
			return errActivationFenced
		}
	}
	return nil
}

func (c *Coordinator) pinPair(ctx context.Context, row journalRequest, lease int64, v cr.Census, p cj.ActivationProof) (cj.ErasureFloors, error) {
	pair, err := c.discoverPair(ctx, row, lease, v, p)
	if err != nil {
		return cj.ErasureFloors{}, err
	}
	r := cj.ActivationReceipt{ActivationProof: p, Owner: cj.UserManagement, Kind: cj.ReceiptCensus, Subject: cj.StoreSubject}
	at, err := rdb.WallNow(c.store.sys(ctx), time.Now)
	if err != nil {
		return cj.ErasureFloors{}, err
	}
	r.ObservedAt = at.UTC().Truncate(time.Microsecond)
	r.Evidence, err = c.keys.Sign(ctx, cj.PurposeStoredReceipt, cr.CensusPayload(r, pair.floors()))
	if err != nil {
		return cj.ErasureFloors{}, err
	}
	err = c.withLeasedRequest(ctx, row, lease, func(tx *gorm.DB, policy ControlAdmissionPolicyRevision, now time.Time) error {
		if !row.onPolicy(policy) || !r.ValidShape() || r.ObservedAt.After(now) {
			return errActivationFenced
		}
		set, hash, err := c.proofs(tx, row)
		if err != nil {
			return err
		}
		if len(set) != 0 || hash != nil {
			return errActivationFenced
		}
		if err := c.checkPair(tx, p, pair, now); err != nil {
			return err
		}
		digest := sha256.Sum256(r.Evidence)
		return tx.Create(&journalReceipt{ActivationReceipt: r, EvidenceHash: digest[:], CreatedAt: now}).Error
	})
	return pair.floors(), err
}
