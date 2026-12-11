// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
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
	Reference string
}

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
// Exclusion starts when the reservation commits. No caller may hand off an
// effect until a fresh consume has committed. Exclusion ends when release
// commits, with evidence appropriate to the recorded exposure state.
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
	ctx, seen := rdb.ObserveTenantIncarnation(ctx)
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
		if !errors.As(err, &conflictErr) || conflictErr.Code != "23505" || conflictErr.ConstraintName != "effect_permits_pkey" {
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
		return map[string]any{"state": permitExposed}, nil
	})
}

// Recover transfers a reservation that is proven unexposed. The durable state
// rules out a committed consume and rotating the generation fences the old
// worker before the new one can consume. Evidence names the abandoned attempt.
func (s permitStore) recover(ctx context.Context, lease permitLease, owner string, evidence permitEvidence) (permitLease, error) {
	if !permitIdentifier(owner) || evidence.Kind != permitUnexposed || strings.TrimSpace(evidence.Reference) == "" {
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
// After consume, only a conclusive device result or proof that no delivery can
// still occur may close it. Callers will supply verifiable references when wired.
// A transport claim, send acknowledgement, timeout or age is insufficient.
func (s permitStore) release(ctx context.Context, lease permitLease, evidence permitEvidence) error {
	if strings.TrimSpace(evidence.Reference) == "" {
		return errPermitEvidence
	}
	return s.change(ctx, lease, false, func(row effectPermit) (map[string]any, error) {
		if !permitCanRelease(row.State, evidence.Kind) {
			return nil, errPermitState
		}
		return map[string]any{"state": permitReleased, "evidence_kind": evidence.Kind, "evidence_ref": evidence.Reference}, nil
	})
}

func permitCanRelease(state permitDecision, evidence permitEvidenceKind) bool {
	return (state == permitReserved && evidence == permitUnexposed) ||
		(state == permitExposed && (evidence == permitDeviceResult || evidence == permitFencedDelivery))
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
