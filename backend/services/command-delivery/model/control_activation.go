// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var errControlDeferred = errors.New("control admission could not be verified, retry the command")

// errAbortProjectionMismatch refuses an ABORT whose projection no longer
// matches the release it would restore. It is a deferral like any other.
var errAbortProjectionMismatch = fmt.Errorf("%w: the projection does not match the release an abort would restore", errControlDeferred)

// Only isolated fixtures supply a boundary. Dormant writers must never wait
// for a policy lock, even if the evidence pool or journal is unavailable.
func (api *Api) checksControl() bool {
	return control.Enforced || api.commandBoundary != nil
}

// sharedOwnerFence is the writers' side of the lock every activation step takes.
const sharedOwnerFence = "SELECT pg_advisory_xact_lock_shared(hashtextextended(?, 20270405000106))"

// activationTx returns the options for a transaction that reads the
// activation under the owner fence: READ COMMITTED on postgres, whatever the
// database's default, so each read sees the state the fence admitted. Inside
// an open transaction it returns none and the outer transaction's level
// applies; readCommandActivation defers unless that level is READ COMMITTED.
// With no control boundary nothing reads the activation, and none either.
func (api *Api) activationTx(db *gorm.DB) []*sql.TxOptions {
	if !api.checksControl() || db.Dialector.Name() != "postgres" {
		return nil
	}
	if _, nested := db.Statement.ConnPool.(gorm.TxCommitter); nested {
		return nil
	}
	return []*sql.TxOptions{{Isolation: sql.LevelReadCommitted}}
}

// BrokerDispatchEnforced resolves the authoritative local policy before the
// broker chooses its claim path. A staged or unreadable tenant returns an error.
func (api *Api) BrokerDispatchEnforced(ctx context.Context) (bool, error) {
	active, err := api.commandActivation(api.RDB.DB(ctx))
	return active.Verified, err
}

func (api *Api) commandActivation(db *gorm.DB) (control.Activation, error) {
	return api.readCommandActivation(db, true)
}

// Settlement and status still need the original released gate while held.
func (api *Api) readCommandActivation(db *gorm.DB, delivery bool) (control.Activation, error) {
	var active control.Activation
	if !api.checksControl() {
		return active, nil
	}
	ctx := db.Statement.Context
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" || core.IsSystemContext(ctx) {
		return active, core.ErrNoTenant
	}
	if opts := api.activationTx(db); opts != nil {
		// Outside a transaction each statement would be its own, releasing the
		// fence before the reads it guards. Read inside one at READ COMMITTED.
		err := db.Transaction(func(tx *gorm.DB) error {
			var err error
			active, err = api.readCommandActivation(tx, delivery)
			return err
		}, opts...)
		return active, err
	}
	db = db.Session(&gorm.Session{NewDB: true, Context: tenantWideReadContext(ctx)})
	// Take the owner fence before the policy row, in an activation step's order.
	// The guard takes it later in this transaction anyway, and asking for it with
	// the policy row already locked could deadlock with such a step. The reads
	// below must see the state the fence admits: a REPEATABLE READ snapshot can
	// predate the transition the fence waited for, so any isolation but READ
	// COMMITTED defers. Every transaction that reaches here is opened with
	// activationTx, so that refusal is only for a caller that broke the rule.
	if db.Dialector.Name() == "postgres" {
		if err := db.Exec(sharedOwnerFence, tenant).Error; err != nil {
			return active, err
		}
	}
	// An ordinary tenant ends here. Any other makes every check below.
	shadow, isolation, err := controljournal.ShadowTenant(db, tenant, delivery)
	if err != nil || shadow {
		return active, err
	}
	if isolation != controljournal.ReadCommitted {
		return active, errControlDeferred
	}
	if delivery {
		if err := controljournal.RequireDeliveryOpen(db, tenant); err != nil {
			return active, errors.Join(errControlDeferred, err)
		}
	}
	var policy commandProjection
	result := db.Model(&controljournal.Policy{}).Select("tenant_id", "requested", "effective", "revision", "activation_epoch").
		Clauses(clause.Locking{Strength: "SHARE"}).Where("tenant_id = ?", tenant).Limit(1).Find(&policy)
	if result.Error != nil {
		return active, result.Error
	}
	var pending int64
	if err := db.Model(&controljournal.ActivationStage{}).Where("tenant_id = ?", tenant).Count(&pending).Error; err != nil {
		return active, err
	}
	if pending != 0 {
		return active, errControlDeferred
	}
	if delivery && control.Enforced && policy.Effective == control.ModeEnforce {
		bound, err := api.OwnerTransport.Released(ctx)
		if err != nil {
			return active, errControlDeferred
		}
		// WithContext alone would bring back the conditions of the query that db was made from.
		db = db.Session(&gorm.Session{NewDB: true, Context: tenantWideReadContext(bound)})
	}
	// A tenant whose return to SHADOW is released has no signed placement any more.
	// Like one that never enforced, it sends from wherever its rows are.
	unplaced := policy.Effective == control.ModeShadow
	if err := api.checkRelease(db, tenant, policy, false, unplaced || control.Enforced && !delivery); err != nil {
		return active, err
	}
	if result.RowsAffected == 0 {
		return active, nil // Inherited SHADOW.
	}
	if policy.TenantId != tenant || policy.Revision < 0 {
		return active, errControlDeferred
	}
	if policy.Effective == control.ModeShadow && policy.ActivationEpoch == nil &&
		(policy.Requested == control.ModeInherit || policy.Requested == control.ModeShadow) {
		return active, nil
	}
	if policy.Effective != control.ModeEnforce || policy.ActivationEpoch == nil || *policy.ActivationEpoch <= 0 || policy.Revision == 0 {
		return active, errControlDeferred
	}
	return control.Activation{Mode: control.ModeEnforce, Verified: true,
		PolicyStamp: control.PolicyStamp{Tenant: tenant, Epoch: *policy.ActivationEpoch, Revision: policy.Revision}}, nil
}

// Read the projection before asking DM. Re-read it under the effect's
// transaction so a transition during the remote read cannot bless old evidence.
func (api *Api) beginEnqueue(ctx context.Context, effect ControlEffect) (*enqueueControlReceipt, error) {
	r := api.controlEnqueueReceipt(ctx, effect)
	if !api.checksControl() {
		return r, nil
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" || core.IsSystemContext(ctx) {
		return nil, core.ErrNoTenant
	}
	// For an ordinary tenant one read is enough: admitEnqueue proves it again under the fence.
	if shadow, err := controljournal.ShadowTenantHint(api.RDB.DB(tenantWideReadContext(ctx)), tenant); err != nil || shadow {
		return r, err
	}
	active, err := api.commandActivation(api.RDB.DB(ctx))
	if err != nil {
		return nil, err
	}
	r.activation = active
	return r, nil
}

func (api *Api) lockedControlFloor(tx *gorm.DB, tenant string, captured time.Time) (dispatchTenantEpoch, commandControlFloor, error) {
	tx = tx.Session(&gorm.Session{NewDB: true, Context: tenantWideReadContext(tx.Statement.Context)})
	var floor commandControlFloor
	placement := api.RDB.EvidencePlacementOf(tx.Statement.Context)
	incarnation, err := controljournal.EvidenceIncarnation(tx, tenant, captured)
	if err != nil {
		return dispatchTenantEpoch{}, floor, err
	}
	if !incarnation.Known || !placement.Known || placement.Group < 0 {
		return dispatchTenantEpoch{}, floor, errControlDeferred
	}
	key := dispatchEpoch(tenant, placement, incarnation)
	route, err := api.floorRoute(tx.Statement.Context, tx, key)
	if err != nil {
		return key, floor, errControlDeferred
	}
	key.pin = route.Pin
	err = floorAt(tx.Where("tenant_id = ?", tenant), key).Clauses(clause.Locking{Strength: "SHARE"}).Take(&floor).Error
	if control.Enforced && err == nil {
		after, checkErr := api.floorRoute(tx.Statement.Context, tx, key)
		if checkErr != nil || after.Pin != key.pin || after.Floors == nil || floor.SourceEpoch != after.Floors.Device {
			return key, floor, errControlDeferred
		}
	}
	version := control.ClaimFloor{Tenant: tenant, Group: placement.Group, Generation: floor.Generation,
		Presence: floor.Presence, CoverageEpoch: floor.CoverageEpoch, ObservedAt: floor.ObservedAt}
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return key, floor, err
	}
	if err != nil || route.Floors != nil && floor.SourceEpoch != route.Floors.Device || !version.Valid() || !readinessFloorCurrent(floor, time.Now()) {
		return key, floor, errControlDeferred
	}
	return key, floor, nil
}

type enqueueTarget struct {
	*Command
	hold         *DispatchHold
	unit         unitswap.ResolvedUnit
	expected     *frozenUnit
	reissuedFrom sql.NullInt64
}

func replacedUnitRefusal(device string) BatchDeviceRefusal {
	return BatchDeviceRefusal{DeviceToken: device, Code: RejectDeviceReplaced,
		Reason: "the checked physical unit is no longer admitting commands"}
}

// Caller fences come first. Take unit gates before control locks and command writes.
func (api *Api) admitEnqueue(tx *gorm.DB, r *enqueueControlReceipt, targets []enqueueTarget, partial *[]BatchDeviceRefusal) ([]enqueueTarget, error) {
	if api.Replacement != nil && len(targets) != 0 {
		units := make([]unitswap.ResolvedUnit, 0, len(targets))
		for _, target := range targets {
			units = append(units, target.unit)
		}
		admitted, err := unitswap.AdmitResolvedSet(tx, units)
		if err != nil {
			return nil, err
		}
		accepted := targets[:0]
		for i, target := range targets {
			if admitted[i] && (target.expected == nil || target.expected.matches(target.unit.DeviceID, target.unit.Generation)) {
				accepted = append(accepted, target)
				continue
			}
			refusal := replacedUnitRefusal(target.DeviceToken)
			if partial == nil {
				return nil, errors.Join(unitswap.ErrBlocked, rejected(refusal.Code, "%s", refusal.Reason))
			}
			*partial = append(*partial, refusal)
		}
		targets = accepted
	}
	for _, target := range targets {
		if target.hold != nil {
			stampHold(target.Command, *target.hold)
		}
	}
	active, err := api.commandActivation(tx)
	if err != nil {
		return nil, err
	}
	if r != nil && r.activation != active {
		return nil, errControlDeferred
	}
	if !active.Verified {
		return targets, nil
	}
	if r == nil {
		return nil, errControlDeferred
	}
	key, floor, err := api.lockedControlFloor(tx, active.Tenant, r.captured)
	if err != nil || key.placement != r.placement {
		return nil, errors.Join(errControlDeferred, err)
	}
	r.captured = time.Now()
	accepted := targets[:0]
	for _, target := range targets {
		row := r.row(active.Tenant, "", target.DeviceToken, target.Name)
		d := row.Decision
		if d.ObservedAt == nil || !currentControlDecision(d, *d.ObservedAt, floor, r.captured) {
			return nil, errControlDeferred
		}
		api.controlBoundary(&row, active, r.activation.PolicyStamp)
		var refusal *EnqueueRejected
		switch row.Action {
		case control.ActionContinue:
			err := api.commandInterlock(tx, active, row, 0)
			if err == nil {
				accepted = append(accepted, target)
				continue
			}
			if !errors.As(err, &refusal) {
				return nil, err
			}
		case control.ActionRefuse:
			refusal = rejected(RejectionCode(d.Reason), "a control claim covers this command")
		default:
			return nil, errControlDeferred
		}
		if partial == nil {
			return nil, refusal
		}
		*partial = append(*partial, BatchDeviceRefusal{DeviceToken: target.DeviceToken, Code: refusal.Code, Reason: refusal.Reason})
	}
	return accepted, nil
}

// Mark only the admitted insert in its own transaction. A batch's children
// must reference the same parent by ID and token.
func markCommandEnqueue(tx *gorm.DB, r *enqueueControlReceipt, path, token string) error {
	if r == nil || !r.activation.Verified || tx.Dialector.Name() != "postgres" {
		return nil
	}
	a := r.activation
	return tx.Exec(`SELECT set_config('dc.control_enqueue',
		jsonb_build_array(?::text, ?::bigint, ?::bigint, ?::text, ?::text)::text, true)`,
		a.Tenant, a.Epoch, a.Revision, path, token).Error
}

// CommandGrantsClear supplies the command owner's part of the quiescence
// proof after all writers are fenced. Never clear a grant by deleting it:
// a SENT row (even a legacy one without a nonce) must settle or expire.
// The coordinator must also drain OTA grants before committing this stamp.
// The time is the database's, from the transaction that checked.
func (api *Api) CommandGrantsClear(ctx context.Context, stamp control.PolicyStamp, cleared ...string) (observed time.Time, clear bool, err error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" || core.IsSystemContext(ctx) || tenant != stamp.Tenant || stamp.Epoch <= 0 || stamp.Revision <= 0 {
		return time.Time{}, false, errControlDeferred
	}
	db := api.RDB.DB(ctx)
	// Inside a caller's transaction the answer could rest on rows that never commit.
	if _, nested := db.Statement.ConnPool.(gorm.TxCommitter); nested {
		return time.Time{}, false, errControlDeferred
	}
	var count int64
	err = db.Transaction(func(tx *gorm.DB) error {
		if tx.Dialector.Name() == "postgres" {
			// Wait out claims that passed the trigger before prepare committed.
			// Once drained, the stage keeps both old and new claimers fenced.
			// Wait with no other lock held: a writer may itself be waiting for an
			// activation step that wants the stage row below.
			if err := tx.Exec(`LOCK TABLE "command-delivery".commands IN SHARE MODE`).Error; err != nil {
				return errors.Join(errControlDeferred, err)
			}
		}
		var stage controljournal.ActivationStage
		err := tx.Clauses(clause.Locking{Strength: "SHARE"}).Where("tenant_id = ?", tenant).Take(&stage).Error
		if err != nil || stage.PreparedEpoch != stamp.Epoch || stage.PreparedRevision != stamp.Revision {
			return errors.Join(errControlDeferred, err)
		}
		now, err := rdb.WallNow(tx, time.Now)
		if err != nil {
			return errors.Join(errControlDeferred, err)
		}
		observed = now.UTC().Truncate(time.Microsecond)
		if tx.Dialector.Name() == "postgres" {
			if err := inspectHandoffGuard(tx); err != nil {
				return errors.Join(errControlDeferred, err)
			}
			var owner commandIdentity
			if err := tx.Where("tenant_id = ?", tenant).Take(&owner).Error; err != nil ||
				owner.Epoch != stamp.Epoch || owner.Revision != stamp.Revision || owner.State != controljournal.OwnerPrepared {
				return errors.Join(errControlDeferred, err)
			}
			if err := api.currentBinding(tx, owner.ActivationBinding, now); err != nil {
				return err
			}
		}
		idle, err := dispatchIdle(tx, tenant)
		if err != nil || !idle {
			count = 1
			return err
		}
		return tx.Model(&Command{}).Where("tenant_id = ? AND status = ?", tenant, CommandSent.String()).Count(&count).Error
	})
	// Release the routed connection before reading the instance registry.
	// The caller rechecks the binding under the owner lock before signing.
	if err == nil && count == 0 {
		err = api.shadowClear(ctx, cleared)
	}
	return observed, err == nil && count == 0, err
}

// legacyDispatchGuardDormant checks the v1.16 guard that overlapping v1.16
// readiness probes still compare: installed, disabled and unchanged.
func legacyDispatchGuardDormant(tx *gorm.DB) (bool, error) {
	var guards int
	err := tx.Raw(`SELECT count(*) FROM pg_catalog.pg_trigger t
		JOIN pg_catalog.pg_proc p ON p.oid = t.tgfoid
		WHERE t.tgrelid = '"command-delivery".commands'::regclass AND t.tgname = 'dc_enforce_dispatch_control'
		AND t.tgenabled = 'D' AND t.tgtype = 23 AND t.tgqual IS NULL AND t.tgattr::text = ''
		AND NOT t.tgisinternal AND t.tgnargs = 0 AND NOT p.prosecdef AND p.proconfig IS NULL
		AND p.oid = '"command-delivery".dc_require_dispatch_control()'::regprocedure
		AND p.prosrc = ?`, dispatchGuardFunctionSource).Scan(&guards).Error
	return guards == 1, err
}
