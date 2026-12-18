// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	h "github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// DispatchAuthority is the local slice 4A boundary. Verify checks the signed
// typed envelope, UM certificate, current lifecycle, audience, workload, site
// and command:claim where applicable. Sign fills only the envelope metadata.
// Both return the canonical signed digest. None of them may perform RPC under
// the gate lock.
// prior is the digest of the stored receipt this envelope would occupy, or
// zero if there is none. An authentic envelope with that digest is an exact
// replay and stays valid after its window: a drain can outlast the seal's, and
// an outbox retries a stored settlement. Only a fresh envelope needs its window.
// ProveSettlement must exclude further sender capability for terminal reports
// and require independent reconciliation after UNKNOWN or loss of the holder.
type DispatchAuthority interface {
	Verify(ctx context.Context, op h.Operation, envelope any, prior h.Digest) (h.Digest, error)
	Sign(context.Context, h.Operation, h.Producer, any) (h.Digest, error)
	ProveSettlement(context.Context, h.Envelope[h.Settlement], h.AttemptState) error
}

type DispatchStore struct {
	API       *Api
	Authority DispatchAuthority
	Primary   DispatchPrimary
}

var _ h.Gate = (*DispatchStore)(nil)
var _ h.Reservations = (*DispatchStore)(nil)

var ErrDrainPending = errors.New("dispatch gate sealed with outstanding handoffs")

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

// verify names the receipt phase whose exact replay may be answered, or none.
// The digest is compared again with the receipt under the gate lock.
func (s *DispatchStore) verify(ctx context.Context, b h.Binding, op h.Operation, phase string, envelope any) (h.Digest, error) {
	tenant, ok := core.TenantFromContext(ctx)
	id, err := uuid.Parse(b.RequestID)
	if s == nil || s.API == nil || s.Authority == nil || !s.API.checksControl() || !ok || tenant == "" || tenant != b.Activation.Tenant || core.IsSystemContext(ctx) ||
		err != nil || id == uuid.Nil || id.String() != b.RequestID || b.Incarnation == 0 || b.GateSequence <= 0 || b.DMErasureEpoch < 0 || b.CDErasureEpoch < 0 {
		return h.Digest{}, errControlDeferred
	}
	var prior h.Digest
	if phase != "" {
		r, err := receiptAt(s.API.RDB.DB(ctx), b, phase)
		if err == nil {
			prior = h.Digest(r.Digest)
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return h.Digest{}, errors.Join(errControlDeferred, err)
		}
	}
	d, err := s.Authority.Verify(ctx, op, envelope, prior)
	if err != nil || d == (h.Digest{}) {
		return h.Digest{}, errors.Join(errControlDeferred, err)
	}
	return d, nil
}

// sameIntent and sameAttempt compare instants, not the clock reading or zone
// pointer a caller's copy happens to carry.
func sameIntent(a, b h.Intent) bool {
	a.LeaseUntil, b.LeaseUntil = a.LeaseUntil.UTC(), b.LeaseUntil.UTC()
	return a == b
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
	active, err := s.API.commandActivation(tx)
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
	return s.API.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		g, err := s.lockGate(tx, b)
		if err != nil {
			return err
		}
		return fn(tx, g)
	})
}

func unresolved(tx *gorm.DB, tenant string) *gorm.DB {
	return tx.Model(&dispatchReservation{}).Where("tenant_id = ? AND state IN ?", tenant, []h.AttemptState{h.Reserved, h.InFlight, h.Unknown})
}

func outstandingCommand(tx *gorm.DB) *gorm.DB {
	return tx.Model(&dispatchReservation{}).Select("1").
		Where("tenant_id = commands.tenant_id AND command_id = commands.id AND state IN ?", []h.AttemptState{h.Reserved, h.InFlight, h.Unknown})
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
	hash, err := s.verify(ctx, b, h.OpSeal, string(h.OpSeal), in)
	if err != nil || i.OperationSequence <= 0 || i.RequestHash == (h.Digest{}) || i.ActorHash == (h.Digest{}) || i.ScopeHash == (h.Digest{}) {
		return out, errors.Join(errControlDeferred, err)
	}
	pending := false
	err = s.locked(ctx, b, func(tx *gorm.DB, g dispatchGate) error {
		if g.Sequence != b.GateSequence {
			return errControlDeferred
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
		var n int64
		if err := unresolved(tx, g.TenantId).Count(&n).Error; err != nil {
			return err
		}
		pending = n != h.DrainOutstanding
		if pending {
			return nil
		}
		return changeGate(tx, g, map[string]any{"state": h.GateDrained})
	})
	if err != nil {
		return out, err
	}
	if pending {
		return out, ErrDrainPending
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
		d, err := s.Authority.Sign(ctx, h.OpDrained, in.Certificate.Producer, &out)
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

func (s *DispatchStore) Reopen(ctx context.Context, in h.Envelope[h.Decision]) error {
	d := in.Body
	b := d.Intent.Binding
	hash, err := s.verify(ctx, b, h.OpDecision, string(h.OpDecision), in)
	if err != nil {
		return err
	}
	return s.locked(ctx, b, func(tx *gorm.DB, g dispatchGate) error {
		if g.Sequence != b.GateSequence {
			r, err := receiptAt(tx, b, string(h.OpDecision))
			if err == nil && h.Digest(r.Digest) == hash {
				return nil
			}
			return errors.Join(errControlDeferred, err)
		}
		seal, err := receiptAt(tx, b, string(h.OpSeal))
		var intent h.Envelope[h.Intent]
		if err != nil || g.IntentID != b.RequestID || h.Digest(seal.Digest) != d.SealHash ||
			json.Unmarshal([]byte(seal.Envelope), &intent) != nil || !sameIntent(intent.Body, d.Intent) {
			return errors.Join(errControlDeferred, err)
		}
		switch d.Kind {
		case h.Committed:
			drain, err := receiptAt(tx, b, string(h.OpDrained))
			// Every commit bumps DM's claim head, so the new floor must move
			// past the one installed by the previous decision. Evidence
			// observed before it can then never satisfy the gate. A claim
			// change moves the generation, a membership change only the
			// coverage epoch. Only a placement has a claim token, and the
			// intent does not say which this is, so CD cannot require one.
			if err != nil || g.State != h.CommitRequires || d.DrainedHash != h.Digest(drain.Digest) ||
				d.Generation < g.Generation || d.CoverageEpoch < g.CoverageEpoch ||
				d.Generation == g.Generation && d.CoverageEpoch == g.CoverageEpoch {
				return errors.Join(errControlDeferred, err)
			}
			g.Generation, g.CoverageEpoch = d.Generation, d.CoverageEpoch
		case h.Cancelled:
			if g.State != h.GateSealed && g.State != h.GateDrained || d.ClaimToken != "" || d.Generation != 0 || d.CoverageEpoch != 0 {
				return errControlDeferred
			}
			// A cancellation names no drain or exactly the one CD signed.
			if d.DrainedHash != (h.Digest{}) {
				drain, err := receiptAt(tx, b, string(h.OpDrained))
				if err != nil || d.DrainedHash != h.Digest(drain.Digest) {
					return errors.Join(errControlDeferred, err)
				}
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
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant != b.Activation.Tenant || core.IsSystemContext(ctx) || s.API == nil || !s.API.checksControl() {
		return errControlDeferred
	}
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
		if err := transitionAttempt(tx, r, h.NotSent, nil); err != nil {
			return err
		}
		if err := s.repairCancelled(tx, r); err != nil {
			return err
		}
	}
	return nil
}
