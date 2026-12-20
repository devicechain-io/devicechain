// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	h "github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type commandIdentity struct {
	controljournal.ActivationBinding
	BindingHash             []byte
	State                   controljournal.OwnerState
	PreparedAt              time.Time
	CommittedAt, ReleasedAt *time.Time
}

func (commandIdentity) TableName() string { return "control_activation_identities" }
func (commandIdentity) AuditExempt() bool { return true }

type commandRelease struct {
	controljournal.ActivationBinding
	BindingHash, ReleaseHash, Authorization []byte
	ReleasedAt                              time.Time
}

func (commandRelease) TableName() string { return "control_activation_releases" }
func (commandRelease) AuditExempt() bool { return true }

type commandProjection struct {
	controljournal.Policy
	ActivationEpoch *int64
}

func sameBinding(a, b controljournal.ActivationBinding) bool {
	if a.ErasureEpoch == nil || b.ErasureEpoch == nil || *a.ErasureEpoch != *b.ErasureEpoch {
		return false
	}
	a.ErasureEpoch, b.ErasureEpoch = nil, nil
	return a == b
}

func (api *Api) currentBinding(tx *gorm.DB, b controljournal.ActivationBinding, now time.Time) error {
	placement := api.RDB.EvidencePlacementOf(tx.Statement.Context)
	inc, err := controljournal.EvidenceIncarnation(tx, b.TenantId, now)
	if err != nil {
		return err
	}
	if !inc.Known || !placement.Known || placement.Group != int(b.PlacementGroup) ||
		placement.Generation != uint64(b.PlacementEpoch) || b.ErasureEpoch == nil ||
		dispatchEpoch(b.TenantId, placement, inc).epoch != *b.ErasureEpoch {
		return errControlDeferred
	}
	return nil
}

func (p commandProjection) matches(b controljournal.ActivationBinding, refreshed bool) bool {
	if p.TenantId != b.TenantId || p.Effective != b.Target {
		return false
	}
	if b.Target == control.ModeShadow {
		return p.ActivationEpoch == nil && (p.Requested == control.ModeShadow || p.Requested == control.ModeInherit) &&
			(p.Revision == b.Revision || (refreshed && p.Revision > b.Revision))
	}
	return p.Requested == control.ModeEnforce && p.ActivationEpoch != nil &&
		*p.ActivationEpoch == b.Epoch && p.Revision == b.Revision
}

// releasedProjection reads the database clock itself, and only for a tenant that has been
// through an activation.
func (api *Api) releasedProjection(tx *gorm.DB, tenant string, p commandProjection) error {
	var i commandIdentity
	var r commandRelease
	if err := tx.Where("tenant_id = ?", tenant).Limit(1).Find(&i).Error; err != nil {
		return err
	}
	if err := tx.Where("tenant_id = ?", tenant).Order("incarnation DESC, epoch DESC").Limit(1).Find(&r).Error; err != nil {
		return err
	}
	if i.TenantId == "" && r.TenantId == "" && p.Effective != control.ModeEnforce {
		return nil
	}
	sum := sha256.Sum256(r.Authorization)
	if i.State != controljournal.OwnerReleased || !p.matches(i.ActivationBinding, true) ||
		!sameBinding(i.ActivationBinding, r.ActivationBinding) || i.ReleasedAt == nil || !i.ReleasedAt.Equal(r.ReleasedAt) ||
		len(i.BindingHash) != sha256.Size || !bytes.Equal(i.BindingHash, r.BindingHash) ||
		len(r.Authorization) == 0 || !bytes.Equal(sum[:], r.ReleaseHash) {
		return errControlDeferred
	}
	now, err := rdb.WallNow(tx, time.Now)
	if err != nil {
		return err
	}
	return api.currentBinding(tx, i.ActivationBinding, now)
}

// RegisteredShadowBoots is the command owner's DRAIN inventory. The
// collector must use a WRITERS_IDLE read-back for this exact operation.
// In particular a failed PREPARE cannot yield an empty inventory.
func (api *Api) RegisteredShadowBoots(ctx context.Context, op controljournal.OwnerOperation) ([]controljournal.ShadowBoot, error) {
	if op.Action != controljournal.ReceiptWritersIdle {
		return nil, errControlDeferred
	}
	if _, err := api.ApplyControlOperation(ctx, op); err != nil {
		return nil, err
	}
	return api.shadowBoots(ctx)
}

// ApplyControlOperation applies a request that OwnerProcess.Answer has opened, and returns
// the database time of the state it left or read. UM's signature covers the tenant's
// lifecycle and incarnation and the authority for the phase, with both ACKs for RELEASED.
// No endpoint calls this yet, and it refuses while enforcement is compiled off.
func (api *Api) ApplyControlOperation(ctx context.Context, op controljournal.OwnerOperation) (time.Time, error) {
	if !api.checksControl() || !op.Valid() || op.Owner != controljournal.CommandDelivery {
		return time.Time{}, errControlDeferred
	}
	binding, err := op.ActivationBinding.Canonical()
	if err != nil {
		return time.Time{}, err
	}
	command := commandOperation{Binding: op.ActivationBinding, Phase: controljournal.OwnerPrepared, SignedBinding: binding,
		Authorization: op.Release, DMErasureEpoch: op.DeviceErasureEpoch, Deadline: op.Deadline}
	switch op.Action {
	case controljournal.ReceiptStaged:
	case controljournal.ReceiptWritersIdle:
		command.ReadBack = true
	case controljournal.ReceiptGrantsClear:
		// The stage keeps it clear. One transaction cannot also take the activation lock: a
		// writer holds that lock shared while it waits for the table this check locks. The
		// read-back confirms that the stage is this operation's. The check dates the receipt.
		observed, clear, err := api.CommandGrantsClear(ctx, control.PolicyStamp{Tenant: op.TenantId, Epoch: op.Epoch, Revision: op.Revision}, op.ClearedBoots...)
		if err != nil || !clear {
			return time.Time{}, errors.Join(errControlDeferred, err)
		}
		command.ReadBack = true
		if _, err := api.applyCommandOperation(ctx, command); err != nil {
			return time.Time{}, err
		}
		return observed, nil
	case controljournal.ReceiptHandoffsClear:
		// Read the committed stage BEFORE inspecting local state. Checking
		// zero beforehand could miss a send that won just before PREPARE.
		command.ReadBack = true
		if _, err := api.applyCommandOperation(ctx, command); err != nil {
			return time.Time{}, err
		}
		s := api.shadow
		if s == nil || s.boot.BootID != op.Subject || s.boot.PodUID != op.Boot.PodUID || s.boot.PodName != op.Boot.PodName {
			return time.Time{}, unresolvedBoot(op.Subject)
		}
		if err := s.drained(ctx, s.count(op.TenantId)); err != nil {
			return time.Time{}, err
		}
		// Date the answer and recheck the same stage after any PONG.
	case controljournal.ReceiptAck:
		command.Phase = controljournal.OwnerCommitted
		if _, err := api.applyCommandOperation(ctx, command); err != nil {
			return time.Time{}, err
		}
	case controljournal.ReceiptReleased:
		command.Phase = controljournal.OwnerReleased
	default:
		return time.Time{}, errControlDeferred
	}
	return api.applyCommandOperation(ctx, command)
}

// provisionedGate reads the dispatch gate this operation provisioned. A SHADOW operation has none.
func provisionedGate(tx *gorm.DB, b controljournal.ActivationBinding, device *int64) (dispatchGate, error) {
	var g dispatchGate
	if b.Target != control.ModeEnforce {
		return g, nil
	}
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("tenant_id = ?", b.TenantId).Take(&g).Error; err != nil ||
		device == nil || g.DMErasureEpoch != *device || g.CDErasureEpoch != *b.ErasureEpoch ||
		g.Incarnation != b.Incarnation || g.PlacementGroup != b.PlacementGroup || g.PlacementEpoch != b.PlacementEpoch ||
		g.Revision != b.Revision || g.Epoch != b.Epoch {
		return g, errors.Join(errControlDeferred, err)
	}
	return g, nil
}

type commandOperation struct {
	Binding                      controljournal.ActivationBinding
	Phase                        controljournal.OwnerState
	SignedBinding, Authorization []byte
	// DMErasureEpoch is device-management's purge floor, which the dispatch gate stores.
	DMErasureEpoch *int64
	Deadline       time.Time
	// ReadBack refuses to create a stage that is not already there.
	ReadBack bool
}

// applyCommandOperation takes one phase of an authenticated operation. A separate
// transaction must commit before anything signs what it observed, so it refuses a caller's.
func (api *Api) applyCommandOperation(ctx context.Context, op commandOperation) (time.Time, error) {
	var observed time.Time
	b := op.Binding
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" || tenant != b.TenantId || core.IsSystemContext(ctx) ||
		!op.Phase.ValidFor(controljournal.CommandDelivery) || b.Incarnation == 0 || b.Epoch <= 0 || b.Revision <= 0 ||
		b.PlacementGroup < 0 || b.PlacementEpoch < 0 || b.ErasureEpoch == nil || *b.ErasureEpoch < 0 ||
		(b.Target != control.ModeEnforce && b.Target != control.ModeShadow) || b.RequestID == "" ||
		len(op.SignedBinding) == 0 || (op.Phase == controljournal.OwnerReleased && (len(op.Authorization) == 0 || len(op.Authorization) > 65536)) {
		return observed, errControlDeferred
	}
	hash := sha256.Sum256(op.SignedBinding)
	db := api.RDB.DB(ctx)
	if _, nested := db.Statement.ConnPool.(gorm.TxCommitter); nested {
		return observed, errControlDeferred
	}
	var opts *sql.TxOptions
	if db.Dialector.Name() == "postgres" {
		// A snapshot from before the lock wait would miss the transition it waited for.
		opts = &sql.TxOptions{Isolation: sql.LevelReadCommitted}
	}
	err := db.Transaction(func(tx *gorm.DB) error {
		if tx.Dialector.Name() == "postgres" {
			if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 20270405000106))", tenant).Error; err != nil {
				return err
			}
		}
		var i commandIdentity
		var s controljournal.ActivationStage
		var p commandProjection
		for _, row := range []any{&i, &s, &p} {
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("tenant_id = ?", tenant).Limit(1).Find(row).Error; err != nil {
				return err
			}
		}
		now, err := rdb.WallNow(tx, time.Now)
		if err != nil {
			return err
		}
		observed = now.UTC().Truncate(time.Microsecond)
		if !now.Before(op.Deadline) {
			return errControlDeferred
		}
		if err := api.currentBinding(tx, b, now); err != nil {
			return err
		}
		same := sameBinding(i.ActivationBinding, b) && bytes.Equal(hash[:], i.BindingHash)
		staged := s.PreparedEpoch == b.Epoch && s.PreparedRevision == b.Revision
		if op.Phase == controljournal.OwnerPrepared {
			idle, err := dispatchIdle(tx, tenant)
			if err != nil || !idle {
				return errors.Join(errControlDeferred, err)
			}
			// The stage only holds writers back through the guard. A read-back relies on it too.
			if tx.Dialector.Name() == "postgres" {
				if err := inspectHandoffGuard(tx); err != nil {
					return errors.Join(errControlDeferred, err)
				}
			}
			if same && staged && i.State == op.Phase {
				return nil
			}
			if op.ReadBack || s.TenantId != "" || b.Epoch <= i.Epoch || b.Revision <= p.Revision ||
				(i.TenantId != "" && i.Incarnation != b.Incarnation) {
				return errControlDeferred
			}
			if err := api.releasedProjection(tx, tenant, p); err != nil {
				return err
			}
			var reused int64
			if err := tx.Model(&commandRelease{}).Where("tenant_id = ? AND request_id = ?", tenant, b.RequestID).Count(&reused).Error; err != nil || reused != 0 {
				return errors.Join(errControlDeferred, err)
			}
			s = controljournal.ActivationStage{TenantId: tenant, PreparedEpoch: b.Epoch, PreparedRevision: b.Revision}
			if err := tx.Create(&s).Error; err != nil {
				return err
			}
			i = commandIdentity{ActivationBinding: b, BindingHash: hash[:], State: op.Phase, PreparedAt: now}
			return tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "tenant_id"}},
				DoUpdates: clause.AssignmentColumns([]string{"incarnation", "placement_group", "placement_epoch", "erasure_epoch",
					"epoch", "revision", "request_id", "target", "binding_hash", "state", "prepared_at", "committed_at", "released_at"})}).Create(&i).Error
		}
		if !same {
			return errControlDeferred
		}
		if i.State == controljournal.OwnerReleased && op.Phase == i.State && s.TenantId == "" {
			var proof commandRelease
			if err := tx.Where("tenant_id = ? AND incarnation = ? AND epoch = ?", tenant, b.Incarnation, b.Epoch).Take(&proof).Error; err != nil ||
				!bytes.Equal(proof.Authorization, op.Authorization) {
				return errors.Join(errControlDeferred, err)
			}
			// A hold may have closed and reopened the gate since the release.
			if _, err := provisionedGate(tx, b, op.DMErasureEpoch); err != nil {
				return err
			}
			if tx.Dialector.Name() == "postgres" {
				if err := inspectHandoffGuard(tx); err != nil {
					return err
				}
			}
			return api.releasedProjection(tx, tenant, p)
		}
		if !staged {
			return errControlDeferred
		}
		if i.State == controljournal.OwnerPrepared && op.Phase == controljournal.OwnerCommitted {
			idle, err := dispatchIdle(tx, tenant)
			if err != nil || !idle {
				return errors.Join(errControlDeferred, err)
			}
			var sent int64
			if err := tx.Model(&Command{}).Where("tenant_id = ? AND status = ?", tenant, CommandSent.String()).Count(&sent).Error; err != nil || sent != 0 || p.Revision >= b.Revision {
				return errors.Join(errControlDeferred, err)
			}
			p = commandProjection{Policy: controljournal.Policy{TenantId: tenant, Revision: b.Revision, Effective: b.Target, Requested: b.Target, SyncedAt: now}}
			if b.Target == control.ModeEnforce {
				if op.DMErasureEpoch == nil || *op.DMErasureEpoch < 0 {
					return errControlDeferred
				}
				gate := dispatchGate{TenantId: tenant, Incarnation: b.Incarnation, Epoch: b.Epoch, Revision: b.Revision,
					PlacementGroup: b.PlacementGroup, PlacementEpoch: b.PlacementEpoch, CDErasureEpoch: *b.ErasureEpoch,
					DMErasureEpoch: *op.DMErasureEpoch, Sequence: 1, State: h.GateOpen}
				if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "tenant_id"}}, UpdateAll: true}).Create(&gate).Error; err != nil {
					return err
				}
				p.ActivationEpoch = &b.Epoch
			}
			if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "tenant_id"}}, UpdateAll: true}).Create(&p).Error; err != nil {
				return err
			}
			if err := tx.Where("tenant_id = ?", tenant).Delete(&commandControlVerdict{}).Error; err != nil {
				return err
			}
			return tx.Model(&i).Where("tenant_id = ?", tenant).Updates(map[string]any{"state": op.Phase, "committed_at": now}).Error
		}
		// A separate COMMITTED replay is the ACK readback. The coordinator
		// can sign that result repeatedly without clearing the stage.
		if i.State != controljournal.OwnerCommitted || !p.matches(b, false) {
			return errControlDeferred
		}
		// ACK and RELEASE must observe the same provisioned gate, even if
		// the owner restarted between committing the projection and readback.
		if g, err := provisionedGate(tx, b, op.DMErasureEpoch); err != nil {
			return err
		} else if b.Target == control.ModeEnforce && (g.State != h.GateOpen || g.Sequence != 1) {
			return errControlDeferred
		}
		if tx.Dialector.Name() == "postgres" {
			if err := inspectHandoffGuard(tx); err != nil {
				return err
			}
		}
		if op.Phase == controljournal.OwnerCommitted {
			return nil
		}
		sum := sha256.Sum256(op.Authorization)
		proof := commandRelease{ActivationBinding: b, BindingHash: hash[:], ReleaseHash: sum[:], Authorization: op.Authorization, ReleasedAt: now}
		if err := tx.Create(&proof).Error; err != nil {
			return err
		}
		if err := tx.Model(&i).Where("tenant_id = ?", tenant).Updates(map[string]any{"state": op.Phase, "released_at": now}).Error; err != nil {
			return err
		}
		result := tx.Where("tenant_id = ? AND prepared_epoch = ? AND prepared_revision = ?", tenant, b.Epoch, b.Revision).Delete(&s)
		if result.Error != nil || result.RowsAffected != 1 {
			return errors.Join(errControlDeferred, result.Error)
		}
		return nil
	}, opts)
	if err != nil {
		return time.Time{}, err
	}
	return observed, nil
}
