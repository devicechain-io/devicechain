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
	return api.checkBinding(tx, b, now, false)
}

func (api *Api) checkBinding(tx *gorm.DB, b controljournal.ActivationBinding, now time.Time, previous bool) error {
	placement := api.RDB.EvidencePlacementOf(tx.Statement.Context)
	inc, err := controljournal.EvidenceIncarnation(tx, b.TenantId, now)
	if err != nil {
		return err
	}
	if _, err := controljournal.CheckPlacement(tx.Statement.Context, controljournal.CommandDelivery, b, placement, now, previous); err != nil || !inc.Known || b.ErasureEpoch == nil ||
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

// copiedReturn reports a projection that already holds exactly the staged SHADOW return. A
// writer from the previous release refreshes without the stage interlock, so during a rolling
// upgrade it can copy user-management's committed return before this owner commits it. The
// stage fences dispatch meanwhile, so COMMIT installs the same row rather than refusing on every
// retry. Nothing else ahead of the stage is accepted.
func (p commandProjection) copiedReturn(b controljournal.ActivationBinding) bool {
	return b.Target == control.ModeShadow && p.matches(b, false)
}

func (i commandIdentity) matchesRelease(r commandRelease, p commandProjection) bool {
	sum := sha256.Sum256(r.Authorization)
	return i.State == controljournal.OwnerReleased && p.matches(i.ActivationBinding, true) &&
		sameBinding(i.ActivationBinding, r.ActivationBinding) && i.ReleasedAt != nil && i.ReleasedAt.Equal(r.ReleasedAt) &&
		len(i.BindingHash) == sha256.Size && bytes.Equal(i.BindingHash, r.BindingHash) &&
		len(r.Authorization) > 0 && bytes.Equal(sum[:], r.ReleaseHash)
}

// releasedProjection reads the database clock itself, and only for a tenant that has been
// through an activation.
func (api *Api) releasedProjection(tx *gorm.DB, tenant string, p commandProjection) error {
	return api.checkRelease(tx, tenant, p, false, false)
}

func (api *Api) checkRelease(tx *gorm.DB, tenant string, p commandProjection, previous, historical bool) error {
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
	if !i.matchesRelease(r, p) {
		return errControlDeferred
	}
	now, err := rdb.WallNow(tx, time.Now)
	if err != nil {
		return err
	}
	if historical {
		// Settlement and status name a verified historical gate. They cannot
		// grant a send. Do not strand them when the global generation advances.
		place := api.RDB.EvidencePlacementOf(tx.Statement.Context)
		inc, err := controljournal.EvidenceIncarnation(tx, tenant, now)
		if err != nil || !inc.Known || !place.Known || place.Group != 0 || i.PlacementGroup != 0 || i.ErasureEpoch == nil || dispatchEpoch(tenant, place, inc).epoch != *i.ErasureEpoch {
			return errControlDeferred
		}
		return nil
	}
	return api.checkBinding(tx, i.ActivationBinding, now, previous)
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

// AnswerControlFloor shares the owner lock order and exact restoration
// checks with ABORT. The probe never applies an operation.
func (api *Api) AnswerControlFloor(ctx context.Context, process *controljournal.OwnerProcess, request []byte) ([]byte, error) {
	if !api.checksControl() {
		return nil, errControlDeferred
	}
	return process.AnswerFloor(ctx, controljournal.CommandDelivery, request, api.PlacementMirror, api.probeControlFloor)
}

func (api *Api) probeControlFloor(ctx context.Context, s controljournal.Continuity, abort []byte) (rdb.TenantIncarnation, time.Time, error) {
	var inc rdb.TenantIncarnation
	at, err := api.applyCommandOperation(ctx, commandOperation{Binding: s.ActivationBinding, Abort: abort, Deadline: s.Deadline, Phase: controljournal.OwnerPrepared, probe: &inc})
	return inc, at, err
}

// AnswerControlOperation binds the decision to this boot before touching the
// database. Answer signs only after the independent owner transaction commits.
func (api *Api) AnswerControlOperation(ctx context.Context, process *controljournal.OwnerProcess, request []byte) ([]byte, error) {
	if !api.checksControl() {
		return nil, errControlDeferred
	}
	return process.Answer(request, func(op controljournal.OwnerOperation) (time.Time, error) {
		if op.Target == control.ModeEnforce && op.Action != controljournal.ReceiptAborted {
			return time.Time{}, errControlDeferred // only with its routes, see AnswerRouteOperation
		}
		bound, err := process.OwnerContext(ctx, op.Boot, api.PlacementMirror, op.Continuity, op.TenantId)
		if err != nil {
			return time.Time{}, err
		}
		return api.ApplyControlOperation(bound, op)
	})
}

// AnswerRouteOperation is the only way an ENFORCE step but ABORT reaches this owner.
func (api *Api) AnswerRouteOperation(ctx context.Context, process *controljournal.OwnerProcess, request []byte) ([]byte, error) {
	if !api.checksControl() {
		return nil, errControlDeferred
	}
	return process.AnswerRoute(ctx, request, api.PlacementMirror, api.RDB.DB, api.ApplyControlOperation)
}

// ownRouteParts reads this store's parts at the placement the activation pinned.
// No build proves HTTP_PULL RESPONSES_CLEAR yet, so CheckRound refuses every
// real manifest here. Tests supply the missing part.
var ownRouteParts = func(tx *gorm.DB, b controljournal.ActivationBinding) ([]controljournal.RouteComponentEvidence, error) {
	key := dispatchTenantEpoch{tenant: b.TenantId, epoch: *b.ErasureEpoch, known: true, pin: uint64(b.PlacementEpoch),
		placement: rdb.EvidencePlacement{Known: true, Group: int(b.PlacementGroup), Generation: uint64(b.PlacementEpoch)}}
	own := controljournal.ReadinessProbe(b.TenantId)
	err := commandRouteEvidence(tx, &own, key)
	return own.RouteComponents, err
}

func (api *Api) AnswerDelivery(ctx context.Context, process *controljournal.OwnerProcess, request []byte) ([]byte, error) {
	if !api.checksControl() {
		return nil, errControlDeferred
	}
	return process.AnswerDelivery(request, func(op controljournal.DeliveryOperation) (time.Time, error) {
		bound, err := process.OwnerContext(ctx, op.Boot, api.PlacementMirror, op.Continuity, op.Binding().TenantId)
		if err != nil {
			return time.Time{}, err
		}
		return api.applyDelivery(bound, op)
	})
}

func (api *Api) applyDelivery(ctx context.Context, o controljournal.DeliveryOperation) (time.Time, error) {
	if _, err := o.Encode(); err != nil || !api.checksControl() || o.Boot.Area != controljournal.CommandDelivery || !o.CheckContinuity(ctx) {
		return time.Time{}, errControlDeferred
	}
	return api.applyCommandOperation(ctx, commandOperation{Binding: o.Binding(), Deadline: o.Deadline, Phase: controljournal.OwnerPrepared, Delivery: &o})
}

// ApplyControlOperation applies a request that OwnerProcess.Answer has opened, and returns
// the database time of the state it left or read. It refuses a request built by hand or
// changed since it was opened. UM's signature covers the tenant's lifecycle and incarnation
// and the authority for the phase, with both ACKs for RELEASED.
// The listener and this operation both refuse while enforcement is compiled off.
func (api *Api) ApplyControlOperation(ctx context.Context, op controljournal.OwnerOperation) (time.Time, error) {
	if !api.checksControl() || op.Owner != controljournal.CommandDelivery || !op.Bound(ctx) {
		return time.Time{}, errControlDeferred
	}
	command := commandOperation{Binding: op.ActivationBinding, Phase: controljournal.OwnerPrepared,
		Authorization: op.Release, DMErasureEpoch: op.DeviceErasureEpoch, Deadline: op.Deadline}
	switch op.Action {
	case controljournal.ReceiptCreationClean:
		return api.applyTenantCreation(ctx, op)
	case controljournal.ReceiptAborted:
		command.Abort = op.Abort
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
		if control.Enforced {
			if err := checkShadowDispatches(api.RDB.Database.WithContext(ctx), op.Subject); err != nil {
				return time.Time{}, err
			}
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
	probe         *rdb.TenantIncarnation
	Abort         []byte
	Delivery      *controljournal.DeliveryOperation
	Binding       controljournal.ActivationBinding
	Phase         controljournal.OwnerState
	Authorization []byte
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
	probe := op.probe
	if probe != nil {
		b.ErasureEpoch = new(int64)
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" || tenant != b.TenantId || core.IsSystemContext(ctx) ||
		!op.Phase.ValidFor(controljournal.CommandDelivery) || b.Incarnation == 0 || b.Epoch <= 0 || b.Revision <= 0 ||
		b.PlacementGroup < 0 || b.PlacementEpoch < 0 || b.ErasureEpoch == nil || *b.ErasureEpoch < 0 ||
		(b.Target != control.ModeEnforce && b.Target != control.ModeShadow) || b.RequestID == "" ||
		(op.Phase == controljournal.OwnerReleased && (len(op.Authorization) == 0 || len(op.Authorization) > 65536)) {
		return observed, errControlDeferred
	}
	binding, err := b.Canonical()
	if err != nil {
		return observed, err
	}
	hash := sha256.Sum256(binding)
	db := api.RDB.DB(ctx)
	if _, nested := db.Statement.ConnPool.(gorm.TxCommitter); nested {
		return observed, errControlDeferred
	}
	var opts *sql.TxOptions
	if db.Dialector.Name() == "postgres" {
		// A snapshot from before the lock wait would miss the transition it waited for.
		opts = &sql.TxOptions{Isolation: sql.LevelReadCommitted}
	}
	err = db.Transaction(func(tx *gorm.DB) error {
		if tx.Dialector.Name() == "postgres" {
			if err := tx.Exec("SET LOCAL lock_timeout = '500ms'").Error; err != nil {
				return err
			}
			if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 20270405000106))", tenant).Error; err != nil {
				return err
			}
			// Protect the absence of a purge row too. Plant and lift both write this table.
			if err := tx.Exec(`LOCK TABLE "command-delivery".purged_tenants IN SHARE MODE`).Error; err != nil {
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
		if tx.Dialector.Name() == "postgres" {
			if err := CheckControlRecovery(tx); err != nil {
				return err
			}
			if err := inspectHandoffGuard(tx); err != nil {
				return errors.Join(errControlDeferred, err)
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
		if probe != nil {
			*probe, err = controljournal.EvidenceIncarnation(tx, tenant, now)
			if err != nil || !probe.Known {
				return errControlDeferred
			}
			if !probe.Epoch.IsZero() {
				*b.ErasureEpoch = probe.Epoch.UnixMicro()
			}
			binding, err = b.Canonical()
			if err != nil {
				return err
			}
			hash = sha256.Sum256(binding)
		}
		if err := api.currentBinding(tx, b, now); err != nil {
			return err
		}
		same := sameBinding(i.ActivationBinding, b) && bytes.Equal(hash[:], i.BindingHash)
		staged := s.PreparedEpoch == b.Epoch && s.PreparedRevision == b.Revision
		replayed, err := controljournal.CheckOwnerRecovery(tx, b, op.Abort, op.Phase == controljournal.OwnerPrepared && op.Delivery == nil && !same)
		if err != nil || replayed {
			return err
		}
		if err := controljournal.CheckRound(ctx, tx, controljournal.CommandDelivery, !same,
			func() ([]controljournal.RouteComponentEvidence, error) { return ownRouteParts(tx, b) }); err != nil {
			return errors.Join(errControlDeferred, err)
		}
		if delivery := op.Delivery; delivery != nil {
			if !same {
				return errControlDeferred
			}
			switch i.State {
			case controljournal.OwnerPrepared, controljournal.OwnerCommitted:
				if delivery.Return != nil || !staged || (i.State == controljournal.OwnerCommitted && !p.matches(b, false)) {
					return errControlDeferred
				}
			case controljournal.OwnerReleased:
				if s.TenantId != "" {
					return errControlDeferred
				}
				if err := api.releasedProjection(tx, tenant, p); err != nil {
					return err
				}
				if delivery.Return != nil {
					var proof commandRelease
					if err := tx.Where("tenant_id = ? AND incarnation = ? AND epoch = ?", tenant, b.Incarnation, b.Epoch).Take(&proof).Error; err != nil || !bytes.Equal(proof.Authorization, delivery.Release) {
						return errors.Join(errControlDeferred, err)
					}
				}
			default:
				return errControlDeferred
			}
			return controljournal.ApplyDelivery(tx, *delivery)
		}
		if probe != nil || len(op.Abort) != 0 {
			prepared := i.State == controljournal.OwnerPrepared
			if prepared && (!same || !staged || i.CommittedAt != nil || i.ReleasedAt != nil) || !prepared && s.TenantId != "" {
				return errControlDeferred
			}
			var current *commandIdentity
			if i.TenantId != "" {
				current = &i
			}
			verify := func(previous *commandIdentity) error {
				var r commandRelease
				if err := tx.Where("tenant_id = ?", tenant).Order("incarnation DESC, epoch DESC").Limit(1).Find(&r).Error; err != nil {
					return err
				}
				if previous == nil {
					if r.TenantId != "" {
						return errControlDeferred
					}
					if p.TenantId != "" && (p.Effective != control.ModeShadow || p.ActivationEpoch != nil) {
						return errAbortProjectionMismatch
					}
				} else if previous.TenantId != tenant || previous.Incarnation != b.Incarnation || previous.Epoch >= b.Epoch || previous.CommittedAt == nil {
					return errControlDeferred
				} else if !p.matches(previous.ActivationBinding, true) {
					return errAbortProjectionMismatch
				} else if !previous.matchesRelease(r, p) {
					return errControlDeferred
				} else if err := api.checkBinding(tx, previous.ActivationBinding, now, true); err != nil {
					return err
				}
				var used int64
				if err := tx.Model(&commandRelease{}).Where("tenant_id = ? AND request_id = ?", tenant, b.RequestID).Count(&used).Error; err != nil {
					return err
				}
				if used != 0 {
					return errControlDeferred
				}
				return nil
			}
			if probe != nil {
				return controljournal.CheckUndo(tx, b, current, prepared, verify)
			}
			return controljournal.AbortPrepared(tx, b, op.Abort, current, prepared, verify)
		}
		if op.Phase == controljournal.OwnerPrepared {
			idle, err := dispatchIdle(tx, tenant)
			if err != nil || !idle {
				return errors.Join(errControlDeferred, err)
			}
			if same && staged && i.State == op.Phase {
				return nil
			}
			if op.ReadBack || s.TenantId != "" || b.Epoch <= i.Epoch || b.Revision <= p.Revision ||
				(i.TenantId != "" && i.Incarnation != b.Incarnation) {
				return errControlDeferred
			}
			if err := api.checkRelease(tx, tenant, p, true, false); err != nil {
				return err
			}
			var reused int64
			if err := tx.Model(&commandRelease{}).Where("tenant_id = ? AND request_id = ?", tenant, b.RequestID).Count(&reused).Error; err != nil || reused != 0 {
				return errors.Join(errControlDeferred, err)
			}
			var previous *commandIdentity
			if i.TenantId != "" {
				previous = &i
			}
			if err := controljournal.CaptureUndo(tx, b, previous); err != nil {
				return err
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
			if err := tx.Model(&Command{}).Where("tenant_id = ? AND status = ?", tenant, CommandSent.String()).Count(&sent).Error; err != nil || sent != 0 || (p.Revision >= b.Revision && !p.copiedReturn(b)) {
				return errors.Join(errControlDeferred, err)
			}
			if err := controljournal.DiscardUndo(tx, b); err != nil {
				return err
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

func (api *Api) AnswerRegistered(ctx context.Context, process *controljournal.OwnerProcess, request []byte) ([]byte, error) {
	if !api.checksControl() {
		return nil, errControlDeferred
	}
	return process.AnswerRegistered(request, func(op controljournal.OwnerOperation) ([]controljournal.ShadowBoot, time.Time, error) {
		bound, err := process.OwnerContext(ctx, op.Boot, api.PlacementMirror, op.Continuity, op.TenantId)
		if err != nil {
			return nil, time.Time{}, err
		}
		boots, err := api.RegisteredShadowBoots(bound, op)
		if err != nil {
			return nil, time.Time{}, err
		}
		at, err := api.ApplyControlOperation(bound, op)
		return boots, at, err
	})
}
