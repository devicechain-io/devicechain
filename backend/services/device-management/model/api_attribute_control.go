// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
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
	attributeClaimsEnabled = control.Enforced
	attributeBoundary      = (*controljournal.Journal).BoundaryFor
	errControlDeferred     = errors.New("control admission could not be verified, retry the write")
)

// Read the owning store's committed projection under the same transaction as
// the effect. A prepared transition fences writes, it never authorizes one.
func attributeActivation(tx *gorm.DB) (control.Activation, error) {
	var active control.Activation
	if !attributeClaimsEnabled {
		return active, nil
	}
	ctx := controlFactContext(tx.Statement.Context)
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" || core.IsSystemContext(ctx) {
		return active, core.ErrNoTenant
	}
	db := tx.WithContext(ctx)
	// FOR SHARE cannot lock an absent stage (or the first policy). Take
	// SHARE before either read. It allows concurrent writers but conflicts
	// with the ROW EXCLUSIVE taken by every prepare/commit stage mutation.
	// Defer immediately if a transition already owns the table.
	if db.Dialector.Name() == "postgres" {
		if err := db.Exec(`LOCK TABLE "device-management".control_activation_stages IN SHARE MODE NOWAIT`).Error; err != nil {
			return active, fmt.Errorf("%w: %w", errControlDeferred, err)
		}
	}
	var policy struct {
		TenantId        string
		Effective       control.Mode
		Revision        int64
		ActivationEpoch *int64
	}
	result := db.Model(&controljournal.Policy{}).Select("tenant_id", "effective", "revision", "activation_epoch").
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
	if result.RowsAffected == 0 {
		return active, nil // Inherits SHADOW.
	}
	if policy.TenantId != tenant || policy.Revision < 0 {
		return active, errControlDeferred
	}
	if policy.Effective == control.ModeShadow && policy.ActivationEpoch == nil {
		return active, nil
	}
	if policy.Effective != control.ModeEnforce || policy.ActivationEpoch == nil || *policy.ActivationEpoch <= 0 || policy.Revision == 0 {
		return active, errControlDeferred
	}
	return control.Activation{Mode: control.ModeEnforce, Verified: true,
		PolicyStamp: control.PolicyStamp{Tenant: tenant, Epoch: *policy.ActivationEpoch, Revision: policy.Revision}}, nil
}

func controlWriteMarker(stamp control.PolicyStamp) string {
	return fmt.Sprintf("%d:%d:%s", stamp.Epoch, stamp.Revision, stamp.Tenant)
}

// lockedAttributeControl runs after K_device. Shared family and claims locks
// stabilize membership and the claim head until the write commits. Never use
// the asynchronous SHADOW prefetch as authority for a write.
func (api *Api) lockedAttributeControl(tx *gorm.DB, device uint, active control.Activation) (attributeControlCapture, error) {
	ctx := controlFactContext(tx.Statement.Context)
	fact := tx.WithContext(ctx)
	if err := api.lockMembershipWriterFamily(ctx, fact, "device", device); err != nil {
		return attributeControlCapture{}, fmt.Errorf("%w: %w", errControlDeferred, err)
	}
	if tx.Dialector.Name() == "postgres" {
		if err := fact.Exec("SELECT pg_advisory_xact_lock_shared(?)", controlClaimsKey(active.Tenant)).Error; err != nil {
			return attributeControlCapture{}, fmt.Errorf("%w: %w", errControlDeferred, err)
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
	now, err := controlClaimNow(fact)
	if err != nil {
		return fmt.Errorf("%w: %w", errControlDeferred, err)
	}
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
			rows[key] = row
		case control.ActionRefuse:
			return &ConfigurationRefusal{Code: string(row.Decision.Reason), Message: "a control claim covers this attribute"}
		default:
			return errControlDeferred
		}
	}
	return markControlWrite(fact, active.PolicyStamp)
}

// A device cascade owns K_dev and the device row. An orphan batch rechecks
// owner absence in its DELETE. Neither changes desired state on a live device.
// Both must respect a prepared transition and use the current tenant stamp.
func markAttributeCleanup(tx *gorm.DB) error {
	active, err := attributeActivation(tx)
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
	kind          control.Kind
	read          *attributeControlRead
	requireClaims bool
}

type attributeControlRead struct {
	placement rdb.EvidencePlacement
	livePool  gorm.ConnPool
	ready     chan struct{}
	deadline  time.Time
	snapshot  attributeControlSnapshot
}

type attributeControlSnapshot struct {
	version          attributeControlVersion
	coverage         *ControlCoverage
	unverifiedGroups bool
	failure          control.Reason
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

func (api *Api) prefetchAttributeControl(ctx context.Context, entityType, scope string, id uint) *attributeControlRead {
	if api.ControlJournal == nil || !attributeOriginStamped(entityType, scope) ||
		api.RDB.Database.Dialector.Name() != "postgres" {
		return nil
	}
	read := &attributeControlRead{placement: api.RDB.EvidencePlacementOf(ctx), ready: make(chan struct{})}
	if base := api.RDB.EvidenceStores()[read.placement.Group]; base != nil {
		read.livePool = base.Config.ConnPool
	}
	tenant, _ := core.TenantFromContext(ctx)
	switch {
	case ctx.Err() != nil:
		read.snapshot.failure = control.ReasonBudgetExhausted
	case read.livePool == nil || tenant == "":
		read.snapshot.failure = control.ReasonClaimStoreUnavailable
	default:
		if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= attributeControlReadBudget {
			read.snapshot.failure = control.ReasonBudgetExhausted
		} else if !api.commandEvidence.trySlot() {
			read.snapshot.failure = control.ReasonClaimStoreUnavailable
		}
	}
	if read.snapshot.failure != "" {
		close(read.ready)
		return read
	}
	// One 100 ms budget from launch, including scheduling and any wait at
	// the write boundary. A retry cannot start a second wait budget.
	read.deadline = time.Now().Add(attributeControlReadBudget)
	go func() {
		defer close(read.ready)
		defer api.commandEvidence.releaseSlot()
		readCtx, cancel := context.WithDeadline(core.WithTenant(context.Background(), tenant), read.deadline)
		defer cancel()
		read.snapshot.failure = attributeReadFailure(func() error {
			return api.controlReadOnPlacement(readCtx, read.placement, func(tx *gorm.DB) error {
				return api.readAttributeControlSnapshot(tx, tenant, id, &read.snapshot)
			})
		})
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
		device.Claims = slices.DeleteFunc(device.Claims, func(claim ControlClaim) bool {
			return claim.ScopeKind == string(ControlScopeGroupVersion) && claim.ScopeRef == scope
		})
		for _, claim := range coverage.groupClaims {
			if claim.ScopeRef == scope && !slices.ContainsFunc(device.Unresolved, func(c ControlClaim) bool { return c.ID == claim.ID }) {
				device.Unresolved = append(device.Unresolved, claim)
			}
		}
	}
	snapshot.coverage, snapshot.version = coverage, version
	return nil
}

func (read *attributeControlRead) await(ctx context.Context) attributeControlSnapshot {
	// Prefer an already published snapshot, including a synchronous failure.
	select {
	case <-read.ready:
		return read.snapshot
	default:
	}
	select {
	case <-read.ready:
		return read.snapshot
	case <-ctx.Done():
		return attributeControlSnapshot{failure: control.ReasonBudgetExhausted}
	case <-time.After(time.Until(read.deadline)):
		return attributeControlSnapshot{failure: control.ReasonTimeout}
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
			capture.snapshot = read.await(ctx)
			return capture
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
	var decision control.Decision
	switch {
	case err != nil:
		decision = control.UnknownDecision(control.ReasonInvalidEvidence)
	case admission.Undecided && c.snapshot.unverifiedGroups:
		decision = control.UnknownDecision(control.ReasonWriteBoundaryUnverified)
	case admission.Undecided:
		decision = control.UnknownDecision(control.ReasonUnresolvedScope)
	case !coverage.At.Add(time.Since(c.at)).Before(admission.ValidUntil):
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
	ctx, cancel := context.WithTimeout(core.WithTenant(ctx, e.tenant), attributeControlReadBudget)
	defer cancel()
	var version attributeControlVersion
	reason := attributeReadFailure(func() error {
		if api.RDB.EvidencePlacementOf(ctx) != proof.placement {
			return controljournal.ErrStoreUnavailable
		}
		return api.commandEvidence.withSlot(func() error {
			return api.controlReadOnPlacement(ctx, proof.placement, func(tx *gorm.DB) error {
				var err error
				version, _, err = readAttributeControlVersion(tx, e.tenant)
				if err != nil {
					return err
				}
				return version.readScopes(tx, e.device, proof.scopes)
			})
		})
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
