// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const attributeControlReadBudget = 100 * time.Millisecond

// Tests exercise the enforcing writer in isolation. A dormant writer must
// never wait on a policy read, even when the observation sink is unavailable.
var (
	// Protocol 3 remains closed. Only the isolated budget test opens
	// this seam to exercise reservation rollback for a future facet writer.
	facetClaimsEnabled     = false
	attributeClaimsEnabled = control.Enforced
	attributeBoundary      = (*controljournal.Journal).BoundaryFor
	errControlDeferred     = errors.New("control admission could not be verified, retry the write")
	// errAbortProjectionMismatch refuses an ABORT whose projection no longer
	// matches the release it would restore. It is a deferral like any other.
	errAbortProjectionMismatch = fmt.Errorf("%w: the projection does not match the release an abort would restore", errControlDeferred)
)

// attributeActivationTx pins PostgreSQL transactions that can read activation to
// READ COMMITTED so the reads see the state admitted by the owner fence. Dormant
// writers and other dialects keep their defaults. A savepoint inherits the outer
// transaction's isolation, which lockAttributeActivation still checks.
func attributeActivationTx(db *gorm.DB, readsActivation bool) []*sql.TxOptions {
	if !readsActivation || db.Dialector.Name() != "postgres" {
		return nil
	}
	if _, nested := db.Statement.ConnPool.(gorm.TxCommitter); nested {
		return nil
	}
	return []*sql.TxOptions{{Isolation: sql.LevelReadCommitted}}
}

// Read the owning store's committed projection under the same transaction as
// the effect. A prepared transition fences writes, it never authorizes one.
func (api *Api) attributeActivation(tx *gorm.DB, route rdb.EvidencePlacement) (control.Activation, error) {
	if !attributeClaimsEnabled {
		return control.Activation{}, nil
	}
	if state, _ := tx.Statement.Context.Value(attributeTxContextKey{}).(*attributeTxState); state != nil && state.floor.placement.Known {
		route = state.floor.placement
	}
	return api.readAttributeActivation(tx, route, true)
}

// A previously issued revision can be replayed without reading claim or
// policy evidence. It still has to pass the independent delivery hold.
func lockAttributeActivation(tx *gorm.DB, delivery bool) (*gorm.DB, string, error) {
	ctx := controlFactContext(tx.Statement.Context)
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" || core.IsSystemContext(ctx) {
		return nil, "", core.ErrNoTenant
	}
	db := tx.WithContext(ctx)
	// Take the same tenant key as the legacy-writer trigger before reading
	// any projection, even on a tenant's first activation. The reads below
	// must see the state the lock admits: under REPEATABLE READ a snapshot
	// taken before a transition committed would still read SHADOW, so any
	// isolation but READ COMMITTED defers, as the SQL guard refuses it.
	if db.Dialector.Name() == "postgres" {
		var fence struct {
			Acquired  bool
			Isolation string
		}
		if err := db.Raw("SELECT pg_try_advisory_xact_lock_shared(hashtextextended('dm:control:' || ?, 0)) AS acquired, current_setting('transaction_isolation') AS isolation", tenant).Scan(&fence).Error; err != nil {
			return nil, "", fmt.Errorf("%w: %w", errControlDeferred, err)
		}
		if !fence.Acquired || fence.Isolation != "read committed" {
			return nil, "", errControlDeferred
		}
	}
	if delivery {
		if err := controljournal.RequireDeliveryOpen(db, tenant); err != nil {
			return nil, "", errors.Join(errControlDeferred, err)
		}
	}
	return db, tenant, nil
}

// readAttributeActivation is attributeActivation without the dormant fast path. A writer never
// calls it directly: a dormant writer must not wait on a policy read. Claim mutation rounds pass
// delivery=false: they must still be able to settle their dispatch seals while a delivery hold
// stands, but they cannot issue a configuration delivery.
func (api *Api) readAttributeActivation(tx *gorm.DB, route rdb.EvidencePlacement, delivery bool) (control.Activation, error) {
	var active control.Activation
	db, tenant, err := lockAttributeActivation(tx, delivery && !attributeClaimsEnabled)
	if err != nil {
		return active, err
	}
	// An ordinary tenant ends here. Any other makes every check below. A dormant
	// build answers DownlinkMode with the statements it always issued.
	if attributeClaimsEnabled {
		if shadow, _, err := controljournal.ShadowTenant(db, tenant, delivery); err != nil {
			return active, fmt.Errorf("%w: %w", errControlDeferred, err)
		} else if shadow {
			return active, nil
		}
		if delivery {
			if err := controljournal.RequireDeliveryOpen(db, tenant); err != nil {
				return active, errors.Join(errControlDeferred, err)
			}
		}
	}
	var policy controlProjection
	result := db.Model(&controljournal.Policy{}).Select("tenant_id", "requested", "effective", "revision", "activation_epoch").
		Clauses(clause.Locking{Strength: "SHARE"}).Where("tenant_id = ?", tenant).Limit(1).Find(&policy)
	if result.Error != nil {
		return active, fmt.Errorf("%w: %w", errControlDeferred, result.Error)
	}
	var pending int64
	if err := db.Model(&controljournal.ActivationStage{}).Where("tenant_id = ?", tenant).Count(&pending).Error; err != nil {
		return active, fmt.Errorf("%w: %w", errControlDeferred, err)
	}
	if pending != 0 {
		return active, errControlDeferred
	}
	i, r, err := readControlOwner(db, tenant)
	if err != nil {
		return active, fmt.Errorf("%w: %w", errControlDeferred, err)
	}
	var live uint64
	if i.TenantId == "" {
		if r.TenantId != "" {
			return active, errControlDeferred
		}
		if result.RowsAffected == 0 {
			return active, nil
		}
		if policy.Effective != control.ModeShadow {
			return active, errControlDeferred
		}
	} else {
		if !i.matchesRelease(r) || !policy.matches(i) {
			return active, errControlDeferred
		}
		now, err := controlClaimNow(db)
		if err != nil {
			return active, fmt.Errorf("%w: %w", errControlDeferred, err)
		}
		// A tenant whose return to SHADOW is released has no signed placement any more.
		// Like one that never enforced, it writes wherever its rows are.
		if policy.Effective != control.ModeShadow {
			if live, err = api.controlWritePlacement(db.Statement.Context, i.binding(), route, now); err != nil {
				return active, errControlDeferred
			}
		}
		epoch, err := controlEpoch(db, tenant, now)
		if err != nil || epoch != i.ErasureEpoch {
			return active, errControlDeferred
		}
	}
	if policy.TenantId != tenant || policy.Revision < 0 {
		return active, errControlDeferred
	}
	if policy.Effective == control.ModeShadow && (policy.Requested == control.ModeInherit || policy.Requested == control.ModeShadow) && policy.ActivationEpoch == nil {
		return active, nil
	}
	if policy.Effective != control.ModeEnforce || policy.ActivationEpoch == nil || *policy.ActivationEpoch <= 0 || policy.Revision == 0 {
		return active, errControlDeferred
	}
	if state, _ := tx.Statement.Context.Value(attributeTxContextKey{}).(*attributeTxState); delivery && state != nil {
		state.floor.placement, state.floor.binding, state.floor.live = route, i.binding(), live
	}
	return control.Activation{Mode: control.ModeEnforce, Verified: true,
		PolicyStamp: control.PolicyStamp{Tenant: tenant, Epoch: *policy.ActivationEpoch, Revision: policy.Revision}}, nil
}

type attributeWriteFloor struct {
	placement              rdb.EvidencePlacement
	binding                controljournal.ActivationBinding
	live                   uint64
	admittedAt, validUntil time.Time
}

func (api *Api) checkAttributeWriteFloor(ctx context.Context, floor attributeWriteFloor, now time.Time) error {
	live, err := api.controlWritePlacement(ctx, floor.binding, floor.placement, now)
	if err != nil || live != floor.live || now.Before(floor.admittedAt) ||
		(!floor.validUntil.IsZero() && !now.Before(floor.validUntil)) {
		return errControlDeferred
	}
	return nil
}

// The owner, device and claim locks hold the stored inputs. They do not
// hold the live route or clock while the effect's SQL waits.
func (api *Api) recheckAttributeWriteFloor(tx *gorm.DB, floor attributeWriteFloor) error {
	if floor.binding.TenantId == "" {
		return nil
	}
	now, err := controlClaimNow(tx)
	if err != nil {
		return fmt.Errorf("%w: %w", errControlDeferred, err)
	}
	return api.checkAttributeWriteFloor(tx.Statement.Context, floor, now)
}

func controlWriteMarker(stamp control.PolicyStamp) string {
	return fmt.Sprintf("%d:%d:%s", stamp.Epoch, stamp.Revision, stamp.Tenant)
}

// lockedAttributeControl runs after K_device. Shared family and claims locks
// stabilize membership and the claim head until the write commits. Never use
// the asynchronous SHADOW prefetch as authority for a write.
func (api *Api) lockedAttributeControl(tx *gorm.DB, device uint, active control.Activation) (attributeControlCapture, error) {
	if err := api.lockAttributeControl(tx, device, active); err != nil {
		return attributeControlCapture{}, err
	}
	return api.readLockedAttributeControl(tx, device, active)
}

func (api *Api) lockAttributeControl(tx *gorm.DB, device uint, active control.Activation) error {
	ctx := controlFactContext(tx.Statement.Context)
	fact := tx.WithContext(ctx)
	if err := api.lockMembershipWriterFamily(ctx, fact, "device", device); err != nil {
		return fmt.Errorf("%w: %w", errControlDeferred, err)
	}
	state, _ := ctx.Value(attributeTxContextKey{}).(*attributeTxState)
	if state != nil && state.barrier.replay {
		if err := lockControlClaims(ctx, fact); err != nil {
			return err
		}
	} else if tx.Dialector.Name() == "postgres" {
		if err := fact.Exec("SELECT pg_advisory_xact_lock_shared(?)", controlClaimsKey(active.Tenant)).Error; err != nil {
			return fmt.Errorf("%w: %w", errControlDeferred, err)
		}
	}
	return nil
}

func (api *Api) readLockedAttributeControl(tx *gorm.DB, device uint, active control.Activation) (attributeControlCapture, error) {
	ctx := controlFactContext(tx.Statement.Context)
	fact := tx.WithContext(ctx)
	state, _ := ctx.Value(attributeTxContextKey{}).(*attributeTxState)
	pending, err := outstandingHold(fact)
	if err != nil {
		return attributeControlCapture{}, errControlDeferred
	}
	caller := tx.Statement.Context
	if state != nil && state.caller != nil {
		caller = state.caller
	}
	if pending.Phase == "COMMITTED" && state != nil && state.barrier.matches(caller, pending) {
		state.barrier.delivery = &pending
		return attributeControlCapture{}, errMembershipReplayed
	}
	if pending.Phase == holdPending {
		if state == nil || !state.barrier.matches(caller, pending) {
			return attributeControlCapture{}, errControlDeferred
		}
		state.barrier.pending = &pending
	}
	if state != nil && state.barrier.replay {
		now, err := controlClaimNow(fact)
		if err != nil {
			return attributeControlCapture{}, err
		}
		if err := state.barrier.verify(fact, now); err != nil {
			return attributeControlCapture{}, err
		}
	}
	capture := attributeControlCapture{at: time.Now(), placement: api.RDB.EvidencePlacementOf(ctx)}
	if err := api.readAttributeControlSnapshot(fact, active.Tenant, device, &capture.snapshot); err != nil {
		return attributeControlCapture{}, fmt.Errorf("%w: %w", errControlDeferred, err)
	}
	if !capture.snapshot.version.incarnation.Known {
		return attributeControlCapture{}, errControlDeferred
	}
	return capture, nil
}

func (api *Api) admitAttributeKeys(tx *gorm.DB, keys []string, rows map[string]controljournal.Row, active control.Activation) error {
	fact := tx.WithContext(controlFactContext(tx.Statement.Context))
	state, _ := fact.Statement.Context.Value(attributeTxContextKey{}).(*attributeTxState)
	if state == nil || state.floor.binding.TenantId != active.Tenant {
		return errControlDeferred
	}
	now, err := controlClaimNow(fact)
	if err != nil {
		return fmt.Errorf("%w: %w", errControlDeferred, err)
	}
	if err := api.checkAttributeWriteFloor(fact.Statement.Context, state.floor, now); err != nil {
		return err
	}
	state.floor.admittedAt = now
	for _, key := range keys {
		row := rows[key]
		row.TenantId, row.CapturedAt = active.Tenant, now
		action := attributeBoundary(api.ControlJournal, &row, active, active.PolicyStamp)
		if !active.Verified || row.Mode != control.ModeEnforce || row.Action != action ||
			row.TenantId != active.Tenant || row.PolicyRevisionSource != "DECISION" || row.PolicyRevision != active.Revision {
			return errControlDeferred
		}
		switch action {
		case control.ActionContinue:
			if until := row.Decision.ValidUntil; until != nil && (state.floor.validUntil.IsZero() || until.Before(state.floor.validUntil)) {
				state.floor.validUntil = *until
			}
			rows[key] = row
		case control.ActionRefuse:
			return &ConfigurationRefusal{Code: string(row.Decision.Reason), Message: fmt.Sprintf("a control claim covers attribute %q; nothing was written", key)}
		default:
			return errControlDeferred
		}
	}
	return markControlWrite(fact, active.PolicyStamp)
}

// A device cascade owns K_dev and the device row. An orphan batch rechecks
// owner absence in its DELETE. Neither changes desired state on a live device.
// Both must respect a prepared transition and use the current tenant stamp,
// and both pass the caller's current placement: a cleanup on a stale placement
// is deferred exactly like a configuration write.
func (api *Api) markAttributeCleanup(tx *gorm.DB, route rdb.EvidencePlacement) error {
	active, err := api.attributeActivation(tx, route)
	if err != nil || active.Mode != control.ModeEnforce {
		return err
	}
	return markControlWrite(tx.WithContext(controlFactContext(tx.Statement.Context)), active.PolicyStamp)
}

func markControlWrite(fact *gorm.DB, stamp control.PolicyStamp) error {
	if fact.Dialector.Name() == "postgres" {
		if err := fact.Exec("SELECT set_config('devicechain.control_write', ?, true)", controlWriteMarker(stamp)).Error; err != nil {
			return fmt.Errorf("%w: %w", errControlDeferred, err)
		}
	}
	return nil
}

type attributeControlAttempt struct {
	edge          bool
	kind          control.Kind
	read          *attributeControlRead
	requireClaims bool
	facet         bool
}

type attributeControlRead struct {
	placement rdb.EvidencePlacement
	livePool  gorm.ConnPool
	ready     chan struct{}
	deadline  time.Time
	snapshot  attributeControlSnapshot
	// waited is the writer's own record of a wait that ended without a
	// snapshot. Only the writer goroutine reads or writes it.
	waited control.Reason
}

type attributeControlSnapshot struct {
	version          attributeControlVersion
	coverage         *ControlCoverage
	unverifiedGroups bool
	failure          control.Reason
	// observed is the local clock when the snapshot was published. The
	// verdict's age is measured from here, never from a capture that began
	// before the read finished.
	observed time.Time
}

type attributeControlCapture struct {
	at        time.Time
	placement rdb.EvidencePlacement
	snapshot  attributeControlSnapshot
}

type attributeControlProof struct {
	placement rdb.EvidencePlacement
	version   attributeControlVersion
	scopes    []string
}

// Tests may park the business writer before the boundary to make the prefetch order explicit.
var attributeControlPrefetchHook func(<-chan struct{})

// Tests may delay the evidence reader itself, inside its budget.
var attributeControlReadHook func()

func (api *Api) attributeControlBudget() time.Duration {
	if api.attributeControlReadBudgetForTest != 0 {
		return api.attributeControlReadBudgetForTest
	}
	return attributeControlReadBudget
}

func (api *Api) attributeControlReaderEnabled() bool {
	return api.ControlJournal != nil && api.RDB.Database.Dialector.Name() == "postgres"
}

func (api *Api) prefetchAttributeControl(ctx context.Context, entityType, scope string, id uint) *attributeControlRead {
	if !attributeOriginStamped(entityType, scope) || !api.attributeControlReaderEnabled() {
		return nil
	}
	return api.startAttributeControl(ctx, id, false)
}

func (api *Api) startAttributeControl(ctx context.Context, id uint, bulk bool) *attributeControlRead {
	read := &attributeControlRead{placement: api.RDB.EvidencePlacementOf(ctx), ready: make(chan struct{})}
	if base := api.RDB.EvidenceStores()[read.placement.Group]; base != nil {
		read.livePool = base.Config.ConnPool
	}
	budget := api.attributeControlBudget()
	tenant, _ := core.TenantFromContext(ctx)
	switch {
	case ctx.Err() != nil:
		read.snapshot.failure = control.ReasonBudgetExhausted
	case read.livePool == nil || tenant == "":
		read.snapshot.failure = control.ReasonClaimStoreUnavailable
	default:
		deadline, ok := ctx.Deadline()
		if bulk {
			// fleetAttributeEvidence started the budget before it looked up the line.
			read.deadline = deadline
		} else if ok && time.Until(deadline) <= budget {
			read.snapshot.failure = control.ReasonBudgetExhausted
		} else if !api.commandEvidence.trySlot() {
			read.snapshot.failure = control.ReasonClaimStoreUnavailable
		}
	}
	if read.snapshot.failure != "" {
		close(read.ready)
		return read
	}
	// One 100 ms budget, including a bulk line's target lookup, scheduling and the writer's
	// join before its transaction (awaitAttributeControl). A retry of the
	// write reuses this read, so it cannot start a second budget.
	if read.deadline.IsZero() {
		read.deadline = time.Now().Add(budget)
	}
	go func() {
		readCtx, cancel := context.WithDeadline(core.WithTenant(context.Background(), tenant), read.deadline)
		defer cancel()
		var snapshot attributeControlSnapshot
		run := func() error {
			if attributeControlReadHook != nil {
				attributeControlReadHook()
			}
			return api.controlReadOnPlacement(readCtx, read.placement, func(tx *gorm.DB) error {
				return api.readAttributeControlSnapshot(tx, tenant, id, &snapshot)
			})
		}
		snapshot.failure = attributeReadFailure(func() error {
			if bulk {
				return api.commandEvidence.withSlotWithin(readCtx, run)
			}
			defer api.commandEvidence.releaseSlot()
			return run()
		})
		read.publish(snapshot)
	}()
	if attributeControlPrefetchHook != nil {
		attributeControlPrefetchHook(read.ready)
	}
	return read
}

func attributeReadFailure(read func() error) (reason control.Reason) {
	defer func() {
		if recover() != nil {
			reason = control.ReasonReaderPanic
		}
	}()
	err := read()
	switch {
	case err == nil:
		return ""
	case errors.Is(err, ErrControlProtocolUnsupported):
		return control.ReasonUnsupportedProtocol
	case rdb.IsLockNotAvailable(err) || rdb.IsStatementCanceled(err):
		return control.ReasonTimeout
	default:
		return controljournal.ClaimReadFailure(err).Reason
	}
}

func (api *Api) readAttributeControlSnapshot(tx *gorm.DB, tenant string, id uint, snapshot *attributeControlSnapshot) error {
	version, head, err := readAttributeControlVersion(tx, tenant)
	if err != nil {
		return err
	}
	coverage, err := controlCoverageForHead(tx, []uint{id}, version.at, head)
	if err != nil {
		return err
	}
	if err := version.readScopes(tx, id, coverage.groupScopes); err != nil {
		return err
	}
	device := coverage.Devices[id]
	for _, scope := range coverage.groupScopes {
		complete, err := version.scopeComplete(tx, api, scope)
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if complete {
			continue
		}
		snapshot.unverifiedGroups = true
		device.Claims = slices.DeleteFunc(device.Claims, func(claim *ControlClaim) bool {
			return claim.ScopeKind == string(ControlScopeGroupVersion) && claim.ScopeRef == scope
		})
		for _, claim := range coverage.groupClaims {
			if claim.ScopeRef == scope && !slices.ContainsFunc(device.Unresolved, func(c *ControlClaim) bool { return c.ID == claim.ID }) {
				device.Unresolved = append(device.Unresolved, claim)
			}
		}
	}
	snapshot.coverage, snapshot.version = coverage, version
	return nil
}

// publish hands the snapshot to the writer. A snapshot that arrives after the
// budget is a TIMEOUT, whatever it says: the budget is a promise to the writer,
// and a result that is late but published before the writer looks must not
// quietly extend it.
func (read *attributeControlRead) publish(snapshot attributeControlSnapshot) {
	defer close(read.ready)
	if now := time.Now(); now.After(read.deadline) {
		read.snapshot = attributeControlSnapshot{failure: control.ReasonTimeout}
	} else {
		snapshot.observed = now
		read.snapshot = snapshot
	}
}

// awaitAttributeControl joins a SHADOW prefetch before the caller opens its write
// transaction, so the wait never holds the device lock or a before-image row lock.
// It waits only for what is left of the budget set at launch, so a retry of the
// write cannot start a second one. Paths that read inside their own transaction (facet
// import, a bulk line of a tenant without claims) do not call it and keep a non-blocking
// capture.
func (api *Api) awaitAttributeControl(ctx context.Context, read *attributeControlRead) {
	if read == nil {
		return
	}
	select {
	case <-read.ready:
		return
	default:
	}
	timer := time.NewTimer(time.Until(read.deadline))
	defer timer.Stop()
	select {
	case <-read.ready:
	case <-ctx.Done():
		read.waited = control.ReasonBudgetExhausted
	case <-timer.C:
		read.waited = control.ReasonTimeout
	}
}

func (api *Api) captureAttributeControl(ctx context.Context, tx *gorm.DB, read *attributeControlRead) attributeControlCapture {
	capture := attributeControlCapture{at: time.Now(), placement: api.RDB.EvidencePlacementOf(ctx)}
	if read != nil {
		if read.livePool != tx.Config.ConnPool {
			// A move can occur after the caller opened the write transaction.
			// Do not let that write produce evidence on the new primary.
			capture.placement = rdb.EvidencePlacement{Group: -1, Known: true}
		} else if read.placement == capture.placement {
			select {
			case <-read.ready:
				capture.snapshot = read.snapshot
				return capture
			default:
			}
			if read.waited != "" {
				capture.snapshot.failure = read.waited
				return capture
			}
		} else {
			capture.placement = read.placement
		}
	}
	capture.snapshot.failure = control.ReasonWriteBoundaryUnverified
	return capture
}

func (c attributeControlCapture) decision(device uint, key string, effect control.Effect) control.Decision {
	if failure := c.snapshot.failure; failure != "" {
		return control.UnknownDecision(failure)
	}
	coverage := c.snapshot.coverage
	if coverage == nil || coverage.Devices[device] == nil {
		return control.UnknownDecision(control.ReasonInvalidEvidence)
	}
	admission, err := coverage.Devices[device].Admit(effect, key, coverage.At)
	// The locked path reads synchronously after capture began; a prefetch is
	// aged from its publication.
	observed := c.at
	if !c.snapshot.observed.IsZero() {
		observed = c.snapshot.observed
	}
	var decision control.Decision
	switch {
	case err != nil:
		decision = control.UnknownDecision(control.ReasonInvalidEvidence)
	case admission.Undecided && c.snapshot.unverifiedGroups:
		decision = control.UnknownDecision(control.ReasonWriteBoundaryUnverified)
	case admission.Undecided:
		decision = control.UnknownDecision(control.ReasonUnresolvedScope)
	case !coverage.At.Add(time.Since(observed)).Before(admission.ValidUntil):
		decision = control.UnknownDecision(control.ReasonVerdictExpired)
	default:
		decision = control.DecisionFromVerdict(admission.Verdict)
		decision.ValidUntil = &admission.ValidUntil
	}
	decision.ObservedAt = &coverage.At
	decision.Generation, decision.GenerationFrom = &coverage.Generation, control.GenerationSnapshot
	return decision
}

func attributeControlRow(device uint, key string, effect control.Effect, decision control.Decision,
	capture attributeControlCapture) controljournal.Row {
	return controljournal.Row{Stage: controljournal.StageAttributeObservation, Point: key,
		Device: strconv.FormatUint(uint64(device), 10), Class: effect.Stamp.Class, Kind: effect.Kind, Writer: effect.Stamp.Writer,
		CapturedAt: capture.at, Placement: capture.placement, Decision: decision, Baseline: controljournal.BaselineCommitted}
}

func attributeControlID(device uint, scope string, generation int64) string {
	return fmt.Sprintf("attribute/%d/%s/%d", device, scope, generation)
}

// finalizeAttributeControl verifies the captured verdict using versions and the DB
// clock alone. A later coverage result cannot replace the write's observation.
func (api *Api) finalizeAttributeControl(ctx context.Context, e controlObservedEffect) {
	audit := e.audit
	var at time.Time
	var invalid control.Reason
	if proof := audit.controlProof; proof != nil {
		for _, row := range audit.controlRows {
			if row.Decision.ValidUntil != nil {
				at, invalid = api.verifyAttributeControl(ctx, e, *proof, row.Incarnation)
				break
			}
		}
	}
	for i := range audit.controlRows {
		row := &audit.controlRows[i]
		if deadline := row.Decision.ValidUntil; deadline != nil {
			reason := invalid
			if reason == "" && !at.IsZero() && !at.Before(*deadline) {
				reason = control.ReasonVerdictExpired
			}
			if reason != "" {
				row.Decision.Result, row.Decision.Reason, row.Decision.ClaimToken = control.OutcomeUnknown, reason, ""
			}
		}
		row.TenantId = e.tenant
		if row.Action == "" {
			row.Action = api.ControlJournal.Boundary(row.Stage, row.Decision)
		}
		api.ControlJournal.Try(*row)
	}
}

func (api *Api) verifyAttributeControl(ctx context.Context, e controlObservedEffect, proof attributeControlProof,
	incarnation rdb.TenantIncarnation) (time.Time, control.Reason) {
	ctx, cancel := context.WithTimeout(core.WithTenant(ctx, e.tenant), api.attributeControlBudget())
	defer cancel()
	var version attributeControlVersion
	reason := attributeReadFailure(func() error {
		if api.RDB.EvidencePlacementOf(ctx) != proof.placement {
			return controljournal.ErrStoreUnavailable
		}
		check := func() error {
			return api.controlReadOnPlacement(ctx, proof.placement, func(tx *gorm.DB) error {
				var err error
				version, _, err = readAttributeControlVersion(tx, e.tenant)
				if err != nil {
					return err
				}
				return version.readScopes(tx, e.device, proof.scopes)
			})
		}
		if control.KindOf(e.stamp) == control.KindBulk && proof.version.present {
			return api.commandEvidence.withSlotWithin(ctx, check)
		}
		return api.commandEvidence.withSlot(check)
	})
	if reason != "" {
		return time.Time{}, reason
	}
	if !incarnation.Known {
		return version.at, control.ReasonWriteBoundaryUnverified
	}
	before := proof.version
	if !incarnation.Epoch.Equal(before.incarnation.Epoch) || !before.matches(version) ||
		api.RDB.EvidencePlacementOf(ctx) != proof.placement {
		return version.at, control.ReasonGenerationRaced
	}
	return version.at, ""
}

// ControlEnforced reads the same tenant release as the writer. Never
// report an incomplete transition as an active policy.
func (api *Api) ControlEnforced(ctx context.Context) (bool, error) {
	if !attributeClaimsEnabled {
		return false, nil
	}
	var active control.Activation
	db := api.passDB(ctx)
	err := db.Transaction(func(tx *gorm.DB) error {
		var err error
		active, err = api.attributeActivation(tx, api.RDB.EvidencePlacementOf(ctx))
		return err
	}, attributeActivationTx(db, true)...)
	return err == nil && active.Verified && active.Mode == control.ModeEnforce, err
}
