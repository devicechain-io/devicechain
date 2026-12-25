// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	cr "github.com/devicechain-io/dc-user-management/internal/claimreadiness"
	"github.com/rs/zerolog/log"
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
	if !c.recoveryArmed() || InSnapshot(ctx) {
		return nil, errOwnersNeeded
	}
	qualified, err := c.liveStatus(ctx, journalKey{tenant: tenant}, nil)
	if err != nil {
		return nil, err
	}
	if qualified == nil || !qualified.Active {
		return nil, errActivationFenced
	}
	return c.releasedStatement(ctx, releasedTenant{tenant, qualified.Incarnation, qualified.governing})
}

// renewTenants statements are signed at once. Each holds one tenant's locks and one connection.
const renewTenants = 16

// RenewalPause is the time between two passes. A tenant keeps its place in the pass, so its
// next renewal comes one pass and one pause later, or two of each when a whole pass fails.
// With passes of up to renewalSlow both fit in cj.ContinuityLifetime, jitter included.
const RenewalPause = 4 * time.Second

// renewalSlow is the longest pass that leaves room for a failed one. A test changes it.
var renewalSlow = 10 * time.Second

// ReleasePass delivers one pass of signed releases to all writers. Send does not wait for a
// writer, and Close reports the writers that missed a renewal. After it, Answered lists the
// writers that proved their process and renewed a release.
type ReleasePass interface {
	Send(statement []byte)
	Close() error
	Answered() map[string][]cr.Writer
}

type releasedTenant struct {
	TenantId    string
	Incarnation uint
	Epoch       int64
}

// releasedTenants lists the governing releases, after a tenant and up to a limit when given.
func (c *Coordinator) releasedTenants(ctx context.Context, after string, limit int) ([]releasedTenant, error) {
	ctx, cancel := context.WithTimeout(ctx, ReadSnapshotTimeout)
	defer cancel()
	db := c.store.sys(ctx)
	q := db.Model(&journalRequest{}).Select("tenant_id", "incarnation", "epoch").
		Where("phase = ? AND target = ? AND tenant_id > ? AND (tenant_id, incarnation, epoch) IN (?)", completeActivation, control.ModeEnforce, after,
			latestJournalEpochs(db).Where("phase <> ?", abortedActivation)).
		Order("tenant_id, incarnation DESC")
	if limit > 0 {
		q = q.Limit(limit)
	}
	var out []releasedTenant
	return out, q.Scan(&out).Error
}

// inPlace starts every pass of this process with the same tenant. Moving the start between
// passes would double the time to a tenant's next renewal. The first start is random, so that
// a process that is restarted in the middle of its passes does not always miss the same ones.
func (c *Coordinator) inPlace(tenants []releasedTenant) []releasedTenant {
	first := slices.IndexFunc(tenants, func(t releasedTenant) bool { return t.TenantId == c.renewal.from })
	if first < 0 {
		first = rand.IntN(len(tenants))
		c.renewal.from = tenants[first].TenantId
	}
	return append(slices.Clone(tenants[first:]), tenants[:first]...)
}

// RenewReleased sends every governing release to all live writers. One inventory, one
// capability probe and one proof of each writer's boot serve the whole pass. Each tenant is
// still checked under its own locks, and each owner checks its own guard and routes, so the
// pass needs no full read of the owners. It records no loss: ReviewReleased does.
func (c *Coordinator) RenewReleased(ctx context.Context, open func(ctx context.Context, writers map[string][]cr.Writer, tenants int) ReleasePass) error {
	if !c.recoveryArmed() || open == nil || InSnapshot(ctx) {
		return errOwnersNeeded
	}
	started := time.Now()
	tenants, err := c.releasedTenants(ctx, "", 0)
	if err != nil || len(tenants) == 0 {
		return err
	}
	// Only the newest incarnation of a tenant can hold a release.
	tenants = slices.CompactFunc(tenants, func(a, b releasedTenant) bool { return a.TenantId == b.TenantId })
	tenants = c.inPlace(tenants)
	writers := c.capable(ctx, tenants[0].TenantId, cj.DeviceManagement, cj.CommandDelivery).Serving()
	if !writers.Renewable() {
		return errActivationFenced
	}
	names := make([]string, len(tenants))
	byName := make(map[string]releasedTenant, len(tenants))
	for i, t := range tenants {
		names[i], byName[t.TenantId] = t.TenantId, t
	}
	pass := open(ctx, writers.Writers, len(tenants))
	_, err = core.ForEachTenantN(ctx, names, renewTenants, func(ctx context.Context, tenant string) error {
		statement, err := c.releasedStatement(ctx, byName[tenant])
		if err == nil {
			pass.Send(statement)
		}
		return err
	})
	err = errors.Join(err, pass.Close())
	c.losses.answered(pass.Answered())
	took := time.Since(started)
	if slow := took > renewalSlow; slow != c.renewal.slow {
		c.renewal.slow = slow
		if slow {
			log.Warn().Dur("took", took).Int("tenants", len(tenants)).Msg("Claim release renewal is too slow for its lifetime")
		} else {
			log.Info().Dur("took", took).Int("tenants", len(tenants)).Msg("Claim release renewal is back in time")
		}
	}
	return err
}

// ReviewReleased reads both owners in full for the next released tenant, and records a loss
// when they show one. An owner serves about one full read a second to all callers, so this
// takes one tenant a turn. A release its owner no longer earns stops earlier, at the owner.
func (c *Coordinator) ReviewReleased(ctx context.Context) error {
	if !c.recoveryArmed() || InSnapshot(ctx) {
		return errOwnersNeeded
	}
	next, err := c.releasedTenants(ctx, c.losses.reviewed, 1)
	if err == nil && len(next) == 0 && c.losses.reviewed != "" {
		next, err = c.releasedTenants(ctx, "", 1)
	}
	if err != nil || len(next) == 0 {
		return err
	}
	c.losses.reviewed = next[0].TenantId
	ctx, cancel := context.WithTimeout(ctx, resumeTimeout)
	defer cancel()
	var census cr.Census
	status, err := c.liveStatus(ctx, journalKey{tenant: next[0].TenantId, incarnation: next[0].Incarnation}, &census)
	if err == nil && (status == nil || !status.Active) {
		return errActivationFenced
	}
	return err
}

func (c *Coordinator) releasedStatement(ctx context.Context, t releasedTenant) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, ReadSnapshotTimeout)
	defer cancel()
	key := journalKey{tenant: t.TenantId, incarnation: t.Incarnation}
	return c.issueContinuity(ctx, cj.PurposeReleasedContinuity, func(sign signPayload) error {
		return c.store.renewActivation(ctx, key, func(tx *gorm.DB, _ ControlAdmissionPolicyRevision, place activationPlace) error {
			c := *c
			c.keys = newTransactionKeys(tx, c.keys)
			var row journalRequest
			status, err := c.storedStatus(context.WithValue(ctx, snapshotKey{}, tx), key, &row)
			if err != nil {
				return err
			}
			if status == nil || !status.Active || status.governing != t.Epoch {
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

// transactionKeys reads each public key once, in one transaction and after its locks. One
// renewal checks about thirty signatures, nearly all by the same key. Use it for nothing longer:
// the next tenant's transaction has to see a key that changed meanwhile.
type transactionKeys struct {
	cr.Keys
	stored cj.KeyLookup
	seen   map[string]ed25519.PublicKey
}

func newTransactionKeys(tx *gorm.DB, keys cr.Keys) *transactionKeys {
	return &transactionKeys{keys, keys.CollectorKeys(tx).Stored, map[string]ed25519.PublicKey{}}
}

// Verify reads the same registry row as the signer's own Verify, retired keys included: stored
// evidence outlives a rotation.
func (k *transactionKeys) Verify(_ *gorm.DB, purpose cj.ActivationPurpose, evidence []byte) ([]byte, error) {
	return cj.VerifyActivationEvidence(purpose, evidence, func(kid string) (ed25519.PublicKey, error) {
		if key, ok := k.seen[kid]; ok {
			return key, nil
		}
		key, err := k.stored(kid)
		if err == nil {
			k.seen[kid] = key
		}
		return key, err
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
