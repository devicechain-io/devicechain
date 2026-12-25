// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/rdb"
	cr "github.com/devicechain-io/dc-user-management/internal/claimreadiness"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// A committed ENFORCE can only finish forward. The first loss fixes the
// decision and both historical bindings. A new census cannot clear it.
type deliveryRecovery struct {
	TenantId                      string `gorm:"primaryKey"`
	Incarnation                   uint   `gorm:"primaryKey;autoIncrement:false"`
	Epoch                         int64  `gorm:"primaryKey;autoIncrement:false"`
	RequestID                     string
	Target                        control.Mode
	Revision                      int64
	PlacementGroup                int32
	PlacementEpoch, ProofRound    int64
	CensusHash                    []byte
	DeviceFloor, CommandFloor     int64
	Reason                        string
	CreatedAt                     time.Time
	DeviceHoldAck, CommandHoldAck []byte
}

func (deliveryRecovery) TableName() string { return "iam_control_delivery_recovery" }

func (r journalRequest) committedEnforce() bool {
	return r.Target == control.ModeEnforce && (r.Phase == commitActivation || r.Phase == ackActivation ||
		r.Phase == releaseActivation || r.Phase == completeActivation)
}

// deliveryLoss judges a census that carries the pinned manifest of r. A route can
// read excluded again after it was open for a while, so the parts are compared too.
func deliveryLoss(v cr.Census, r journalRequest) (string, error) {
	if len(v.RecoveryBlockers()) != 0 {
		return "PARTICIPATION_LOST", nil
	}
	if len(v.RouteBlockers(r.TenantId)) != 0 {
		return "EXCLUSION_LOST", nil
	}
	part, err := v.LostPart(r.TenantId, r.Phase != completeActivation)
	if err != nil || part == "" {
		return "", err
	}
	return "EXCLUSION_LOST", nil
}

// pinCommitted puts the frozen manifest of a committed ENFORCE onto v.
func (c *Coordinator) pinCommitted(db *gorm.DB, r journalRequest, v *cr.Census) error {
	var pin journalReceipt
	slot := storeProof(cj.UserManagement, cj.ReceiptCensus)
	if err := db.Where("tenant_id = ? AND incarnation = ? AND epoch = ? AND proof_round = ? AND owner = ? AND kind = ?",
		r.TenantId, r.Incarnation, r.Epoch, r.ProofRound, slot.Owner, slot.Kind).Take(&pin).Error; err != nil {
		return err
	}
	if !r.committedEnforce() || !matchesReceipt(pin.ActivationReceipt, r.proof(pin.CensusHash), slot) {
		return errActivationFenced
	}
	return c.pinnedCensus(db, pin.ActivationReceipt, v)
}

// An owner process answers one full read at a time, so a background scan often
// finds a replica busy. Unless a store itself reports its guard off, ask for
// the capabilities before recording that participation was lost, and retry while
// all of them still answer. Silence from both owners can mean that only this pod
// is cut off, so that is a retry too: a recorded loss needs an operator to undo,
// and without renewal each release expires anyway. One silent writer may only be a
// pod that is starting, so its silence has to last (silenceLasts). An answer that
// disqualifies a writer, and a pod nobody qualified, are recorded at once.
func (c *Coordinator) backgroundDeliveryLoss(ctx context.Context, v cr.Census, r journalRequest) (string, error) {
	tenant := r.TenantId
	reason, err := deliveryLoss(v, r)
	if err != nil {
		return "", err
	}
	// An owner can report a route that this build does not judge. That blocks an
	// activation, but it does not show that a release lost anything.
	// Say which one when it changes, so that it cannot stay unnoticed.
	var unknown []string
	lost := false
	for _, b := range v.RouteBlockers(tenant) {
		if b.Code == "ROUTE_UNRECOGNIZED" {
			unknown = append(unknown, b.Area+"/"+b.Subject)
		} else {
			lost = true
		}
	}
	answered := v.Evidence[cj.DeviceManagement].Tenant == tenant && v.Evidence[cj.CommandDelivery].Tenant == tenant
	if answered {
		c.losses.unjudged(tenant, strings.Join(unknown, " "))
	}
	// Only these two hold a guard. Evidence can name an area that has none.
	areas := []string{cj.DeviceManagement, cj.CommandDelivery}
	disarmed := false
	for _, area := range areas {
		e, ok := v.Evidence[area]
		disarmed = disarmed || ok && e.Guard != cj.GuardArmed
	}
	if reason == "PARTICIPATION_LOST" && !disarmed {
		probe := c.capable(ctx, tenant, areas...)
		if probe.Capable(tenant, areas...) {
			c.losses.silentSince(tenant, nil)
			return "", errActivationFenced
		}
		if v.Unanswered() && probe.Unanswered() {
			return "", errActivationFenced
		}
		silent, other := v.Silence()
		again, otherAgain := probe.Silence()
		silent = slices.DeleteFunc(silent, func(w cr.SilentWriter) bool { return !slices.Contains(again, w) })
		if !other && !otherAgain && c.losses.silentSince(tenant, silent) < silenceLasts {
			// Both owners may still have answered in full, and a route that opened does not wait.
			if !answered {
				return "", errActivationFenced
			}
			reason = "EXCLUSION_LOST"
		}
	} else {
		c.losses.silentSince(tenant, nil)
	}
	if reason == "EXCLUSION_LOST" && !lost {
		// Every judged route reads excluded, but one may have opened and closed again.
		if part, err := v.LostPart(tenant, r.Phase != completeActivation); err != nil || part == "" {
			return "", errors.Join(errActivationFenced, err)
		}
	}
	return reason, ctx.Err()
}

// lossWatch is what the reviews remember between passes. A review and a recovery pass can
// both judge a loss, so they share it under a lock. A status read has none (nil).
type lossWatch struct {
	clock         func() time.Time
	mu            sync.Mutex
	unknownRoutes string                                   // last reported and not judged
	silence       map[string]map[cr.SilentWriter]time.Time // tenant -> writer -> first silent review

	reviewed string // ReviewReleased's last tenant. Only that task uses it.
}

// answered ends the silence of writers that renewed a release, for every tenant: the same
// process takes part for all of them. A listed one also ends the silence of an empty area.
func (l *lossWatch) answered(writers map[string][]cr.Writer) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, silent := range l.silence {
		for w := range silent {
			if slices.ContainsFunc(writers[w.Area], func(v cr.Writer) bool { return w.UID == "" || w.UID == v.UID }) {
				delete(silent, w)
			}
		}
	}
}

func (l *lossWatch) unjudged(tenant, routes string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if routes == l.unknownRoutes {
		return
	}
	l.unknownRoutes = routes
	if routes != "" {
		log.Warn().Str("tenant", tenant).Str("routes", routes).Msg("An owner reports routes this release does not judge")
	}
}

// silenceLasts separates two reviews that may count one writer as gone.
const silenceLasts = 5 * time.Minute

// silentSince replaces the tenant's silent writers with this review's, and returns how long
// the longest of them has been silent. A writer that answered, or that is another pod now,
// starts again. The times are kept in memory: a restart of this process only delays a loss.
func (l *lossWatch) silentSince(tenant string, silent []cr.SilentWriter) time.Duration {
	if l == nil {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	before := l.silence[tenant]
	delete(l.silence, tenant)
	if len(silent) == 0 {
		return 0
	}
	now, longest := l.clock(), time.Duration(0)
	since := make(map[cr.SilentWriter]time.Time, len(silent))
	for _, w := range silent {
		first, ok := before[w]
		if !ok {
			first = now
			log.Warn().Str("tenant", tenant).Str("area", w.Area).Str("writer", w.Name).Str("uid", w.UID).
				Msg("An owner process did not answer a claims review; its participation is recorded as lost if this lasts")
		}
		since[w], longest = first, max(longest, now.Sub(first))
	}
	if l.silence == nil {
		l.silence = map[string]map[cr.SilentWriter]time.Time{}
	}
	l.silence[tenant] = since
	return longest
}

func (r journalRequest) deliveryFenced(db *gorm.DB) (bool, error) {
	if !r.committedEnforce() {
		return false, nil
	}
	var n int64
	err := db.Model(&deliveryRecovery{}).Where("tenant_id = ? AND incarnation = ? AND epoch = ?", r.TenantId, r.Incarnation, r.Epoch).Count(&n).Error
	return n != 0, err
}

// Called under the tenant, policy, placement and request locks. Authenticate
// the frozen proof, never the replacement census, and require the matching
// global decision. Commit this transaction before returning a refusal.
func (c *Coordinator) recordDeliveryLoss(tx *gorm.DB, r journalRequest, reason string) error {
	if !r.committedEnforce() || !c.recoveryArmed() {
		return errActivationFenced
	}
	if held, err := r.deliveryFenced(tx); err != nil || held {
		return err
	}
	set, err := c.committedDelivery(tx, r)
	if err != nil {
		return err
	}
	pin := set[storeProof(cj.UserManagement, cj.ReceiptCensus)]
	floors, err := c.pinnedFloors(tx, pin)
	if err != nil {
		return err
	}
	now, err := rdb.WallNow(tx, time.Now)
	if err != nil {
		return err
	}
	if err := tx.Create(&deliveryRecovery{
		TenantId: r.TenantId, Incarnation: r.Incarnation, Epoch: r.Epoch, RequestID: r.RequestID, Target: r.Target,
		Revision: r.Revision, PlacementGroup: r.PlacementGroup, PlacementEpoch: r.PlacementEpoch,
		ProofRound: r.ProofRound, CensusHash: pin.CensusHash, DeviceFloor: floors.Device, CommandFloor: floors.Command,
		Reason: reason, CreatedAt: now,
	}).Error; err != nil {
		return err
	}
	// A return request can discover loss while another worker is collecting.
	// Invalidate that lease so no late receipt or transition can be accepted.
	if r.FinishedAt == nil {
		return r.key().request(tx).UpdateColumns(map[string]any{"lease_owner": nil, "lease_until": nil}).Error
	}
	return nil
}

// A cancelled return can leave an earlier release in force. Bind the
// decision to the release, not the cancelled operation.
func governingActivation(tx *gorm.DB, tenant string, incarnation uint) (journalRequest, error) {
	var row journalRequest
	err := tx.Where("tenant_id = ? AND incarnation = ? AND phase <> ?", tenant, incarnation, abortedActivation).
		Order("epoch DESC").Clauses(clause.Locking{Strength: "UPDATE"}).Take(&row).Error
	return row, err
}

// An already released activation has no worker lease. Recheck its identity
// under the admission locks after the out-of-transaction scan.
func (c *Coordinator) fenceRelease(ctx context.Context, release journalRequest, reason string) error {
	return c.store.advanceActivation(ctx, release.key(), func(tx *gorm.DB, p ControlAdmissionPolicyRevision, place activationPlace) error {
		r, err := governingActivation(tx, release.TenantId, release.Incarnation)
		if err != nil {
			return err
		}
		if r.proof(nil).ActivationBinding != release.proof(nil).ActivationBinding || r.ProofRound != release.ProofRound ||
			r.Phase != completeActivation || !r.onPolicy(p) {
			return errActivationFenced
		}
		return c.recordDeliveryLoss(tx, r, reason)
	})
}

// The phase and policy alone cannot establish COMMIT. Authenticate the
// original STAGED bindings against the signed floor pair, even on takeover.
// Discovery's undo probe is precommit only. A committed or released store
// checks the historical floor under its own lock when applying the hold.
func (c *Coordinator) committedDelivery(tx *gorm.DB, r journalRequest) (receipts, error) {
	if !r.committedEnforce() {
		return nil, errActivationFenced
	}
	var event activationEvent
	if err := tx.Where("tenant_id = ? AND incarnation = ? AND epoch = ? AND step = ? AND revision = ?",
		r.TenantId, r.Incarnation, r.Epoch, commitActivation, r.Revision).Take(&event).Error; err != nil {
		return nil, err
	}
	set, _, err := c.proofs(tx, r)
	if err != nil {
		return nil, err
	}
	if event.Actor != r.Actor || event.Reason != r.Reason || !set.complete(prepareActivation, cr.Census{}) {
		return nil, errActivationFenced
	}
	return set, nil
}

// Re-read under the request and recovery locks on both sides of the
// owner RPC. Authenticate any saved attestations against the original
// STAGED bindings before treating their slots as complete.
func (c *Coordinator) lockedRecovery(tx *gorm.DB, r journalRequest, p ControlAdmissionPolicyRevision) (deliveryRecovery, receipts, error) {
	var d deliveryRecovery
	if !r.onPolicy(p) {
		return d, nil, ErrControlAdmissionPolicyRevision
	}
	if err := tx.Where("tenant_id = ? AND incarnation = ? AND epoch = ?", r.TenantId, r.Incarnation, r.Epoch).
		Clauses(clause.Locking{Strength: "UPDATE"}).Take(&d).Error; err != nil {
		return d, nil, err
	}
	set, err := c.committedDelivery(tx, r)
	if err != nil {
		return d, nil, err
	}
	if r.Phase == completeActivation && (!set.complete(commitActivation, cr.Census{}) ||
		!set.complete(ackActivation, cr.Census{}) || !set.complete(releaseActivation, cr.Census{})) {
		return d, nil, errActivationFenced
	}
	if d.RequestID != r.RequestID || d.Target != r.Target || d.Revision != r.Revision ||
		d.PlacementGroup != r.PlacementGroup || d.PlacementEpoch != r.PlacementEpoch || d.ProofRound != r.ProofRound ||
		!bytes.Equal(d.CensusHash, set[storeProof(cj.UserManagement, cj.ReceiptCensus)].CensusHash) ||
		d.DeviceFloor != *set[storeProof(cj.DeviceManagement, cj.ReceiptStaged)].ErasureEpoch ||
		d.CommandFloor != *set[storeProof(cj.CommandDelivery, cj.ReceiptStaged)].ErasureEpoch {
		return d, nil, errActivationFenced
	}
	for area, ack := range map[string][]byte{cj.DeviceManagement: d.DeviceHoldAck, cj.CommandDelivery: d.CommandHoldAck} {
		if len(ack) == 0 {
			continue
		}
		want, err := holdStatement(set, area)
		if err != nil {
			return d, nil, errActivationFenced
		}
		got, err := c.keys.Verify(tx, cj.PurposeStoredReceipt, ack)
		if err != nil || !bytes.Equal(got, want) {
			return d, nil, errActivationFenced
		}
	}
	return d, set, nil
}

// holdAck returns one owner's stored acknowledgement and its column. Empty
// means outstanding: SQLite stores a nil slice as an empty blob, not NULL.
func (d deliveryRecovery) holdAck(area string) ([]byte, string) {
	if area == cj.CommandDelivery {
		return d.CommandHoldAck, "command_hold_ack"
	}
	return d.DeviceHoldAck, "device_hold_ack"
}

// Persist UM's attestation to the verified hold, separate from the activation
// receipt vocabulary. Its identity survives expiry of the boot endorsement.
func holdStatement(set receipts, area string) ([]byte, error) {
	return json.Marshal(struct {
		Owner        string
		DeliveryHold cj.ActivationProof
	}{area, set[storeProof(area, cj.ReceiptStaged)].ActivationProof})
}

// Completed requests cannot be leased or reopened. Serialize each
// database step on the tenant and governing release instead. Concurrent
// workers can repeat an idempotent hold, but only the first can fill an
// empty slot, and a promoted successor invalidates every late result.
func (c *Coordinator) withHoldPlacement(ctx context.Context, row journalRequest, lease int64, fn func(*gorm.DB, ControlAdmissionPolicyRevision, time.Time, activationPlace) error) error {
	if row.Phase != completeActivation {
		return c.withLeasedPlacement(ctx, row, lease, fn)
	}
	return c.store.advanceActivation(ctx, row.key(), func(tx *gorm.DB, p ControlAdmissionPolicyRevision, place activationPlace) error {
		r, err := governingActivation(tx, row.TenantId, row.Incarnation)
		if err != nil {
			return err
		}
		if !c.recoveryArmed() || r.Phase != completeActivation || r.FinishedAt == nil || !r.onPolicy(p) ||
			r.proof(nil).ActivationBinding != row.proof(nil).ActivationBinding || r.ProofRound != row.ProofRound ||
			r.Actor != row.Actor || r.Reason != row.Reason || !place.Routed {
			return errActivationFenced
		}
		if ok, err := r.continuous(tx, place); err != nil || !ok {
			return errors.Join(errActivationFenced, err)
		}
		now, err := rdb.WallNow(tx, time.Now)
		if err != nil {
			return err
		}
		return fn(tx, p, now, place)
	})
}

func qualifiedRecovery(v cr.Census, tenant string) bool {
	return len(v.RecoveryBlockers()) == 0 && v.Evidence[cj.DeviceManagement].Tenant == tenant &&
		v.Evidence[cj.CommandDelivery].Tenant == tenant
}

func (c *Coordinator) requireHolds(tx *gorm.DB, row journalRequest, p ControlAdmissionPolicyRevision) error {
	d, _, err := c.lockedRecovery(tx, row, p)
	if err != nil {
		return err
	}
	if len(d.DeviceHoldAck) == 0 || len(d.CommandHoldAck) == 0 {
		return errActivationFenced
	}
	return nil
}

func (c *Coordinator) resumeCompletedRecovery(ctx context.Context, row journalRequest) error {
	if err := c.resumeHolds(ctx, row, 0); err != nil {
		return err
	}
	if !c.armed() {
		return errActivationFenced
	}
	v := c.census(ctx, row.TenantId, row.Revision)
	if !qualifiedRecovery(v, row.TenantId) {
		return errActivationFenced
	}
	return c.withHoldPlacement(ctx, row, 0, func(tx *gorm.DB, p ControlAdmissionPolicyRevision, now time.Time, place activationPlace) error {
		if err := c.requireHolds(tx, row, p); err != nil {
			return err
		}
		// A cancelled return restores the release but consumes its own
		// epoch. Authenticate every restoration and promote after the last.
		var later []journalRequest
		if err := tx.Where("tenant_id = ? AND incarnation = ? AND epoch > ?", row.TenantId, row.Incarnation, row.Epoch).
			Order("epoch").Find(&later).Error; err != nil {
			return err
		}
		last := row
		for _, undo := range later {
			if undo.Phase != abortedActivation || undo.Target != control.ModeShadow || undo.FinishedAt == nil {
				return errActivationFenced
			}
			if _, _, err := c.proofs(tx, undo); err != nil {
				return err
			}
			if ok, err := undo.continuous(tx, place); err != nil || !ok {
				return errors.Join(errActivationFenced, err)
			}
			last = undo
		}
		return last.startReturn(tx, now, p)
	})
}

func (c *Coordinator) resumeHolds(ctx context.Context, row journalRequest, lease int64) error {
	var pending error
	for _, area := range []string{cj.DeviceManagement, cj.CommandDelivery} {
		var d deliveryRecovery
		var set receipts
		err := c.withHoldPlacement(ctx, row, lease, func(tx *gorm.DB, p ControlAdmissionPolicyRevision, _ time.Time, _ activationPlace) error {
			var err error
			d, set, err = c.lockedRecovery(tx, row, p)
			return err
		})
		if err != nil {
			return err
		}
		ack, column := d.holdAck(area)
		if len(ack) != 0 {
			continue
		}
		statement, err := holdStatement(set, area)
		if err != nil {
			return err
		}

		// As for ABORT, reserve time for the peer even on timeout. A local
		// journal failure can mean loss of the lease and stops the pass.
		attempt, cancel := context.WithTimeout(ctx, 8*time.Second)
		a, err := c.collectHold(attempt, row, lease, set, area, d)
		cancel()
		if err != nil {
			pending = errors.Join(pending, fmt.Errorf("%s delivery hold: %w", area, err))
			continue
		}
		ack, err = c.keys.Sign(ctx, cj.PurposeStoredReceipt, statement)
		if err != nil {
			return err
		}
		err = c.withHoldPlacement(ctx, row, lease, func(tx *gorm.DB, p ControlAdmissionPolicyRevision, _ time.Time, _ activationPlace) error {
			current, proofs, err := c.lockedRecovery(tx, row, p)
			if err != nil {
				return err
			}
			want, err := holdStatement(proofs, area)
			if err != nil || !bytes.Equal(want, statement) {
				return errActivationFenced
			}
			// The recovery row lock may have waited past the lease or boot.
			now, err := rdb.WallNow(tx, time.Now)
			if err != nil {
				return err
			}
			if row.Phase != completeActivation && (row.LeaseUntil == nil || !row.LeaseUntil.After(now)) {
				return errActivationFenced
			}
			if _, err := a.op.VerifyAnswer(a.request, a.answer, c.keys.CollectorKeys(tx), now); err != nil {
				return err
			}
			// lockedRecovery holds the row lock, so this read decides the slot.
			if stored, _ := current.holdAck(area); len(stored) != 0 {
				return errActivationFenced
			}
			result := tx.Model(&current).UpdateColumn(column, ack)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return errActivationFenced
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return pending
}

func (c *Coordinator) collectHold(ctx context.Context, row journalRequest, lease int64, set receipts, area string, d deliveryRecovery) (deliveryAnswer, error) {
	// Ask only this owner's writers, and only what they support. Its peer may
	// be unreachable, and a store read would be refused while a send is
	// unsettled or right after another read. The owner checks its guard, its
	// binding and its placement in the transaction that applies the hold.
	v := c.capable(ctx, row.TenantId, area)
	if !v.Capable(row.TenantId, area) {
		return deliveryAnswer{}, errOwnersNeeded
	}
	proof := row.proof(d.CensusHash)
	target, err := c.resolveOwner(ctx, v, proof, area)
	if err != nil {
		return deliveryAnswer{}, err
	}
	floors := cj.ErasureFloors{Device: d.DeviceFloor, Command: d.CommandFloor}
	var payload []byte
	err = c.withHoldPlacement(ctx, row, lease, func(tx *gorm.DB, p ControlAdmissionPolicyRevision, now time.Time, place activationPlace) error {
		if !row.onPolicy(p) {
			return errActivationFenced
		}
		var err error
		payload, err = c.continuityPayload(tx, place, proof, &floors, now, cj.Continuity.Encode)
		return err
	})
	if err != nil {
		return deliveryAnswer{}, err
	}
	statement, err := c.keys.Sign(ctx, cj.PurposeContinuity, payload)
	if err != nil {
		return deliveryAnswer{}, err
	}
	op := cj.DeliveryOperation{Held: set[storeProof(area, cj.ReceiptStaged)].ActivationBinding,
		Boot: target.Boot, Continuity: statement}
	a, err := c.sendDelivery(ctx, op)
	if err != nil {
		return deliveryAnswer{}, err
	}
	fresh := c.capable(ctx, row.TenantId, area)
	if !fresh.Capable(row.TenantId, area) || !fresh.SameInventory(v, area) {
		return deliveryAnswer{}, errActivationFenced
	}
	live, err := c.resolveOwner(ctx, fresh, proof, area)
	if err != nil || live.Boot != op.Boot {
		return deliveryAnswer{}, errActivationFenced
	}
	db := c.store.sys(ctx)
	now, err := rdb.WallNow(db, time.Now)
	if err != nil {
		return deliveryAnswer{}, err
	}
	_, err = a.op.VerifyAnswer(a.request, a.answer, c.keys.CollectorKeys(db), now)
	return a, err
}
