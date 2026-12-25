// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	cr "github.com/devicechain-io/dc-user-management/internal/claimreadiness"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type receipts map[cr.Requirement]cj.ActivationReceipt

func storeProof(owner string, kind cj.ReceiptKind) cr.Requirement {
	return cr.Requirement{Owner: owner, Kind: kind, Subject: cj.StoreSubject}
}

func (set receipts) has(owner string, kind cj.ReceiptKind) bool {
	_, ok := set[storeProof(owner, kind)]
	return ok
}

func matchesReceipt(r cj.ActivationReceipt, p cj.ActivationProof, want cr.Requirement) bool {
	b := r.ActivationBinding
	b.ErasureEpoch = nil
	return r.ValidShape() && b == p.ActivationBinding && r.ProofRound == p.ProofRound && bytes.Equal(r.CensusHash, p.CensusHash) &&
		r.Owner == want.Owner && r.Kind == want.Kind && r.Subject == want.Subject
}

// Check the signed columns again on read, including after a lease takeover.
// One owner's purge floor may never change part way through the operation.
func (c *Coordinator) proofs(db *gorm.DB, row journalRequest) (receipts, []byte, error) {
	var rows []journalReceipt
	// Decisions and durable answers belong to the epoch. A different round
	// must fence this one, even if every expiring proof here is fresh.
	if err := db.Where("tenant_id = ? AND incarnation = ? AND epoch = ?", row.TenantId, row.Incarnation, row.Epoch).
		Where("proof_round = ? OR kind IN ?", row.ProofRound, []cj.ReceiptKind{cj.ReceiptAbort, cj.ReceiptAborted, cj.ReceiptRelease, cj.ReceiptReleased, cj.ReceiptAck}).Find(&rows).Error; err != nil {
		return nil, nil, err
	}
	set := receipts{}
	floors := map[string]int64{}
	var pinned *cj.ErasureFloors
	var hash []byte
	for _, stored := range rows {
		r := stored.ActivationReceipt
		if hash == nil {
			hash = r.CensusHash
		}
		key := cr.Requirement{Owner: r.Owner, Kind: r.Kind, Subject: r.Subject}
		digest := sha256.Sum256(r.Evidence)
		if !matchesReceipt(r, row.proof(hash), key) || !bytes.Equal(stored.EvidenceHash, digest[:]) || c.keys == nil {
			return nil, nil, errActivationFenced
		}
		// The census is authenticated below, by the reader for its own format.
		if r.Kind == cj.ReceiptCensus && r.Owner == cj.UserManagement {
			pair, err := c.pinnedFloors(db, r)
			if err != nil {
				return nil, nil, fmt.Errorf("%w: census receipt: %w", errActivationFenced, err)
			}
			pinned = &pair
		} else if err := cr.Authenticate(db, c.keys, r); err != nil {
			return nil, nil, fmt.Errorf("%w: %s %s receipt: %w", errActivationFenced, r.Owner, r.Kind, err)
		}
		if r.ErasureEpoch != nil {
			if floor, ok := floors[r.Owner]; ok && floor != *r.ErasureEpoch {
				return nil, nil, errActivationFenced
			}
			floors[r.Owner] = *r.ErasureEpoch
		}
		set[key] = r
	}
	if pinned != nil {
		for area, floor := range floors {
			if !pinned.Matches(area, floor) {
				return nil, nil, errActivationFenced
			}
		}
	}
	aborting := set.has(cj.UserManagement, cj.ReceiptAbort)
	if aborting && !row.beforeCommit() && row.Phase != abortedActivation || row.Phase == abortedActivation && !aborting {
		return nil, nil, errActivationFenced
	}
	for need := range set {
		switch need.Kind {
		case cj.ReceiptAborted:
			if !aborting {
				return nil, nil, errActivationFenced
			}
		case cj.ReceiptAck, cj.ReceiptReleased, cj.ReceiptRelease:
			if aborting || row.beforeCommit() {
				return nil, nil, errActivationFenced
			}
		}
	}
	if row.Phase == abortedActivation && !set.complete(abortingActivation, cr.Census{}) {
		return nil, nil, errActivationFenced
	}
	return set, hash, nil
}

func required(phase string, census cr.Census) []cr.Requirement {
	both := func(kind cj.ReceiptKind) []cr.Requirement {
		return []cr.Requirement{storeProof(cj.DeviceManagement, kind), storeProof(cj.CommandDelivery, kind)}
	}
	switch phase {
	case abortingActivation:
		return both(cj.ReceiptAborted)
	case prepareActivation:
		return append([]cr.Requirement{storeProof(cj.UserManagement, cj.ReceiptCensus)}, both(cj.ReceiptStaged)...)
	case drainActivation:
		needs := both(cj.ReceiptWritersIdle)
		for _, boot := range census.Boots {
			needs = append(needs, cr.Requirement{Owner: cj.CommandDelivery, Kind: cj.ReceiptHandoffsClear, Subject: boot.BootID})
		}
		return append(needs, storeProof(cj.CommandDelivery, cj.ReceiptGrantsClear))
	case commitActivation:
		return both(cj.ReceiptAck)
	case ackActivation:
		return []cr.Requirement{storeProof(cj.UserManagement, cj.ReceiptRelease)}
	case releaseActivation:
		return both(cj.ReceiptReleased)
	}
	return nil
}

func (set receipts) complete(phase string, census cr.Census) bool {
	for _, need := range required(phase, census) {
		if _, ok := set[need]; !ok {
			return false
		}
	}
	return true
}

func (set receipts) expired(now time.Time) bool {
	for _, receipt := range set {
		if receipt.ValidUntil != nil && !receipt.ValidUntil.After(now) {
			return true
		}
	}
	return false
}

// Resume just one barrier per tenant. No RPC holds a transaction open.
// Every replica can run this pass. A lost lease only delays the next pass.
func (c *Coordinator) Resume(ctx context.Context) error {
	if !c.recoveryArmed() || strings.TrimSpace(c.worker) == "" {
		return errActivationFenced
	}
	tenants, err := c.pendingRecoveryTenants(ctx)
	if err != nil {
		return err
	}
	db := c.store.sys(ctx)
	_, err = core.ForEachTenant(ctx, tenants, func(ctx context.Context, tenant string) error {
		readCtx, cancel := context.WithTimeout(ctx, ReadSnapshotTimeout)
		var row journalRequest
		err := db.WithContext(readCtx).Where("tenant_id = ? AND phase <> ?", tenant, abortedActivation).
			Order("epoch DESC").Take(&row).Error
		cancel()
		if err != nil {
			return err
		}
		return c.resume(ctx, row)
	})
	return err
}

const resumeTimeout = 20 * time.Second

func latestJournalEpochs(db *gorm.DB) *gorm.DB {
	return db.Model(&journalRequest{}).Select("tenant_id, incarnation, MAX(epoch)").Group("tenant_id, incarnation")
}

func (c *Coordinator) pendingRecoveryTenants(ctx context.Context) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, ReadSnapshotTimeout)
	defer cancel()
	var tenants []string
	db := c.store.sys(ctx)
	now, err := rdb.WallNow(db, time.Now)
	if err != nil {
		return nil, err
	}
	// A completed release cannot take a lease. Schedule outstanding
	// holds and unpromoted returns only while that release governs.
	// Aborted returns leave the earlier ENFORCE in force.
	queued := db.Model(&pendingReturn{}).Select("tenant_id, incarnation").
		Where("(tenant_id, incarnation, after_epoch) IN (?)", latestJournalEpochs(db))
	outstanding := db.Model(&deliveryRecovery{}).Select("tenant_id, incarnation, epoch").
		Where("COALESCE(LENGTH(device_hold_ack), 0) = 0 OR COALESCE(LENGTH(command_hold_ack), 0) = 0 OR (tenant_id, incarnation) IN (?)", queued)
	governing := latestJournalEpochs(db).Where("phase <> ?", abortedActivation)
	err = db.Model(&journalRequest{}).
		Where("finished_at IS NULL AND (lease_until IS NULL OR lease_until <= ?)", now).
		Or(`phase = ? AND target = ? AND (tenant_id, incarnation, epoch) IN (?)
			AND (tenant_id, incarnation, epoch) IN (?)`, completeActivation, control.ModeEnforce, outstanding, governing).
		Order("updated_at,tenant_id").Pluck("tenant_id", &tenants).Error
	return tenants, err
}

func (r journalRequest) beforeCommit() bool {
	return r.Phase == prepareActivation || r.Phase == drainActivation || r.Phase == quiesceActivation
}

// onPolicy reports whether the policy is still the one this open operation began from, or after
// COMMIT the one it wrote. A v1.18 pod writes policy without looking for an open operation, so
// every step asks again under the policy table lock. The answer never returns to true: revisions
// only grow, and the owners hold a stage that is bound to this revision.
func (r journalRequest) onPolicy(p ControlAdmissionPolicyRevision) bool {
	expected := r.ExpectedRevision
	if !r.beforeCommit() {
		expected++
	}
	return r.Revision == r.ExpectedEffectiveRevision+1 && p.Revision == expected &&
		p.InstanceRevision == r.ExpectedEffectiveRevision-r.ExpectedRevision && (r.beforeCommit() || p.Requested == r.Target)
}

func (c *Coordinator) resume(ctx context.Context, row journalRequest) error {
	ctx, cancel := context.WithTimeout(ctx, resumeTimeout)
	defer cancel()
	db := c.store.sys(ctx)
	if row.Phase == completeActivation {
		return c.resumeCompletedRecovery(ctx, row)
	}
	generation, err := claimJournalLease(db, row.key(), c.worker, 0, 30*time.Second)
	if err != nil {
		return err
	}
	if err := row.key().request(db).Where("lease_owner = ? AND lease_generation = ?", c.worker, generation).Take(&row).Error; err != nil {
		return err
	}
	// A pre-upgrade append can already have invalidated the leased round.
	// Check before collecting or signing anything, then release the locks
	// for network I/O. advance checks again in the transition transaction.
	// Before COMMIT a build that can abort lets the drift through: its only
	// exit is the signed ABORT decided (or resumed) below.
	abortable := c.abort != nil && row.beforeCommit()
	var held, releasing bool
	var vpartition int
	if err := c.store.advanceActivation(ctx, row.key(), func(tx *gorm.DB, p ControlAdmissionPolicyRevision, place activationPlace) error {
		if !row.onPolicy(p) && !abortable {
			return ErrControlAdmissionPolicyRevision
		}
		var err error
		if held, err = row.deliveryFenced(tx); err != nil {
			return err
		}
		// Prove the route before any owner call: the first one can durably stage at an owner.
		if ok, err := row.continuous(tx, place); err != nil || !ok {
			return errors.Join(errActivationFenced, err)
		}
		vpartition = place.VPartition
		releasing = row.releasesClaims(p)
		return nil
	}); err != nil {
		return err
	}
	if held {
		if err := c.resumeHolds(ctx, row, generation); err != nil {
			return errors.Join(errActivationFenced, err)
		}
	}
	pre := row.beforeCommit()
	revision := row.Revision
	if pre {
		revision = row.ExpectedEffectiveRevision
	}
	set, old, err := c.proofs(db, row)
	if err != nil {
		return err
	}
	if set.has(cj.UserManagement, cj.ReceiptAbort) {
		var census cr.Census
		if !set.complete(abortingActivation, census) {
			census = c.census(ctx, row.TenantId, revision)
		}
		return c.resumeAbort(ctx, row, generation, census, set)
	}
	census := c.census(ctx, row.TenantId, revision).ForIncarnation(row.Incarnation)
	slot := storeProof(cj.UserManagement, cj.ReceiptCensus)
	if pin, ok := set[slot]; ok {
		if err := c.pinnedCensus(db, pin, &census); err != nil {
			return err
		}
	}
	census.Held = held
	if row.committedEnforce() && !held {
		reason, err := c.backgroundDeliveryLoss(ctx, census, row)
		if err != nil {
			return err
		}
		if reason != "" {
			err := c.withLeasedRequest(ctx, row, generation, func(tx *gorm.DB, _ ControlAdmissionPolicyRevision, _ time.Time) error {
				return c.recordDeliveryLoss(tx, row, reason)
			})
			if err != nil {
				return err
			}
			return errActivationFenced
		}
	}
	if !c.armed() {
		return errActivationFenced
	}
	// A takeover, SHADOW return and post-COMMIT release all need current
	// writers, even with a key and every receipt already on disk. An abort
	// already decided is not held to this: it qualifies only the area still
	// owing a readback, against that area's own inventory.
	if !qualifiedRecovery(census, row.TenantId) {
		if len(census.IssuerBlockers()) != 0 {
			return cr.ErrOldIssuer
		}
		return errActivationFenced
	}
	if held {
		// Only this exact committed proof may finish without exclusions.
		// Both authenticated holds must already have committed.
		if err := c.withLeasedRequest(ctx, row, generation, func(tx *gorm.DB, p ControlAdmissionPolicyRevision, _ time.Time) error {
			return c.requireHolds(tx, row, p)
		}); err != nil {
			return err
		}
	}
	hash := census.RoundHash()
	now, err := rdb.WallNow(db, time.Now)
	if err != nil {
		return err
	}
	if pre && c.abort != nil {
		policy, err := c.store.ControlAdmissionPolicy(ctx, row.TenantId)
		if err != nil {
			return err
		}
		if !row.onPolicy(policy) {
			return c.decideAbort(ctx, row, generation, census, cj.UserManagement, "POLICY_CHANGED", true)
		}
	}
	// Wait here for the operator, before a round is opened that would only expire.
	if releasing && row.Phase == prepareActivation {
		if err := c.requireConfirmed(ctx, row, census); err != nil {
			return err
		}
	}
	// A part that no longer stands gives no hash. It stops the round here
	// without spending it, and one that came back changed starts a new one.
	changed := old != nil && hash != nil && !bytes.Equal(old, hash)
	if pre && (changed || set.expired(now)) {
		return c.advance(ctx, row, generation, census, true)
	}
	if pre && row.Target == control.ModeEnforce {
		if blockers := census.ActivationBlockers(row.TenantId); len(blockers) != 0 {
			return fmt.Errorf("%w: %s: %s", errActivationFenced, blockers[0].Code, blockers[0].Subject)
		}
	}
	if pre && hash == nil {
		return errActivationFenced
	}
	// Pin both observations in one durable CENSUS before asking even the
	// first owner to stage. Recovery uses that same pair, including after
	// a lost answer. A changed round must discover and compare again.
	if !pre {
		if old == nil || !set.complete(prepareActivation, census) {
			return errActivationFenced
		}
		hash = old
	}
	proof := row.proof(hash)
	if !set.complete(row.Phase, census) {
		if err := c.keys.Mint(ctx, census); err != nil {
			return err
		}
	}
	if _, ok := set[slot]; !ok {
		if row.Phase != prepareActivation {
			return errActivationFenced
		}
		if err := c.pinPair(ctx, row, generation, census, proof, vpartition); err != nil {
			return err
		}
		if set, hash, err = c.proofs(db, row); err != nil {
			return err
		}
		// Everything later uses what was stored, never what was just built.
		if err := c.pinnedCensus(db, set[slot], &census); err != nil {
			return err
		}
		proof = row.proof(hash)
	}
	census.Continuity, err = c.continuity(ctx, row, generation, proof, &census.Floors)
	if err != nil {
		return err
	}
	// Never use a PREPARE inventory. Re-enumerate before COMMIT too,
	// including after a lease takeover. A new container can keep UID and IP.
	if row.Phase == drainActivation || row.Phase == quiesceActivation {
		if !set.complete(prepareActivation, census) {
			return errActivationFenced
		}
		boots, err := c.registered(ctx, census, row.proof(hash))
		if err != nil {
			return err
		}
		if err := census.BindBoots(boots); err != nil {
			return fmt.Errorf("%w: %w", errActivationFenced, err)
		}
		current := make(map[string]bool, len(boots))
		for _, boot := range boots {
			current[boot.BootID] = true
		}
		for need := range set {
			if need.Kind == cj.ReceiptHandoffsClear && !current[need.Subject] {
				return c.advance(ctx, row, generation, census, true)
			}
		}
		if set.has(cj.CommandDelivery, cj.ReceiptGrantsClear) {
			for _, need := range required(drainActivation, census) {
				if _, ok := set[need]; !ok {
					return fmt.Errorf("%w: missing %s for %s", errActivationFenced, need.Kind, need.Subject)
				}
			}
		}
	}
	for _, need := range required(row.Phase, census) {
		if _, ok := set[need]; ok {
			continue
		}
		var receipt cj.ActivationReceipt
		if need.Owner == cj.UserManagement {
			if need.Kind == cj.ReceiptRelease && !set.complete(commitActivation, census) {
				return errActivationFenced
			}
			receipt = cj.ActivationReceipt{ActivationProof: proof, Owner: need.Owner, Kind: need.Kind, Subject: need.Subject, ObservedAt: now.UTC().Truncate(time.Microsecond)}
		} else {
			var release *cj.ActivationReceipt
			if need.Kind == cj.ReceiptReleased {
				decision, ok := set[storeProof(cj.UserManagement, cj.ReceiptRelease)]
				if !ok {
					return errActivationFenced
				}
				release = &decision
			}
			// A concurrent return may have fenced this epoch since the
			// previous owner answered. Never dispatch the next operation.
			if fenced, err := row.deliveryFenced(db); err != nil || fenced != held {
				return errors.Join(errActivationFenced, err)
			}
			if census.RoutePin != nil {
				if census.RouteContinuity, err = c.routeContinuity(ctx, row, generation, proof, census); err != nil {
					return err
				}
			}
			receipt, err = c.owners(ctx, census, proof, need, release)
			if err != nil {
				if need.Kind == cj.ReceiptHandoffsClear {
					return fmt.Errorf("command boot %s: %w", need.Subject, err)
				}
				return err
			}
			if !matchesReceipt(receipt, proof, need) || !census.Floors.Matches(need.Owner, *receipt.ErasureEpoch) {
				return fmt.Errorf("%w: %s for %s", errActivationFenced, need.Kind, need.Subject)
			}
			observed, err := rdb.WallNow(db, time.Now)
			if err != nil {
				return err
			}
			if need.Kind == cj.ReceiptHandoffsClear && receipt.ObservedAt.Before(set[storeProof(cj.CommandDelivery, cj.ReceiptStaged)].ObservedAt) {
				return fmt.Errorf("%w: command boot %s answered before staging", errActivationFenced, need.Subject)
			}
			if receipt.ObservedAt.After(observed.Add(cj.OwnerClockSkew)) || receipt.ObservedAt.Before(row.CreatedAt.Truncate(time.Microsecond).Add(-cj.OwnerClockSkew)) ||
				(pre && receipt.ValidUntil == nil) || (!pre && receipt.ValidUntil != nil) {
				return errActivationFenced
			}
		}
		// Attest only the verified statement. Persist no service bearer or
		// ephemeral pod key. Replays use the original immutable attestation, which
		// JWT key rotation does not affect.
		receipt.Evidence, err = cr.Attest(ctx, c.keys, receipt)
		if err != nil {
			return err
		}
		if err := appendJournalReceipt(db, c.worker, generation, receipt); err != nil {
			return err
		}
	}
	// A claim placed before device-management staged is not one the operator
	// saw. From STAGED on it refuses every change of a claim.
	if releasing && row.Phase == prepareActivation {
		if err := c.requireConfirmed(ctx, row, census); err != nil {
			return err
		}
	}
	// COMMIT ends the claims' effect. Read once more what it ends.
	if releasing && row.Phase == quiesceActivation {
		if err := c.requireConfirmed(ctx, row, census); err != nil {
			return err
		}
	}
	return c.advance(ctx, row, generation, census, false)
}

func (c *Coordinator) advance(ctx context.Context, row journalRequest, generation int64, census cr.Census, restart bool) error {
	var lifts []deliveryAnswer
	if row.Phase == releaseActivation && row.Target == control.ModeShadow {
		var err error
		lifts, err = c.liftDelivery(ctx, row, generation, census)
		if err != nil {
			return err
		}
		// Before COMPLETE, so a failed reopening is tried again.
		if err := c.reopenRoutes(ctx, row.TenantId, row.Actor, row.RequestID, row.Reason, row.Revision); err != nil {
			return err
		}
	}
	key := row.key()
	return c.withLeasedRequest(ctx, row, generation, func(tx *gorm.DB, p ControlAdmissionPolicyRevision, now time.Time) error {
		pre := row.beforeCommit()
		if pre && row.Target == control.ModeEnforce {
			var tenant Tenant
			if err := tx.First(&tenant, row.Incarnation).Error; err != nil {
				return err
			}
			if !tenant.Enabled {
				return errActivationFenced
			}
		}
		if !row.onPolicy(p) {
			return ErrControlAdmissionPolicyRevision
		}
		if row.committedEnforce() {
			held, err := row.deliveryFenced(tx)
			if err != nil {
				return err
			}
			if held {
				if !qualifiedRecovery(census, row.TenantId) {
					return errActivationFenced
				}
				if err := c.requireHolds(tx, row, p); err != nil {
					return err
				}
			} else if reason, err := deliveryLoss(census, row); err != nil || reason != "" {
				return errors.Join(errActivationFenced, err)
			}
		}
		changes := map[string]any{"lease_owner": nil, "lease_until": nil, "updated_at": now}
		set, hash, err := c.proofs(tx, row)
		if err != nil {
			return err
		}
		if set.has(cj.UserManagement, cj.ReceiptAbort) {
			return errActivationFenced
		}
		if pre && (restart || set.expired(now) || !bytes.Equal(hash, census.RoundHash())) {
			if row.ProofRound == math.MaxInt64 {
				return errActivationFenced
			}
			changes["proof_round"], changes["phase"] = row.ProofRound+1, prepareActivation
		} else {
			if !set.complete(row.Phase, census) || !set.complete(prepareActivation, census) {
				return errActivationFenced
			}
			switch row.Phase {
			case prepareActivation:
				changes["phase"] = drainActivation
			case drainActivation:
				changes["phase"] = quiesceActivation
				// A proof round can repeat QUIESCE, but the legacy audit key is
				// per epoch. The supplementary receipts retain each round.
				if err := row.event(tx.Clauses(clause.OnConflict{DoNothing: true}), quiesceActivation, now); err != nil {
					return err
				}
			case quiesceActivation:
				if !set.complete(drainActivation, census) || (row.Target == control.ModeEnforce && len(census.ActivationBlockers(row.TenantId)) != 0) {
					return errActivationFenced
				}
				// The policy trigger requires this transaction's matching COMMIT.
				// Both writes roll back together if the append fails.
				if err := row.event(tx, commitActivation, now); err != nil {
					return err
				}
				if _, err := appendControlAdmissionPolicy(tx, p, row.Target, p.Revision, row.Actor, row.Reason); err != nil {
					return err
				}
				changes["phase"] = commitActivation
			case commitActivation:
				for _, owner := range []string{cj.DeviceManagement, cj.CommandDelivery} {
					if err := row.event(tx, owner, now); err != nil {
						return err
					}
				}
				changes["phase"] = ackActivation
			case ackActivation, releaseActivation:
				if !set.complete(commitActivation, census) || !set.complete(ackActivation, census) {
					return errActivationFenced
				}
				changes["phase"] = releaseActivation
				if row.Phase == releaseActivation {
					// COMPLETE records the pair atomically with dropping the
					// move fence. Lost answers retry both idempotent lifts.
					for _, a := range lifts {
						if !bytes.Equal(a.op.Release, set[storeProof(cj.UserManagement, cj.ReceiptRelease)].Evidence) {
							return errActivationFenced
						}
						if _, err := a.op.VerifyAnswer(a.request, a.answer, c.keys.CollectorKeys(tx), now); err != nil {
							return err
						}
					}
					changes["phase"], changes["finished_at"] = completeActivation, now
				}
			default:
				return errActivationFenced
			}
		}
		if err := key.request(tx).UpdateColumns(changes).Error; err != nil {
			return err
		}
		if changes["phase"] != completeActivation {
			return nil
		}
		if row.Target == control.ModeEnforce {
			if err := row.startReturn(tx, now, p); err != nil {
				return err
			}
		}
		return settleInterval(tx, row.TenantId, row.Incarnation)
	})
}

// The request pins the tenant's placement epoch at admission. Later
// table generations can reflect other tenants. A move of this tenant
// is excluded by the config lock and open request until completion.
func (row journalRequest) atPlacement(place rdb.EvidencePlacement) bool {
	return place.Known && place.Group == int(row.PlacementGroup) && row.PlacementEpoch >= 0 && place.Generation >= uint64(row.PlacementEpoch)
}

// Network calls and signing run outside these locks. Recheck the immutable
// binding, proof round and lease after every wait.
func (c *Coordinator) withLeasedRequest(ctx context.Context, row journalRequest, generation int64, fn func(*gorm.DB, ControlAdmissionPolicyRevision, time.Time) error) error {
	return c.withLeasedPlacement(ctx, row, generation, func(tx *gorm.DB, p ControlAdmissionPolicyRevision, now time.Time, _ activationPlace) error {
		return fn(tx, p, now)
	})
}

func (c *Coordinator) withLeasedPlacement(ctx context.Context, row journalRequest, generation int64, fn func(*gorm.DB, ControlAdmissionPolicyRevision, time.Time, activationPlace) error) error {
	key := row.key()
	return c.store.advanceActivation(ctx, key, func(tx *gorm.DB, p ControlAdmissionPolicyRevision, place activationPlace) error {
		var locked journalRequest
		err := key.request(tx).Where("finished_at IS NULL AND phase = ? AND proof_round = ? AND lease_owner = ? AND lease_generation = ?", row.Phase, row.ProofRound, c.worker, generation).
			Clauses(clause.Locking{Strength: "UPDATE"}).Take(&locked).Error
		if err != nil {
			return err
		}
		now, err := rdb.WallNow(tx, time.Now)
		if err != nil {
			return err
		}
		if locked.LeaseUntil == nil || !locked.LeaseUntil.After(now) || locked.Epoch != row.Epoch || locked.Target != row.Target || locked.Revision != row.Revision ||
			!c.recoveryArmed() {
			return errActivationFenced
		}
		if ok, err := row.continuous(tx, place); err != nil || !ok {
			return errors.Join(errActivationFenced, err)
		}
		if locked.PlacementGroup != row.PlacementGroup || locked.PlacementEpoch != row.PlacementEpoch ||
			locked.ExpectedRevision != row.ExpectedRevision || locked.ExpectedEffectiveRevision != row.ExpectedEffectiveRevision ||
			locked.Actor != row.Actor || locked.Reason != row.Reason {
			return errActivationFenced
		}
		return fn(tx, p, now, place)
	})
}
