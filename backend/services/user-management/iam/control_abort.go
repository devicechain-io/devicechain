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

	"github.com/devicechain-io/dc-microservice/control"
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
	generation, err := claimJournalLease(db, key, c.worker, 0, 30*time.Second)
	// A failed pass keeps its lease, so wait for one to end. Never take a live one.
	for until := time.Now().Add(35 * time.Second); errors.Is(err, errLeaseHeld) && time.Now().Before(until) && ctx.Err() == nil; {
		time.Sleep(200 * time.Millisecond)
		generation, err = claimJournalLease(db, key, c.worker, 0, 30*time.Second)
	}
	if err != nil {
		return nil, err
	}
	// The request may have moved on meanwhile. decideAbort refuses one that is past COMMIT.
	if err := key.request(db).Where("epoch = ?", in.ExpectedEpoch).Take(&row).Error; err != nil {
		return nil, err
	}
	census := c.census(ctx, in.Tenant, row.ExpectedEffectiveRevision)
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
	pair, err := c.discoverPair(ctx, row, generation, v, proof)
	if err != nil {
		return err
	}
	observed, err := rdb.WallNow(db, time.Now)
	if err != nil {
		return err
	}
	r := cj.ActivationReceipt{ActivationProof: proof, Owner: cj.UserManagement, Kind: cj.ReceiptAbort,
		Subject: cj.StoreSubject, ObservedAt: observed.UTC().Truncate(time.Microsecond)}
	a := cj.AbortAuthorization{ActivationReceipt: r, Actor: actor, Reason: reason, DeviceFloor: pair.dm.floor, CommandFloor: pair.cd.floor}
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
		if err := c.checkPair(tx, proof, pair, now); err != nil {
			return err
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
		r, err := c.collectAbort(attempt, row, generation, v, decision, need, a)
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
	// Aborting a return to SHADOW restores ENFORCE, which still relies on the
	// closed routes and whose owners would refuse to open them.
	if row.Target == control.ModeEnforce {
		if err := c.reopenRoutes(ctx, row.TenantId, row.Actor, row.RequestID, row.Reason, row.ExpectedEffectiveRevision); err != nil {
			return err
		}
	}
	return locked(true)
}

func (c *Coordinator) collectAbort(ctx context.Context, row journalRequest, lease int64, v cr.Census, decision cj.ActivationReceipt, need cr.Requirement, a cj.AbortAuthorization) (cj.ActivationReceipt, error) {
	db := c.store.sys(ctx)
	statement, err := c.continuity(ctx, row, lease, decision.ActivationProof, nil)
	if err != nil {
		return cj.ActivationReceipt{}, err
	}
	target, err := c.discover(ctx, v, decision.ActivationProof, need.Owner, statement, decision.Evidence)
	if err != nil {
		return cj.ActivationReceipt{}, err
	}
	if err := c.recheck(ctx, v, decision.ActivationProof, target); err != nil {
		return cj.ActivationReceipt{}, err
	}
	floors := cj.ErasureFloors{Device: a.DeviceFloor, Command: a.CommandFloor}
	if !floors.Matches(need.Owner, target.floor) {
		return cj.ActivationReceipt{}, errActivationFenced
	}
	statement, err = c.continuity(ctx, row, lease, decision.ActivationProof, &floors)
	if err != nil {
		return cj.ActivationReceipt{}, err
	}
	deadline, err := c.continuityDeadline(ctx, statement)
	if err != nil {
		return cj.ActivationReceipt{}, err
	}
	op := cj.OwnerOperation{ActivationProof: decision.ActivationProof, Owner: need.Owner, Action: need.Kind,
		Subject: need.Subject, Boot: target.Boot, Deadline: deadline}
	op.ErasureEpoch = &target.floor
	op.Continuity = statement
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
	now, err := rdb.WallNow(db, time.Now)
	if err != nil {
		return cj.ActivationReceipt{}, err
	}
	r, err := op.VerifyReceipt(auth, answer, keys, now)
	if err != nil {
		return cj.ActivationReceipt{}, err
	}
	if r.ObservedAt.Before(decision.ObservedAt.Add(-cj.OwnerClockSkew)) || r.ObservedAt.After(now.Add(cj.OwnerClockSkew)) {
		return cj.ActivationReceipt{}, errActivationFenced
	}
	r.Evidence, err = cr.Attest(ctx, c.keys, r)
	return r, err
}
