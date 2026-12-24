// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	cr "github.com/devicechain-io/dc-user-management/internal/claimreadiness"
	"gorm.io/gorm"
)

// Only the local signature may run under admission locks. Prepare the key
// before entering the transaction and never expose evidence on rollback.
type continuitySignature = func(cj.ActivationPurpose, []byte) ([]byte, error)
type signPayload func([]byte, error) error

type continuityIssuer interface {
	WithContinuitySigner(*gorm.DB, func(continuitySignature) error) error
}

func (c *Coordinator) issueContinuity(ctx context.Context, purpose cj.ActivationPurpose, locked func(signPayload) error) ([]byte, error) {
	issuer, ok := c.keys.(continuityIssuer)
	if !ok {
		return nil, errOwnersNeeded
	}
	var signed []byte
	err := issuer.WithContinuitySigner(c.store.sys(ctx), func(sign continuitySignature) error {
		return locked(func(payload []byte, err error) error {
			if err != nil {
				return err
			}
			signed, err = sign(purpose, payload)
			return err
		})
	})
	if err != nil {
		return nil, err
	}
	return signed, nil
}

func (c *Coordinator) continuity(ctx context.Context, row journalRequest, lease int64, proof cj.ActivationProof, floors *cj.ErasureFloors) ([]byte, error) {
	return c.leasedContinuity(ctx, row, lease, proof, floors, cj.Continuity.Encode)
}

// routeContinuity is the statement Collect needs. It expires, so sign one for
// every owner step, from the pin and manifest of the round's own CENSUS.
func (c *Coordinator) routeContinuity(ctx context.Context, row journalRequest, lease int64, proof cj.ActivationProof, census cr.Census) ([]byte, error) {
	pin := *census.RoutePin
	return c.leasedContinuity(ctx, row, lease, proof, &pin.Floors, func(s cj.Continuity) ([]byte, error) {
		return cj.RouteContinuity{Placement: s, Routes: census.Routes}.Encode(pin)
	})
}

func (c *Coordinator) leasedContinuity(ctx context.Context, row journalRequest, lease int64, proof cj.ActivationProof, floors *cj.ErasureFloors, encode func(cj.Continuity) ([]byte, error)) ([]byte, error) {
	if !c.recoveryArmed() || proof.ActivationBinding != row.proof(nil).ActivationBinding || proof.ProofRound != row.ProofRound {
		return nil, errActivationFenced
	}
	return c.issueContinuity(ctx, cj.PurposeContinuity, func(sign signPayload) error {
		return c.withLeasedPlacement(ctx, row, lease, func(tx *gorm.DB, p ControlAdmissionPolicyRevision, now time.Time, place activationPlace) error {
			// Loss revokes the old lease. A fresh lease can only finish the
			// frozen decision after both owners have acknowledged their holds.
			if held, err := row.deliveryFenced(tx); err != nil {
				return err
			} else if held {
				if err := c.requireHolds(tx, row, p); err != nil {
					return err
				}
			}
			return sign(c.continuityPayload(tx, place, proof, floors, now, encode))
		})
	})
}

func (c *Coordinator) continuityPayload(tx *gorm.DB, place activationPlace, proof cj.ActivationProof, floors *cj.ErasureFloors, now time.Time, encode func(cj.Continuity) ([]byte, error)) ([]byte, error) {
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
	return encode(s)
}

// ReleasedContinuity renews delivery evidence outside the lease protocol.
// Qualify outside the transaction. Recheck status, including any ABORTED
// returns, under the tenant, policy and placement locks used by fenceRelease.
func (c *Coordinator) ReleasedContinuity(ctx context.Context, tenant string) ([]byte, error) {
	return c.releasedContinuity(ctx, tenant, nil)
}

// RenewReleased refreshes all live writers of the governing releases. A
// durable hold or an unqualified release cannot produce a renewal statement.
func (c *Coordinator) RenewReleased(ctx context.Context, renew func(context.Context, string, cr.Writer, []byte) error) error {
	if !c.recoveryArmed() || renew == nil || InSnapshot(ctx) {
		return errOwnersNeeded
	}
	readCtx, cancel := context.WithTimeout(ctx, ReadSnapshotTimeout)
	db := c.store.sys(readCtx)
	var tenants []string
	err := db.Model(&journalRequest{}).Distinct("tenant_id").
		Where("phase = ? AND target = ? AND (tenant_id, incarnation, epoch) IN (?)", completeActivation, control.ModeEnforce,
			latestJournalEpochs(db).Where("phase <> ?", abortedActivation)).
		Order("tenant_id").Pluck("tenant_id", &tenants).Error
	cancel()
	if err != nil {
		return err
	}
	_, err = core.ForEachTenantN(ctx, tenants, 4, func(ctx context.Context, tenant string) error {
		ctx, cancel := context.WithTimeout(ctx, resumeTimeout)
		defer cancel()
		var census cr.Census
		statement, err := c.releasedContinuity(ctx, tenant, &census)
		if err != nil {
			return err
		}
		var pending error
		for _, area := range []string{cj.DeviceManagement, cj.CommandDelivery} {
			for _, writer := range census.Writers[area] {
				pending = errors.Join(pending, renew(ctx, area, writer, statement))
			}
		}
		return pending
	})
	return err
}

func (c *Coordinator) releasedContinuity(ctx context.Context, tenant string, census *cr.Census) ([]byte, error) {
	if !c.recoveryArmed() || InSnapshot(ctx) {
		return nil, errOwnersNeeded
	}
	qualified, err := c.liveStatus(ctx, journalKey{tenant: tenant}, census)
	if err != nil {
		return nil, err
	}
	if qualified == nil || !qualified.Active {
		return nil, errActivationFenced
	}
	ctx, cancel := context.WithTimeout(ctx, ReadSnapshotTimeout)
	defer cancel()
	key := journalKey{tenant: tenant, incarnation: qualified.Incarnation}
	return c.issueContinuity(ctx, cj.PurposeReleasedContinuity, func(sign signPayload) error {
		return c.store.advanceActivation(ctx, key, func(tx *gorm.DB, _ ControlAdmissionPolicyRevision, place activationPlace) error {
			var row journalRequest
			status, err := c.storedStatus(context.WithValue(ctx, snapshotKey{}, tx), key, &row)
			if err != nil {
				return err
			}
			if status == nil || !status.Active || status.Epoch != qualified.Epoch {
				return errActivationFenced
			}
			set, hash, err := c.proofs(tx, row)
			if err != nil {
				return err
			}
			floors, err := c.pinnedFloors(tx, set[storeProof(cj.UserManagement, cj.ReceiptCensus)])
			if err != nil {
				return err
			}
			now, err := rdb.WallNow(tx, time.Now)
			if err != nil {
				return err
			}
			return sign(c.continuityPayload(tx, place, row.proof(hash), &floors, now, cj.Continuity.Encode))
		})
	})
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
	if !c.recoveryArmed() || !v.HasOwnerInventory(area) {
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

type floorPair struct {
	dm, cd observation
	issuer *int64 // of an ENFORCE census about to be pinned
}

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
			var pinned cr.Census
			if err := c.pinnedCensus(tx, r.ActivationReceipt, &pinned); err != nil || pinned.Floors != pair.floors() ||
				pair.issuer != nil && (pinned.RoutePin == nil || pinned.RoutePin.IssuerFloor != *pair.issuer) {
				return errActivationFenced
			}
		} else if r.ErasureEpoch != nil && !pair.floors().Matches(r.Owner, *r.ErasureEpoch) {
			return errActivationFenced
		}
	}
	return nil
}

// pinnedCensus reads the round's frozen floors, and for an ENFORCE round its
// route pin and manifest, onto v. The target alone selects the format: an
// ENFORCE census without routes, or a return that carries them, is refused.
func (c *Coordinator) pinnedCensus(db *gorm.DB, r cj.ActivationReceipt, v *cr.Census) error {
	if r.Target != control.ModeEnforce {
		var err error
		v.Floors, err = cr.PinnedFloors(db, c.keys, r)
		return err
	}
	if c.store.db.Microservice == nil {
		return errActivationFenced
	}
	pin, routes, err := cr.PinnedRoutes(db, c.keys, r, c.store.db.Microservice.InstanceId)
	if err == nil {
		v.PinRoutes(pin, routes)
	}
	return err
}

func (c *Coordinator) pinnedFloors(db *gorm.DB, r cj.ActivationReceipt) (cj.ErasureFloors, error) {
	var v cr.Census
	err := c.pinnedCensus(db, r, &v)
	return v.Floors, err
}

// pinReceipt fixes what the round observed. An ENFORCE round is bound to
// the route manifest, which can only be built now that both floors are known,
// so its proof replaces the writer-only one the floors were asked under.
func pinReceipt(row journalRequest, v cr.Census, p cj.ActivationProof, pin cj.RoutePin, at time.Time) (cj.ActivationReceipt, []byte, error) {
	r := cj.ActivationReceipt{ActivationProof: p, Owner: cj.UserManagement, Kind: cj.ReceiptCensus, Subject: cj.StoreSubject,
		ObservedAt: at.UTC().Truncate(time.Microsecond)}
	if row.Target != control.ModeEnforce {
		return r, cr.CensusPayload(r, pin.Floors), nil
	}
	if v.IssuerFloor == nil {
		return r, nil, errActivationFenced
	}
	pin.IssuerFloor = *v.IssuerFloor
	routes, err := v.RouteProof(pin)
	if err != nil {
		return r, nil, err
	}
	if r.CensusHash, err = routes.CensusHash(); err != nil {
		return r, nil, err
	}
	payload, err := v.RouteCensusPayload(r, pin, routes)
	return r, payload, err
}

func (c *Coordinator) pinPair(ctx context.Context, row journalRequest, lease int64, v cr.Census, p cj.ActivationProof, vpartition int) error {
	pair, err := c.discoverPair(ctx, row, lease, v, p)
	if err != nil {
		return err
	}
	if row.Target == control.ModeEnforce {
		pair.issuer = v.IssuerFloor
	}
	at, err := rdb.WallNow(c.store.sys(ctx), time.Now)
	if err != nil {
		return err
	}
	r, payload, err := pinReceipt(row, v, p, cj.RoutePin{Instance: c.store.db.Microservice.InstanceId, TenantId: row.TenantId,
		Incarnation: row.Incarnation, PlacementGroup: row.PlacementGroup, PlacementEpoch: row.PlacementEpoch,
		VPartition: vpartition, Floors: pair.floors()}, at)
	if err != nil {
		return err
	}
	r.Evidence, err = c.keys.Sign(ctx, cj.PurposeStoredReceipt, payload)
	if err != nil {
		return err
	}
	return c.withLeasedRequest(ctx, row, lease, func(tx *gorm.DB, policy ControlAdmissionPolicyRevision, now time.Time) error {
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
}
