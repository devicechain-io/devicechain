// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	h "github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type DispatchStore struct {
	API       *Api
	Authority DispatchAuthority
	Primary   DispatchPrimary
}

var _ h.Gate = (*DispatchStore)(nil)
var _ h.Reservations = (*DispatchStore)(nil)

type dispatchGate struct {
	TenantId                                       string `gorm:"primaryKey"`
	Incarnation                                    uint
	PlacementGroup                                 int32
	PlacementEpoch, DMErasureEpoch, CDErasureEpoch int64
	Epoch, Revision, Sequence                      int64
	State                                          h.GateState
	IntentID                                       string
	OperationSequence                              int64
	Generation, CoverageEpoch                      int64
	DecisionHash                                   []byte
}

func (dispatchGate) TableName() string { return "command_dispatch_gates" }
func (dispatchGate) AuditExempt() bool { return true }

type dispatchReservation struct {
	TenantId                    string `gorm:"primaryKey"`
	Incarnation                 uint   `gorm:"primaryKey;autoIncrement:false"`
	RequestID                   string `gorm:"primaryKey"`
	ReservationID, WinningNonce string
	Sequence                    int64
	CommandID                   uint
	Device                      string
	Attempt                     h.Attempt `gorm:"serializer:json;type:text"`
	Original                    Command   `gorm:"serializer:json;type:text"`
	State                       h.AttemptState
	StartBefore                 time.Time
	SendHash                    []byte
	// Rejected marks a NOT_SENT the receiving server refused. The command
	// stays SENT for its failure answer and is never queued again.
	Rejected bool
}

func (dispatchReservation) TableName() string { return "command_dispatch_reservations" }
func (dispatchReservation) AuditExempt() bool { return true }

type handoffReceipt struct {
	TenantId    string `gorm:"primaryKey"`
	Incarnation uint   `gorm:"primaryKey;autoIncrement:false"`
	RequestID   string `gorm:"primaryKey"`
	Phase       string `gorm:"primaryKey"`
	Sequence    int64
	Producer    h.Producer `gorm:"serializer:json;type:text"`
	Envelope    string
	Digest      []byte
}

func (handoffReceipt) TableName() string { return "control_handoff_receipts" }
func (handoffReceipt) AuditExempt() bool { return true }

func (g dispatchGate) binding(request string) h.Binding {
	return h.Binding{Activation: control.PolicyStamp{Tenant: g.TenantId, Epoch: g.Epoch, Revision: g.Revision},
		Incarnation: g.Incarnation, PlacementGroup: g.PlacementGroup, PlacementEpoch: g.PlacementEpoch,
		DMErasureEpoch: g.DMErasureEpoch, CDErasureEpoch: g.CDErasureEpoch, GateSequence: g.Sequence, RequestID: request}
}

// sameIntent, sameDecision and sameAttempt compare instants, not the clock reading or zone
// pointer a caller's copy happens to carry.
func sameIntent(a, b h.Intent) bool {
	a.LeaseUntil, b.LeaseUntil = a.LeaseUntil.UTC(), b.LeaseUntil.UTC()
	return a == b
}

func sameDecision(a, b h.Decision) bool {
	same := sameIntent(a.Intent, b.Intent)
	a.Intent, b.Intent = h.Intent{}, h.Intent{}
	return same && a == b
}

func sameAttempt(a, b h.Attempt) bool {
	for _, x := range []*h.Attempt{&a, &b} {
		for _, at := range []*time.Time{&x.CreatedAt, &x.StartBefore, &x.Admission.ObservedAt, &x.Admission.ValidUntil} {
			*at = at.UTC()
		}
	}
	return a == b
}

func requestAt(tx *gorm.DB, b h.Binding) *gorm.DB {
	return tx.Where("tenant_id = ? AND incarnation = ? AND request_id = ?", b.Activation.Tenant, b.Incarnation, b.RequestID)
}

func receiptAt(tx *gorm.DB, b h.Binding, phase string) (handoffReceipt, error) {
	var r handoffReceipt
	err := requestAt(tx, b).Where("sequence = ? AND phase = ?", b.GateSequence, phase).Take(&r).Error
	if err == nil && len(r.Digest) != len(h.Digest{}) {
		err = errControlDeferred
	}
	return r, err
}

func saveReceipt(tx *gorm.DB, b h.Binding, phase string, p h.Producer, env any, d h.Digest) error {
	data, err := json.Marshal(env)
	if err != nil || d == (h.Digest{}) || p.BootID == "" {
		return errors.Join(errControlDeferred, err)
	}
	return tx.Create(&handoffReceipt{TenantId: b.Activation.Tenant, Incarnation: b.Incarnation, RequestID: b.RequestID, Sequence: b.GateSequence, Phase: phase, Producer: p, Envelope: string(data), Digest: d[:]}).Error
}

// lockGate is the serialization point even for status recovery after a
// cancellation. A late settlement still names the original sequence.
func (s *DispatchStore) lockGate(tx *gorm.DB, b h.Binding) (dispatchGate, error) {
	var g dispatchGate
	// The owner operation takes this tenant's activation lock exclusively
	// before it reads the gate. Take it shared first, as the dispatch guard
	// does, so a reservation and an activation step cannot deadlock.
	if tx.Dialector.Name() == "postgres" {
		if err := tx.Exec("SELECT pg_advisory_xact_lock_shared(hashtextextended(?, 20270405000106))", b.Activation.Tenant).Error; err != nil {
			return g, errors.Join(errControlDeferred, err)
		}
	}
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("tenant_id = ?", b.Activation.Tenant).Take(&g).Error
	if err != nil {
		return g, errors.Join(errControlDeferred, err)
	}
	want := g.binding(b.RequestID)
	if b.GateSequence > g.Sequence {
		return g, errControlDeferred
	}
	want.GateSequence = b.GateSequence
	if b != want {
		return g, errControlDeferred
	}
	active, err := s.API.readCommandActivation(tx, false)
	if err != nil || !active.Verified || active.PolicyStamp != b.Activation {
		return g, errors.Join(errControlDeferred, err)
	}
	var owner commandIdentity
	if err := tx.Where("tenant_id = ?", g.TenantId).Take(&owner).Error; err != nil || owner.Incarnation != b.Incarnation ||
		owner.PlacementGroup != b.PlacementGroup || owner.PlacementEpoch != b.PlacementEpoch || owner.ErasureEpoch == nil || *owner.ErasureEpoch != b.CDErasureEpoch {
		return g, errors.Join(errControlDeferred, err)
	}
	return g, nil
}

func (s *DispatchStore) locked(ctx context.Context, b h.Binding, fn func(*gorm.DB, dispatchGate) error) error {
	if err := s.addressed(ctx, b); err != nil {
		return err
	}
	db := s.API.RDB.DB(ctx)
	return db.Transaction(func(tx *gorm.DB) error {
		g, err := s.lockGate(tx, b)
		if err != nil {
			return err
		}
		return fn(tx, g)
	}, s.API.activationTx(db)...)
}

func unresolved(tx *gorm.DB, tenant string) *gorm.DB {
	return unresolvedStates(tx.Model(&dispatchReservation{}).Where("tenant_id = ?", tenant))
}

func unresolvedStates(tx *gorm.DB) *gorm.DB {
	return tx.Where("state IN ?", []h.AttemptState{h.Reserved, h.InFlight, h.Unknown})
}

// Receipt phases that say an attempt ended with its delivery unknown.
var endedPhases = []string{string(h.HolderStopped), string(h.OperatorAssumed)}

// outstandingCommand matches a command that its current attempt still governs:
// unresolved sends, refusals awaiting an answer and spent, uncertain sends
// must all be excluded from requeue and nonce rotation.
func outstandingCommand(tx *gorm.DB) *gorm.DB {
	stopped := tx.Model(&handoffReceipt{}).Select("1").Where("phase IN ?", endedPhases).
		Where("tenant_id = command_dispatch_reservations.tenant_id AND incarnation = command_dispatch_reservations.incarnation").
		Where("request_id = command_dispatch_reservations.request_id")
	return tx.Model(&dispatchReservation{}).Select("1").
		Where("tenant_id = commands.tenant_id AND command_id = commands.id").
		Where("state IN ? OR winning_nonce = commands.dispatch_nonce AND (rejected OR state = ? AND EXISTS (?))",
			[]h.AttemptState{h.Reserved, h.InFlight, h.Unknown}, h.HandedOff, stopped)
}

func storedAttempt(tx *gorm.DB, b h.Binding) (dispatchReservation, error) {
	var r dispatchReservation
	if err := requestAt(tx, b).Take(&r).Error; err != nil || r.Attempt.Request.Binding != b {
		return r, errors.Join(errControlDeferred, err)
	}
	return r, nil
}

func dispatchIdle(tx *gorm.DB, tenant string) (bool, error) {
	var n int64
	if err := unresolved(tx, tenant).Count(&n).Error; err != nil || n != 0 {
		return false, err
	}
	err := tx.Model(&dispatchGate{}).Where("tenant_id = ? AND state <> ?", tenant, h.GateOpen).Count(&n).Error
	return n == 0 && err == nil, err
}

func changeGate(tx *gorm.DB, g dispatchGate, values map[string]any) error {
	result := tx.Model(&dispatchGate{}).Where("tenant_id = ? AND sequence = ? AND state = ?", g.TenantId, g.Sequence, g.State).Updates(values)
	if result.Error != nil || result.RowsAffected != 1 {
		return errors.Join(errControlDeferred, result.Error)
	}
	return nil
}

// Seal commits closure independently of signing. If the signer or process
// fails, retrying the identical seal resumes from SEALED or DRAINED.
func (s *DispatchStore) Seal(ctx context.Context, in h.Envelope[h.Intent]) (h.Envelope[h.Drained], error) {
	var out h.Envelope[h.Drained]
	i := in.Body
	b := i.Binding
	if i.OperationSequence <= 0 || i.RequestHash == (h.Digest{}) || i.ActorHash == (h.Digest{}) || i.ScopeHash == (h.Digest{}) {
		return out, errControlDeferred
	}
	var hash h.Digest
	var pending []dispatchReservation
	err := s.locked(ctx, b, func(tx *gorm.DB, g dispatchGate) error {
		if g.Sequence != b.GateSequence {
			return errControlDeferred
		}
		var err error
		if hash, err = s.verify(tx, h.OpSeal, string(h.OpSeal), in,
			DispatchExpected{Workload: workloadDeviceManagement, Binding: g.binding(b.RequestID)}); err != nil {
			return err
		}
		switch g.State {
		case h.GateOpen:
			if i.OperationSequence <= g.OperationSequence {
				return errControlDeferred
			}
			if err := saveReceipt(tx, b, string(h.OpSeal), in.Certificate.Producer, in, hash); err != nil {
				return err
			}
			if err := changeGate(tx, g, map[string]any{"state": h.GateSealed, "intent_id": b.RequestID, "operation_sequence": i.OperationSequence}); err != nil {
				return err
			}
			g.State = h.GateSealed
		case h.GateSealed, h.GateDrained:
			r, err := receiptAt(tx, b, string(h.OpSeal))
			if err != nil || g.IntentID != b.RequestID || h.Digest(r.Digest) != hash {
				return errors.Join(errControlDeferred, err)
			}
		default:
			return errControlDeferred
		}
		if g.State == h.GateDrained {
			return nil
		}
		if err := s.revokeReserved(tx, g, false); err != nil {
			return err
		}
		if err := unresolved(tx, g.TenantId).Order("sequence, request_id").Find(&pending).Error; err != nil {
			return err
		}
		if len(pending) != h.DrainOutstanding {
			return nil
		}
		return changeGate(tx, g, map[string]any{"state": h.GateDrained})
	})
	if err != nil {
		return out, err
	}
	if len(pending) != h.DrainOutstanding {
		held := &DrainPending{}
		for _, r := range pending {
			held.Attempts = append(held.Attempts, r.Attempt.Request.Binding)
		}
		return out, held
	}
	err = s.locked(ctx, b, func(tx *gorm.DB, g dispatchGate) error {
		if g.State != h.GateDrained || g.IntentID != b.RequestID || g.Sequence != b.GateSequence {
			return errControlDeferred
		}
		r, err := receiptAt(tx, b, string(h.OpDrained))
		if err == nil {
			return json.Unmarshal([]byte(r.Envelope), &out)
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		out.Body = h.Drained{Intent: i, SealHash: hash, State: g.State}
		d, err := s.Authority.Sign(ctx, b, h.OpDrained, in.Certificate.Producer, &out)
		if err != nil {
			return err
		}
		return saveReceipt(tx, b, string(h.OpDrained), out.Certificate.Producer, out, d)
	})
	if err != nil {
		return h.Envelope[h.Drained]{}, err
	}
	return out, nil
}

// decisionReplay reports whether a decision is already stored for this intent,
// and the receipt phase its verification must name. DM may sign the same body
// again after the stored envelope expired. That envelope is a new one, so it
// names no receipt and needs its own window. Any other body is refused.
func decisionReplay(tx *gorm.DB, in h.Envelope[h.Decision]) (bool, string, error) {
	phase := string(h.OpDecision)
	r, err := receiptAt(tx, in.Body.Intent.Binding, phase)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, phase, nil
	}
	var prior h.Envelope[h.Decision]
	if err != nil || json.Unmarshal([]byte(r.Envelope), &prior) != nil || !sameDecision(prior.Body, in.Body) {
		return false, "", errors.Join(errControlDeferred, err)
	}
	if prior.Signature != in.Signature || prior.Certificate.Producer != in.Certificate.Producer ||
		!prior.IssuedAt.Equal(in.IssuedAt) || !prior.ValidUntil.Equal(in.ValidUntil) {
		phase = ""
	}
	return true, phase, nil
}

func (s *DispatchStore) Reopen(ctx context.Context, in h.Envelope[h.Decision]) error {
	d := in.Body
	b := d.Intent.Binding
	return s.locked(ctx, b, func(tx *gorm.DB, g dispatchGate) error {
		seal, err := receiptAt(tx, b, string(h.OpSeal))
		// A seal lost on its way left nothing here, yet DM keeps its cancellation outstanding until it
		// is acknowledged. Its own signed word is then enough: it only moves an open gate one sequence
		// on, which also refuses that seal should it still arrive.
		unsealed := errors.Is(err, gorm.ErrRecordNotFound) && d.Kind == h.Cancelled
		intent, sealHash := h.Envelope[h.Intent]{Body: d.Intent}, d.SealHash
		if !unsealed {
			intent = h.Envelope[h.Intent]{}
			if err != nil || json.Unmarshal([]byte(seal.Envelope), &intent) != nil {
				return errors.Join(errControlDeferred, err)
			}
			sealHash = h.Digest(seal.Digest)
		}
		want := DispatchExpected{Workload: workloadDeviceManagement, Binding: intent.Body.Binding,
			Intent: intent.Body, SealHash: sealHash}
		drain, err := receiptAt(tx, b, string(h.OpDrained))
		if err == nil {
			want.DrainedHash = h.Digest(drain.Digest)
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		stored, phase, err := decisionReplay(tx, in)
		if err != nil {
			return err
		}
		hash, err := s.verify(tx, h.OpDecision, phase, in, want)
		if err != nil || stored {
			return err // The stored decision has already moved the gate.
		}
		if g.Sequence != b.GateSequence {
			return errControlDeferred
		}
		if unsealed && g.State != h.GateOpen || !unsealed && g.IntentID != b.RequestID ||
			want.SealHash != d.SealHash || !sameIntent(intent.Body, d.Intent) {
			return errControlDeferred
		}
		switch d.Kind {
		case h.Committed:
			// Every commit bumps DM's claim head, so the new floor must move
			// past the one installed by the previous decision. Evidence
			// observed before it can then never satisfy the gate. A claim
			// change moves the generation, a membership change only the
			// coverage epoch. DM enforces the claim token of a placement.
			if g.State != h.CommitRequires || want.DrainedHash == (h.Digest{}) || d.DrainedHash != want.DrainedHash ||
				!d.Advances(g.Generation, g.CoverageEpoch) {
				return errControlDeferred
			}
			g.Generation, g.CoverageEpoch = d.Generation, d.CoverageEpoch
		case h.Cancelled:
			if !unsealed && g.State != h.GateSealed && g.State != h.GateDrained || d.ClaimToken != "" || d.Generation != 0 || d.CoverageEpoch != 0 {
				return errControlDeferred
			}
			// A cancellation names no drain or exactly the one CD signed.
			if d.DrainedHash != (h.Digest{}) && d.DrainedHash != want.DrainedHash {
				return errControlDeferred
			}
		default:
			return errControlDeferred
		}
		if err := saveReceipt(tx, b, string(h.OpDecision), in.Certificate.Producer, in, hash); err != nil {
			return err
		}
		if err := tx.Where("tenant_id = ?", g.TenantId).Delete(&commandControlVerdict{}).Error; err != nil {
			return err
		}
		if err := tx.Model(&commandControlFloor{}).Where("tenant_id = ?", g.TenantId).UpdateColumn("synced_at", nil).Error; err != nil {
			return err
		}
		return changeGate(tx, g, map[string]any{"state": h.GateOpen, "sequence": g.Sequence + 1, "intent_id": "", "generation": g.Generation, "coverage_epoch": g.CoverageEpoch, "decision_hash": hash[:]})
	})
}

// RecoverExpired releases only unbegun starts. Never infer non-transmission
// from the passage of time, an expired command, or a missing pod.
func (s *DispatchStore) RecoverExpired(ctx context.Context, b h.Binding) error {
	return s.locked(ctx, b, func(tx *gorm.DB, g dispatchGate) error { return s.revokeReserved(tx, g, true) })
}

func (s *DispatchStore) revokeReserved(tx *gorm.DB, g dispatchGate, expiredOnly bool) error {
	q := tx.Where("tenant_id = ? AND state = ?", g.TenantId, h.Reserved)
	if expiredOnly {
		now, err := rdb.WallNow(tx, time.Now)
		if err != nil {
			return err
		}
		q = q.Where("start_before <= ?", now)
	}
	var rows []dispatchReservation
	if err := q.Order("command_id").Find(&rows).Error; err != nil {
		return err
	}
	for _, r := range rows {
		if err := s.discharge(tx, r, h.NotSent, false); err != nil {
			return err
		}
	}
	return nil
}
