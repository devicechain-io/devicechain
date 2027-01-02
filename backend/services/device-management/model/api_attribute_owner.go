// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/attrprotocol"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/entity"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	attributeWriteAttempts        = 5
	attributeWriteJitterMin       = 10 * time.Millisecond
	attributeWriteJitterMax       = 80 * time.Millisecond
	attributeWriteDeadlockRetries = 2
)

var errAttributeRowBusy = errors.New("device attribute row busy")

// AttributeWriteBusyError refuses an exhausted write without committing any of it.
// Return it directly so graphql-go sees the same Extensions hook as ConfigurationRefusal.
type AttributeWriteBusyError struct{}

func (*AttributeWriteBusyError) Error() string   { return "device attributes are busy; retry the write" }
func (*AttributeWriteBusyError) Retryable() bool { return true }
func (*AttributeWriteBusyError) Extensions() map[string]any {
	return map[string]any{"code": "ATTRIBUTE_WRITE_BUSY"}
}

// AttributePatch is applied in bytewise key, then scope order. An unset carries
// only Scope and Key. SkipUnchanged preserves restore/import's no-op semantics.
type AttributePatch []AttributeOp
type AttributeOp struct {
	Scope, Key, ValueType string
	Value                 *string
	LastUpdated           time.Time
	Unset, SkipUnchanged  bool
}
type AttributeChange struct {
	Scope, Key   string
	Before       []EntityAttribute // nil means absent; duplicates are retained, never hidden.
	After        *EntityAttribute
	RowsAffected int64
	Generation   int64
}
type AttributeReceipt struct {
	activation   control.Activation
	controlRows  []controljournal.Row
	controlProof *attributeControlProof
	Changes      []AttributeChange
	Duplicates   bool
	RowsAffected int64
}

var (
	deviceAttributeLockWait       = promauto.NewHistogramVec(prometheus.HistogramOpts{Name: "device_attribute_lock_wait_seconds", Help: "Time spent acquiring a device attribute advisory lock."}, []string{"path"})
	deviceAttributeWriteYields    = promauto.NewCounterVec(prometheus.CounterOpts{Name: "device_attribute_write_yields_total", Help: "Device attribute row-lock yields and exhausted writes."}, []string{"path", "result"})
	deviceAttributeWriteDeadlocks = promauto.NewCounterVec(prometheus.CounterOpts{Name: "device_attribute_write_deadlocks_total", Help: "Deadlocks encountered by device attribute transactions."}, []string{"path"})
	// Test-only observation points. Nil in production; tests must not install them in parallel.
	attributeBeforeCommitHook func(*gorm.DB) error
	attributeAfterReadHook    func(*gorm.DB) error
	// attributeYieldHook runs after a busy attempt has rolled back and before the retry sleep.
	attributeYieldHook func(attempt int)
)

func init() {
	for _, path := range []string{"set", "unset", "restore", "copy", "delete", "import", "repair"} {
		deviceAttributeLockWait.WithLabelValues(path)
		deviceAttributeWriteDeadlocks.WithLabelValues(path)
		for _, result := range []string{"retried", "busy"} {
			deviceAttributeWriteYields.WithLabelValues(path, result)
		}
	}
}

type attributeTxContextKey struct{}
type attributeTxState struct {
	caller     context.Context
	activation *control.Activation
	floor      attributeWriteFloor
	barrier    membershipBarrier
	path       string
	owner      uint
	locked     bool
	pool       gorm.ConnPool

	outcomeSource *OutcomeSource
	outcomeCheck  func(*gorm.DB) error
}

func attributeRowError(err error) error {
	if rdb.IsLockNotAvailable(err) {
		return fmt.Errorf("%w: %v", errAttributeRowBusy, err)
	}
	return err
}

// A scoped device writer can see the owner, but cannot read arbitrary
// attribute or membership tables. Recheck that device under the caller's
// scope after locking it, on every pass. Use the tenant fact context only
// for that device's internal work, retaining the caller for hold admission.
func (api *Api) scopedAttributeWrite(tx *gorm.DB, kind, scope string, id uint) (*gorm.DB, error) {
	ctx := tx.Statement.Context
	if _, limited := auth.ScopeFromContext(ctx); !limited || !attributeClaimsEnabled || !attributeOriginStamped(kind, scope) {
		return tx, nil
	}
	if _, err := auth.AuthorizeScoped(ctx, auth.DeviceWrite); err != nil {
		return nil, err
	}
	fact := tx.WithContext(controlFactContext(ctx))
	if err := lockAttributeOwnerTx(ctx, fact, kind, id); err != nil {
		return nil, err
	}
	if err := tx.Select("id").First(&Device{}, id).Error; err != nil {
		return nil, err
	}
	active, err := api.attributeActivation(tx, api.RDB.EvidencePlacementOf(ctx))
	if err != nil {
		return nil, err
	}
	if active.Mode != control.ModeEnforce || !active.Verified {
		return nil, auth.ErrScopeUnsupported
	}
	state := ctx.Value(attributeTxContextKey{}).(*attributeTxState)
	state.caller, state.activation = ctx, &active
	return fact, nil
}

func (api *Api) runDeviceAttributeTx(ctx context.Context, path string, fn func(tx *gorm.DB) error) error {
	// The next attempt of a write makes its own request, so a cancelled one is retryable too.
	return holdRetry(retryAttributeTx(ctx, path, func() error {
		state := &attributeTxState{path: path}
		attemptCtx := context.WithValue(ctx, attributeTxContextKey{}, state)
		if attributeClaimsEnabled {
			state.floor.placement = api.RDB.EvidencePlacementOf(attemptCtx)
		}
		db := api.passDB(attemptCtx)
		// A delete waiting behind prepare must see the newly committed outbox row.
		readsReplacement := path == "delete" && api.Replacement != nil
		err := db.Transaction(func(tx *gorm.DB) error {
			if err := fn(tx); err != nil {
				return err
			}
			if len(state.barrier.joins) > 0 {
				return errPrepareMembership
			}
			if state.barrier.pending != nil {
				return errHoldChanged
			}
			if attributeBeforeCommitHook != nil {
				if err := attributeBeforeCommitHook(tx); err != nil {
					return err
				}
			}
			if err := api.recheckAttributeWriteFloor(tx, state.floor); err != nil {
				return err
			}
			if state.outcomeCheck != nil {
				return state.outcomeCheck(tx)
			}
			return nil
		}, attributeActivationTx(db, attributeClaimsEnabled || readsReplacement)...)
		if err == nil {
			return nil
		}
		if row := state.barrier.delivery; row != nil {
			if deliveryErr := api.deliverHold(ctx, *row); deliveryErr != nil {
				return deliveryErr
			}
			return err
		}
		if errors.Is(err, errPrepareMembership) {
			return api.commitMembership(ctx, state, fn)
		}
		if state.barrier.pending != nil && !retryHoldWrite(err) {
			return api.cancelRefusedHold(ctx, *state.barrier.pending, err)
		}
		return err
	}), errHoldChanged, errHoldCancelled)
}

func retryAttributeTx(ctx context.Context, path string, run func() error) error {
	deadlocks := 0
	for attempt := 0; attempt < attributeWriteAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := run()
		switch {
		case err == nil:
			return nil
		case attributeClaimsEnabled && rdb.IsLockNotAvailable(err):
			return fmt.Errorf("%w: %w", ErrControlClaimsBusy, err)
		case errors.Is(err, errAttributeRowBusy):
			if attempt == attributeWriteAttempts-1 {
				deviceAttributeWriteYields.WithLabelValues(path, "busy").Inc()
				return &AttributeWriteBusyError{}
			}
			deviceAttributeWriteYields.WithLabelValues(path, "retried").Inc()
			if attributeYieldHook != nil {
				attributeYieldHook(attempt)
			}
		case errors.Is(err, errConfigurationDeclarationMoved):
			// Every attempt re-reads the declaration, so the next one validates against the
			// version that moved it. The bound still holds against a publish storm.
			if attempt == attributeWriteAttempts-1 {
				return err
			}
		case rdb.IsDeadlock(err):
			deviceAttributeWriteDeadlocks.WithLabelValues(path).Inc()
			if deadlocks >= attributeWriteDeadlockRetries || attempt == attributeWriteAttempts-1 {
				return err
			}
			deadlocks++
		default:
			return err
		}
		delay := attributeWriteJitterMin + time.Duration(rand.Int64N(int64(attributeWriteJitterMax-attributeWriteJitterMin)+1))
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	panic("unreachable device attribute retry exhaustion")
}

// lockDeviceAttributes calls the ONE SQL definition of the key. Missing migration
// is a hard error. Never implement or change the hash in Go.
func lockDeviceAttributes(ctx context.Context, tx *gorm.DB, id uint) error {
	if tx == nil || tx.Statement == nil {
		return errors.New("device attribute protocol requires a transaction")
	}
	if _, ok := tx.Statement.ConnPool.(gorm.TxCommitter); !ok {
		return errors.New("device attribute protocol requires a transaction")
	}
	// 🔴 ONLY INSIDE runDeviceAttributeTx. The runner is what carries the one-device state, the
	// bounded retry on a busy row and the post-commit discipline; a plain Transaction has none of
	// them, so a lock taken there is refused rather than quietly given a fresh state.
	state, _ := tx.Statement.Context.Value(attributeTxContextKey{}).(*attributeTxState)
	if state == nil {
		return errors.New("device attribute protocol requires runDeviceAttributeTx")
	}
	// No device lock after the control claims lock (api_control_claims.go).
	if err := controlClaimLockOrderOK(tx, ""); err != nil {
		return err
	}
	if state.locked && state.owner != id {
		return errors.New("device attribute transaction cannot own two devices")
	}
	if tx.Dialector.Name() != "postgres" {
		state.owner, state.locked, state.pool = id, true, tx.Statement.ConnPool
		return nil
	}
	path := state.path
	reacquire := state.locked && state.owner == id
	started := time.Now()
	err := acquireDeviceAttributeLock(tx, id)
	if !reacquire {
		// A same-owner re-acquire is free (the transaction already holds the lock); observing it
		// would skew the wait histogram toward zero.
		deviceAttributeLockWait.WithLabelValues(path).Observe(time.Since(started).Seconds())
	}
	if err != nil {
		return err
	}
	// Reacquire and mark even for the same owner: ROLLBACK TO SAVEPOINT can undo
	// both database effects without undoing the Go state. Never trust that cache.
	if err := tx.Exec(attrprotocol.MarkerSQL+deviceOwnerColumnSQL, id).Error; err != nil {
		return err
	}
	state.owner, state.locked, state.pool = id, true, tx.Statement.ConnPool
	return nil
}

func acquireDeviceAttributeLock(tx *gorm.DB, id uint) error {
	return tx.Exec(`SELECT "device-management".dc_entity_attr_lock('device', ?)`, id).Error
}

// deviceOwnerSetting names, transaction-locally, the device whose K_dev this transaction
// most recently took. It is set right after the lock and, like the lock, is undone by a
// ROLLBACK TO SAVEPOINT taken before it (a local setting reverts with its subtransaction),
// so assertMembershipDeviceOwner can read it instead of scanning pg_locks: that view
// copies the server's whole lock table under every lock-partition lock, on every write.
const deviceOwnerSetting = "devicechain.attr_device"

// deviceOwnerColumnSQL sets that setting. The lock helpers append it to the protocol
// marker's SELECT, so both are set by one statement right after K_dev is granted.
const deviceOwnerColumnSQL = ", set_config('" + deviceOwnerSetting + "', CAST(CAST(? AS bigint) AS text), true)"

type createdDeviceMembershipOwnerKey struct{}
type createdDeviceMembershipOwner struct {
	id   uint
	pool gorm.ConnPool
}

// lockCreatedDeviceForMembership is only for IDs inserted by the current create
// transaction, before enrollment. Those IDs are not yet visible to other writers.
// Batch creation can own several new devices; it must not relax the attribute
// runner's one-existing-device rule or manufacture an attribute writer state.
// No attributes are written here, so no writer-protocol marker is needed.
func lockCreatedDeviceForMembership(tx *gorm.DB, id uint) (*gorm.DB, error) {
	if tx == nil || tx.Statement == nil {
		return nil, errors.New("new device membership requires a transaction")
	}
	if _, ok := tx.Statement.ConnPool.(gorm.TxCommitter); !ok {
		return nil, errors.New("new device membership requires a transaction")
	}
	if err := controlClaimLockOrderOK(tx, ""); err != nil {
		return nil, err
	}
	if tx.Dialector.Name() == "postgres" {
		if err := acquireDeviceAttributeLock(tx, id); err != nil {
			return nil, err
		}
		if err := tx.Exec("SELECT TRUE"+deviceOwnerColumnSQL, id).Error; err != nil {
			return nil, err
		}
	}
	owner := createdDeviceMembershipOwner{id: id, pool: tx.Statement.ConnPool}
	return tx.WithContext(context.WithValue(tx.Statement.Context, createdDeviceMembershipOwnerKey{}, owner)), nil
}

// tryLockDeviceAttributes is lockDeviceAttributes without the wait: it answers false, having taken and
// marked nothing, when another transaction holds the device's lock. A fleet operation's posting transaction
// uses it so it never queues ahead of an interactive writer. The key is the same one (the try function
// repeats the hash, and a test holds the two in step). When it answers true the transaction owns the device
// and carries the writer-protocol marker exactly as if lockDeviceAttributes had run, so the primitive's own
// later acquire of the same lock is a free re-acquire.
func tryLockDeviceAttributes(ctx context.Context, tx *gorm.DB, id uint) (bool, error) {
	if tx == nil || tx.Statement == nil {
		return false, errors.New("device attribute protocol requires a transaction")
	}
	if _, ok := tx.Statement.ConnPool.(gorm.TxCommitter); !ok {
		return false, errors.New("device attribute protocol requires a transaction")
	}
	state, _ := tx.Statement.Context.Value(attributeTxContextKey{}).(*attributeTxState)
	if state == nil {
		return false, errors.New("device attribute protocol requires runDeviceAttributeTx")
	}
	if err := controlClaimLockOrderOK(tx, ""); err != nil {
		return false, err
	}
	if state.locked && state.owner != id {
		return false, errors.New("device attribute transaction cannot own two devices")
	}
	if tx.Dialector.Name() != "postgres" {
		state.owner, state.locked, state.pool = id, true, tx.Statement.ConnPool
		return true, nil
	}
	var got bool
	if err := tx.WithContext(tx.Statement.Context).Raw(`SELECT "device-management".dc_entity_attr_try_lock('device', ?)`, id).Scan(&got).Error; err != nil {
		return false, err
	}
	if !got {
		return false, nil
	}
	if err := tx.Exec(attrprotocol.MarkerSQL+deviceOwnerColumnSQL, id).Error; err != nil {
		return false, err
	}
	state.owner, state.locked, state.pool = id, true, tx.Statement.ConnPool
	return true, nil
}

// lockAttributeOwnerTx may precede declaration discovery, which itself reads the
// device. The primitive reuses that lock in the same attempt. A runner transaction
// never locks two devices, including copy's source and target.
func lockAttributeOwnerTx(ctx context.Context, tx *gorm.DB, entityType string, id uint) error {
	if entityType != string(entity.TypeDevice) {
		return nil
	}
	state, _ := tx.Statement.Context.Value(attributeTxContextKey{}).(*attributeTxState)
	if state != nil && state.locked {
		if state.owner != id {
			return errors.New("device attribute transaction cannot own two devices")
		}
	}
	if err := lockDeviceAttributes(ctx, tx, id); err != nil {
		return err
	}
	// Row 2: the device must still exist. On Postgres FOR KEY SHARE also makes a hard
	// DELETE of the device row — from any pod version, or from tenant purge — wait for
	// this transaction. The existence check runs on every dialect so a write never
	// creates attributes for a device deleted after its token was resolved.
	var device Device
	read := tx.Select("id")
	if tx.Dialector.Name() == "postgres" {
		read = read.Clauses(clause.Locking{Strength: "KEY SHARE"})
	}
	if err := read.First(&device, id).Error; err != nil {
		return err
	}
	if state != nil {
		state.owner, state.locked = id, true
	}
	return nil
}

func attributeWillApply(op AttributeOp, before []EntityAttribute) bool {
	if !op.SkipUnchanged {
		return true
	}
	if op.Unset {
		return len(before) != 0
	}
	return len(before) != 1 || before[0].ValueType != op.ValueType || before[0].Value != rdb.NullStrOf(op.Value)
}

// applyAttributePatchTx is the ONLY code that writes EntityAttribute rows (set/unset) on a device.
//
// stamp is the ORIGIN of the write (ADR-088 C1), recorded on the generation head of every device
// SHARED op the patch bumps; every other op's bump (another scope; a patch can mix them) clears
// the head's origin. A patch with a device SHARED op and an invalid stamp is refused before
// anything is read or written: the class is recorded, never guessed.
func (api *Api) applyAttributePatchTx(ctx context.Context, tx *gorm.DB, entityType string, entityId uint, patch AttributePatch, stamp control.Stamp, attempts ...attributeControlAttempt) (*AttributeReceipt, error) {
	shared := false
	for _, op := range patch {
		if attributeOriginStamped(entityType, op.Scope) {
			if err := stamp.Validate(); err != nil {
				return nil, fmt.Errorf("a device SHARED attribute write needs a valid origin stamp: %w", err)
			}
			shared = true
			break
		}
	}
	ops := slices.Clone(patch)
	slices.SortStableFunc(ops, func(a, b AttributeOp) int {
		return cmp.Or(strings.Compare(a.Key, b.Key), strings.Compare(a.Scope, b.Scope))
	})
	receipt := &AttributeReceipt{Changes: make([]AttributeChange, 0, len(ops))}
	if len(ops) == 0 {
		if err := lockAttributeOwnerTx(ctx, tx, entityType, entityId); err != nil {
			return nil, err
		}
		return receipt, nil
	}
	pairs := make([][]any, 0, len(ops))
	for _, op := range ops {
		pairs = append(pairs, []any{op.Scope, op.Key})
	}
	before, err := readAttributeBeforeImageTx(ctx, tx, entityType, entityId, pairs)
	if err != nil {
		return nil, err
	}
	if attributeAfterReadHook != nil {
		if err := attributeAfterReadHook(tx); err != nil {
			return nil, err
		}
	}
	images := map[[2]string][]EntityAttribute{}
	for _, row := range before {
		key := [2]string{row.Scope, row.AttrKey}
		images[key] = append(images[key], row)
		if len(images[key]) > 1 {
			receipt.Duplicates = true
		}
	}
	if shared && (len(attempts) == 0 || !attempts[0].edge) {
		for _, op := range ops {
			if op.Key == edgeRulesKey && op.Scope == string(AttributeScopeShared) &&
				(api.EdgeAlarmsWriter != nil || enrolledEdgePlan(images[[2]string{op.Scope, op.Key}])) {
				return nil, errEdgeReserved
			}
		}
	}
	effect := control.Effect{Kind: control.KindDirect, Stamp: stamp}
	var capture attributeControlCapture
	var incarnation *rdb.TenantIncarnation
	var admitted map[string]controljournal.Row
	var read *attributeControlRead
	if len(attempts) > 0 {
		effect.Kind, read = attempts[0].kind, attempts[0].read
	}
	required := len(attempts) > 0 && attempts[0].requireClaims
	if required && (!shared || !attributeClaimsEnabled) {
		return nil, errControlDeferred
	}
	if shared && attributeClaimsEnabled {
		state, _ := tx.Statement.Context.Value(attributeTxContextKey{}).(*attributeTxState)
		var active control.Activation
		if state != nil && state.caller != nil {
			active = *state.activation
		} else {
			active, err = api.attributeActivation(tx, api.RDB.EvidencePlacementOf(tx.Statement.Context))
			if err != nil {
				return nil, err
			}
			if state != nil {
				state.activation = &active
			}
		}
		if required && active.Mode != control.ModeEnforce {
			return nil, errControlDeferred
		}
		if active.Mode == control.ModeEnforce {
			if len(attempts) > 0 && attempts[0].facet && !facetClaimsEnabled {
				return nil, errControlDeferred
			}
			receipt.activation = active
			// The first change of a repeated key must differ from the
			// original image. One decision covers all its writes.
			var keys []string
			for _, op := range ops {
				if op.Scope == string(AttributeScopeShared) && attributeWillApply(op, images[[2]string{op.Scope, op.Key}]) {
					keys = append(keys, op.Key)
				}
			}
			if len(ops) > 0 {
				if state, _ := tx.Statement.Context.Value(attributeTxContextKey{}).(*attributeTxState); state != nil {
					if err := state.barrier.bind(api, tx, entityId, stamp.Writer, ops); err != nil {
						return nil, err
					}
				}
				capture, err = api.lockedAttributeControl(tx, entityId, active)
				if err != nil {
					return nil, err
				}
			}
			if len(keys) != 0 {
				keys = slices.Compact(keys)
				admitted = make(map[string]controljournal.Row, len(keys))
				for _, key := range keys {
					row := attributeControlRow(entityId, key, effect, capture.decision(entityId, key, effect), capture)
					row.Incarnation = capture.snapshot.version.incarnation
					admitted[key] = row
				}
				if err := api.admitAttributeKeys(tx, keys, admitted, active); err != nil {
					return nil, err
				}
			}
		}
	}
	if shared && admitted == nil && api.ControlJournal != nil {
		capture = api.captureAttributeControl(ctx, tx, read)
		if capture.snapshot.version.incarnation.Known {
			receipt.controlProof = &attributeControlProof{placement: capture.placement,
				version: capture.snapshot.version, scopes: capture.snapshot.coverage.groupScopes}
		}
		var writeCtx context.Context
		writeCtx, incarnation = rdb.ObserveTenantIncarnation(tx.Statement.Context)
		tx = tx.WithContext(writeCtx)
	}
	for _, op := range ops {
		key := [2]string{op.Scope, op.Key}
		change := AttributeChange{Scope: op.Scope, Key: op.Key, Before: slices.Clone(images[key])}
		value := rdb.NullStrOf(op.Value)
		apply := attributeWillApply(op, change.Before)
		var row controljournal.Row
		observe := apply && (incarnation != nil || admitted != nil) && op.Scope == string(AttributeScopeShared)
		if observe && admitted != nil {
			var ok bool
			if row, ok = admitted[op.Key]; !ok {
				return nil, errControlDeferred
			}
		} else if observe {
			row = attributeControlRow(entityId, change.Key, effect, capture.decision(entityId, op.Key, effect), capture)
		}
		if op.Unset {
			if apply {
				result := tx.Where("entity_type = ? AND entity_id = ? AND scope = ? AND attr_key = ?", entityType, entityId, op.Scope, op.Key).Delete(&EntityAttribute{})
				if result.Error != nil {
					return nil, result.Error
				}
				change.RowsAffected = result.RowsAffected
			}
			images[key] = nil
		} else {
			if !apply {
				row := change.Before[0]
				change.After = &row
			} else {
				row := &EntityAttribute{EntityType: entityType, EntityId: entityId, Scope: op.Scope, AttrKey: op.Key, ValueType: op.ValueType, Value: value, LastUpdated: op.LastUpdated}
				if err := upsertAttributeOnTx(tx, row); err != nil {
					return nil, err
				}
				change.After, change.RowsAffected = row, 1
			}
			images[key] = []EntityAttribute{*change.After}
		}
		if entityType == string(entity.TypeDevice) {
			// Restore/copy SkipUnchanged no-ops wrote nothing and must not bump.
			// An ordinary unset of an absent key is still a protocol operation.
			if !op.SkipUnchanged || change.RowsAffected > 0 {
				var origin *control.Stamp
				if attributeOriginStamped(entityType, op.Scope) {
					origin = &stamp
				}
				change.Generation, err = bumpAttributeGenerationTx(tx, entityId, op.Scope, op.Key, origin)
			} else {
				change.Generation, _, err = attributeGeneration(tx, entityId, op.Scope, op.Key)
			}
			if err != nil {
				return nil, err
			}
		}
		if observe && (!op.SkipUnchanged || change.RowsAffected > 0) {
			row.EffectID = attributeControlID(entityId, change.Scope, change.Generation)
			if incarnation != nil {
				row.Incarnation = *incarnation
			}
			receipt.controlRows = append(receipt.controlRows, row)
		}
		receipt.RowsAffected += change.RowsAffected
		receipt.Changes = append(receipt.Changes, change)
	}
	return receipt, nil
}

// attributeOriginStamped reports whether a write to this entity type and scope records its origin
// on the generation head: a device's SHARED attributes, the desired configuration.
func attributeOriginStamped(entityType, scope string) bool {
	return entityType == string(entity.TypeDevice) && scope == string(AttributeScopeShared)
}

// attributeStampFor is the origin stamp of an attribute write made under the caller's verified
// token. A token that names nobody gives a stamp that fails Validate.
func attributeStampFor(ctx context.Context) control.Stamp {
	claims, _ := auth.ClaimsFromContext(ctx)
	return control.Stamp{Class: control.FromClaims(claims, false), Writer: control.WriterFor(claims)}
}

// upsertAttributeOnTx lets the database serialize competing writes to a live key.
// RETURNING preserves stored identity and creation time. Only the owner calls it.
func upsertAttributeOnTx(db *gorm.DB, row *EntityAttribute) error {
	return db.Clauses(clause.OnConflict{
		Columns:     []clause.Column{{Name: "tenant_id"}, {Name: "entity_type"}, {Name: "entity_id"}, {Name: "scope"}, {Name: "attr_key"}},
		TargetWhere: clause.Where{Exprs: []clause.Expression{clause.Expr{SQL: "deleted_at IS NULL"}}},
		DoUpdates:   clause.AssignmentColumns([]string{"value_type", "value", "last_updated", "updated_at"}),
	}, clause.Returning{}).Create(row).Error
}

// Non-device families retain their transaction semantics without device locks or retries.
func (api *Api) runAttributeEntityTx(ctx context.Context, entityType, path string, fn func(*gorm.DB) error) error {
	if entityType == string(entity.TypeDevice) {
		return api.runDeviceAttributeTx(ctx, path, fn)
	}
	return api.RDB.DB(ctx).Transaction(fn)
}

// Keep lock acquisition and the before-image read adjacent: the receipt describes
// the image protected by this attempt's owner lock, never a pre-lock snapshot.
func readAttributeBeforeImageTx(ctx context.Context, tx *gorm.DB, entityType string, entityId uint, pairs [][]any) ([]EntityAttribute, error) {
	var before []EntityAttribute
	read := tx.Where("entity_type = ? AND entity_id = ?", entityType, entityId).Where("(scope, attr_key) IN ?", pairs).Order("id")
	if entityType == string(entity.TypeDevice) && tx.Dialector.Name() == "postgres" {
		read = read.Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"})
	}
	if err := lockAttributeOwnerTx(ctx, tx, entityType, entityId); err != nil {
		return nil, err
	}
	err := read.Find(&before).Error
	return before, attributeRowError(err)
}
