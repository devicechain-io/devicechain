// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/governance"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// The control fence. Every control transition (start, pause, resume, abort, expire) runs the same
// protocol, and it is the ONLY way the dispatch state of an operation changes:
//
//	(a) autocommit a database-time control request marker, before taking any lock;
//	(b) BEGIN; take the operation's fence (K_op) EXCLUSIVE, waiting at most 15 s;
//	(c) read the operation row FOR UPDATE and check the transition is legal;
//	(d) apply it, bump the execution epoch, append the event;
//	(e) COMMIT, then autocommit a conditional clear of this request's marker.
//
// Every posting transaction takes the same fence SHARED and re-reads dispatch and epoch after it holds
// it, so once a control call returns, no line is applied under the old state. A wait that times out
// answers FENCE_PENDING without changing dispatch or lines, leaving the marker so the driver backs
// off for up to 30 s and the caller's retry can win. Other errors clear this request's marker too.
// The posting path never touches the operation row; the lock order is: fence, then operation row,
// then (start and resume only) the admission locks.

// Control refusals. They ride extensions.code.
const (
	FleetCodeFencePending           = "FENCE_PENDING"
	FleetCodeIllegalTransition      = "ILLEGAL_TRANSITION"
	FleetCodeContractDigestMismatch = "CONTRACT_DIGEST_MISMATCH"
	FleetCodeContractWidened        = "CONTRACT_WIDENED"
	FleetCodeThresholdStillExceeded = "THRESHOLD_STILL_EXCEEDED"
	// FleetCodeNotActivated is answered when snapshot writers have not converged, the database
	// does not enforce the device attribute writer protocol, or the tenant has orphaned attribute rows.
	FleetCodeNotActivated = "BULK_CHANGES_NOT_ACTIVATED"
	// FleetCodeActivationUnverified is answered when the orphaned-attribute check could not be
	// completed (it timed out, or the database failed): nothing is known to be wrong, and the
	// request may be retried.
	FleetCodeActivationUnverified = "ACTIVATION_CHECK_UNAVAILABLE"
	FleetCodeExpired              = "OPERATION_EXPIRED"

	// FleetCodeNewerThanServer refuses control that requires understanding the operation's protocol.
	FleetCodeNewerThanServer = "OPERATION_NEWER_THAN_SERVER"
)

// Pause reasons this release writes.
const (
	FleetPauseUser             = "USER"
	FleetAbortExpiredUnstarted = "EXPIRED_UNSTARTED"
	FleetAbortPlanningDropped  = "PLANNING_ABANDONED"
)

// Dispatch states and event kinds the control path writes.
const (
	FleetDispatchRunning    = string(ledger.DispatchRunning)
	FleetDispatchPaused     = string(ledger.DispatchPaused)
	FleetDispatchAborted    = string(ledger.DispatchAborted)
	FleetPostingCancelled   = string(ledger.PostingCancelled)
	FleetPostingPosted      = string(ledger.PostingPosted)
	fleetEventStart         = "START"
	fleetEventPause         = "PAUSE"
	fleetEventResume        = "RESUME"
	fleetEventAbort         = "ABORT"
	fleetEventHandover      = "HANDOVER"
	fleetEventExpire        = "EXPIRE"
	fleetStartAuthorities   = "device:write fleet:operate"
	fleetEvidenceClosedText = "CLOSED"
)

// fleetFenceWait bounds how long a control transition waits for the posters in flight. Each poster
// lives at most 8 s, so the wait has real margin. It is a variable only so a test can shorten it.
var fleetFenceWait = "15s"

// fleetActivationCheck is the posting-time check of the database guard; a variable only so a test of the
// transitions on a database that has no such guard (the SQLite fixtures) can stand in for it.
var fleetActivationCheck = CheckFleetOperationActivation

func fleetCheckWriterActivation(tx *gorm.DB, op *FleetOperation) error {
	if fleetHandedOver(op) {
		return nil
	}
	return fleetActivationCheck(tx)
}

// Fixed release budgets; tests may lower them to exercise upgrades and quota boundaries
// without inserting a million lines. These are not operator configuration.
var fleetAdmissionBudgets = struct {
	tenantDispatching, instanceDispatching, tenantEvidenceOpen, instanceEvidenceOpen int64
}{ledger.TenantDispatchingOperations, ledger.InstanceDispatchingOperations,
	ledger.TenantEvidenceOpenLines, ledger.InstanceEvidenceOpenLines}

// The bounded orphan scan is an activation gate, never part of a fenced transaction.
// A previous-release delete can leave these rows behind during a rolling upgrade;
// they cannot affect a live device's before-image, so posting does not repeat this scan.
func (api *Api) fleetCheckOrphans(ctx context.Context) error {
	if tenant, ok := core.TenantFromContext(ctx); !ok || tenant == "" {
		return errors.New("a bulk change needs a tenant in the context")
	}
	orphans, err := api.HasOrphanedDeviceAttributes(ctx)
	if err != nil {
		// Could not tell is neither answer: not "orphans remain" (the operator would wait for a
		// sweep that has nothing to do), and never "none remain".
		log.Warn().Err(err).Msg("Could not check for orphaned device attribute rows before a bulk change start or resume.")
		return fleetErr(FleetCodeActivationUnverified, "could not verify that no orphaned device attribute rows remain; retry")
	}
	if orphans {
		return fleetErr(FleetCodeNotActivated, "orphaned device attribute rows remain; the sweep removes them")
	}
	return nil
}

// OpenFleetActivationForTest replaces the activation check and returns the function that restores it.
func OpenFleetActivationForTest(check func(tx *gorm.DB) error) (restore func()) {
	prev := fleetActivationCheck
	fleetActivationCheck = check
	return func() { fleetActivationCheck = prev }
}

// ShortenFleetFenceWaitForTest sets the fence wait and returns the function that restores it.
func ShortenFleetFenceWaitForTest(wait string) (restore func()) {
	prev := fleetFenceWait
	fleetFenceWait = wait
	return func() { fleetFenceWait = prev }
}

// FleetApprover is who approves a contract at start: the sign-in name, the authorities that were
// checked, and the token's session identifier when the claims carry one.
type FleetApprover struct {
	Name        string
	Authorities string
	Session     string
	// permit says the person started the intent, not this one bulk change. Only RunIntentWave sets it.
	permit  *IntentPermit
	outcome *OutcomeOffer
}

// FleetResumeSafety is an optional change to the effective limits at resume. A nil field keeps the
// current value; the Clear flags remove a threshold. Anything looser than the approved contract is
// refused (CONTRACT_WIDENED): a wider contract is a new approval, which this release does not offer.
type FleetResumeSafety struct {
	MaxPostsPerSecond       *int32
	FailureThreshold        *int32
	AmbiguityThreshold      *int32
	ClearFailureThreshold   bool
	ClearAmbiguityThreshold bool
}

func (api *Api) fleetControlRefusal(op *FleetOperation, transition string) error {
	if transition == fleetEventResume && fleetIntentStarted(op) {
		return fleetErr(FleetCodeInvalidRequest, "a bulk change an intent started cannot be resumed or handed over; abort it, and the intent needs a new review")
	}
	if fleetHandedOver(op) {
		switch transition {
		case fleetEventStart, fleetEventResume:
			if !api.FleetHandoffActive(op.Kind) {
				return fleetErr(FleetCodeNotActivated, "bulk changes of kind %s are not available right now", op.Kind)
			}
			return nil
		case fleetEventAbort, fleetEventExpire:
			return nil
		case fleetEventDispatched, fleetEventAutoPause:
			if api.fleetHandoffWired(op.Kind) {
				return nil
			}
		}
	}
	switch transition {
	case fleetEventPause:
		return nil
	case fleetEventAbort:
		if fleetOperationMaintainable(op) || fleetSnapshotV2(op) {
			return nil
		}
	case fleetEventExpire:
		if fleetOperationMaintainable(op) {
			return nil
		}
	default:
		if fleetOperationDrivable(op) {
			return nil
		}
		if fleetSnapshotV2(op) {
			if api.snapshotActivated() {
				return nil
			}
			if transition == fleetEventResume {
				return errSnapshotInactive
			}
		}
	}
	return fleetErr(FleetCodeNewerThanServer, "this bulk change was created by a newer release; retry, or pause it")
}

// fleetControl runs one control transition under the fence. fn runs with the operation row locked and
// the transition not yet applied; it returns the changes and the event to append.
// Only an explicit pause may touch a newer protocol: it changes no lines.
//
// now is the database's clock, read in this transaction once the row lock is held. It supplies the
// transition's stamps and initial checks. Every replica, the driver and the executor's STALLED
// rule read these stamps against clock_timestamp().
func (api *Api) fleetControl(ctx context.Context, token, transition string, fn func(tx *gorm.DB, op *FleetOperation, now time.Time) (map[string]any, *FleetOperationEvent, error), startDigest ...string) (*FleetOperation, error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" {
		return nil, errors.New("a bulk change needs a tenant in the context")
	}
	head, err := api.fleetOperationByToken(ctx, token)
	if err != nil {
		return nil, err
	}
	if head == nil {
		return nil, gorm.ErrRecordNotFound
	}
	if err := api.fleetControlRefusal(head, transition); err != nil {
		return nil, err
	}
	if (transition == fleetEventStart || transition == fleetEventResume) && !fleetHandedOver(head) {
		if err := api.fleetCheckOrphans(ctx); err != nil {
			return nil, err
		}
	}
	if transition == fleetEventStart && fleetSnapshotV2(head) && head.Dispatch == FleetDispatchReady {
		if len(startDigest) != 1 || startDigest[0] != head.ContractDigest {
			return nil, fleetErr(FleetCodeContractDigestMismatch, "the contract digest presented is not the operation's current one")
		}
		if _, err := api.reviewFleetSnapshotPlan(ctx, head.ID, head.ContractDigest); err != nil {
			return nil, err
		}
	}
	// The runtime row is outside the fence's lock order. Publish in autocommit and
	// capture exactly the value written, so completion cannot clear a newer caller.
	db := api.passDB(ctx).Session(&gorm.Session{SkipDefaultTransaction: true})
	var request FleetOperationRuntime
	written := db.Model(&request).Where("operation_id = ?", head.ID).
		Clauses(clause.Returning{Columns: []clause.Column{{Name: "control_requested_at"}}}).
		Update("control_requested_at", fleetTimestamp(db))
	if written.Error != nil {
		return nil, written.Error
	}
	if written.RowsAffected != 1 || !request.ControlRequestedAt.Valid {
		return nil, gorm.ErrRecordNotFound
	}
	var enteredRunning bool
	var enteredDispatch, reason string
	guarded := fleetSnapshotV2(head) && transition != fleetEventPause && transition != fleetEventAbort
	err = api.snapshotWriteTx(db, guarded, func(tx *gorm.DB) error {
		enteredRunning, enteredDispatch, reason = false, "", ""
		if err := fleetSetLockTimeout(tx, fleetFenceWait); err != nil {
			return err
		}
		if err := fleetFence(tx, fleetOpKey(tenant, head.ID), false, transition); err != nil {
			return err
		}
		var op FleetOperation
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&op, head.ID).Error; err != nil {
			return err
		}
		if err := api.fleetControlRefusal(&op, transition); err != nil {
			return err
		}
		tx = fleetOperationAudit(tx, op.Kind)
		now, err := fleetDBNow(tx)
		if err != nil {
			return err
		}
		changes, event, err := fn(tx, &op, now)
		if err != nil {
			return err
		}
		if fleetSnapshotV2(&op) && (transition == fleetEventStart || transition == fleetEventResume) {
			if !api.snapshotActivated() {
				return errSnapshotInactive
			}
			if err := checkSnapshotApproval(tx, &op, tenant, transition == fleetEventStart); err != nil {
				return err
			}
		}
		enteredRunning = changes["dispatch"] == FleetDispatchRunning
		enteredDispatch, _ = changes["dispatch"].(string)
		if event != nil {
			reason = event.Reason
		}
		// An intent cannot resume. Fence further steps with the pause itself,
		// even if this operation's post already advanced the permit.
		if enteredDispatch == FleetDispatchPaused && outcomeWave(&op) {
			if err := op.closeOutcomePermit(tx, reason); err != nil {
				return err
			}
		}
		changes["execution_epoch"] = op.ExecutionEpoch + 1
		changes["state_changed_at"] = now
		if err := tx.Model(&FleetOperation{ID: op.ID}).Updates(changes).Error; err != nil {
			return err
		}
		if event != nil {
			event.OperationId = int64(op.ID)
			event.At = now
			event.Epoch = sql.NullInt64{Int64: op.ExecutionEpoch + 1, Valid: true}
			if err := tx.Create(event).Error; err != nil {
				return err
			}
		}
		// Admission and the writes above can wait past expiry. Recheck before commit
		// so an expired start rolls back its approval, dispatch change and event together.
		if transition == fleetEventStart && op.ExpiresAt.Valid {
			finishedAt, err := fleetDBNow(tx)
			if err != nil {
				return err
			}
			return checkFleetStartExpiry(&op, finishedAt)
		}
		return nil
	})
	if err == nil && enteredDispatch != "" {
		bulkMetrics.transition(enteredDispatch, reason)
	}
	bulkMetrics.refused(err)
	if rdb.IsLockNotAvailable(err) {
		err = fleetErr(FleetCodeFencePending, "the operation is still draining in-flight work; retry")
	}
	var refusal *FleetOperationError
	fencePending := errors.As(err, &refusal) && refusal.Code == FleetCodeFencePending
	if fencePending {
		bulkMetrics.pending(transition)
	}
	if !fencePending {
		// A canceled caller is a non-retry outcome too. Cleanup keeps the tenant
		// context, outlives that request, and has its own bounded database wait.
		clearCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		clean := api.passDB(clearCtx).Session(&gorm.Session{SkipDefaultTransaction: true})
		// A start or resume begins a new execution epoch, and a hold an earlier epoch left is not
		// this one's. It is cleared BEFORE the marker, while the marker still holds every driver
		// pass off, so no pass can see the new epoch with the old hold. The dependency auto-pause
		// does not rely on this clear: its clock never starts before the epoch did (see
		// DriveFleetOperation), so a clear lost to a stopped process or a failed statement cannot
		// re-pause the resumed operation either. This one keeps holdCode honest.
		if err == nil && enteredRunning {
			if holdErr := clean.Model(&FleetOperationRuntime{}).Where("operation_id = ?", head.ID).
				Updates(map[string]any{"hold_code": "", "hold_since": nil, "hold_seen_at": nil}).Error; holdErr != nil {
				log.Warn().Err(holdErr).Str("bulkChange", token).Str("transition", transition).
					Msg("Unable to clear a bulk change's earlier hold after its transition committed; the next pass replaces it")
			}
		}
		clearErr := clean.Model(&FleetOperationRuntime{}).
			Where("operation_id = ? AND control_requested_at = ?", head.ID, request.ControlRequestedAt).
			Update("control_requested_at", nil).Error
		switch {
		case clearErr == nil:
		case err == nil:
			// The transition committed: it is reported as done, because it is, and a retry would only
			// be refused as illegal. A marker left behind holds the driver off for its 30 seconds.
			log.Warn().Err(clearErr).Str("bulkChange", token).Str("transition", transition).
				Msg("Unable to clear a bulk change's control request after its transition committed; it lapses in 30 seconds")
		default:
			err = errors.Join(err, clearErr)
		}
	}
	if err != nil {
		return nil, err
	}
	return api.fleetOperationByToken(ctx, token)
}

func illegal(op *FleetOperation, to string) error {
	return fleetErr(FleetCodeIllegalTransition, "an operation that is %s cannot be %s", op.Dispatch, to)
}

func (api *Api) fleetBrokerFailClosed() bool {
	return api.FleetNatsConfig != nil && api.FleetNatsConfig.MqttFailClosed
}

// StartFleetOperation moves a READY operation to RUNNING, on the strength of the contract digest the
// caller presents: what the person reviewed is what runs. The starter approves contract version 1 and
// becomes the grantee the engine runs on behalf of. Broker fail-closed is snapshotted as informational
// evidence only; it does not affect admission, dispatch or settlement.
func (api *Api) StartFleetOperation(ctx context.Context, token, contractDigest string, by FleetApprover) (*FleetOperation, error) {
	if err := api.refuseProposedChange(ctx, token); err != nil {
		return nil, err
	}
	return api.startFleetOperation(ctx, token, contractDigest, by, nil)
}

// startFleetOperation is StartFleetOperation with consume, when given, run in the same transaction
// once the contract is approved: what it returns decides whether the start commits.
func (api *Api) startFleetOperation(ctx context.Context, token, contractDigest string, by FleetApprover, consume func(tx *gorm.DB) error) (*FleetOperation, error) {
	tenant, _ := core.TenantFromContext(ctx)
	return api.fleetControl(ctx, token, fleetEventStart, func(tx *gorm.DB, op *FleetOperation, now time.Time) (map[string]any, *FleetOperationEvent, error) {
		if k, ok := fleetHandoffKinds[op.Kind]; ok {
			if err := checkFleetHandoffWriter(ctx, op.Kind, by.Name); err != nil {
				return nil, nil, err
			}
			by.Authorities = k.startAuthorities()
		}
		if outcomeWave(op) != (by.outcome != nil) || fleetIntentStarted(op) && by.permit == nil && by.outcome == nil {
			return nil, nil, fleetErr(FleetCodeInvalidRequest, "an intent starts its own bulk changes; stop the intent or abort this one")
		}
		if op.Dispatch != FleetDispatchReady {
			return nil, nil, illegal(op, "started")
		}
		if contractDigest != op.ContractDigest {
			return nil, nil, fleetErr(FleetCodeContractDigestMismatch, "the contract digest presented is not the operation's current one")
		}
		if err := checkFleetStartExpiry(op, now); err != nil {
			return nil, nil, err
		}
		if err := fleetCheckWriterActivation(tx, op); err != nil {
			if errors.Is(err, ErrFleetOperationNotActivated) {
				return nil, nil, fleetErr(FleetCodeNotActivated, "%s", err.Error())
			}
			return nil, nil, err
		}
		if err := api.fleetAdmitDispatching(ctx, tx, tenant, op, op.EffPostsPerSecond); err != nil {
			return nil, nil, err
		}
		if by.outcome != nil {
			if _, err := by.outcome.lockStep(tx, op.IntentPermitId.Int64); err != nil {
				return nil, nil, err
			}
		}
		if by.permit != nil {
			if _, err := lockIntentPermit(tx, by.permit.ID, "SHARE"); err != nil {
				return nil, nil, err // The intent was stopped after this wave was made.
			}
		}
		if err := api.fleetApproveContract(tx, op, by, now); err != nil {
			return nil, nil, err
		}
		if consume != nil {
			if err := consume(tx); err != nil {
				return nil, nil, err
			}
		}
		changes := map[string]any{
			"dispatch": FleetDispatchRunning, "pause_reason": "", "grantee": by.Name,
			"grant_bound_at": sql.NullTime{Time: now, Valid: true}, "started_at": sql.NullTime{Time: now, Valid: true},
			"state_changed_by": by.Name, "broker_fail_closed": api.fleetBrokerFailClosed(),
		}
		if op.TargetKind == fleetTargetKindSnapshot {
			// Erasure acquires generation before stripes. Pin it in that
			// order through the final approval check and dispatch change.
			striped, err := fleetStriped(tx, op)
			if err != nil {
				return nil, nil, err
			}
			if striped {
				if err := fleetSnapshotGeneration(tx, op.ID, false); err != nil {
					return nil, nil, err
				}
			}
			if err := openFleetWave(tx, op, 0, now); err != nil {
				return nil, nil, err
			}
			changes["active_wave"] = 0
		}
		return changes, &FleetOperationEvent{Kind: fleetEventStart, Actor: sql.NullString{String: by.Name, Valid: true},
			ContractVersion: sql.NullInt32{Int32: op.ContractVersion, Valid: true}}, nil
	}, contractDigest)
}

func checkFleetStartExpiry(op *FleetOperation, now time.Time) error {
	if op.ExpiresAt.Valid && !op.ExpiresAt.Time.After(now) {
		return fleetErr(FleetCodeExpired, "the operation expired before it was started")
	}
	return nil
}

func (api *Api) fleetApproveContract(tx *gorm.DB, op *FleetOperation, by FleetApprover, now time.Time) error {
	updates := map[string]any{
		"approved_by": sql.NullString{String: by.Name, Valid: true}, "authorities": sql.NullString{String: by.Authorities, Valid: true},
		"approved_at": sql.NullTime{Time: now, Valid: true}, "activated_at": sql.NullTime{Time: now, Valid: true},
	}
	if by.Session != "" {
		updates["actor_session"] = sql.NullString{String: by.Session, Valid: true}
	}
	res := tx.Model(&FleetOperationContract{}).Where("operation_id = ? AND version = ?", op.ID, op.ContractVersion).Updates(updates)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return errors.New("the operation's contract version is missing")
	}
	return nil
}

// fleetAdmitDispatching recounts dispatch slots and evidence exposure under K_adm(tenant)
// then K_adm(instance), on the transaction holding both locks until the transition commits.
// Excluding the candidate before adding one makes start and resume share the same rule,
// including when a later release lowers a budget below the already-admitted population.
func (api *Api) fleetAdmitDispatching(ctx context.Context, tx *gorm.DB, tenant string, op *FleetOperation, rate int32) error {
	// The operation is fenced. Refresh the tier on each transition before
	// taking either admission lock. A resume may propose a lower rate.
	var limits governance.FleetCeilings
	tenantEvidence := fleetAdmissionBudgets.tenantEvidenceOpen
	if op.TargetKind == fleetTargetKindSnapshot {
		var err error
		limits, err = api.FleetCeiling.Resolve(ctx, tenant)
		if err != nil {
			return err
		}
		if op.TargetCount <= 0 || int(op.TargetCount) > limits.TargetsPerOperation {
			return fleetErr(FleetCodeOperationTooLarge, "snapshot planning is limited to %d members", limits.TargetsPerOperation)
		}
		if rate < 1 || int(rate) > limits.AttemptsPerSecond {
			return fleetQuotaExceeded("tenant.attemptsPerSecond", "the effective rate exceeds the current tenant limit of %d", limits.AttemptsPerSecond)
		}
		tenantEvidence = int64(limits.EvidenceOpenLines)
	}
	if err := fleetSetLockTimeout(tx, fleetAdmissionLockTimeout); err != nil {
		return err
	}
	for _, key := range []int64{fleetAdmissionTenantKey(tenant), fleetAdmissionInstanceKey()} {
		if err := fleetLock(tx, key, false); err != nil {
			if rdb.IsLockNotAvailable(err) {
				return fleetErr(FleetCodeAdmissionBusy, "bulk change admission is busy; retry")
			}
			return err
		}
	}
	// The fence wait set above is restored for the rest of the transaction.
	if err := fleetSetLockTimeout(tx, fleetFenceWait); err != nil {
		return err
	}
	dispatching := []string{FleetDispatchRunning, FleetDispatchPaused}
	var tenantCount int64
	if err := tx.Model(&FleetOperation{}).Where("dispatch IN ? AND id <> ?", dispatching, op.ID).Count(&tenantCount).Error; err != nil {
		return err
	}
	if tenantCount+1 > fleetAdmissionBudgets.tenantDispatching {
		return fleetUsageExceeded(ctx, "tenant.dispatchingOperations", "the tenant already has %d operations running or paused (limit %d)", tenantCount, fleetAdmissionBudgets.tenantDispatching)
	}
	var instanceCount int64
	// System context reads counts only for the instance budgets, on this same locked transaction.
	systemTx := tx.WithContext(core.WithSystemContext(ctx))
	if err := systemTx.Model(&FleetOperation{}).Where("dispatch IN ? AND id <> ?", dispatching, op.ID).Count(&instanceCount).Error; err != nil {
		return err
	}
	if instanceCount+1 > fleetAdmissionBudgets.instanceDispatching {
		e := fleetErr(FleetCodeQuotaExceeded, "the instance-wide limit dispatchingOperations is reached; retry later")
		e.Quota = "instance.dispatchingOperations"
		return e
	}
	if op.TargetKind == fleetTargetKindSnapshot {
		if err := fleetCheckLineBudgets(tx, "tenant", 0, limits.UnpostedLines, limits.RetainedLines, false); err != nil {
			return err
		}
		if err := fleetCheckLineBudgets(systemTx, "instance", 0, ledger.InstanceUnpostedLines, ledger.InstanceRetainedLines, false); err != nil {
			return err
		}
	}
	tenantOpen, err := fleetEvidenceOpenCount(tx, op)
	if err != nil {
		return err
	}
	if tenantOpen > tenantEvidence {
		e := fleetErr(FleetCodeQuotaExceeded, "the tenant evidence-open line limit is reached; retry after evidence settles")
		e.Quota = "tenant.evidenceOpenLines"
		return e
	}
	instanceOpen, err := fleetEvidenceOpenCount(systemTx, op)
	if err != nil {
		return err
	}
	if instanceOpen > fleetAdmissionBudgets.instanceEvidenceOpen {
		e := fleetErr(FleetCodeQuotaExceeded, "the instance-wide evidence-open line limit is reached; retry after evidence settles")
		e.Quota = "instance.evidenceOpenLines"
		return e
	}
	return nil
}

// A snapshot must fit alongside all in-flight report-producing operations.
// Count the candidate (zero for a new reservation) and RUNNING/PAUSED headers
// as a set, so a resume includes itself once. A concurrent post can move a
// line between the two counts, so they must share one statement snapshot.
func fleetSnapshotExposure(tx *gorm.DB, candidate uint) (int64, error) {
	active := tx.Model(&FleetOperation{}).Select("id").
		Where("(id = ? OR dispatch IN ?)", candidate, []string{FleetDispatchRunning, FleetDispatchPaused}).
		Where("kind NOT IN ?", []string{FleetKindFacetsSet, FleetKindDevicesSetEnabled, FleetKindGroupsMembership})
	pending := tx.Model(&FleetOperationLine{}).Select("COUNT(*)").
		Where("operation_id IN (?) AND posting IN ?", active, []string{FleetPostingPlanned, string(ledger.PostingDispatching), string(ledger.PostingUnknown)})
	open := fleetOpenEvidenceLines(tx).Select("COUNT(*)")
	var n int64
	err := tx.Raw("SELECT (?) + (?)", open, pending).Scan(&n).Error
	return n, err
}

const fleetOTAExposurePending = fleetOTAPendingSQL + " AND ota_source_instance IS NOT NULL"

// fleetOTAExposure counts the handoff lines that are reserved but not yet posted. They hold no evidence
// open yet, but they will. Only a handoff kind's admission asks for it, as a statement of its
// own, so every other operation's admission count stays exactly the two it always was.
func fleetOTAExposure(tx *gorm.DB) (int64, error) {
	var n int64
	err := tx.Model(&FleetOperationLine{}).Where("(" + fleetOTAExposurePending + ")").Count(&n).Error
	return n, err
}

func fleetOpenEvidenceLines(tx *gorm.DB) *gorm.DB {
	return tx.Model(&FleetOperationLine{}).
		Where("posting = 'POSTED' AND (settlement IS NULL OR settlement = 'AMBIGUOUS') AND code <> 'TARGET_ERASED'")
}

// Count line state, irrespective of the header's dispatch/evidence: aborted operations
// can still be awaiting evidence. For explicit lists only the candidate's remaining plans add new exposure, and
// only for a kind that waits for a device's report: a facets.set or devices.setEnabled line is settled by the server
// in the same write that posts it (SERVER_APPLIED), so it never holds evidence open.
//
// Two counts, of disjoint sets (POSTED, and the candidate's PLANNED), each written so an index
// answers it: the open lines are exactly the predicate of the partial index
// ix_fleet_operation_lines_evidence_open (keyed by tenant), and the candidate's plans are its
// (operation_id) range. As one OR'd predicate no index served the AMBIGUOUS arm, so the count read
// every retained line under the admission locks. The literals are the index's predicate, spelled
// as it is, so the planner can prove the index applies. An OTA operation adds its reservations as
// a third statement. The statements run earliest state first (plans, reservations, open lines).
func fleetEvidenceOpenCount(tx *gorm.DB, op *FleetOperation) (int64, error) {
	if op.TargetKind == fleetTargetKindSnapshot {
		return fleetSnapshotExposure(tx, op.ID)
	}
	// A line moves PLANNED -> reserved -> POSTED while these statements run, under no admission lock,
	// so count the EARLIER state first: a line that moves between two statements is then counted twice,
	// which only refuses a little early, and never in neither, which would let the cap be exceeded.
	var open, planned, reserved int64
	if !fleetServerAppliedKind(op.Kind) {
		if err := tx.Model(&FleetOperationLine{}).Where("operation_id = ? AND "+fleetPlannedPredicate, op.ID).Count(&planned).Error; err != nil {
			return 0, err
		}
	}
	if fleetHandedOver(op) {
		var err error
		if reserved, err = fleetOTAExposure(tx); err != nil {
			return 0, err
		}
	}
	err := fleetOpenEvidenceLines(tx).Count(&open).Error
	return open + planned + reserved, err
}

// PauseFleetOperation stops new reservations. An OTA reservation that already
// committed can still post. Stopping needs no more authority than writing a device.
func (api *Api) PauseFleetOperation(ctx context.Context, token, actor string) (*FleetOperation, error) {
	return api.fleetControl(ctx, token, fleetEventPause, func(tx *gorm.DB, op *FleetOperation, now time.Time) (map[string]any, *FleetOperationEvent, error) {
		if op.Dispatch != FleetDispatchRunning {
			return nil, nil, illegal(op, "paused")
		}
		return map[string]any{"dispatch": FleetDispatchPaused, "pause_reason": FleetPauseUser, "state_changed_by": actor},
			&FleetOperationEvent{Kind: fleetEventPause, Reason: FleetPauseUser, Actor: sql.NullString{String: actor, Valid: true}}, nil
	})
}

// AbortFleetOperation cancels planned lines. Committed OTA handoffs can
// still post after abort, and previously posted lines keep settling.
func (api *Api) AbortFleetOperation(ctx context.Context, token, actor string) (*FleetOperation, error) {
	return api.abortFleetOperation(ctx, token, actor, true)
}

// abortFleetOperation with byPerson also ends the permission of the intent that made the bulk change, in
// the transaction that aborts it: whatever a pass concluded before, it can neither renew that permit nor
// make another wave under it. The permit is locked after the operation's fence and row, as a start and a
// post lock it, and before the lines. Nothing that holds a permit waits for a fence or an operation row.
func (api *Api) abortFleetOperation(ctx context.Context, token, actor string, byPerson bool) (*FleetOperation, error) {
	aborted, err := api.fleetControl(ctx, token, fleetEventAbort, func(tx *gorm.DB, op *FleetOperation, now time.Time) (map[string]any, *FleetOperationEvent, error) {
		var posted int64
		if !byPerson && outcomeWave(op) {
			// A post shares the operation fence until commit. Its header can
			// still be RUNNING while finishDriven waits for this same fence.
			if err := tx.Model(&FleetOperationLine{}).Where("operation_id = ? AND "+fleetPostedPredicate, op.ID).Count(&posted).Error; err != nil {
				return nil, nil, err
			}
			if posted != 0 && op.Dispatch != FleetDispatchPaused {
				return nil, nil, errFleetNotDue
			}
		}
		switch op.Dispatch {
		case FleetDispatchReady, FleetDispatchRunning, FleetDispatchPaused:
		default:
			if op.Dispatch != FleetDispatchPlanning || byPerson || !outcomeWave(op) {
				return nil, nil, illegal(op, "aborted")
			}
		}
		if outcomeWave(op) && (byPerson || op.Dispatch == FleetDispatchPaused) {
			reason := IntentWaveAborted
			if op.Dispatch == FleetDispatchPaused { // an older writer could pause without closing
				reason = op.PauseReason
			}
			if err := op.closeOutcomePermit(tx, reason); err != nil {
				return nil, nil, err
			}
			// A pause after the last post superseded the driver's epoch.
			// Finish under this fence, leaving the pause in the event history.
			if !byPerson && posted > 0 && posted == int64(op.TargetCount) {
				changes, event := fleetDispatchChanges(op, posted, now)
				changes["pause_reason"] = ""
				return changes, event, nil
			}
		} else if byPerson && op.IntentPermitId.Valid {
			if _, err := closeIntentPermits(tx, tx.Where("id = ?", op.IntentPermitId.Int64), IntentWaveAborted, actor); err != nil {
				return nil, nil, err
			}
		}
		return fleetAbortChanges(tx, op, now, actor, "", fleetEventAbort)
	})
	if errors.Is(err, errFleetNotDue) {
		return nil, nil
	}
	return aborted, err
}

// fleetLockPlannedLines locks the operation's PLANNED lines in the order every line-locking statement
// uses, and answers their ids. The posting value is the literal predicate for the reason
// fleetPlannedRemains gives.
func fleetLockPlannedLines(tx *gorm.DB, opID uint) ([]uint, error) {
	var ids []uint
	err := tx.Model(&FleetOperationLine{}).Where("operation_id = ? AND "+fleetPlannedPredicate, opID).
		Scopes(fleetLineLockOrder).Pluck("id", &ids).Error
	return ids, err
}

const fleetAbortChunk = 1000

// Lock ALL planned lines in ID order before the first update takes a counter
// lock. Otherwise erasure could hold a later line and wait on our counter.
// Under the operation fence no new plans can appear. Revisit locked pages
// for the mutations so neither pass retains an operation-sized ID list.
func fleetCancelPlanned(tx *gorm.DB, op *FleetOperation) error {
	opID := op.ID
	page := func(after uint) ([]uint, error) {
		return fleetLockPlannedLines(tx.Where("id > ?", after).Limit(fleetAbortChunk), opID)
	}
	ids, err := page(0)
	if err != nil {
		return err
	}
	if len(ids) == fleetAbortChunk {
		for len(ids) == fleetAbortChunk {
			ids, err = page(ids[len(ids)-1])
			if err != nil {
				return err
			}
		}
		ids, err = page(0)
		if err != nil {
			return err
		}
	}
	// Every page's stripes, including the independent operation totals,
	// must be locked before page one. No new line lock after this point.
	striped, err := fleetStriped(tx, op)
	if err != nil {
		return err
	}
	if striped {
		if op.Dispatch == FleetDispatchReady || op.Dispatch == FleetDispatchPlanning {
			var generation FleetOperationCounter
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("operation_id = ?", opID).Take(&generation).Error; err != nil {
				return err
			}
		}
		if _, _, err := fleetCheckedWaves(tx, op, true); err != nil {
			return err
		}
	} else if op.TargetKind == fleetTargetKindSnapshot {
		if err := fleetLockLegacyAccounting(tx, int64(op.ID), true); err != nil {
			return err
		}
	}
	for len(ids) > 0 {
		result := tx.Model(&FleetOperationLine{}).Where("id IN ? AND operation_id = ? AND "+fleetPlannedPredicate, ids, opID).
			Update("posting", FleetPostingCancelled)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != int64(len(ids)) {
			return errors.New("bulk-change lines changed during cancellation")
		}
		if len(ids) < fleetAbortChunk {
			break
		}
		ids, err = page(ids[len(ids)-1])
		if err != nil {
			return err
		}
	}
	return nil
}

// fleetAbortChanges cancels the PLANNED lines and returns the header changes of an abort. An
// operation that ends with nothing applied holds no evidence, so it is closed at once.
func fleetAbortChanges(tx *gorm.DB, op *FleetOperation, now time.Time, actor, reason, kind string) (map[string]any, *FleetOperationEvent, error) {
	if err := fleetCancelPlanned(tx, op); err != nil {
		return nil, nil, err
	}
	var posted int64
	if op.TargetKind == fleetTargetKindSnapshot {
		total, err := fleetSnapshotCounts(tx, op)
		if err != nil {
			return nil, nil, err
		}
		if total.Planned != 0 {
			return nil, nil, errFleetWaveState
		}
		posted = total.Posted
	} else if err := tx.Model(&FleetOperationLine{}).Where("operation_id = ? AND (posting = ? OR (? AND "+fleetOTAPendingSQL+"))",
		op.ID, FleetPostingPosted, fleetHandedOver(op)).Count(&posted).Error; err != nil {
		return nil, nil, err
	}
	changes := map[string]any{"dispatch": FleetDispatchAborted, "pause_reason": reason, "state_changed_by": actor,
		"dispatched_at": sql.NullTime{Time: now, Valid: true}}
	if posted == 0 || fleetServerAppliedKind(op.Kind) {
		changes["evidence"] = fleetEvidenceClosedText
		changes["closed_at"] = sql.NullTime{Time: now, Valid: true}
	}
	ev := &FleetOperationEvent{Kind: kind, Reason: reason}
	if actor != "" {
		ev.Actor = sql.NullString{String: actor, Valid: true}
	}
	return changes, ev, nil
}

// FleetResumePreview is what resuming with a given safety would do, computed without writing.
type FleetResumePreview struct {
	WithinContract         bool
	ContractVersion        int32
	ContractDigest         string
	Contract               string
	StepUpRequired         bool
	ThresholdStillExceeded bool
}

func fleetContractSafety(op *FleetOperation) ledger.Safety {
	s := ledger.Safety{SettleDeadlineSeconds: int64(op.SettleDeadlineS)}
	rate := int64(op.MaxPostsPerSecond)
	s.MaxPostsPerSecond = &rate
	if op.FailureThreshold.Valid {
		v := int64(op.FailureThreshold.Int32)
		s.FailureThreshold = &v
	}
	if op.AmbiguityThreshold.Valid {
		v := int64(op.AmbiguityThreshold.Int32)
		s.AmbiguityThreshold = &v
	}
	return s
}

// effectiveSafety applies a resume's requested change to the operation's current effective limits.
func effectiveSafety(op *FleetOperation, in *FleetResumeSafety) (rate int32, failure, ambiguity sql.NullInt32, err error) {
	rate, failure, ambiguity = op.EffPostsPerSecond, op.EffFailureThreshold, op.EffAmbiguityThreshold
	if in == nil {
		return
	}
	if in.MaxPostsPerSecond != nil {
		if *in.MaxPostsPerSecond < 1 {
			return 0, failure, ambiguity, fleetErr(FleetCodeInvalidRequest, "maxPostsPerSecond must be at least 1")
		}
		rate = *in.MaxPostsPerSecond
	}
	set := func(v *int32, clear bool, cur sql.NullInt32, name string) (sql.NullInt32, error) {
		if clear && v != nil {
			return cur, fleetErr(FleetCodeInvalidRequest, "%s cannot be both set and cleared", name)
		}
		if clear {
			return sql.NullInt32{}, nil
		}
		if v != nil {
			if *v < 1 {
				return cur, fleetErr(FleetCodeInvalidRequest, "%s must be at least 1", name)
			}
			return sql.NullInt32{Int32: *v, Valid: true}, nil
		}
		return cur, nil
	}
	if failure, err = set(in.FailureThreshold, in.ClearFailureThreshold, failure, "failureThreshold"); err != nil {
		return
	}
	ambiguity, err = set(in.AmbiguityThreshold, in.ClearAmbiguityThreshold, ambiguity, "ambiguityThreshold")
	return
}

// withinContract reports whether effective limits are no looser than the approved contract's: a rate
// at or below the ceiling (raising it back up to the ceiling is allowed), and a threshold at or below
// the contract's, or any threshold where the contract has none.
func withinContract(op *FleetOperation, rate int32, failure, ambiguity sql.NullInt32) bool {
	if rate > op.MaxPostsPerSecond {
		return false
	}
	loose := func(eff, contract sql.NullInt32) bool {
		if !contract.Valid {
			return false // the contract has none: anything is within it
		}
		return !eff.Valid || eff.Int32 > contract.Int32
	}
	return !loose(failure, op.FailureThreshold) && !loose(ambiguity, op.AmbiguityThreshold)
}

// fleetFailureCount counts lines that failed after being applied, plus those refused at post time.
// Plan-time refusals never count: an operation approved with five unknown tokens and a threshold of
// five does not pause at start.
func fleetFailureCount(tx *gorm.DB, op *FleetOperation) (int64, error) {
	if op.TargetKind == fleetTargetKindSnapshot {
		total, err := fleetSnapshotCounts(tx, op)
		return total.Failures, err
	}
	var n int64
	err := tx.Model(&FleetOperationLine{}).Where("operation_id = ? AND ((posting = ? AND settlement = ?) OR (posting = ? AND refused_at_plan = ?))",
		op.ID, FleetPostingPosted, string(ledger.SettlementFailed), FleetPostingRefused, false).Count(&n).Error
	return n, err
}

func fleetAmbiguityCount(tx *gorm.DB, op *FleetOperation) (int64, error) {
	if op.TargetKind == fleetTargetKindSnapshot {
		total, err := fleetSnapshotCounts(tx, op)
		return total.Ambiguities, err
	}
	var n int64
	err := tx.Model(&FleetOperationLine{}).Where("operation_id = ? AND posting = ? AND settlement = ? AND code <> ?",
		op.ID, FleetPostingPosted, string(ledger.SettlementAmbiguous), "TARGET_ERASED").Count(&n).Error
	return n, err
}

// Read both thresholds from one snapshot in preview and one locked set
// after admission on resume. Explicit lists retain their line predicates.
func fleetResumeCounts(db *gorm.DB, op *FleetOperation, fenced bool) (int64, int64, error) {
	var failures, ambiguities int64
	read := func(tx *gorm.DB) error {
		if op.TargetKind == fleetTargetKindSnapshot {
			_, total, err := fleetCheckedWaves(tx, op, fenced)
			failures, ambiguities = total.Failures, total.Ambiguities
			return err
		}
		var err error
		failures, err = fleetFailureCount(tx, op)
		if err != nil {
			return err
		}
		ambiguities, err = fleetAmbiguityCount(tx, op)
		return err
	}
	var err error
	if fenced {
		err = read(db)
	} else {
		err = rdb.ReadSnapshotDB(db.Statement.Context, db, rdb.SnapshotOptions{}, read)
	}
	return failures, ambiguities, err
}

// PreviewFleetOperationResume reports what resuming with this safety would do. It writes nothing.
func (api *Api) PreviewFleetOperationResume(ctx context.Context, token string, in *FleetResumeSafety) (*FleetResumePreview, error) {
	op, err := api.fleetOperationByToken(ctx, token)
	if err != nil {
		return nil, err
	}
	if op == nil {
		return nil, gorm.ErrRecordNotFound
	}
	if err := checkFleetHandoffWriter(ctx, op.Kind, ""); err != nil {
		return nil, err
	}
	if err := checkFleetHandoffRead(ctx, op); err != nil {
		return nil, err
	}
	if err := api.fleetControlRefusal(op, fleetEventResume); err != nil {
		return nil, err
	}
	rate, failure, ambiguity, err := effectiveSafety(op, in)
	if err != nil {
		return nil, err
	}
	body, err := api.FleetOperationContractBody(ctx, op)
	if err != nil {
		return nil, err
	}
	db := api.RDB.DB(ctx)
	failures, ambiguities, err := fleetResumeCounts(db, op, false)
	if err != nil {
		return nil, err
	}
	return &FleetResumePreview{
		WithinContract: withinContract(op, rate, failure, ambiguity), ContractVersion: op.ContractVersion, ContractDigest: op.ContractDigest,
		Contract: body, StepUpRequired: false,
		ThresholdStillExceeded: (failure.Valid && failures >= int64(failure.Int32)) || (ambiguity.Valid && ambiguities >= int64(ambiguity.Int32)),
	}, nil
}

// ResumeFleetOperation moves a PAUSED operation back to RUNNING. The caller presents the current
// contract digest; a change of the effective limits is applied only if it stays within the approved
// contract, because widening a contract is a new approval this release does not offer. A resumer who is
// not the grantee must hold the authorities (the resolver checks them) and becomes the grantee.
func (api *Api) ResumeFleetOperation(ctx context.Context, token, contractDigest string, in *FleetResumeSafety, by FleetApprover) (*FleetOperation, error) {
	tenant, _ := core.TenantFromContext(ctx)
	return api.fleetControl(ctx, token, fleetEventResume, func(tx *gorm.DB, op *FleetOperation, now time.Time) (map[string]any, *FleetOperationEvent, error) {
		if err := checkFleetHandoffWriter(ctx, op.Kind, by.Name); err != nil {
			return nil, nil, err
		}
		if op.Dispatch != FleetDispatchPaused {
			return nil, nil, illegal(op, "resumed")
		}
		// The digest comes first: only a caller who holds the current contract learns the canary's outcome.
		if contractDigest != op.ContractDigest {
			return nil, nil, fleetErr(FleetCodeContractDigestMismatch, "the contract digest presented is not the operation's current one")
		}
		if fleetHandedOver(op) {
			canary, err := fleetOTACanary(tx.Clauses(clause.Locking{Strength: "SHARE"}), op)
			if err != nil {
				return nil, nil, err
			}
			switch reason := fleetOTACanaryFailure(canary); reason {
			case "":
			case fleetOTACanaryAmbiguous:
				return nil, nil, fleetErr(FleetCodeIllegalTransition, "the canary line is ambiguous; resolve it before resuming")
			default:
				return nil, nil, fleetErr(FleetCodeIllegalTransition, "%s requires a new operation and approval", reason)
			}
		}
		rate, failure, ambiguity, err := effectiveSafety(op, in)
		if err != nil {
			return nil, nil, err
		}
		if !withinContract(op, rate, failure, ambiguity) {
			return nil, nil, fleetErr(FleetCodeContractWidened, "that change is wider than the approved contract, and approving a wider contract is not available in this release")
		}
		if err := fleetCheckWriterActivation(tx, op); err != nil {
			if errors.Is(err, ErrFleetOperationNotActivated) {
				return nil, nil, fleetErr(FleetCodeNotActivated, "%s", err.Error())
			}
			return nil, nil, err
		}
		if err := api.fleetAdmitDispatching(ctx, tx, tenant, op, rate); err != nil {
			return nil, nil, err
		}
		failures, ambiguities, err := fleetResumeCounts(tx, op, true)
		if err != nil {
			return nil, nil, err
		}
		if (failure.Valid && failures >= int64(failure.Int32)) || (ambiguity.Valid && ambiguities >= int64(ambiguity.Int32)) {
			return nil, nil, fleetErr(FleetCodeThresholdStillExceeded, "the failure or ambiguity limit is still reached; raise it within the contract or abort")
		}
		changes := map[string]any{"dispatch": FleetDispatchRunning, "pause_reason": "", "eff_posts_per_second": rate,
			"eff_failure_threshold": failure, "eff_ambiguity_threshold": ambiguity, "state_changed_by": by.Name}
		// Re-read the instance setting on every resume, including a handover. Evidence can only weaken.
		changes["broker_fail_closed"] = op.BrokerFailClosed && api.fleetBrokerFailClosed()
		event := &FleetOperationEvent{Kind: fleetEventResume, Actor: sql.NullString{String: by.Name, Valid: true},
			ContractVersion: sql.NullInt32{Int32: op.ContractVersion, Valid: true}}
		if op.Grantee != by.Name {
			// Handover: the resumer holds the authorities and becomes the person the engine runs for.
			changes["grantee"] = by.Name
			changes["grant_bound_at"] = sql.NullTime{Time: now, Valid: true}
			event.Kind = fleetEventHandover
			event.FromGrantee = sql.NullString{String: op.Grantee, Valid: op.Grantee != ""}
			event.ToGrantee = sql.NullString{String: by.Name, Valid: true}
		}
		return changes, event, nil
	})
}

// ExpireFleetOperations aborts, for the tenant of ctx, the operations nobody finished: a READY one past
// its expiry (EXPIRED_UNSTARTED) and a header that has sat in PLANNING too long (PLANNING_ABANDONED),
// each through the same fence as any other control transition. It returns how many it aborted. It also
// aborts, uncounted, what a stopped intent left open.
// Both the discovery and the re-judgment under the fence read the database's clock: the stamps
// they compare with were written on it.
func (api *Api) ExpireFleetOperations(ctx context.Context) (int, error) {
	if core.IsSystemContext(ctx) {
		return 0, errors.New("bulk-change expiry must not inherit system authority")
	}
	db := api.passDB(ctx)
	if tenant, ok := core.TenantFromContext(ctx); ok {
		if err := rdb.ReadFenceIfEnforced(ctx, db, tenant); errors.Is(err, rdb.ErrTenantPurged) {
			return 0, nil // the purge erases these rows; expiring them would only be in its way
		} else if err != nil {
			return 0, err
		}
	}
	seen, err := fleetDBNow(db)
	if err != nil {
		return 0, err
	}
	var due []FleetOperation
	if err := fleetExpiryCandidates(db, seen).Order("id").Limit(100).Find(&due).Error; err != nil {
		return 0, err
	}
	aborted := 0
	var lastErr error
	for _, d := range due {
		_, err := api.fleetControl(ctx, d.Token, fleetEventExpire, func(tx *gorm.DB, op *FleetOperation, now time.Time) (map[string]any, *FleetOperationEvent, error) {
			// Re-judged under the fence: a start or a finisher may have got here first.
			stillReady := op.Dispatch == FleetDispatchReady && op.ExpiresAt.Valid && !op.ExpiresAt.Time.After(now)
			stillPlanning := op.Dispatch == FleetDispatchPlanning && !op.CreatedAt.After(now.Add(-ledger.PlanningAbandonedAfter))
			if !stillReady && !stillPlanning {
				return nil, nil, errFleetNotDue
			}
			reason := FleetAbortExpiredUnstarted
			if stillPlanning {
				reason = FleetAbortPlanningDropped
			}
			return fleetAbortChanges(tx, op, now, "", reason, fleetEventExpire)
		})
		if errors.Is(err, errFleetNotDue) {
			continue
		}
		var fe *FleetOperationError
		if errors.As(err, &fe) && (fe.Code == FleetCodeFencePending || fe.Code == FleetCodeNewerThanServer) {
			continue // a busy operation or a protocol changed after discovery must not starve the sweep
		}
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return aborted, ctxErr
			}
			// One operation that keeps failing must not hold back the tenant's others, which sort after it.
			lastErr = err
			continue
		}
		aborted++
	}
	var stranded []string
	if err := intentStrandedWaves(db, seen).Model(&FleetOperation{}).Order("id").Limit(100).Pluck("token", &stranded).Error; err != nil {
		return aborted, err
	}
	api.abortIntentWaves(ctx, stranded, "")
	// Snapshot plans are never selected by ordinary expiry. Their
	// stranded charge is released by the planner's own fenced drop.
	dropped, err := api.expireFleetSnapshotPlans(ctx, seen, 100)
	aborted += dropped
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return aborted, ctxErr
		}
		lastErr = err
	}
	if len(api.OutcomeProfiles) == 0 {
		return aborted, lastErr
	}
	// Also expire approvals for tenants with no operation to drive.
	err = db.Transaction(func(tx *gorm.DB) error {
		code := IntentExecutionExpired
		if !api.OutcomePreview {
			code = OutcomePreviewOff
		}
		return CloseOutcomePermits(tx, api.expiredOutcomes(tx, seen).Limit(tenantSweepPageSize), code)
	})
	return aborted, errors.Join(lastErr, err)
}

var errFleetNotDue = errors.New("the operation is no longer due")
