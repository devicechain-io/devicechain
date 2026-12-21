// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"time"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/rdb"
	cr "github.com/devicechain-io/dc-user-management/internal/claimreadiness"
	"gorm.io/gorm"
)

// ControlAbort identifies the original request. The authenticated operator
// supplies a separate reason, without changing the activation audit.
type ControlAbort struct {
	Tenant, RequestID, Actor, Reason string
	ExpectedEpoch                    int64
	ExpectedIncarnation              uint
}

// Abort records a decision only. Resume drives delivery from committed evidence.
func (c *Coordinator) Abort(ctx context.Context, in ControlAbort) (*ControlStatus, error) {
	reason, err := controlAuditReason(in.Actor, in.Reason)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.Actor) == "" || strings.TrimSpace(in.Tenant) == "" || strings.TrimSpace(in.RequestID) == "" ||
		len(in.RequestID) > 128 || in.ExpectedEpoch <= 0 || in.ExpectedIncarnation == 0 {
		return nil, errActivationFenced
	}
	if !c.armed() || c.abort == nil {
		return nil, errOwnersNeeded
	}
	tenant, err := c.store.TenantByToken(ctx, in.Tenant)
	if err != nil {
		return nil, err
	}
	if tenant.PurgeState.Deleted() {
		return nil, ErrTenantPurging
	}
	if in.ExpectedIncarnation != tenant.ID {
		return nil, errActivationFenced
	}
	key := journalKey{in.Tenant, in.ExpectedIncarnation, in.RequestID}
	db := c.store.sys(ctx)
	var row journalRequest
	if err := key.request(db).Where("epoch = ?", in.ExpectedEpoch).Take(&row).Error; err != nil {
		return nil, err
	}
	set, _, err := c.proofs(db, row)
	if err != nil {
		return nil, err
	}
	if r, ok := set[storeProof(cj.UserManagement, cj.ReceiptAbort)]; ok {
		a, err := c.openAbort(db, r)
		if err != nil || a.Actor != in.Actor || a.Reason != reason {
			return nil, errActivationFenced
		}
		return c.status(ctx, key)
	}
	if !row.beforeCommit() || row.FinishedAt != nil {
		return nil, errActivationFenced
	}
	census := c.census(ctx, in.Tenant, row.ExpectedEffectiveRevision)
	generation, err := claimJournalLease(db, key, c.worker, 0, 30*time.Second)
	if err != nil {
		return nil, err
	}
	if err := c.decideAbort(ctx, row, generation, census, in.Actor, reason, false); err != nil {
		return nil, err
	}
	return c.status(ctx, key)
}

func (c *Coordinator) openAbort(db *gorm.DB, r cj.ActivationReceipt) (cj.AbortAuthorization, error) {
	payload, err := c.keys.Verify(db, cj.PurposeAbortAuthorization, r.Evidence)
	if err != nil {
		return cj.AbortAuthorization{}, err
	}
	return cj.DecodeAbort(payload)
}

// Resolve is read-only. Require positive capability for each store, including
// the one that might never have seen PREPARE. Never infer it from readiness.
func (c *Coordinator) abortTarget(ctx context.Context, v cr.Census, p cj.ActivationProof, area string) (cr.AbortTarget, error) {
	var none cr.AbortTarget
	if !c.armed() || c.abort == nil || !v.HasOwnerInventory(area) {
		return none, errOwnersNeeded
	}
	target, err := c.abort.Resolve(ctx, v, p, area)
	if err != nil {
		return none, err
	}
	b := target.Boot
	if b.Area != area || target.Floor < 0 {
		return none, errActivationFenced
	}
	found := false
	for _, w := range v.Writers[area] {
		if !w.Trusted {
			return none, errOwnersNeeded
		}
		if w.Name == b.PodName && w.UID == b.PodUID && w.ContainerID == b.ContainerID {
			found = true
		}
	}
	if !found {
		return none, errActivationFenced
	}
	keys := c.keys.CollectorKeys(c.store.sys(ctx))
	if _, err := cj.VerifyOwnerEndorsement(b, target.Endorsement, keys.Live, time.Now()); err != nil {
		return none, err
	}
	return target, nil
}

// COMMIT writes the phase and epoch event atomically. A v1.18 policy
// append can have exactly the same revision and target without committing.
func (r journalRequest) checkAbort(tx *gorm.DB, p ControlAdmissionPolicyRevision) error {
	if !r.beforeCommit() || r.Revision != r.ExpectedEffectiveRevision+1 || p.Revision < r.ExpectedRevision ||
		p.InstanceRevision < r.ExpectedEffectiveRevision-r.ExpectedRevision {
		return errActivationFenced
	}
	var n int64
	if err := tx.Model(&activationEvent{}).Where("tenant_id = ? AND incarnation = ? AND epoch = ? AND step IN ?", r.TenantId, r.Incarnation, r.Epoch,
		[]string{commitActivation, cj.DeviceManagement, cj.CommandDelivery}).Count(&n).Error; err != nil {
		return err
	}
	if n != 0 {
		return errActivationFenced
	}
	return nil
}

func (c *Coordinator) decideAbort(ctx context.Context, row journalRequest, generation int64, v cr.Census, actor, reason string, drift bool) error {
	db := c.store.sys(ctx)
	set, hash, err := c.proofs(db, row)
	if err != nil {
		return err
	}
	currentHash := v.Hash()
	if !row.beforeCommit() || set.has(cj.UserManagement, cj.ReceiptAbort) || currentHash == nil {
		return errActivationFenced
	}
	if hash == nil {
		hash = currentHash
	}
	// Before the first PREPARE there may be no registry key yet. Owner
	// enrolment itself depends on it. No decision is made until both qualify.
	if err := c.keys.Mint(ctx, v); err != nil {
		return err
	}
	proof := row.proof(hash)
	dm, err := c.abortTarget(ctx, v, proof, cj.DeviceManagement)
	if err != nil {
		return err
	}
	cd, err := c.abortTarget(ctx, v, proof, cj.CommandDelivery)
	if err != nil {
		return err
	}
	observed, err := rdb.WallNow(db, time.Now)
	if err != nil {
		return err
	}
	r := cj.ActivationReceipt{ActivationProof: proof, Owner: cj.UserManagement, Kind: cj.ReceiptAbort,
		Subject: cj.StoreSubject, ObservedAt: observed.UTC().Truncate(time.Microsecond)}
	a := cj.AbortAuthorization{ActivationReceipt: r, Actor: actor, Reason: reason, DeviceFloor: dm.Floor, CommandFloor: cd.Floor}
	payload, err := a.Encode()
	if err != nil {
		return err
	}
	r.Evidence, err = c.keys.Sign(ctx, cj.PurposeAbortAuthorization, payload)
	if err != nil {
		return err
	}
	return c.withLeasedRequest(ctx, row, generation, func(tx *gorm.DB, p ControlAdmissionPolicyRevision, now time.Time) error {
		if err := row.checkAbort(tx, p); err != nil {
			return err
		}
		if drift && row.onPolicy(p) {
			return errActivationFenced
		}
		current, old, err := c.proofs(tx, row)
		if err != nil {
			return err
		}
		if current.has(cj.UserManagement, cj.ReceiptAbort) || old != nil && !bytes.Equal(old, hash) || !r.ValidShape() ||
			r.ObservedAt.After(now) || !matchesAbortFloors(a, current) {
			return errActivationFenced
		}
		// A restarted proof round can have no receipts yet, while the owner
		// still holds a stage from an earlier one. Never rebind across a purge.
		if row.ProofRound > 1 {
			var changed int64
			if err := tx.Model(&journalReceipt{}).
				Where("tenant_id = ? AND incarnation = ? AND epoch = ?", row.TenantId, row.Incarnation, row.Epoch).
				Where("(owner = ? AND erasure_epoch <> ?) OR (owner = ? AND erasure_epoch <> ?)", cj.DeviceManagement, dm.Floor, cj.CommandDelivery, cd.Floor).
				Count(&changed).Error; err != nil {
				return err
			}
			if changed != 0 {
				return errActivationFenced
			}
		}
		if err := cr.Authenticate(tx, c.keys, r); err != nil {
			return err
		}
		// The immutable decision itself is the pending marker. Keep the
		// request open and pin its round until both tombstones are read back.
		digest := sha256.Sum256(r.Evidence)
		if err := tx.Create(&journalReceipt{ActivationReceipt: r, EvidenceHash: digest[:], CreatedAt: now}).Error; err != nil {
			return err
		}
		return row.key().request(tx).UpdateColumns(map[string]any{"lease_owner": nil, "lease_until": nil, "updated_at": now}).Error
	})
}

func matchesAbortFloors(a cj.AbortAuthorization, set receipts) bool {
	for _, r := range set {
		if (r.Owner == cj.DeviceManagement && *r.ErasureEpoch != a.DeviceFloor) ||
			(r.Owner == cj.CommandDelivery && *r.ErasureEpoch != a.CommandFloor) {
			return false
		}
	}
	return true
}

func (c *Coordinator) resumeAbort(ctx context.Context, row journalRequest, generation int64, v cr.Census, set receipts) error {
	db := c.store.sys(ctx)
	decision := set[storeProof(cj.UserManagement, cj.ReceiptAbort)]
	a, err := c.openAbort(db, decision)
	if err != nil {
		return err
	}
	if !matchesAbortFloors(a, set) {
		return errActivationFenced
	}
	// Recheck before sending as well as before closing. No lock spans an owner call.
	locked := func(finish bool) error {
		return c.withLeasedRequest(ctx, row, generation, func(tx *gorm.DB, p ControlAdmissionPolicyRevision, now time.Time) error {
			if err := row.checkAbort(tx, p); err != nil {
				return err
			}
			current, _, err := c.proofs(tx, row)
			if err != nil {
				return err
			}
			if !bytes.Equal(current[storeProof(cj.UserManagement, cj.ReceiptAbort)].Evidence, decision.Evidence) || !matchesAbortFloors(a, current) {
				return errActivationFenced
			}
			if !finish {
				return nil
			}
			if !current.complete(abortingActivation, v) {
				return errActivationFenced
			}
			if err := row.key().request(tx).UpdateColumns(map[string]any{"phase": abortedActivation, "finished_at": now, "updated_at": now, "lease_owner": nil, "lease_until": nil}).Error; err != nil {
				return err
			}
			if err := row.startReturn(tx, now, p); err != nil {
				return err
			}
			return settleInterval(tx, row.TenantId, row.Incarnation)
		})
	}
	if !set.complete(abortingActivation, v) {
		if err := locked(false); err != nil {
			return err
		}
	}
	var pending error
	for _, need := range required(abortingActivation, v) {
		if _, done := set[need]; done {
			continue
		}
		// A missing store cannot veto cleanup at the other one. Bound
		// each attempt within the pass so a timeout leaves time for its peer.
		attempt, cancel := context.WithTimeout(ctx, 8*time.Second)
		r, err := c.collectAbort(attempt, v, decision, need)
		cancel()
		if err != nil {
			pending = errors.Join(pending, fmt.Errorf("%s abort readback: %w", need.Owner, err))
			continue
		}
		// A local journal failure may mean we lost the lease. Stop the pass.
		if err := appendJournalReceipt(db, c.worker, generation, r); err != nil {
			return err
		}
	}
	if pending != nil {
		return pending
	}
	return locked(true)
}

func (c *Coordinator) collectAbort(ctx context.Context, v cr.Census, decision cj.ActivationReceipt, need cr.Requirement) (cj.ActivationReceipt, error) {
	db := c.store.sys(ctx)
	target, err := c.abortTarget(ctx, v, decision.ActivationProof, need.Owner)
	if err != nil {
		return cj.ActivationReceipt{}, err
	}
	op := cj.OwnerOperation{ActivationProof: decision.ActivationProof, Owner: need.Owner, Action: need.Kind,
		Subject: need.Subject, Boot: target.Boot, Deadline: time.Now().UTC().Truncate(time.Microsecond).Add(time.Minute)}
	op.ErasureEpoch = &target.Floor
	keys := c.keys.CollectorKeys(db)
	if err := op.BindAbort(decision.Evidence, keys.Stored); err != nil {
		return cj.ActivationReceipt{}, err
	}
	raw, err := op.Encode()
	if err != nil {
		return cj.ActivationReceipt{}, err
	}
	auth, err := c.keys.Sign(ctx, cj.PurposeActivationBinding, raw)
	if err != nil {
		return cj.ActivationReceipt{}, err
	}
	answer, err := c.abort.Send(ctx, target.Boot, auth)
	if err != nil {
		return cj.ActivationReceipt{}, err
	}
	r, err := op.VerifyReceipt(auth, answer, keys, time.Now())
	if err != nil {
		return cj.ActivationReceipt{}, err
	}
	now, err := rdb.WallNow(db, time.Now)
	if err != nil {
		return cj.ActivationReceipt{}, err
	}
	if r.ObservedAt.Before(decision.ObservedAt.Add(-cj.OwnerClockSkew)) || r.ObservedAt.After(now.Add(cj.OwnerClockSkew)) {
		return cj.ActivationReceipt{}, errActivationFenced
	}
	r.Evidence, err = cr.Attest(ctx, c.keys, r)
	return r, err
}
