// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ledger"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// The driver pass: what one replica does for one RUNNING operation each time it looks. Nothing in it is
// leader-elected; every replica may run it, and the posting transaction's claim is what keeps two of them
// from applying one line twice. The service schedules it through RunFleetDriver only when ledger.Served.
//
//	0  yield to a control request for 30 seconds on the database clock
//	   then the COMPLETION: nothing left PLANNED means the operation is DISPATCHED, whatever its counts.
//	   A threshold pauses what is still to be posted; once nothing is, there is nothing to hold back, and
//	   the pass that posted the last line may not be the one that finishes (a replica stopped, a race).
//	1  a LEASE: a fresh, uncached answer from user-management that the grantee still holds the authorities,
//	   good for five seconds from the moment the question was SENT (a slow answer does not stretch it)
//	2  the thresholds: a failure or ambiguity count at its limit pauses the operation
//	3  PERMITS: how many posting attempts this operation may start in this second, taken from the database
//	4  the HINTS: the due PLANNED lines in ordinal order (an unlocked read, no claim)
//	5  the posts, a few at a time, each a PostFleetLine
//	6  the completion again, for the pass that posted the last line

// Pause reasons the driver writes, and the holds it reports (a hold waits; it never pauses).
const (
	FleetPauseAuthorityRevoked = "AUTHORITY_REVOKED"
	FleetPauseFailureThreshold = "FAILURE_THRESHOLD"
	FleetPauseAmbiguity        = "AMBIGUITY_THRESHOLD"
	FleetPauseDependency       = "DEPENDENCY_UNAVAILABLE"

	FleetHoldAuthorityUnavailable = "AUTHORITY_UNAVAILABLE"
	FleetHoldNotActivated         = "NOT_ACTIVATED"
	FleetHoldRateLimit            = "RATE_LIMIT"
	FleetHoldPostError            = "POST_ERROR"
	FleetHoldControlPending       = "CONTROL_PENDING"

	fleetEventAutoPause  = "AUTO_PAUSE"
	fleetEventDispatched = "DISPATCHED"

	// FleetLeaseTTL is how long a standing answer lets lines commit, from the moment the question was sent.
	FleetLeaseTTL = 5 * time.Second
	// FleetStandingTimeout bounds the question itself.
	FleetStandingTimeout = 4 * time.Second
	// FleetDriverWorkers is how many lines one pass posts at once.
	FleetDriverWorkers = 4
)

// FleetCaps are the budgets a pass shares with the other operations that are running.
type FleetCaps struct {
	TenantPostsPerSecond   int
	InstancePostsPerSecond int
}

// DefaultFleetCaps are the constants of this release.
var DefaultFleetCaps = FleetCaps{TenantPostsPerSecond: ledger.TenantPostsPerSecond, InstancePostsPerSecond: ledger.InstancePostsPerSecond}

// FleetDriveResult says what a pass did.
type FleetDriveResult struct {
	Posted, Refused, Skipped, Busy, LostRace, Retried int
	// Hold is set when the pass waited for something (it did not pause the operation).
	Hold string
	// Paused is the reason the pass paused the operation, if it did.
	Paused string
	// Dispatched is true when the pass finished the operation's posting.
	Dispatched bool
	// withdrawn: this replica's census closed during the pass and its lines showed no hold.
	// NOT_ACTIVATED is this replica's own view, returned but not stored, so it never masks
	// a converged peer's progress.
	withdrawn bool
}

var fleetStandingAuthorities = strings.Fields(fleetStartAuthorities)

// DriveFleetOperation runs one pass for one operation. A token that names no drivable RUNNING operation is a no-op.
func (api *Api) DriveFleetOperation(ctx context.Context, token string, caps FleetCaps) (_ *FleetDriveResult, passErr error) {
	res := &FleetDriveResult{}
	// The accounting rule is decided once per pass and held to its end, so a census
	// that closes mid-pass cannot mix the two rules inside one calculation. An opted-in
	// replica whose census is not open drives nothing: it never counts permits the
	// earlier way beside peers that count them the scale way. It writes nothing either:
	// its census is its own, and the operation's shared runtime row belongs to the
	// replicas that can drive it, so a closed census here never masks a peer's progress.
	mode := api.fleetScaleMode()
	scale := mode.on
	if api.SnapshotScalePreview() && !scale {
		return res, nil
	}
	op := &FleetOperation{}
	err := api.RDB.DB(ctx).Scopes(api.fleetDriverScope).
		Where("token = ?", token).First(op).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return res, nil
	}
	if err != nil {
		return nil, err
	}
	api.touchFleetRuntime(ctx, op, nil, nil) // the heartbeat alone: a hold is not cleared by looking
	defer func() {
		// Every exit records this pass's progress, and every exit that decided its hold records that hold. A
		// pass that failed before deciding one has not shown the operation is unheld, and leaves the hold (and
		// how long it has lasted) alone: a hold is not cleared by failing to look either.
		posted := res.Posted > 0
		if (passErr != nil && res.Hold == "") || res.withdrawn {
			api.touchFleetRuntime(ctx, op, &posted, nil)
			return
		}
		api.touchFleetRuntime(ctx, op, &posted, &res.Hold)
	}()

	// 0. A timed-out control caller needs a chance to win the fence on retry.
	// An abandoned marker expires; PostgreSQL never consults the process clock.
	db := api.RDB.DB(ctx)
	var canary *FleetOperationLine
	handoffUntil := time.Now().Add(fleetHandoffBudget)
	if op.Kind == FleetKindCommandsSend && op.Dispatch == FleetDispatchRunning {
		// Recovery below sends too, so a threshold holds it back, unless nothing is left to send.
		reason, err := fleetThresholdReached(db, op)
		if err != nil {
			return res, err
		}
		if reason != "" {
			if _, finish, err := fleetDriveWork(db, op); err != nil {
				return res, err
			} else if !finish {
				return api.pauseDriven(ctx, res, op, reason)
			}
		}
	}
	if fleetHandedOver(op) {
		recoverErr := api.retryFleetHandoff(ctx, op, caps, mode, res, handoffUntil)
		settleErr := api.settleFleetHandoff(ctx, op)
		if err := errors.Join(recoverErr, settleErr); err != nil || op.Dispatch != FleetDispatchRunning {
			return res, err
		}
		canary, err = fleetOTACanary(db, op)
		if err != nil {
			return res, err
		}
		if reason := fleetOTACanaryFailure(canary); reason != "" {
			return api.pauseDriven(ctx, res, op, reason)
		}
		if canary != nil && canary.Posting != FleetPostingPlanned {
			return res, nil
		}
	}
	cutoff := fleetTimestampAfter(db, -30*time.Second, time.Time{})
	var pending int64
	if err := db.Model(&FleetOperationRuntime{}).
		Where("operation_id = ? AND control_requested_at > ?", op.ID, cutoff).Count(&pending).Error; err != nil {
		return nil, err
	}
	if pending > 0 {
		res.Hold = FleetHoldControlPending
		return res, nil
	}
	// Completion comes before every pause: the thresholds and the dependency clock only hold back lines
	// still to be posted, and a finished operation paused by them could never be resumed (its counts
	// never fall) nor reach DISPATCHED.
	post, finish, err := fleetDriveWork(db, op)
	if err != nil {
		return nil, err
	}
	if finish && canary == nil {
		return api.finishDriven(ctx, res, op)
	}
	if !post || fleetHandedOver(op) && !api.FleetHandoffActive(op.Kind) {
		return res, nil
	}
	// A continuous POST_ERROR hold is the first failure time, on the database clock.
	// Recheck that retrying lines remain: a stale hold alone must never pause a finished operation.
	// The clock never starts before this execution epoch did: a hold carried across a pause and a
	// resume is the earlier epoch's, and a resume whose clear of it was lost (a stopped process, a
	// failed statement) must still give the resumed operation its own 24 hours.
	var unavailable int64
	dependencyCutoff := fleetTimestampAfter(db, -24*time.Hour, time.Time{})
	held := db.Model(&FleetOperationRuntime{}).
		Where("operation_id = ? AND hold_code = ? AND hold_since <= ?", op.ID, FleetHoldPostError, dependencyCutoff)
	if op.TargetKind == fleetTargetKindSnapshot {
		// The freshness storeFleetHold applies: a snapshot hold no pass has seen for the stall window
		// went unobserved through a closed activation, so its age is not a continuous failure. This
		// pass's own hold restarts the clock instead.
		held = held.Where("(hold_seen_at IS NULL OR hold_seen_at >= ?)", fleetTimestampAfter(db, -fleetExecutorStall, time.Time{}))
	}
	if err := held.
		Where("EXISTS (?)", db.Model(&FleetOperation{}).Select("1").
			Where("id = ? AND execution_epoch = ? AND state_changed_at <= ?", op.ID, op.ExecutionEpoch, dependencyCutoff)).
		Where("EXISTS (?)", fleetDependencyLines(db, op).Select("1")).Count(&unavailable).Error; err != nil {
		return nil, err
	}
	if unavailable > 0 {
		return api.pauseDriven(ctx, res, op, FleetPauseDependency)
	}

	// Only the confirming pass carries freshly observed evidence.
	if outcomeWave(op) && ctx.Value(outcomeStepKey{}) == nil {
		// Waiting for confirmation must not reset a real dependency failure.
		return res, api.holdForUndecidedLines(db, op, res)
	}
	// 1. The lease.
	lease, hold, err := api.fleetLease(ctx, op)
	bulkMetrics.decided(lease, hold, err)
	if err != nil {
		return nil, err
	}
	if hold != "" {
		res.Hold = hold
		return res, nil
	}
	if lease == nil {
		// A definite "no": the grantee no longer holds the authorities. Nothing posted is undone.
		if _, perr := api.fleetAutoPause(ctx, token, op.ExecutionEpoch, FleetPauseAuthorityRevoked); perr != nil && !isStaleDecision(perr) {
			return nil, perr
		}
		res.Paused = FleetPauseAuthorityRevoked
		return res, nil
	}

	// 2. Snapshot thresholds were checked with the wave hints and any
	// transition rechecks them under the fence. Legacy operations recount.
	if op.TargetKind != fleetTargetKindSnapshot {
		if reason, err := fleetThresholdReached(db, op); err != nil {
			return nil, err
		} else if reason != "" {
			return api.pauseDriven(ctx, res, op, reason)
		}
	}

	// 3-4. Bound the due read before charging attempts, including retries.
	caps, err = api.fleetPacingCaps(ctx, op, caps, scale)
	if err != nil {
		return nil, err
	}
	allowed, err := api.fleetAllowed(ctx, op, caps, scale)
	if err != nil {
		return nil, err
	}
	limit := allowed
	if scale {
		limit = min(limit, fleetScaleBatch)
	}
	// A census that withdrew the pass's rule since it was decided ends the pass the
	// way a withdrawal after posting does: replica-local, never over a peer's hold.
	if !mode.holds() {
		return api.holdWithdrawnPass(db, op, res)
	}
	var due []FleetOperationLine
	if canary != nil {
		due, err = fleetDueLinesInRange(db, op, min(limit, 1), &fleetOrdinalBounds{hi: 1})
	} else {
		due, err = api.selectFleetDueLines(db, op, limit, mode)
	}
	if err != nil {
		return nil, err
	}
	// The census can withdraw the rule while selection reads; an empty probe must not
	// then decide (and clear) the operation's shared hold under the withdrawn rule.
	if !mode.holds() {
		return api.holdWithdrawnPass(db, op, res)
	}
	if len(due) == 0 {
		// Nothing this replica may take now: every line it probed is backing off, or a
		// foreign range it has not probed yet still has work for its owner or a later pass.
		// One waiting out an undecided failure keeps its hold.
		if err := api.holdForUndecidedLines(db, op, res); err != nil {
			return res, err
		}
		return res, nil
	}
	granted, err := api.acquireFleetPermits(ctx, op.ID, op.TargetKind, len(due), allowed, time.Time{}, caps, mode)
	if errors.Is(err, errFleetScaleModeChanged) {
		// The census withdrew the scale rule while this pass waited for the permit
		// locks. Nothing was charged; the next pass decides the rule afresh. An
		// undecided dependency keeps POST_ERROR, so its auto-pause clock runs on.
		return api.holdWithdrawnPass(db, op, res)
	}
	if err != nil {
		return nil, err
	}
	bulkMetrics.permitted(len(due), granted)
	if granted == 0 {
		if err := api.holdForUndecidedLines(db, op, res); err != nil {
			return res, err
		}
		if res.Hold == "" {
			res.Hold = FleetHoldRateLimit
		}
		return res, nil
	}
	due = due[:granted]

	// 5. The posts.
	var mu sync.Mutex
	var wg sync.WaitGroup
	workers := FleetDriverWorkers
	if scale {
		workers = fleetScaleWorkers
	}
	if db.Dialector.Name() != "postgres" {
		workers = 1 // the SQLite fixtures take one writer at a time
	}
	sem := make(chan struct{}, workers)
	var stop, withdrawn bool
	var firstErr error
	// stillPacing reports, under mu, whether the pass's pinned rule still holds, and
	// stops the pass once it does not: nothing more posts under the permits it charged.
	stillPacing := func() bool {
		if !withdrawn && !mode.holds() {
			withdrawn, stop = true, true
		}
		return !withdrawn
	}
posting:
	for _, line := range due {
		mu.Lock()
		stillPacing()
		halted := stop
		mu.Unlock()
		if halted || fleetHandedOver(op) && !time.Now().Before(handoffUntil) {
			break
		}
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			mu.Lock()
			firstErr = errors.Join(firstErr, ctx.Err())
			mu.Unlock()
			break posting
		}
		wg.Add(1)
		go func(lineID uint) {
			defer wg.Done()
			defer func() { <-sem }()
			release, err := api.acquireFleetDriverPost(ctx)
			if err != nil {
				mu.Lock()
				firstErr = errors.Join(firstErr, err)
				mu.Unlock()
				return
			}
			defer release()
			// Both waits above may outlast the census: check the pinned rule again last.
			mu.Lock()
			pacing := stillPacing()
			mu.Unlock()
			if !pacing {
				return
			}
			started := time.Now() // a duration on this process's monotonic clock, never compared with stored time
			r, perr := api.PostFleetLine(ctx, op.ID, lineID, *lease)
			if perr == nil && r.Outcome == FleetPostReserved && op.Kind == FleetKindCommandsSend {
				// Nothing limits how many commands are in flight, so the reservation goes out at once
				// under the permit it already holds. One left over is recovered by the retry above.
				r, perr = api.sendFleetHandoff(ctx, op, lineID, time.Time{})
			}
			bulkMetrics.post(op.Kind, r, perr, time.Since(started))
			if perr != nil {
				// An undecided error is neither a refusal nor a reason to starve later lines. Keep it
				// visible with its own code and backoff, and return the error after pass bookkeeping.
				rerr := api.RecordFleetLineRetry(ctx, lineID, FleetHoldPostError, time.Time{})
				mu.Lock()
				defer mu.Unlock()
				res.Hold = FleetHoldPostError
				if firstErr == nil {
					firstErr = perr
				}
				if rerr != nil {
					firstErr = errors.Join(firstErr, rerr)
				}
				return
			}
			mu.Lock()
			defer mu.Unlock()
			switch r.Outcome {
			case FleetPosted:
				res.Posted++
			case FleetPostRefused:
				res.Refused++
			case FleetPostSkipped:
				res.Skipped++
			case FleetPostBusy:
				res.Busy++
			case FleetPostLostRace:
				res.LostRace++
			case FleetPostRetry:
				res.Retried++
				res.Hold = FleetHoldPostError
			case FleetPostNotActivated:
				res.Hold, stop = FleetHoldNotActivated, true
			case FleetPostFenceRefused, FleetPostLeaseExpired, FleetPostFenceBusy:
				stop = true
			}
		}(line.ID)
	}
	wg.Wait()
	if firstErr != nil {
		return res, firstErr
	}
	// A withdrawal while the last posts ran (a snapshot post rolls back as FENCE_REFUSED)
	// is still a withdrawal: the pass holds for it rather than looking unheld.
	stillPacing()
	// 6. Completion.
	if res.Hold == "" && !stop && canary == nil {
		_, finish, err := fleetDriveWork(db, op)
		if err != nil {
			return res, err
		}
		if finish {
			return api.finishDriven(ctx, res, op)
		}
	}
	if withdrawn {
		return api.holdWithdrawnPass(db, op, res)
	}
	// A pass cut short (an expired lease, a busy fence) has not shown the undecided lines recovered:
	// clearing POST_ERROR here would restart the dependency auto-pause clock on every slow pass.
	if err := api.holdForUndecidedLines(db, op, res); err != nil {
		return res, err
	}
	return res, nil
}

// holdWithdrawnPass ends a pass whose pacing rule the census withdrew. A hold read from
// the operation's own lines (undecided dependency lines keep POST_ERROR) is stored like
// any pass's, so the dependency clock starts; otherwise the pass returns NOT_ACTIVATED,
// a blocking hold that is this replica's view only and is not stored over a peer's.
func (api *Api) holdWithdrawnPass(db *gorm.DB, op *FleetOperation, res *FleetDriveResult) (*FleetDriveResult, error) {
	if err := api.holdForUndecidedLines(db, op, res); err != nil {
		return res, err
	}
	if res.Hold == "" {
		res.Hold = FleetHoldNotActivated
		res.withdrawn = true
	}
	return res, nil
}

// fleetRunnableRemains is fleetPlannedRemains for the gauges: a snapshot operation's
// runnable lines are its active wave's, never a later wave's waiting for its turn.
func fleetRunnableRemains(db *gorm.DB, op *FleetOperation) (bool, error) {
	if op.TargetKind != fleetTargetKindSnapshot {
		return fleetPlannedRemains(db, op.ID)
	}
	var ids []int64
	err := fleetDriverPlans(db, op).Limit(1).Pluck("operation_id", &ids).Error
	return len(ids) > 0, err
}

// fleetDueLineUnion supplies the FROM clause of a typed FleetOperationLine read.
type fleetDueLineUnion struct{ clause.Expr }

func (fleetDueLineUnion) Name() string { return "FROM" }

func (union fleetDueLineUnion) MergeClause(c *clause.Clause) { c.Expression = union.Expr }

// fleetDueLines reads the next lines the driver may post: PLANNED and not backing off, in ordinal order.
// The posting value is the literal predicate for the reason fleetPlannedRemains gives.
func fleetDueLines(db *gorm.DB, op *FleetOperation, limit int) ([]FleetOperationLine, error) {
	return fleetDueLinesInRange(db, op, limit, nil)
}

func fleetDueLinesInRange(db *gorm.DB, op *FleetOperation, limit int, bounds *fleetOrdinalBounds) ([]FleetOperationLine, error) {
	var due []FleetOperationLine
	planned := fleetDriverPlans(db.Session(&gorm.Session{}), op)
	if bounds != nil {
		planned = planned.Where("ordinal > ? AND ordinal <= ?", bounds.lo, bounds.hi)
	}
	if db.Dialector.Name() == "postgres" {
		// The first-attempt index supplies ordinal order for this operation,
		// so it can stop after one batch. For retries, order the elapsed
		// range by ordinal after seeking by time. The order expression keeps
		// LIMIT from favoring an ordinal index walk over future retries.
		planned = planned.Select("id", "ordinal", "tenant_id")
		first := planned.Session(&gorm.Session{}).Where("next_attempt_at IS NULL").Order("ordinal").Limit(limit)
		retries := planned.Session(&gorm.Session{}).Where("next_attempt_at IS NOT NULL AND next_attempt_at <= ?", fleetSettlementCutoff(db, 0)).
			Order("ordinal + 0").Limit(limit)
		// The alias matches the model so the tenant callback can qualify the outer predicate.
		source := fleetDueLineUnion{clause.Expr{
			SQL: "((?) UNION ALL (?)) AS fleet_operation_lines", Vars: []any{first, retries},
		}}
		err := db.Clauses(source).
			Select("id", "ordinal").Order("ordinal").Limit(limit).Find(&due).Error
		return due, err
	}
	err := planned.Select("id", "ordinal").Where("(next_attempt_at IS NULL OR next_attempt_at <= ?)", fleetTimestamp(db)).
		Order("ordinal").Limit(limit).Find(&due).Error
	return due, err
}

// holdForUndecidedLines holds a pass under POST_ERROR while any PLANNED line's last attempt failed undecided,
// so the hold and its start survive the passes that only wait out that line's backoff or post other lines.
// Successful recovery removes the line from this set; retryable failures retain the hold through backoff.
func (api *Api) holdForUndecidedLines(db *gorm.DB, op *FleetOperation, res *FleetDriveResult) error {
	if res.Hold != "" {
		return nil
	}
	var n int64
	if err := fleetDependencyLines(db, op).Count(&n).Error; err != nil {
		return err
	}
	if n > 0 {
		res.Hold = FleetHoldPostError
	}
	return nil
}

// Busy devices are ordinary contention. Undecided errors and retryable dependency failures
// keep POST_ERROR active even on a pass that only waits for next_attempt_at.
func fleetDependencyLines(db *gorm.DB, op *FleetOperation) *gorm.DB {
	return fleetDriverPlans(db, op).Where("attempts > 0 AND last_error_code IN ?",
		[]string{FleetHoldPostError, "CONNECTION_LOST", "DEADLOCK", "SERIALIZATION", "LOCK_TIMEOUT", "STATEMENT_TIMEOUT", "POST_DEADLINE", "ATTRIBUTE_ROW_BUSY", fleetControlDeferred})
}

// Both PostgreSQL ranges, SQLite and retry holds use the same active wave.
// A missing snapshot wave binds NULL and cannot match any line.
func fleetDriverPlans(db *gorm.DB, op *FleetOperation) *gorm.DB {
	q := db.Model(&FleetOperationLine{}).Where("operation_id = ? AND "+fleetPlannedPredicate, op.ID)
	if op.TargetKind == fleetTargetKindSnapshot {
		q = q.Where("wave_no = ?", op.ActiveWave)
	}
	return q
}

// fleetPlannedRemains answers whether any line of the operation is still PLANNED, reading at most one
// entry of idx_fleet_operation_lines_planned. The driver asks on every pass, every second, on every
// replica, and only ever wanted to know whether the answer is zero: a count read every PLANNED line
// of the change (all of a fresh 10,000-target one) to learn that, twice a pass.
//
// The posting value is spelled into the statement, never bound. pgx runs this as a cached prepared
// statement, and once Postgres switches it to a generic plan the planner cannot see a bound value,
// so it cannot prove `posting = $n` implies the partial index's predicate and walks every line of
// the operation through another index instead: all of them for an operation whose lines were all
// posted, the case this asks about most.
func fleetPlannedRemains(db *gorm.DB, opID uint) (bool, error) {
	var ids []int64
	err := db.Model(&FleetOperationLine{}).Where("operation_id = ? AND "+fleetPlannedPredicate, opID).
		Limit(1).Pluck("operation_id", &ids).Error
	return len(ids) > 0, err
}

// fleetPlannedPredicate is idx_fleet_operation_lines_planned's own predicate, as a literal.
const fleetPlannedPredicate = "posting = '" + FleetPostingPlanned + "'"

// fleetPostedPredicate is the predicate of uix_fleet_operation_lines_reverses and the other POSTED
// partial indexes, as a literal, for the same reason: a bound posting value cannot be proved to
// imply it under a generic plan. Use it only where the value is fixed, never for a caller's filter.
const fleetPostedPredicate = "posting = '" + FleetPostingPosted + "'"

func isStaleDecision(err error) bool {
	var fe *FleetOperationError
	return errors.As(err, &fe) && (fe.Code == FleetCodeIllegalTransition || fe.Code == FleetCodeContractWidened)
}

// fleetLease asks for a fresh standing answer. It returns a lease when the grantee still holds the
// authorities, nil with no hold for a definite no, and a hold for anything that is not an answer (an error,
// a timeout, no checker wired): an unavailable answer is never a pass and never a pause.
func (api *Api) fleetLease(ctx context.Context, op *FleetOperation) (*FleetLease, string, error) {
	if api.PrincipalStanding == nil {
		return nil, FleetHoldAuthorityUnavailable, nil
	}
	askCtx, cancel := context.WithTimeout(ctx, FleetStandingTimeout)
	defer cancel()
	sent := time.Now() // the lease counts from when the question was SENT, on this process's monotonic clock
	required := fleetStandingAuthorities
	if k, ok := fleetHandoffKinds[op.Kind]; ok {
		required = strings.Fields(k.startAuthorities())
	}
	if fleetIntentStarted(op) {
		required = strings.Fields(intentStartAuthorities)
	}
	lease := &FleetLease{Epoch: op.ExecutionEpoch, Grantee: op.Grantee, Deadline: sent.Add(FleetLeaseTTL)}
	var qualifies, present bool
	if outcomeWave(op) {
		step, _ := ctx.Value(outcomeStepKey{}).(*outcomeStep)
		if step == nil || !op.IntentPermitId.Valid || step.PermitId == nil || *step.PermitId != op.IntentPermitId.Int64 ||
			step.StartedBy == nil || *step.StartedBy != op.Grantee || step.StartedSession == nil {
			return nil, FleetHoldAuthorityUnavailable, nil
		}
		lease.outcomePermit, lease.outcomeSession = *step.PermitId, *step.StartedSession
		// A retry must still refer to the sign-in that started this operation.
		var contract FleetOperationContract
		if err := api.RDB.DB(askCtx).Select("actor_session").Where("operation_id = ? AND version = ?", op.ID, op.ContractVersion).Take(&contract).Error; err != nil ||
			!contract.ActorSession.Valid || contract.ActorSession.String != lease.outcomeSession {
			return nil, FleetHoldAuthorityUnavailable, nil
		}
		pair := PrincipalSession{Principal: lease.Grantee, Sid: lease.outcomeSession}
		qualifies, present = api.OutcomeStarterStanding(askCtx, pair, required)
	} else {
		answer, err := api.PrincipalStanding.PrincipalStanding(askCtx, []string{op.Grantee}, required)
		if err != nil {
			return nil, FleetHoldAuthorityUnavailable, nil
		}
		qualifies, present = answer[op.Grantee]
	}
	if !present {
		return nil, FleetHoldAuthorityUnavailable, nil
	}
	if !qualifies {
		return nil, "", nil
	}
	return lease, "", nil
}

// fleetAllowed is the most posting attempts this operation may start in a second: its own effective rate,
// the tenant's cap shared among the tenant's running operations, and the instance's shared among the instance's.
func (api *Api) fleetAllowed(ctx context.Context, op *FleetOperation, caps FleetCaps, scale bool) (int, error) {
	var tenantRunning, instanceRunning int64
	if err := api.RDB.DB(ctx).Model(&FleetOperation{}).Where("dispatch = ?", FleetDispatchRunning).Count(&tenantRunning).Error; err != nil {
		return 0, err
	}
	running := api.RDB.DB(core.WithSystemContext(ctx)).Model(&FleetOperation{}).Where("dispatch = ?", FleetDispatchRunning)
	if scale {
		// Split the instance by tenant first. Opening another operation
		// must not buy another tenant's share of the instance.
		running = running.Distinct("tenant_id")
	}
	if err := running.Count(&instanceRunning).Error; err != nil {
		return 0, err
	}
	allowed := int(op.EffPostsPerSecond)
	if scale {
		share := min(caps.TenantPostsPerSecond, caps.InstancePostsPerSecond/int(max(instanceRunning, 1)))
		return min(allowed, max(1, share/int(max(tenantRunning, 1)))), nil
	}
	if t := caps.TenantPostsPerSecond / int(max(tenantRunning, 1)); t < allowed {
		allowed = t
	}
	if i := caps.InstancePostsPerSecond / int(max(instanceRunning, 1)); i < allowed {
		allowed = i
	}
	return max(allowed, 1), nil
}

// AcquireFleetPermits takes up to want posting permits for one operation from its one-second window, under
// the runtime row's lock so replicas share the count. A permit is one posting ATTEMPT, whatever its outcome,
// so the pacing bounds lock traffic and not only successful posts. It returns how many it granted.
// now is a SQLite fixture input only; PostgreSQL ignores the caller's clock.
func (api *Api) AcquireFleetPermits(ctx context.Context, opID uint, want, allowed int, now time.Time) (int, error) {
	return api.acquireFleetPermits(ctx, opID, fleetTargetKindDeviceList, want, allowed, now, DefaultFleetCaps, api.fleetScaleMode())
}

func (api *Api) acquireFleetPermits(ctx context.Context, opID uint, target string, want, allowed int, now time.Time, caps FleetCaps, mode fleetScaleMode) (int, error) {
	if mode.on {
		return api.acquireFleetScalePermits(ctx, opID, target, want, allowed, caps, mode)
	}
	db := api.RDB.DB(ctx)
	if db.Dialector.Name() == "postgres" {
		tenant, ok := core.TenantFromContext(ctx)
		if !ok || tenant == "" {
			return 0, core.ErrNoTenant
		}
		var granted int
		var window sql.NullTime
		err := db.Raw(fleetAcquirePermitsSQL, sql.Named("id", opID), sql.Named("tenant", tenant),
			sql.Named("want", max(want, 0)), sql.Named("allowed", max(allowed, 0))).Row().Scan(&granted, &window)
		if errors.Is(err, sql.ErrNoRows) {
			err = gorm.ErrRecordNotFound
		}
		if err == nil && fleetPermitHook != nil {
			fleetPermitHook(window.Time, granted)
		}
		return granted, err
	}
	if now.IsZero() {
		now = fleetClock()
	}
	granted := 0
	err := db.Transaction(func(tx *gorm.DB) error {
		var rt FleetOperationRuntime
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("operation_id = ?", opID).First(&rt).Error; err != nil {
			return err
		}
		issued := int(rt.PaceIssued)
		start := rt.PaceWindowStart
		// A window that starts in the future rolls, as in the PostgreSQL statement.
		if !start.Valid || !start.Time.After(now.Add(-time.Second)) || start.Time.After(now) {
			start, issued = sql.NullTime{Time: now, Valid: true}, 0
		}
		granted = max(min(want, allowed-issued), 0)
		if err := tx.Model(&FleetOperationRuntime{}).Where("operation_id = ?", opID).
			Updates(map[string]any{"pace_window_start": start, "pace_issued": issued + granted}).Error; err != nil {
			return err
		}
		if fleetPermitHook != nil {
			fleetPermitHook(start.Time, granted)
		}
		return nil
	})
	return granted, err
}

// touchFleetRuntime records the driver's heartbeat and progress (and a cleared hold) in one autocommit
// statement, outside every lock order. A hold it stores goes through storeFleetHold.
func (api *Api) touchFleetRuntime(ctx context.Context, op *FleetOperation, progressed *bool, hold *string) {
	db := api.RDB.DB(ctx)
	now := fleetTimestamp(db)
	changes := map[string]any{"driver_seen_at": now}
	if hold != nil && *hold == "" {
		changes["hold_code"], changes["hold_seen_at"], changes["hold_since"] = "", nil, nil
	}
	if progressed != nil && *progressed {
		changes["last_progress_at"] = now
	}
	// Best effort by design: a missed heartbeat is visible as STALLED, and must never fail the pass.
	_ = db.Model(&FleetOperationRuntime{}).Where("operation_id = ?", op.ID).Updates(changes).Error
	if hold != nil && *hold != "" {
		_ = api.storeFleetHold(db, op, *hold)
	}
}

// fleetHoldFenceWait bounds how long a pass waits for the operation's fence and runtime row to store its
// hold. The write is best effort: one skipped is decided again by the next pass. A variable for tests.
var fleetHoldFenceWait = "2s"

// storeFleetHold stores a pass's hold only while the operation is still RUNNING in the epoch the pass
// read, so a pass that decided its hold before a peer finished, paused or resumed the operation never
// writes that stale hold over the peer's later decision. It reads that state under the operation's
// fence taken SHARED, as the posting path does: a control transition holds the fence exclusively until
// it commits, so the state read here is the committed one (a statement that merely waited for the
// runtime row would still judge the operation from its snapshot taken before the wait). The runtime row
// is then locked before anything is judged, so the statements after it read what committed while it
// waited: posting shares the fence, and scale pacing holds the runtime row in its own transaction.
// Lock order: the fence, then the runtime row; nothing that holds the runtime row waits for the fence.
// POST_ERROR is stored only while a dependency line still qualifies, so a hold decided before a peer
// recovered the line cannot lend its hold_since to a later, unrelated failure.
func (api *Api) storeFleetHold(db *gorm.DB, op *FleetOperation, code string) error {
	now := fleetTimestamp(db)
	// hold_since is when THIS hold began: it moves only when the code changes.
	since := gorm.Expr("CASE WHEN hold_code <> ? THEN ? ELSE hold_since END", code, now)
	if op.TargetKind == fleetTargetKindSnapshot {
		// A snapshot operation is not driven at all while snapshot activation is closed, so a hold
		// it carried through such a gap says nothing about the time in between: its lines may have
		// recovered meanwhile. Its clock restarts when no pass has seen the hold for longer than the
		// executor's stall window, so a stale age is never lent to whatever fails next.
		since = gorm.Expr("CASE WHEN hold_code <> ? OR hold_seen_at < ? THEN ? ELSE hold_since END",
			code, fleetTimestampAfter(db, -fleetExecutorStall, time.Time{}), now)
	}
	held := map[string]any{"hold_code": code, "hold_seen_at": now, "hold_since": since}
	return db.Transaction(func(tx *gorm.DB) error {
		if err := fleetSetLockTimeout(tx, fleetHoldFenceWait); err != nil {
			return err
		}
		if err := fleetFence(tx, fleetOpKey(op.TenantId, op.ID), true, "HOLD"); err != nil {
			return err
		}
		var locked FleetOperationRuntime
		row := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("operation_id").
			Where("operation_id = ?", op.ID).Limit(1).Find(&locked)
		if row.Error != nil || row.RowsAffected == 0 {
			return row.Error
		}
		var cur FleetOperation
		n := tx.Select("id", "dispatch", "execution_epoch", "target_kind", "active_wave").
			Where("id = ? AND dispatch = ? AND execution_epoch = ?", op.ID, FleetDispatchRunning, op.ExecutionEpoch).
			Limit(1).Find(&cur)
		if n.Error != nil || n.RowsAffected == 0 {
			return n.Error
		}
		q := tx.Model(&FleetOperationRuntime{}).Where("operation_id = ?", op.ID)
		if code == FleetHoldPostError {
			q = q.Where("EXISTS (?)", fleetDependencyLines(tx, &cur).Select("1"))
		}
		return q.Updates(held).Error
	})
}

// fleetAutoPause moves a RUNNING operation to PAUSED with a reason, through the same fence as any control
// transition. It is refused as stale (ILLEGAL_TRANSITION) when the operation is no longer in the epoch the
// decision was made in: a decision taken under an old state is never applied to a newer one.
func (api *Api) fleetAutoPause(ctx context.Context, token string, epoch int64, reason string) (*FleetOperation, error) {
	return api.fleetControl(ctx, token, fleetEventAutoPause, func(tx *gorm.DB, op *FleetOperation, now time.Time) (map[string]any, *FleetOperationEvent, error) {
		if op.Dispatch != FleetDispatchRunning || op.ExecutionEpoch != epoch {
			return nil, nil, illegal(op, "paused by the driver")
		}
		return map[string]any{"dispatch": FleetDispatchPaused, "pause_reason": reason},
			&FleetOperationEvent{Kind: fleetEventAutoPause, Reason: reason}, nil
	})
}

// fleetThresholdReached names the threshold an explicit list's counts have reached, or "".
func fleetThresholdReached(db *gorm.DB, op *FleetOperation) (string, error) {
	if op.EffFailureThreshold.Valid {
		if n, err := fleetFailureCount(db, op); err != nil || n >= int64(op.EffFailureThreshold.Int32) {
			return FleetPauseFailureThreshold, err
		}
	}
	if op.EffAmbiguityThreshold.Valid {
		if n, err := fleetAmbiguityCount(db, op); err != nil || n >= int64(op.EffAmbiguityThreshold.Int32) {
			return FleetPauseAmbiguity, err
		}
	}
	return "", nil
}

func (api *Api) pauseDriven(ctx context.Context, res *FleetDriveResult, op *FleetOperation, reason string) (*FleetDriveResult, error) {
	if _, err := api.fleetAutoPause(ctx, op.Token, op.ExecutionEpoch, reason); err != nil && !isStaleDecision(err) {
		return nil, err
	}
	res.Paused = reason
	return res, nil
}

// finishDriven rechecks the driver's decision under the exclusive operation fence.
func (api *Api) finishDriven(ctx context.Context, res *FleetDriveResult, op *FleetOperation) (*FleetDriveResult, error) {
	var decision *FleetOperationEvent
	_, err := api.fleetControl(ctx, op.Token, fleetEventDispatched, func(tx *gorm.DB, cur *FleetOperation, now time.Time) (map[string]any, *FleetOperationEvent, error) {
		if cur.Dispatch != FleetDispatchRunning || cur.ExecutionEpoch != op.ExecutionEpoch {
			return nil, nil, illegal(cur, "dispatched")
		}
		if cur.TargetKind == fleetTargetKindSnapshot {
			changes, event, err := advanceFleetWave(tx, cur, now)
			decision = event
			return changes, event, err
		}
		_, finish, err := fleetDriveWork(tx, cur)
		if err != nil {
			return nil, nil, err
		}
		if !finish {
			return nil, nil, illegal(cur, "dispatched while lines remain")
		}
		var posted int64
		if err := tx.Model(&FleetOperationLine{}).Where("operation_id = ? AND posting = ?", cur.ID, FleetPostingPosted).Count(&posted).Error; err != nil {
			return nil, nil, err
		}
		changes, event := fleetDispatchChanges(cur, posted, now)
		decision = event
		return changes, event, nil
	})
	if err != nil {
		if isStaleDecision(err) {
			return res, nil
		}
		return res, err
	}
	// Report our committed decision even if a successor has since run.
	res.Dispatched = decision.Kind == fleetEventDispatched
	if decision.Kind == fleetEventAutoPause {
		res.Paused = decision.Reason
	}
	return res, nil
}

func fleetDispatchChanges(op *FleetOperation, posted int64, now time.Time) (map[string]any, *FleetOperationEvent) {
	changes := map[string]any{"dispatch": FleetDispatchDispatched, "dispatched_at": now}
	if posted == 0 || fleetServerAppliedKind(op.Kind) {
		changes["evidence"], changes["closed_at"] = fleetEvidenceClosedText, now
	}
	return changes, &FleetOperationEvent{Kind: fleetEventDispatched}
}

// FleetDispatchDispatched is the state an operation rests in once every line has been decided.
const FleetDispatchDispatched = string(ledger.DispatchDispatched)
