// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	errPermitIdentity       = errors.New("effect permit requires a verified tenant and device incarnation and a stable request identity")
	errPermitRequestChanged = errors.New("effect permit request differs from the recorded effect")
	errPermitPlacement      = errors.New("effect permit tenant placement is unknown or has changed")
	errPermitStorage        = errors.New("effect permit requires device-management PostgreSQL storage")
	errPermitOwner          = errors.New("effect permit owner or generation has changed")
	errPermitState          = errors.New("effect permit state does not allow this operation")
	errPermitEvidence       = errors.New("effect permit requires evidence for this operation")
	errPermitNotDelivered   = errors.New("effect permit handoff did not deliver")
)

type permitScope struct {
	Tenant      string
	Incarnation rdb.TenantIncarnation
	Placement   rdb.EvidencePlacement
}

type permitDevice struct {
	ID         uint // stable devices.id, even across a token change
	Token      string
	Generation int64 // zero is the first incarnation of the token
}

type permitRequest struct {
	Scope         permitScope
	Device        permitDevice
	EffectID      string
	RequestHash   [sha256.Size]byte // digest of the caller's canonical effect input
	Writer, Point string            // metadata from the first decision, outside request identity
}

type permitLease struct {
	Scope      permitScope
	Device     permitDevice
	EffectID   string
	Owner      string // the worker attempt, separate from the request identity
	Generation int64
}

type permitDecision string

const (
	permitGranted   permitDecision = "granted"
	permitContended permitDecision = "contended"
	permitReserved  permitDecision = "reserved"
	permitExposed   permitDecision = "exposed"
	permitReleased  permitDecision = "released"
)

type permitResult struct {
	EffectID string // receipt key within the tenant incarnation
	Decision permitDecision
	Replay   bool
	Lease    *permitLease // only a fresh reservation or recovery confers ownership
}

type permitContention struct{ EffectID string }

func (c *permitContention) Error() string { return "another effect owns the device permit" }

func (r permitResult) refusal() error {
	if r.Decision == permitContended {
		return &permitContention{EffectID: r.EffectID}
	}
	return nil
}

type permitEvidenceKind string

const (
	permitUnexposed      permitEvidenceKind = "unexposed"
	permitDeviceResult   permitEvidenceKind = "device_result"
	permitFencedDelivery permitEvidenceKind = "fenced_not_delivered"
)

type permitEvidence struct {
	Kind      permitEvidenceKind
	Lease     permitLease // identity carried by the evidence source, including the attempt generation
	Reference string
}

func (e permitEvidence) matches(lease permitLease) bool {
	return strings.TrimSpace(e.Reference) != "" && e.Lease.EffectID == lease.EffectID &&
		e.Lease.Owner == lease.Owner && e.Lease.Generation == lease.Generation && e.Lease.Device == lease.Device &&
		e.Lease.Scope.Tenant == lease.Scope.Tenant && e.Lease.Scope.Placement == lease.Scope.Placement &&
		e.Lease.Scope.Incarnation.Known && e.Lease.Scope.Incarnation.Epoch.Equal(lease.Scope.Incarnation.Epoch)
}

type permitHandoffState string

const (
	permitHandoffPending  permitHandoffState = "pending"
	permitHandoffStarted  permitHandoffState = "started"
	permitHandoffFinished permitHandoffState = "finished"
)

// effectPermit is tenant-scoped by the normal GORM callbacks and swept with the
// tenant. It has no FK to devices so withdrawal cannot erase possible exposure.
type effectPermit struct {
	TenantId         string    `gorm:"primaryKey"`
	TenantEpoch      time.Time `gorm:"primaryKey"`
	EffectID         string    `gorm:"primaryKey"`
	DeviceID         uint
	DeviceToken      string
	DeviceGeneration int64
	RequestHash      []byte
	Writer           string
	Point            string
	State            permitDecision
	Owner            string
	Generation       int64
	HandoffState     permitHandoffState
	HandoffRef       string
	EvidenceKind     permitEvidenceKind
	EvidenceRef      string
	CreatedAt        time.Time
}

func (effectPermit) AuditExempt() bool { return true }

// permitStore owns one short READ COMMITTED transaction per operation. The order
// is placement, tenant erasure fence, live device FOR SHARE (acquire, consume,
// recover), then permit receipt/index. The device lock pins its current token
// and incarnation while allowing two acquisitions to race on the permit index.
// Release only locks the receipt, so a withdrawn device can still be resolved.
// Keep this transaction outside attribute, control and device-token writers.
// Exclusion starts when the reservation commits. Delivery must go through
// handoff after consume commits. Exclusion ends when release commits.
type permitStore struct{ rdb *rdb.RdbManager }

func (s permitStore) transaction(ctx context.Context, scope permitScope, work func(*gorm.DB) error) error {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || core.IsSystemContext(ctx) || tenant != scope.Tenant || !scope.Incarnation.Known {
		return errPermitIdentity
	}
	if s.rdb == nil || s.rdb.Database == nil || s.rdb.Database.Dialector.Name() != "postgres" {
		return errPermitStorage
	}
	if !scope.Placement.Known || scope.Placement.Group < 0 || s.rdb.EvidencePlacementOf(ctx) != scope.Placement {
		return errPermitPlacement
	}
	ctx, seen := rdb.ObserveFreshTenantIncarnation(ctx)
	return s.rdb.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if err := rdb.CheckTenantFence(ctx, tx, tenant); err != nil {
			return err
		}
		if !seen.Known || !seen.Epoch.Equal(scope.Incarnation.Epoch) {
			return errPermitIdentity
		}
		if err := work(tx); err != nil {
			return err
		}
		if s.rdb.EvidencePlacementOf(ctx) != scope.Placement {
			return errPermitPlacement
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
}

func (s permitStore) acquire(ctx context.Context, req permitRequest, owner string) (permitResult, error) {
	if !req.valid() || !permitIdentifier(owner) {
		return permitResult{}, errPermitIdentity
	}
	var result permitResult
	if err := s.transaction(ctx, req.Scope, func(tx *gorm.DB) error {
		var err error
		result, err = acquirePermitOn(tx, req, owner)
		return err
	}); err != nil {
		return permitResult{}, err
	}
	return result, result.refusal()
}

func (req permitRequest) valid() bool {
	return req.Device.ID != 0 && permitIdentifier(req.Device.Token) && req.Device.Generation >= 0 &&
		permitIdentifier(req.EffectID) && permitIdentifier(req.Writer) && permitIdentifier(req.Point) &&
		req.RequestHash != [sha256.Size]byte{}
}

func permitIdentifier(s string) bool { return len(s) <= 128 && strings.TrimSpace(s) != "" }

// acquirePermitOn runs only inside transaction. The INSERT targets the exact
// partial unique index so an absent index fails closed. The independent receipt
// PK can still collide (the same effect raced on two different devices). A
// savepoint contains that violation before we read the committed receipt.
func acquirePermitOn(tx *gorm.DB, req permitRequest, owner string) (permitResult, error) {
	lookup := permitReceipt(tx, req.Scope, req.EffectID)
	var prior effectPermit
	found := lookup.Find(&prior)
	if found.Error != nil {
		return permitResult{}, found.Error
	}
	if found.RowsAffected != 0 {
		return replayPermit(req, prior)
	}
	if err := lockPermitDevice(tx, req.Scope, req.Device); err != nil {
		// A concurrent acquisition could have committed after our first read,
		// with a withdrawal or token change winning the race for the device lock.
		if errors.Is(err, gorm.ErrRecordNotFound) || errors.Is(err, errPermitIdentity) {
			result, replayErr := loadPermitReplay(tx, req)
			if !errors.Is(replayErr, gorm.ErrRecordNotFound) {
				return result, replayErr
			}
		}
		return permitResult{}, err
	}
	row := effectPermit{
		TenantId: req.Scope.Tenant, TenantEpoch: req.Scope.Incarnation.Epoch,
		EffectID: req.EffectID, DeviceID: req.Device.ID, DeviceToken: req.Device.Token, DeviceGeneration: req.Device.Generation,
		RequestHash: req.RequestHash[:], Writer: req.Writer, Point: req.Point,
		State: permitReserved, Owner: owner, Generation: 1,
	}
	conflict := clause.OnConflict{
		Columns: []clause.Column{{Name: "tenant_id"}, {Name: "tenant_epoch"}, {Name: "device_id"}},
		TargetWhere: clause.Where{Exprs: []clause.Expression{
			clause.Expr{SQL: "state IN ('reserved', 'exposed')"},
		}},
		DoNothing: true,
	}
	var inserted bool
	err := tx.Transaction(func(savepoint *gorm.DB) error {
		res := savepoint.Clauses(conflict).Create(&row)
		inserted = res.RowsAffected == 1
		return res.Error
	})
	if err != nil {
		var conflictErr *pgconn.PgError
		if !errors.As(err, &conflictErr) || !rdb.IsUniqueViolation(conflictErr) || conflictErr.ConstraintName != "effect_permits_pkey" {
			return permitResult{}, err
		}
		return loadPermitReplay(tx, req)
	}
	if inserted {
		lease := permitLease{Scope: req.Scope, Device: req.Device, EffectID: req.EffectID, Owner: owner, Generation: row.Generation}
		return permitResult{EffectID: req.EffectID, Decision: permitGranted, Lease: &lease}, nil
	}
	row.State, row.Owner, row.Generation = permitContended, "", 0
	res := tx.Clauses(clause.OnConflict{OnConstraint: "effect_permits_pkey", DoNothing: true}).Create(&row)
	if res.Error != nil {
		return permitResult{}, res.Error
	}
	if res.RowsAffected == 0 {
		return loadPermitReplay(tx, req)
	}
	return permitResult{EffectID: req.EffectID, Decision: permitContended}, nil
}

func loadPermitReplay(tx *gorm.DB, req permitRequest) (permitResult, error) {
	var row effectPermit
	if err := permitReceipt(tx, req.Scope, req.EffectID).Take(&row).Error; err != nil {
		return permitResult{}, err
	}
	return replayPermit(req, row)
}

func replayPermit(req permitRequest, row effectPermit) (permitResult, error) {
	if row.DeviceID != req.Device.ID || row.DeviceToken != req.Device.Token || row.DeviceGeneration != req.Device.Generation ||
		!bytes.Equal(row.RequestHash, req.RequestHash[:]) {
		return permitResult{}, errPermitRequestChanged
	}
	switch row.State {
	case permitContended:
		return permitResult{EffectID: row.EffectID, Decision: permitContended, Replay: true}, nil
	case permitReserved, permitExposed, permitReleased:
		return permitResult{EffectID: row.EffectID, Decision: permitGranted, Replay: true}, nil
	default:
		return permitResult{}, errPermitState
	}
}

func permitReceipt(tx *gorm.DB, scope permitScope, effectID string) *gorm.DB {
	return tx.Model(&effectPermit{}).Where("tenant_id = ? AND tenant_epoch = ? AND effect_id = ?",
		scope.Tenant, scope.Incarnation.Epoch, effectID)
}

func lockPermitDevice(tx *gorm.DB, scope permitScope, device permitDevice) error {
	var current Device
	if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).Select("id", "token").
		Where("tenant_id = ? AND id = ?", scope.Tenant, device.ID).Take(&current).Error; err != nil {
		return fmt.Errorf("verifying permit device: %w", err)
	}
	if current.Token != device.Token {
		return errPermitIdentity
	}
	var incarnation DeviceTokenIncarnation
	res := tokenTombstone(tx, scope.Tenant, device.Token).Find(&incarnation)
	if res.Error != nil {
		return res.Error
	}
	// Pre-incarnation devices have no row. A live row still holding the token
	// establishes generation zero in that case, as in deviceTokenGeneration.
	if incarnation.Generation != device.Generation || (res.RowsAffected != 0 &&
		(incarnation.DeviceId == nil || *incarnation.DeviceId != device.ID ||
			(incarnation.Generation != 0 && incarnation.OpenedAt == nil))) {
		return errPermitIdentity
	}
	return nil
}

// Consume commits the point of possible exposure before any external handoff.
// Even if the caller crashes immediately afterwards, the device is blocked.
func (s permitStore) consume(ctx context.Context, lease permitLease) error {
	return s.change(ctx, lease, true, func(row effectPermit) (map[string]any, error) {
		if row.State != permitReserved {
			return nil, errPermitState
		}
		return map[string]any{"state": permitExposed, "handoff_state": permitHandoffPending}, nil
	})
}

// permitFinishTimeout bounds recording a finished handoff after deliver returns.
const permitFinishTimeout = 5 * time.Second

// handoff commits an exclusive claim before calling deliver. Deliver must do
// the handoff synchronously and return only when it can no longer initiate a
// send. Deliver may wrap errPermitNotDelivered only when it can verify that
// nothing was sent or queued and no later send is possible. Cancellation or an
// ambiguous transport failure alone is insufficient. A crash or failed finish
// leaves the claim blocking, even across restart.
//
// The claim mints an attempt reference that deliver must send with the effect.
// Only a device result echoing that reference can release a finished handoff,
// so a delayed result from an earlier attempt cannot release a later one even
// if the adapter attributes it to the later lease.
func (s permitStore) handoff(ctx context.Context, lease permitLease, deliver func(ctx context.Context, attempt string) error) error {
	if deliver == nil {
		return errPermitState
	}
	attempt, err := newPermitAttempt()
	if err != nil {
		return err
	}
	if err := s.change(ctx, lease, true, func(row effectPermit) (map[string]any, error) {
		if row.State != permitExposed || row.HandoffState != permitHandoffPending {
			return nil, errPermitState
		}
		return map[string]any{"handoff_state": permitHandoffStarted, "handoff_ref": attempt}, nil
	}); err != nil {
		return err
	}
	deliveryErr := deliver(ctx, attempt)
	// The finish is recorded even when the caller's context ended during deliver:
	// deliver has returned, so it can no longer send, and leaving the claim
	// started would block the device with nothing able to release it.
	finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), permitFinishTimeout)
	defer cancel()
	finishErr := s.change(finishCtx, lease, false, func(row effectPermit) (map[string]any, error) {
		if row.State != permitExposed || row.HandoffState != permitHandoffStarted || row.HandoffRef != attempt {
			return nil, errPermitState
		}
		if errors.Is(deliveryErr, errPermitNotDelivered) {
			return map[string]any{"handoff_state": permitHandoffFinished, "state": permitReleased,
				"evidence_kind": permitFencedDelivery, "evidence_ref": attempt}, nil
		}
		return map[string]any{"handoff_state": permitHandoffFinished}, nil
	})
	return errors.Join(deliveryErr, finishErr)
}

// Recover transfers a reservation that is proven unexposed. The durable state
// rules out a committed consume and rotating the generation fences the old
// worker before the new one can consume. Evidence names the abandoned attempt.
func (s permitStore) recover(ctx context.Context, lease permitLease, owner string, evidence permitEvidence) (permitLease, error) {
	if !permitIdentifier(owner) || evidence.Kind != permitUnexposed || !evidence.matches(lease) {
		return permitLease{}, errPermitEvidence
	}
	err := s.change(ctx, lease, true, func(row effectPermit) (map[string]any, error) {
		if row.State != permitReserved {
			return nil, errPermitState
		}
		return map[string]any{"owner": owner, "generation": row.Generation + 1,
			"evidence_kind": evidence.Kind, "evidence_ref": evidence.Reference}, nil
	})
	if err != nil {
		return permitLease{}, err
	}
	lease.Owner, lease.Generation = owner, lease.Generation+1
	return lease, nil
}

// Release closes the reservation and preserves its original decision for replay.
// The receipt lock serializes release with the handoff claim. Release can fence
// a pending handoff locally. A finished handoff requires a conclusive device
// result from the delivery adapter, carrying the identity from that result.
func (s permitStore) release(ctx context.Context, lease permitLease, evidence permitEvidence) error {
	return s.change(ctx, lease, false, func(row effectPermit) (map[string]any, error) {
		if !evidence.matches(lease) {
			return nil, errPermitEvidence
		}
		if !permitCanRelease(row, evidence.Kind) {
			return nil, errPermitState
		}
		if evidence.Kind == permitDeviceResult && (row.HandoffRef == "" || evidence.Reference != row.HandoffRef) {
			return nil, errPermitEvidence
		}
		return map[string]any{"state": permitReleased, "evidence_kind": evidence.Kind, "evidence_ref": evidence.Reference}, nil
	})
}

// newPermitAttempt returns a reference that names one handoff attempt.
func newPermitAttempt() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "attempt-" + hex.EncodeToString(b[:]), nil
}

func permitCanRelease(row effectPermit, evidence permitEvidenceKind) bool {
	return (row.State == permitReserved && evidence == permitUnexposed) ||
		(row.State == permitExposed && row.HandoffState == permitHandoffPending && evidence == permitFencedDelivery) ||
		(row.State == permitExposed && row.HandoffState == permitHandoffFinished && evidence == permitDeviceResult)
}

func (s permitStore) change(ctx context.Context, lease permitLease, live bool, change func(effectPermit) (map[string]any, error)) error {
	if lease.Device.ID == 0 || !permitIdentifier(lease.Device.Token) || !permitIdentifier(lease.EffectID) ||
		!permitIdentifier(lease.Owner) || lease.Generation <= 0 {
		return errPermitIdentity
	}
	return s.transaction(ctx, lease.Scope, func(tx *gorm.DB) error {
		if live {
			if err := lockPermitDevice(tx, lease.Scope, lease.Device); err != nil {
				return err
			}
		}
		var row effectPermit
		if err := permitReceipt(tx, lease.Scope, lease.EffectID).Clauses(clause.Locking{Strength: "UPDATE"}).Take(&row).Error; err != nil {
			return err
		}
		if !row.ownedBy(lease) {
			return errPermitOwner
		}
		updates, err := change(row)
		if err != nil {
			return err
		}
		res := permitReceipt(tx, lease.Scope, lease.EffectID).UpdateColumns(updates)
		if res.Error == nil && res.RowsAffected != 1 {
			return errPermitOwner
		}
		return res.Error
	})
}

func (row effectPermit) ownedBy(lease permitLease) bool {
	return row.Owner == lease.Owner && row.Generation == lease.Generation && row.DeviceID == lease.Device.ID &&
		row.DeviceToken == lease.Device.Token && row.DeviceGeneration == lease.Device.Generation
}
