// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"reflect"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ActivationRound is what an owner pinned when it staged a route-bound
// activation. It keeps the exact manifest: every later step of the epoch is
// judged against these bytes and never against the ones a request brings.
type ActivationRound struct {
	TenantId    string `gorm:"primaryKey"`
	Incarnation uint
	Epoch       int64
	ProofRound  int64
	RequestID   string
	CensusHash  []byte
	Manifest    []byte
}

func (ActivationRound) TableName() string { return "control_activation_rounds" }
func (ActivationRound) AuditExempt() bool { return true }

type roundKey struct{}

// boundRound admits exactly one opened operation to the owner transaction.
type boundRound struct {
	operation [sha256.Size]byte
	action    ReceiptKind
	deadline  time.Time
	want      ActivationRound
	held      *RecoveryKey // the activation this owner must hold, for a recovery step
}

// Bound reports that this process opened o for the owner transaction, with
// AnswerRoute or with Answer, and that no field has changed since.
func (o OwnerOperation) Bound(ctx context.Context) bool {
	if r, ok := ctx.Value(roundKey{}).(boundRound); ok {
		data, err := o.Encode()
		return err == nil && r.operation == sha256.Sum256(data)
	}
	return o.Authenticated() && o.CheckContinuity(ctx)
}

// AnswerRoute serves a route-bound step. db reads this owner's own store.
//
// The owner cannot recompute the parts its peers proved, so the first STAGED
// takes them from the signed statement and CheckRound compares this owner's
// parts with its own records under the lock. From then on the stored round is
// the only source of the pin and the manifest, until user-management opens a
// later round of the same epoch and stages that. Instance, partition and
// generation always come from this process and its placement mirror.
func (p *OwnerProcess) AnswerRoute(ctx context.Context, raw []byte, mirror PlacementMirror, db func(context.Context) *gorm.DB,
	apply func(context.Context, OwnerOperation) (time.Time, error),
) ([]byte, error) {
	boot, issuer, _, err := p.endorsed(time.Now())
	if err != nil {
		return nil, err
	}
	live := func(string) (ed25519.PublicKey, error) { return issuer, nil }
	var q RouteOperation
	data, err := VerifyActivationEvidence(PurposeActivationBinding, raw, live)
	if err != nil || decodeOwner(data, &q) != nil {
		return nil, ErrOwnerProof
	}
	o := q.Operation
	ctx, err = p.OwnerContext(ctx, boot, mirror, o.Continuity, o.TenantId)
	if err != nil {
		return nil, err
	}
	var stored ActivationRound
	if err := db(ctx).Where("tenant_id = ?", o.TenantId).Limit(1).Find(&stored).Error; err != nil {
		return nil, err
	}
	manifest := stored.Manifest
	held := stored.Incarnation == o.Incarnation && stored.Epoch == o.Epoch
	if o.Action == ReceiptStaged && (!held || o.ProofRound > stored.ProofRound) {
		var s RouteContinuity
		if data, err = VerifyActivationEvidence(PurposeContinuity, o.Continuity, live); err != nil || decodeOwner(data, &s) != nil {
			return nil, ErrOwnerProof
		}
		manifest = s.Routes.Manifest
	} else if !held {
		return nil, ErrOwnerProof
	}
	m, err := DecodeRouteManifest(manifest)
	if err != nil || mirror == nil {
		return nil, ErrOwnerProof
	}
	table := mirror()
	if table.Validate() != nil {
		return nil, ErrStoreUnavailable
	}
	pin, hash := m.RoutePin, sha256.Sum256(manifest)
	pin.Instance, pin.VPartition = boot.Instance, table.VPartition(boot.Instance, o.TenantId)
	return p.AnswerRouteOperation(raw, pin, hash[:], func(q RouteOperation, s RouteContinuity) (time.Time, error) {
		data, err := q.Operation.Encode()
		if err != nil {
			return time.Time{}, err
		}
		check := ctx.Value(placementKey{}).(placementCheck)
		check.pin = &pin
		bound := context.WithValue(ctx, placementKey{}, check)
		round := boundRound{operation: sha256.Sum256(data), action: o.Action, deadline: o.Deadline, want: ActivationRound{
			o.TenantId, o.Incarnation, o.Epoch, o.ProofRound, o.RequestID, bytes.Clone(o.CensusHash), bytes.Clone(s.Routes.Manifest)}}
		if q.Version == recoveryVersion {
			key, err := recoveryKey(o.ActivationBinding)
			if err != nil {
				return time.Time{}, err
			}
			round.held = &key
		}
		return apply(context.WithValue(bound, roundKey{}, round), q.Operation)
	})
}

// StoredPlacement is where this store keeps a tenant's closures for the placement
// its activation pinned. The table's generation moves with every tenant that moves,
// so the live one says nothing about this tenant. A single database records 0.
func StoredPlacement(physical rdb.EvidencePlacement, pin uint64) rdb.EvidencePlacement {
	if physical.Generation != 0 {
		physical.Generation = pin
	}
	return physical
}

// CheckRound compares a route-bound step with the round this owner stored and
// with the closures it holds now. Call it under the owner lock, after the
// deadline and placement checks. unstaged says this owner does not hold the
// binding yet. STAGED then records the round in the transaction that creates
// the stage, and replaces it only with a later round of the epoch, which the
// caller must refuse once it has committed. own reads this owner's parts at the
// pinned placement generation: the live table may have advanced since admission.
//
// A recovery step finishes a committed round whose parts may be gone. It must
// still match the stored round, but this owner's open delivery hold on that
// activation takes the place of its parts: nothing is delivered under the hold,
// and only a completed return to SHADOW lifts it.
//
// A step without a route-bound request passes: a return to SHADOW, or an ABORT.
func CheckRound(ctx context.Context, tx *gorm.DB, area string, unstaged bool, own func() ([]RouteComponentEvidence, error)) error {
	r, ok := ctx.Value(roundKey{}).(boundRound)
	if !ok {
		return nil
	}
	var stored ActivationRound
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("tenant_id = ?", r.want.TenantId).Limit(1).Find(&stored).Error; err != nil {
		return err
	}
	record := r.action == ReceiptStaged && (unstaged ||
		stored.Incarnation == r.want.Incarnation && stored.Epoch == r.want.Epoch && stored.ProofRound < r.want.ProofRound)
	if !record && !reflect.DeepEqual(stored, r.want) {
		return ErrOwnerProof
	}
	if r.held != nil {
		var h DeliveryHold
		if err := tx.Where("tenant_id = ?", r.want.TenantId).Limit(1).Find(&h).Error; err != nil {
			return err
		}
		if h.ReturnedEpoch != nil || !r.held.matches(h.RecoveryKey) {
			return ErrOwnerProof
		}
	} else {
		m, err := DecodeRouteManifest(r.want.Manifest)
		if err != nil {
			return err
		}
		parts, err := own()
		if err != nil {
			return err
		}
		if m.Lost(area, parts, true) != nil {
			return ErrOwnerProof
		}
	}
	// The row lock and the evidence reads may have outlived the request.
	now, err := rdb.WallNow(tx, time.Now)
	if err != nil {
		return err
	}
	if !now.Before(r.deadline) {
		return ErrOwnerProof
	}
	if !record {
		return nil
	}
	return tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "tenant_id"}}, UpdateAll: true}).Create(&r.want).Error
}
