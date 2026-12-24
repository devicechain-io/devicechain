// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"reflect"
	"time"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Keep the tenant key separate from ActivationBinding's composite receipt key.
type controlOwner struct {
	TenantId                                      string `gorm:"primaryKey"`
	Incarnation                                   uint
	PlacementGroup                                int32
	PlacementEpoch, ErasureEpoch, Epoch, Revision int64
	RequestID                                     string
	Target                                        control.Mode
	BindingHash                                   []byte
	State                                         controljournal.OwnerState
	PreparedAt                                    time.Time
	CommittedAt, ReleasedAt                       *time.Time
}

func (controlOwner) TableName() string { return "control_activation_identities" }
func (controlOwner) AuditExempt() bool { return true }

type controlRelease struct {
	controljournal.ActivationBinding
	BindingHash, ReleaseHash, Authorization []byte
	ReleasedAt                              time.Time
}

func (controlRelease) TableName() string { return "control_activation_releases" }
func (controlRelease) AuditExempt() bool { return true }

func (i controlOwner) binding() controljournal.ActivationBinding {
	return controljournal.ActivationBinding{TenantId: i.TenantId, Incarnation: i.Incarnation,
		PlacementGroup: i.PlacementGroup, PlacementEpoch: i.PlacementEpoch, ErasureEpoch: &i.ErasureEpoch,
		Epoch: i.Epoch, Revision: i.Revision, RequestID: i.RequestID, Target: i.Target}
}

func (i controlOwner) matchesRelease(r controlRelease) bool {
	hash := sha256.Sum256(r.Authorization)
	return i.State == controljournal.OwnerReleased && i.CommittedAt != nil && i.ReleasedAt != nil &&
		i.ReleasedAt.Equal(r.ReleasedAt) && reflect.DeepEqual(i.binding(), r.ActivationBinding) &&
		len(i.BindingHash) == sha256.Size && bytes.Equal(i.BindingHash, r.BindingHash) &&
		len(r.Authorization) > 0 && len(r.Authorization) <= 65536 && bytes.Equal(hash[:], r.ReleaseHash)
}

type controlProjection struct {
	controljournal.Policy
	ActivationEpoch *int64
}

func (p controlProjection) matches(i controlOwner) bool {
	if p.TenantId != i.TenantId || p.Effective != i.Target || p.Revision < i.Revision {
		return false
	}
	if i.Target == control.ModeShadow {
		return p.ActivationEpoch == nil && (p.Requested == control.ModeShadow || p.Requested == control.ModeInherit)
	}
	return i.Target == control.ModeEnforce && p.Requested == control.ModeEnforce && p.ActivationEpoch != nil && *p.ActivationEpoch == i.Epoch && p.Revision == i.Revision
}

// copiedReturn reports a projection that already holds exactly the staged SHADOW return. A
// writer from the previous release refreshes without the stage interlock, so during a rolling
// upgrade it can copy user-management's committed return before this owner commits it. The
// stage fences every write meanwhile, so COMMIT installs the same row rather than refusing on
// every retry. Nothing else ahead of the stage is accepted.
func (p controlProjection) copiedReturn(b controljournal.ActivationBinding) bool {
	return b.Target == control.ModeShadow && p.TenantId == b.TenantId && p.Effective == control.ModeShadow &&
		p.ActivationEpoch == nil && (p.Requested == control.ModeShadow || p.Requested == control.ModeInherit) && p.Revision == b.Revision
}

// Only a pristine tenant inherits SHADOW from a missing projection. Compare
// the newest release too, so losing the identity cannot roll back the floor.
func readControlOwner(tx *gorm.DB, tenant string) (controlOwner, controlRelease, error) {
	var i controlOwner
	var r controlRelease
	if err := tx.Where("tenant_id = ?", tenant).Limit(1).Find(&i).Error; err != nil {
		return i, r, err
	}
	err := tx.Where("tenant_id = ?", tenant).Order("incarnation DESC, epoch DESC").Limit(1).Find(&r).Error
	return i, r, err
}

func controlEpoch(tx *gorm.DB, tenant string, now time.Time) (int64, error) {
	inc, err := controljournal.EvidenceIncarnation(tx, tenant, now)
	if err != nil {
		return 0, err
	}
	if !inc.Known {
		return 0, errControlDeferred
	}
	if inc.Epoch.IsZero() {
		return 0, nil
	}
	return inc.Epoch.UnixMicro(), nil
}

// AnswerControlFloor shares the owner lock order and exact restoration
// checks with ABORT. The probe never applies an operation.
func (api *Api) AnswerControlFloor(ctx context.Context, process *controljournal.OwnerProcess, request []byte) ([]byte, error) {
	if !attributeClaimsEnabled {
		return nil, errControlDeferred
	}
	return process.AnswerFloor(ctx, controljournal.DeviceManagement, request, api.PlacementMirror, api.probeControlFloor)
}

func (api *Api) probeControlFloor(ctx context.Context, s controljournal.Continuity, abort []byte) (rdb.TenantIncarnation, time.Time, error) {
	var inc rdb.TenantIncarnation
	at, err := api.applyDeviceStep(ctx, controljournal.ReceiptAborted, controljournal.OwnerOperation{ActivationProof: s.ActivationProof, Abort: abort, Deadline: s.Deadline}, nil, &inc)
	return inc, at, err
}

// AnswerControlOperation binds the decision to this boot before touching the
// database. Answer signs only after the independent owner transaction commits.
func (api *Api) AnswerControlOperation(ctx context.Context, process *controljournal.OwnerProcess, request []byte) ([]byte, error) {
	if !attributeClaimsEnabled {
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
	if !attributeClaimsEnabled {
		return nil, errControlDeferred
	}
	return process.AnswerRoute(ctx, request, api.PlacementMirror, api.RDB.DB, api.ApplyControlOperation)
}

func (api *Api) AnswerDelivery(ctx context.Context, process *controljournal.OwnerProcess, request []byte) ([]byte, error) {
	if !attributeClaimsEnabled {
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
	if _, err := o.Encode(); err != nil || !attributeClaimsEnabled || o.Boot.Area != controljournal.DeviceManagement || !o.CheckContinuity(ctx) {
		return time.Time{}, errControlDeferred
	}
	return api.applyDeviceStep(ctx, "", controljournal.OwnerOperation{ActivationProof: controljournal.ActivationProof{ActivationBinding: o.Binding()}, Deadline: o.Deadline}, &o, nil)
}

// ApplyControlOperation applies a request that OwnerProcess.Answer has opened, and returns
// the database time of the state it left or read. It refuses a request built by hand or
// changed since it was opened. UM's signature covers the tenant's lifecycle and incarnation,
// the census round and the authority for the step, with both ACKs for RELEASED. No endpoint calls this yet, and it refuses while enforcement is compiled off.
func (api *Api) ApplyControlOperation(ctx context.Context, op controljournal.OwnerOperation) (time.Time, error) {
	if !attributeClaimsEnabled || !op.Bound(ctx) {
		return time.Time{}, errControlDeferred
	}
	if op.Action == controljournal.ReceiptAck {
		if _, err := api.applyControlOwner(ctx, ownerCommit, op); err != nil {
			return time.Time{}, err
		}
	}
	return api.applyControlOwner(ctx, op.Action, op)
}

// applyControlOwner takes one step of an authenticated operation.
// The exclusive lock drains even legacy SQL writers before STAGED/WRITERS_IDLE.
// Neither ACK nor COMMIT opens the stage.
func (api *Api) applyControlOwner(ctx context.Context, step controljournal.ReceiptKind, op controljournal.OwnerOperation) (time.Time, error) {
	if !op.Valid() || op.Owner != controljournal.DeviceManagement ||
		(step != op.Action && (step != ownerCommit || op.Action != controljournal.ReceiptAck)) {
		return time.Time{}, errControlDeferred
	}
	return api.applyDeviceStep(ctx, step, op, nil, nil)
}

func (api *Api) applyDeviceStep(ctx context.Context, step controljournal.ReceiptKind, op controljournal.OwnerOperation, delivery *controljournal.DeliveryOperation, probe *rdb.TenantIncarnation) (time.Time, error) {
	var zero, observed time.Time
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" || core.IsSystemContext(ctx) {
		return zero, errControlDeferred
	}
	b := op.ActivationBinding
	binding, err := b.Canonical()
	if err != nil {
		return zero, err
	}
	placement := api.RDB.EvidencePlacementOf(ctx)
	if b.TenantId != tenant || !placement.Known || placement.Group != 0 {
		return zero, errControlDeferred
	}
	hash := sha256.Sum256(binding)
	// Own the transaction, as the UM journal does. Inside a caller's
	// transaction the advisory lock would be a savepoint's, an outer rollback
	// would undo a proof already returned, and a REPEATABLE READ snapshot
	// taken before the lock wait would miss a concurrent transition or purge.
	db := api.RDB.DB(ctx)
	if _, nested := db.Statement.ConnPool.(gorm.TxCommitter); nested {
		return zero, errControlDeferred
	}
	var opts *sql.TxOptions
	if db.Dialector.Name() == "postgres" {
		opts = &sql.TxOptions{Isolation: sql.LevelReadCommitted}
	}
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := fleetSetLockTimeout(tx, controlClaimLockTimeout); err != nil {
			return err
		}
		if routePinned(tx, step, b.Target, probe != nil) {
			if err := lockPinRoutes(tx, tenant); err != nil {
				return err
			}
		}
		if tx.Dialector.Name() == "postgres" {
			if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended('dm:control:' || ?, 0))", tenant).Error; err != nil {
				return err
			}
			// Protect the absence of a purge row too. Plant and lift both write this table.
			if err := tx.Exec(`LOCK TABLE "device-management".purged_tenants IN SHARE MODE`).Error; err != nil {
				return err
			}
			if err := schema.CheckControlRecovery(tx); err != nil {
				return err
			}
			if err := schema.CheckControlGuardV20(tx); err != nil {
				return err
			}
		}
		i, r, err := readControlOwner(tx, tenant)
		if err != nil {
			return err
		}
		var p controlProjection
		var s controljournal.ActivationStage
		for _, row := range []any{&p, &s} {
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("tenant_id = ?", tenant).Limit(1).Find(row).Error; err != nil {
				return err
			}
		}
		now, err := controlClaimNow(tx)
		if err != nil {
			return err
		}
		// A receipt carries microseconds, PostgreSQL's own precision; a
		// finer clock (SQLite) would otherwise fail the receipt's shape.
		now = now.Truncate(time.Microsecond)
		observed = now
		// The lock wait above may have outlived the request.
		if !now.Before(op.Deadline) {
			return errControlDeferred
		}
		if probe != nil {
			*probe, err = controljournal.EvidenceIncarnation(tx, tenant, now)
			if err != nil || !probe.Known {
				return errControlDeferred
			}
			b.ErasureEpoch = new(int64)
			if !probe.Epoch.IsZero() {
				*b.ErasureEpoch = probe.Epoch.UnixMicro()
			}
			binding, err = b.Canonical()
			if err != nil {
				return err
			}
			hash = sha256.Sum256(binding)
		}
		if _, err := controljournal.CheckPlacement(ctx, controljournal.DeviceManagement, b, placement, now, false); err != nil {
			return errControlDeferred
		}
		epoch, err := controlEpoch(tx, tenant, now)
		if err != nil {
			return err
		}
		if epoch != *b.ErasureEpoch || api.RDB.EvidencePlacementOf(ctx) != placement {
			return errControlDeferred
		}
		same := reflect.DeepEqual(i.binding(), b) && bytes.Equal(i.BindingHash, hash[:])
		staged := s.TenantId == tenant && s.PreparedEpoch == b.Epoch && s.PreparedRevision == b.Revision
		replayed, err := controljournal.CheckOwnerRecovery(tx, b, op.Abort, probe != nil || step == controljournal.ReceiptStaged && !same)
		if err != nil || replayed {
			return err
		}
		if err := controljournal.CheckRound(ctx, tx, controljournal.DeviceManagement, !same, func() ([]controljournal.RouteComponentEvidence, error) {
			pinned := placement // the closures were bound before the live table advanced
			pinned.Generation = uint64(b.PlacementEpoch)
			own := controljournal.ReadinessEvidence{Tenant: tenant}
			err := deviceRouteEvidence(tx, &own, routeBinding{tenant: tenant, placement: pinned, epoch: epoch, known: true})
			return own.RouteComponents, err
		}); err != nil {
			return errors.Join(errControlDeferred, err)
		}
		if delivery != nil {
			if !same {
				return errControlDeferred
			}
			switch i.State {
			case controljournal.OwnerPrepared, controljournal.OwnerCommitted:
				if delivery.Return != nil || !staged || (i.State == controljournal.OwnerCommitted && !p.matches(i)) {
					return errControlDeferred
				}
			case controljournal.OwnerReleased:
				if s.TenantId != "" || !i.matchesRelease(r) || !p.matches(i) || (delivery.Return != nil && !bytes.Equal(r.Authorization, delivery.Release)) {
					return errControlDeferred
				}
			default:
				return errControlDeferred
			}
			return controljournal.ApplyDelivery(tx, *delivery)
		}
		if step == controljournal.ReceiptAborted {
			prepared := i.State == controljournal.OwnerPrepared
			if prepared && (!same || !staged || i.CommittedAt != nil || i.ReleasedAt != nil) || !prepared && s.TenantId != "" {
				return errControlDeferred
			}
			var current *controlOwner
			if i.TenantId != "" {
				current = &i
			}
			verify := func(previous *controlOwner) error {
				if previous == nil {
					if r.TenantId != "" {
						return errControlDeferred
					}
					if p.TenantId != "" && (p.Effective != control.ModeShadow || p.ActivationEpoch != nil) {
						return errAbortProjectionMismatch
					}
				} else if previous.TenantId != tenant || previous.Incarnation != b.Incarnation || previous.ErasureEpoch != epoch || previous.Epoch >= b.Epoch ||
					!previous.matchesRelease(r) {
					return errControlDeferred
				} else if _, err := controljournal.CheckPlacement(ctx, controljournal.DeviceManagement, previous.binding(), placement, now, true); err != nil {
					return errControlDeferred
				} else if !p.matches(*previous) {
					return errAbortProjectionMismatch
				}
				var used int64
				if err := tx.Model(&controlRelease{}).Where("tenant_id = ? AND request_id = ?", tenant, b.RequestID).Count(&used).Error; err != nil {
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
			if err := controljournal.AbortPrepared(tx, b, op.Abort, current, prepared, verify); err != nil || !routePinned(tx, step, b.Target, false) {
				return err
			}
			return clearRoutePins(tx, tenant, b.RequestID)
		}
		if step == controljournal.ReceiptStaged && !same {
			if attributeClaimsEnabled {
				outstanding, err := outstandingHold(tx)
				if err != nil {
					return err
				}
				if outstanding.RequestID != "" {
					return errControlDeferred
				}
			}
			if s.TenantId != "" || b.Revision <= p.Revision || b.Epoch <= i.Epoch || b.Revision <= i.Revision {
				return errControlDeferred
			}
			if i.TenantId == "" {
				if r.TenantId != "" || (p.TenantId != "" && p.Effective != control.ModeShadow) {
					return errControlDeferred
				}
			} else if !i.matchesRelease(r) || !p.matches(i) || i.Incarnation != b.Incarnation || i.ErasureEpoch != epoch {
				return errControlDeferred
			}
			var used int64
			if err := tx.Model(&controlRelease{}).Where("tenant_id = ? AND incarnation = ? AND request_id = ?", tenant, b.Incarnation, b.RequestID).Count(&used).Error; err != nil {
				return err
			}
			if used != 0 {
				return errControlDeferred
			}
			var previous *controlOwner
			if i.TenantId != "" {
				previous = &i
			}
			if err := controljournal.CaptureUndo(tx, b, previous); err != nil {
				return err
			}
			i = controlOwner{TenantId: tenant, Incarnation: b.Incarnation, PlacementGroup: b.PlacementGroup, PlacementEpoch: b.PlacementEpoch, ErasureEpoch: epoch,
				Epoch: b.Epoch, Revision: b.Revision, RequestID: b.RequestID, Target: b.Target, BindingHash: hash[:], State: controljournal.OwnerPrepared, PreparedAt: now}
			if err := tx.Create(&controljournal.ActivationStage{TenantId: tenant, PreparedEpoch: b.Epoch, PreparedRevision: b.Revision}).Error; err != nil {
				return err
			}
			if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "tenant_id"}}, UpdateAll: true}).Create(&i).Error; err != nil || !routePinned(tx, step, b.Target, false) {
				return err
			}
			return pinRoutesForPrepare(tx, tenant, b.RequestID, placement, epoch, now)
		}
		if !same {
			return errControlDeferred
		}
		if step == controljournal.ReceiptReleased && i.State == controljournal.OwnerReleased && s.TenantId == "" && i.matchesRelease(r) && p.matches(i) && bytes.Equal(r.Authorization, op.Release) {
			return nil
		}
		if !staged {
			return errControlDeferred
		}
		switch step {
		case controljournal.ReceiptStaged, controljournal.ReceiptWritersIdle:
			if i.State == controljournal.OwnerPrepared {
				return nil
			}
		case ownerCommit:
			if i.State == controljournal.OwnerCommitted && p.matches(i) && p.Revision == b.Revision {
				return nil
			}
			if i.State != controljournal.OwnerPrepared || (p.Revision >= b.Revision && !p.copiedReturn(b)) {
				return errControlDeferred
			}
			if err := controljournal.DiscardUndo(tx, b); err != nil {
				return err
			}
			// A fresh epoch invalidates all earlier decisions. DM has no persisted
			// decision cache: config admission re-reads the claim head under lock.
			next := controlProjection{Policy: controljournal.Policy{TenantId: tenant, Requested: b.Target, Effective: b.Target, Revision: b.Revision, SyncedAt: now}}
			if b.Target == control.ModeEnforce {
				next.ActivationEpoch = &b.Epoch
			}
			if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "tenant_id"}}, UpdateAll: true}).Create(&next).Error; err != nil {
				return err
			}
			if err := tx.Model(&i).Updates(map[string]any{"state": controljournal.OwnerCommitted, "committed_at": now}).Error; err != nil || !routePinned(tx, step, b.Target, probe != nil) {
				return err
			}
			return releaseRoutePins(tx, tenant)
		case controljournal.ReceiptAck, controljournal.ReceiptReleased:
			if i.State != controljournal.OwnerCommitted || i.CommittedAt == nil || !p.matches(i) || p.Revision != b.Revision {
				return errControlDeferred
			}
			if step == controljournal.ReceiptAck {
				return nil
			}
			digest := sha256.Sum256(op.Release)
			if err := tx.Create(&controlRelease{ActivationBinding: b, BindingHash: hash[:], ReleaseHash: digest[:], Authorization: op.Release, ReleasedAt: now}).Error; err != nil {
				return err
			}
			if err := tx.Model(&i).Updates(map[string]any{"state": controljournal.OwnerReleased, "released_at": now}).Error; err != nil {
				return err
			}
			result := tx.Where("tenant_id = ? AND prepared_epoch = ? AND prepared_revision = ?", tenant, b.Epoch, b.Revision).Delete(&controljournal.ActivationStage{})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected == 1 {
				return nil
			}
		}
		return errControlDeferred
	}, opts)
	if err != nil {
		return zero, err
	}
	return observed, nil
}

// COMMIT is an operation, never a new receipt kind in the UM journal.
const ownerCommit controljournal.ReceiptKind = "COMMIT"
