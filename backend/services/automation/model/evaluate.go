// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/intent"
)

// This file is one evaluation: what an intent's holder of a Claim asks device-management, what it
// concludes, and the one Completion it hands back. It writes nothing itself. Everything it learns
// reaches the database through CompleteEvaluation, under the claim's fencing predicate.
//
// 🔴 AN EVALUATION ONLY READS. Every call it makes is one of the observation seam's queries; it
// holds no document that changes a device, and SHADOW is the only mode it can record
// (intent.PlanMode refuses ACTIVE in this build).
//
// 🔴 IT IS BOUNDED AS A WHOLE, NOT CALL BY CALL. One seam call may take 35 s and a walk makes
// many, so the 60 s claim lease bounds nothing by itself. An evaluation runs under ONE deadline
// (EvaluationDeadline), renews its claim on a heartbeat while it runs, and is abandoned the moment
// a renewal finds the claim taken over or the caller's context ends:
//
//   - claim lost: nothing is written; the new holder evaluates;
//   - caller cancelled (the pod is stopping): nothing is written; the claim expires;
//   - deadline passed with the claim still held: the evaluation completes as a dependency failure
//     and backs off. An answer that arrives after the deadline is discarded, never recorded.
//
// 🔴 ONLY CODES ARE KEPT. A failed call's error text and a rejection's reason come from another
// service and are never stored: a plan, the runtime row and the journal carry codes from a closed
// vocabulary (intent's status codes, the seam's six target codes), and the Evaluation an evaluator
// returns names a failure by one of the sentinels below.

const (
	// EvaluationDeadline bounds one whole evaluation: every seam call, the walk and the diff.
	EvaluationDeadline = 4 * time.Minute
	// ClaimRenewInterval is how often a running evaluation renews its claim. A third of the lease,
	// so two renewals may fail before the lease can lapse.
	ClaimRenewInterval = ClaimLease / 3
	// CompletionTimeout bounds the completion transaction's own context.
	CompletionTimeout = 30 * time.Second
	// PlanSampleSize is the most drifted device tokens a plan row keeps as its sample.
	PlanSampleSize = 100
)

// The journal kinds an evaluation appends.
const (
	// EventStatus: the would-be status or its code changed, or an epoch concluded its first status.
	// Its code is StatusEventCode's: the state, then ":" and the status code when there is one
	// (SATISFIED, BLOCKED:NOT_ACTIVATED, PARTIAL:KEY_UNDECLARED), so the state is never lost to a
	// code two states share.
	EventStatus   = "STATUS"
	StatusCleared = "CLEARED"
	// EventOwnerStanding: the owner's standing answer changed. Its code is one of the three below.
	EventOwnerStanding = "OWNER_STANDING"

	OwnerStandingQualifies    = "OWNER_QUALIFIES"
	OwnerStandingNotQualified = intent.StatusOwnerNotQualified
	OwnerStandingUnknown      = intent.StatusOwnerStandingUnknown
)

// StatusEventCode is a STATUS journal entry's code: the state, then ":" and the status code when
// the status has one. The state is kept because a status code alone can belong to two states
// (KEY_UNDECLARED is BLOCKED or PARTIAL; EMPTY_TARGET is SATISFIED).
func StatusEventCode(state intent.State, code string) string {
	if code == "" {
		return string(state)
	}
	return string(state) + ":" + code
}

// The sentinels an Evaluation names a failed or discarded evaluation by. They are for logs and
// metrics; none is stored.
const (
	// FailNoSeam: the pod holds no device-management client.
	FailNoSeam = "NO_SEAM"
	// FailSeamUnserved: a device-management of an earlier release answered.
	FailSeamUnserved = "SEAM_UNSERVED"
	// FailPageTooLarge: one row outgrew the response cap.
	FailPageTooLarge = "SEAM_PAGE_TOO_LARGE"
	// FailNoAnswer: any other failed call (transport, an unreadable answer, a refusal).
	FailNoAnswer = "SEAM_NO_ANSWER"
	// FailInconsistent: an answer that cannot have come from a correct observation.
	FailInconsistent = "SEAM_ANSWER_INCONSISTENT"
	// FailUnknownTargetCode: a rejection with a code this build does not know.
	FailUnknownTargetCode = "SEAM_TARGET_CODE_UNKNOWN"
	// FailReadinessUnknown: device-management answered that it could not tell whether a bulk
	// change could start.
	FailReadinessUnknown = "READINESS_UNKNOWN"
	// FailDeadline: the evaluation's deadline passed.
	FailDeadline = "EVALUATION_DEADLINE"

	// DiscardObservationMoved: the walked rows do not hash to the digest answered before the walk.
	DiscardObservationMoved = "OBSERVATION_MOVED"
	// DiscardCountMoved: the walk found a different number of members than the digest counted.
	DiscardCountMoved = "MEMBER_COUNT_MOVED"
	// DiscardRejectedMidWalk: a page answered that the target is rejected after the digest accepted it.
	DiscardRejectedMidWalk = "TARGET_REJECTED_MID_WALK"
	// DiscardVersionMoved: a page observed another group version than the digest.
	DiscardVersionMoved = "TARGET_VERSION_MOVED"
)

// FailureCodes is every sentinel a dependency failure may be named by, and DiscardCodes every
// sentinel a discard may be: the closed vocabularies a metric label is drawn from. A sentinel added
// above and not here would be filed as "other"; TestEverySentinelIsListed refuses that.
func FailureCodes() []string {
	return []string{FailNoSeam, FailSeamUnserved, FailPageTooLarge, FailNoAnswer, FailInconsistent,
		FailUnknownTargetCode, FailReadinessUnknown, FailDeadline, SeamBusy, SeamTimeout}
}

// DiscardCodes: see FailureCodes.
func DiscardCodes() []string {
	return []string{DiscardObservationMoved, DiscardCountMoved, DiscardRejectedMidWalk, DiscardVersionMoved}
}

// failureCode names a failed seam call. It reads the error's identity and never its text.
func failureCode(err error) string {
	switch code := seamCode(err); {
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return FailDeadline
	case code == SeamBusy, code == SeamTimeout:
		return code
	case errors.Is(err, ErrSeamUnserved):
		return FailSeamUnserved
	case errors.Is(err, ErrSeamPageTooLarge):
		return FailPageTooLarge
	}
	return FailNoAnswer
}

// Evaluation is what one evaluation did.
type Evaluation struct {
	// Outcome is how it completed; empty when nothing was completed (the claim was lost, the
	// caller was cancelled, or the evaluation could not read its own intent).
	Outcome intent.Outcome
	// Code is the sentinel naming a dependency failure or a discard, and empty otherwise.
	Code string
	// Result is the completion's result (the park and epoch-moved answers among them).
	Result CompleteResult
	// Wall is the evaluation's wall time, as the duty cycle counted it.
	Wall time.Duration
}

// Evaluator runs evaluations for claims the reconciler acquired.
type Evaluator struct {
	API *Api
	// Observer is device-management's observation seam beyond the digest (which is API.Seam). A nil
	// Observer, or a nil API.Seam, makes every evaluation a dependency failure.
	Observer Observer
	// Readiness is the per-tenant readiness cache.
	Readiness *ReadinessCache
	// Deadline bounds one whole evaluation; zero is EvaluationDeadline.
	Deadline time.Duration
	// RenewEvery is the claim heartbeat; zero is ClaimRenewInterval.
	RenewEvery time.Duration
	// Lease is how long a claim is taken to hold without a successful renewal; zero is ClaimLease.
	Lease time.Duration
	// Clock measures wall time; nil is the process clock.
	Clock func() time.Time

	// Test seams, nil in production: renew stands in for API.RenewClaim, afterAsk runs once the
	// last call has answered and before the conclusion is sealed, and beforeComplete runs just
	// before the completion.
	renew          func(context.Context, *Claim) error
	afterAsk       func(context.Context)
	beforeComplete func(*Claim)
}

// NewEvaluator builds an evaluator over the intent resource and the seam's observer.
func NewEvaluator(api *Api, observer Observer) *Evaluator {
	return &Evaluator{API: api, Observer: observer, Readiness: NewReadinessCache()}
}

func (e *Evaluator) clock() time.Time {
	if e.Clock != nil {
		return e.Clock()
	}
	return time.Now()
}

func orDefault(d, fallback time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return fallback
}

// Evaluate runs one evaluation for the claim and completes it. It returns ErrClaimLost when the
// claim was taken over (nothing was written), the caller's context error when that ended first
// (nothing was written), and any other error when the evaluation could not be completed; the
// claim then expires and the next holder evaluates again.
func (e *Evaluator) Evaluate(parent context.Context, c *Claim) (Evaluation, error) {
	start := e.clock()
	parent = core.WithTenant(parent, c.TenantID)
	held, lose := context.WithCancelCause(parent)
	defer lose(nil)
	ctx, cancel := context.WithTimeout(held, orDefault(e.Deadline, EvaluationDeadline))
	defer cancel()

	stopHeartbeat := e.heartbeat(ctx, c, lose)
	d, err := e.observe(ctx, c)
	stopHeartbeat()

	switch {
	case errors.Is(context.Cause(held), ErrClaimLost):
		// 🔴 BEFORE ANYTHING ELSE. A lost claim's evaluation is somebody else's now: whatever it
		// found, and whatever error it met on the way out, it writes nothing.
		return Evaluation{}, ErrClaimLost
	case parent.Err() != nil:
		return Evaluation{}, parent.Err()
	case err != nil:
		return Evaluation{}, err
	}
	d.done.Wall = e.clock().Sub(start)
	if h := e.beforeComplete; h != nil {
		h(c)
	}
	// The completion runs under the caller's context, not the evaluation's: an evaluation that
	// ran out its deadline still has to record that it did.
	cctx, ccancel := context.WithTimeout(parent, CompletionTimeout)
	defer ccancel()
	res, err := e.API.CompleteEvaluation(cctx, c, d.done)
	if err != nil {
		return Evaluation{}, err
	}
	return Evaluation{Outcome: d.done.Outcome, Code: d.code, Result: res, Wall: d.done.Wall}, nil
}

// heartbeat renews the claim every RenewEvery until the returned stop is called. A renewal that
// finds the claim gone, or renewals that have failed for a whole lease, call lose(ErrClaimLost),
// which cancels the evaluation's context and so every call in flight.
func (e *Evaluator) heartbeat(ctx context.Context, c *Claim, lose context.CancelCauseFunc) (stop func()) {
	hctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	renew := e.renew
	if renew == nil {
		renew = e.API.RenewClaim
	}
	lease := orDefault(e.Lease, ClaimLease)
	go func() {
		defer close(done)
		ticker := time.NewTicker(orDefault(e.RenewEvery, ClaimRenewInterval))
		defer ticker.Stop()
		last := time.Now()
		for {
			select {
			case <-hctx.Done():
				return
			case <-ticker.C:
			}
			err := renew(hctx, c)
			switch {
			case err == nil:
				last = time.Now()
			case hctx.Err() != nil:
				return
			case errors.Is(err, ErrClaimLost), time.Since(last) >= lease:
				// A claim that could not be renewed for a whole lease can no longer be taken to
				// be held, whatever the reason the renewals failed.
				lose(ErrClaimLost)
				return
			}
		}
	}()
	return func() { cancel(); <-done }
}

// draft is an evaluation's conclusion as it is built: the completion, and the sentinel that names
// a failure or a discard.
type draft struct {
	done Completion
	code string
}

// fail turns the draft into a dependency failure: no plan, no digest, no member set. An owner
// answer already received stays, because it was an answer.
func (d *draft) fail(code string) {
	d.done.Outcome, d.code = intent.OutcomeDependencyFailure, code
	d.done.Plan, d.done.InputsDigest, d.done.ReplaceMembers, d.done.MemberIDs = nil, "", false, nil
}

// discard turns the draft into a discarded evaluation: the observation did not hold still.
func (d *draft) discard(code string) {
	d.fail(code)
	d.done.Outcome = intent.OutcomeDiscarded
}

// evaluationInputs is what an evaluation reads from its own database before it asks anyone.
type evaluationInputs struct {
	owner      string
	spec       intent.Spec
	specDigest string
	// last is the plan at the runtime row's last_plan_id, or nil when there is none.
	last *IntentPlan
}

// readEvaluationInputs reads the claimed intent's owner, the spec of the version the claim was
// taken at, and the last recorded plan, under the tenant's own context.
func (api *Api) readEvaluationInputs(ctx context.Context, c *Claim) (*evaluationInputs, error) {
	db := api.RDB.DB(core.WithTenant(ctx, c.TenantID))
	var owners []Intent
	if err := db.Select("id", "owner").Where("tenant_id = ? AND id = ?", c.TenantID, c.IntentID).Limit(1).Find(&owners).Error; err != nil {
		return nil, err
	}
	var versions []IntentVersion
	if err := db.Where("tenant_id = ? AND intent_id = ? AND version = ?", c.TenantID, c.IntentID, c.Version).
		Limit(1).Find(&versions).Error; err != nil {
		return nil, err
	}
	if len(owners) == 0 || len(versions) == 0 {
		return nil, fmt.Errorf("intent %d has no readable version %d; it is not evaluated", c.IntentID, c.Version)
	}
	spec, err := api.parseStored.read([]byte(versions[0].Spec))
	if err != nil {
		return nil, fmt.Errorf("intent %d version %d holds a spec this build refuses: %w", c.IntentID, c.Version, err)
	}
	in := &evaluationInputs{owner: owners[0].Owner, spec: spec, specDigest: versions[0].SpecDigest}
	if c.Runtime.LastPlanId.Valid {
		var plans []IntentPlan
		if err := db.Where("tenant_id = ? AND intent_id = ? AND id = ?", c.TenantID, c.IntentID, c.Runtime.LastPlanId.Int64).
			Limit(1).Find(&plans).Error; err != nil {
			return nil, err
		}
		if len(plans) == 1 {
			in.last = &plans[0]
		}
	}
	return in, nil
}

// planFacts reads a stored plan row back into the facts a status rests on.
func planFacts(p *IntentPlan) (*intent.PlanFacts, error) {
	var counts intent.Counts
	if err := json.Unmarshal([]byte(p.Counts), &counts); err != nil {
		return nil, fmt.Errorf("plan %d holds counts that do not parse: %w", p.ID, err)
	}
	return &intent.PlanFacts{
		TargetRejectedCode: p.TargetRejectedCode, CeilingExceeded: p.CeilingExceeded,
		TargetCount: int64(p.TargetCount), Counts: counts,
	}, nil
}

// noCounts is the counts document of a plan with no diff: an empty, rejected or over-ceiling target.
var noCounts = func() string {
	doc, err := json.Marshal(intent.Counts{})
	if err != nil {
		panic(err)
	}
	return string(doc)
}()

func toNullBool(v *bool) *sql.NullBool {
	if v == nil {
		return &sql.NullBool{}
	}
	return &sql.NullBool{Bool: *v, Valid: true}
}

// observe asks device-management and builds the completion. The order is the design's: the
// owner's standing on EVERY evaluation, whatever the digest says; then readiness; then the digest,
// and only when the inputs moved (or the epoch did) the walk and the preview.
//
// A returned error is this pod's own failure (its database, a stored spec it refuses) and
// completes nothing. Everything a dependency did or did not answer is a draft.
func (e *Evaluator) observe(ctx context.Context, c *Claim) (*draft, error) {
	in, err := e.API.readEvaluationInputs(ctx, c)
	if err != nil {
		return nil, err
	}
	d := &draft{done: Completion{MinIntervalSeconds: in.spec.Reconcile.MinIntervalSeconds}}
	standing, readiness := intent.StandingUnknown, intent.ReadinessUnknown
	if err := e.ask(ctx, c, in, d, &standing, &readiness); err != nil {
		return nil, err
	}
	if h := e.afterAsk; h != nil {
		h(ctx)
	}
	// 🔴 A LATE ANSWER IS NO ANSWER. Whatever was concluded, a deadline that has passed makes this
	// evaluation a dependency failure: nothing found after the bound is recorded.
	if ctx.Err() != nil && d.done.Outcome != intent.OutcomeDependencyFailure {
		d.fail(FailDeadline)
	}
	if err := seal(c, in, d, standing, readiness); err != nil {
		return nil, err
	}
	return d, nil
}

// seal computes the would-be status from THIS evaluation's answers and the journal entries for
// what changed. The status rests on the plan this evaluation recorded, or else on the last plan of
// the same epoch; a plan of an earlier epoch describes another published version and is no basis.
func seal(c *Claim, in *evaluationInputs, d *draft, standing intent.Standing, readiness intent.Readiness) error {
	basis := d.done.Plan
	if basis == nil && in.last != nil && in.last.Epoch == c.Epoch {
		basis = in.last
	}
	var facts *intent.PlanFacts
	if basis != nil {
		f, err := planFacts(basis)
		if err != nil {
			return err
		}
		facts = f
	}
	health := HealthAfter(d.done.Outcome, c.Runtime.DiscardStreak)
	state, code, err := intent.Status(facts, standing, health, readiness)
	switch {
	case errors.Is(err, intent.ErrNoPlan):
		// A healthy evaluation with nothing recorded yet has no status, never a default one.
		state, code = "", ""
	case err != nil:
		return err
	}
	d.done.Status, d.done.StatusCode = string(state), code
	// 🔴 THE FIRST STATUS OF AN EPOCH IS ALWAYS JOURNALLED. The runtime row keeps the previous
	// epoch's status across a publish, rollback or resume, so comparing with it alone would journal
	// nothing when the new epoch concludes what the old one did, and the shadow report, which reads
	// the journal as the status timeline, would see that epoch as having no status at all.
	newEpoch := !c.Runtime.StatusEpoch.Valid || c.Runtime.StatusEpoch.Int64 != c.Epoch
	if state != "" && (newEpoch || d.done.Status != c.Runtime.Status || code != c.Runtime.StatusCode) {
		d.done.Events = append(d.done.Events, CompletionEvent{Kind: EventStatus, Code: StatusEventCode(state, code)})
	} else if state == "" && !newEpoch && c.Runtime.Status != "" {
		d.done.Events = append(d.done.Events, CompletionEvent{Kind: EventStatus, Code: StatusCleared})
	}
	if q := d.done.OwnerQualifies; q != nil && *q != c.Runtime.OwnerQualifies {
		eventCode := OwnerStandingUnknown
		if q.Valid {
			eventCode = OwnerStandingNotQualified
			if q.Bool {
				eventCode = OwnerStandingQualifies
			}
		}
		d.done.Events = append(d.done.Events, CompletionEvent{Kind: EventOwnerStanding, Code: eventCode})
	}
	return nil
}

// ask makes the evaluation's calls and fills the draft with what they answered.
func (e *Evaluator) ask(ctx context.Context, c *Claim, in *evaluationInputs, d *draft,
	standing *intent.Standing, readiness *intent.Readiness) error {
	seam, obs := e.API.Seam, e.Observer
	if seam == nil || obs == nil {
		d.fail(FailNoSeam)
		return nil
	}
	spec := in.spec

	// 1. The owner's standing. A failed call is not an answer: the stored one stands. An answered
	// "cannot tell" is recorded as unknown.
	sa, err := callSeam(ctx, 0, func() (StandingAnswer, error) { return obs.Standing(ctx, in.owner) })
	if err != nil {
		d.fail(failureCode(err))
		return nil
	}
	d.done.OwnerQualifies = toNullBool(sa.Qualifies)
	if sa.Qualifies != nil {
		*standing = intent.StandingNotQualified
		if *sa.Qualifies {
			*standing = intent.StandingQualifies
		}
	}

	// 2. Readiness, from the tenant's cache. Unknown is a dependency that did not answer: the
	// evaluation stops here, before any observation, and backs off. Only an answered false is
	// NOT_ACTIVATED, and that changes the status alone; the evaluation goes on observing.
	ready, code := e.Readiness.Get(ctx, c.TenantID, obs)
	d.done.Readiness = toNullBool(ready)
	if ready == nil {
		d.fail(code)
		return nil
	}
	*readiness = intent.ReadinessNotReady
	if *ready {
		*readiness = intent.ReadinessReady
	}

	// 3. The digest, and from it whether anything a plan is a function of moved.
	target := Target{GroupToken: spec.Target.GroupToken, Version: spec.Target.GroupVersion}
	// Legacy specs keep the implicit observation bound so they can still query
	// old pods. Larger specs can observe growth up to the compatibility bound
	// and report the exact count when it exceeds their own ceiling.
	bound := int64(intent.MaxDevicesPerIntent)
	if spec.Ceiling.MaxDevices > bound {
		bound = intent.MaxCompatibleDevicesPerIntent
	}
	da, err := callSeam(ctx, 0, func() (DigestAnswer, error) {
		return digestAtBound(ctx, seam, target, spec.Point.ConfigKey, bound)
	})
	if err != nil {
		d.fail(failureCode(err))
		return nil
	}
	plan := &IntentPlan{Counts: noCounts, BulkChangeReady: *d.done.Readiness}
	if da.Rejected {
		// A rejection is its code, from the six this build knows, and nothing else of the answer.
		if da.Code == nil || !KnownTargetCode(*da.Code) {
			d.fail(FailUnknownTargetCode)
			return nil
		}
		plan.TargetRejectedCode = *da.Code
		if plan.ObservationDigest, err = intent.RejectedObservationDigest(*da.Code); err != nil {
			d.fail(FailUnknownTargetCode)
			return nil
		}
	} else {
		if checkDigestAnswer(spec, da, bound) != nil {
			d.fail(FailInconsistent)
			return nil
		}
		plan.ObservationDigest = *da.Digest
	}
	bucket, err := intent.InstantBucket(spec, c.AcquiredAt)
	if err != nil {
		return err
	}
	inputs, err := intent.InputsDigest(in.specDigest, plan.ObservationDigest, bucket, intent.CompilerBuild)
	if err != nil {
		d.fail(FailInconsistent)
		return nil
	}
	// 🔴 A NEW EPOCH ALWAYS RECORDS A PLAN. A suspend and resume, or a republish, moves the epoch
	// without moving the fleet; the last plan then belongs to another epoch, and the evidence of
	// this one starts with its own row whatever the digest says.
	newEpoch := in.last == nil || in.last.Epoch != c.Epoch
	eligibilityMoved := false
	if !newEpoch && in.last.PlannedLines > 0 {
		eligible := *standing == intent.StandingQualifies && *readiness == intent.ReadinessReady
		eligibilityMoved = !in.last.BulkChangeEligible.Valid || in.last.BulkChangeEligible.Bool != eligible
	}
	if inputs == c.Runtime.LastInputsDigest && !newEpoch && !eligibilityMoved {
		d.done.Outcome = intent.OutcomeUnchanged
		return nil
	}
	walked := false
	var members []int64
	switch {
	case da.Rejected:
	case da.MemberCount > spec.Ceiling.MaxDevices:
		// Over the ceiling is refused, never truncated: no walk, and the count is the evidence.
		plan.CeilingExceeded, plan.TargetCount = true, int32(da.MemberCount)
	case da.MemberCount == 0:
		walked = true
		plan.BacklogReconciles = sql.NullInt32{Valid: true}
	default:
		rows, code, discarded := e.walk(ctx, target, spec.Point.ConfigKey, da)
		if code != "" {
			if discarded {
				d.discard(code)
			} else {
				d.fail(code)
			}
			return nil
		}
		if err := e.plan(ctx, c, spec, da, rows, plan, d); err != nil || d.done.Outcome != "" {
			return err
		}
		walked = true
		members = make([]int64, len(rows))
		for i, r := range rows {
			members[i] = r.DeviceID
		}
		plan.TargetCount = int32(da.MemberCount)
	}
	// 🔴 THE MEMBER SET IS REPLACED ONLY BY A COMPLETED WALK, and cleared when an epoch's first
	// plan had none: joined and left are a difference between two walks of ONE epoch, and a set
	// kept from another epoch, or from a walk that was thrown away, would make them wrong evidence.
	switch {
	case walked:
		encoded, err := intent.EncodeMemberSet(members)
		if err != nil {
			return err
		}
		if !newEpoch && len(c.Runtime.LastMemberIds) > 0 {
			if prev, derr := intent.DecodeMemberSet(c.Runtime.LastMemberIds); derr == nil {
				joined, left, jerr := intent.JoinedLeft(prev, members)
				if jerr != nil {
					return jerr
				}
				plan.JoinedCount = sql.NullInt32{Int32: int32(joined), Valid: true}
				plan.LeftCount = sql.NullInt32{Int32: int32(left), Valid: true}
			}
		}
		d.done.ReplaceMembers, d.done.MemberIDs = true, encoded
	case newEpoch:
		d.done.ReplaceMembers, d.done.MemberIDs = true, nil
	}
	d.done.Outcome, d.done.InputsDigest, d.done.Plan = intent.OutcomeRecorded, inputs, plan
	return nil
}

// walk pages every member of an accepted target, re-hashing the rows as they arrive, and compares
// the walk with the digest answered before it. A walk that does not match is DISCARDED (the fleet
// moved under it); a call that failed is a dependency failure. code is empty when the rows are the
// observation the digest named.
func (e *Evaluator) walk(ctx context.Context, target Target, key string, da DigestAnswer) (rows []intent.Row, code string, discarded bool) {
	hasher := intent.NewObservationHasher()
	rows = make([]intent.Row, 0, da.MemberCount)
	after, limit := int64(0), MaxSeamPageRows
	for {
		page, err := callSeam(ctx, 0, func() (PageAnswer, error) { return e.Observer.Page(ctx, target, key, after, limit) })
		switch {
		case err != nil:
			return nil, failureCode(err), false
		case page.Rejected:
			return nil, DiscardRejectedMidWalk, true
		case page.ResolvedVersion != da.ResolvedVersion:
			return nil, DiscardVersionMoved, true
		}
		for _, row := range page.Rows {
			if err := hasher.Add(row); err != nil {
				return nil, FailInconsistent, false
			}
			// More members than the digest counted: the fleet grew under the walk. Stop here, so
			// a walk is never longer than the target the digest described.
			if hasher.Count() > da.MemberCount {
				return nil, DiscardCountMoved, true
			}
			rows = append(rows, row)
		}
		if page.Next == 0 {
			break
		}
		if len(page.Rows) == 0 || page.Next <= after {
			return nil, FailInconsistent, false
		}
		after = page.Next
		// A page the client had to halve stays halved: the rows after it are no smaller.
		if page.Limit >= 1 && page.Limit < limit {
			limit = page.Limit
		}
	}
	switch {
	case hasher.Count() != da.MemberCount:
		return nil, DiscardCountMoved, true
	case hasher.Sum() != *da.Digest:
		return nil, DiscardObservationMoved, true
	}
	return rows, "", false
}

// plan diffs a completed walk and, when a line drifted, asks the planner what a bulk change of the
// chunk would be. It fills plan, or turns the draft into a dependency failure.
//
// 🔴 THE PREVIEW CARRIES A CHUNK, NEVER THE DRIFT. intent.PreviewLines stops at the spec's line cap
// and at the planner's own byte bound (intent.MaxChunkBytes, len(token)+1 per line), so the
// request is inside both of the planner's bounds by construction and what does not fit is the
// backlog, recorded as the number of reconciles it would take.
func (e *Evaluator) plan(ctx context.Context, c *Claim, spec intent.Spec, da DigestAnswer, rows []intent.Row, plan *IntentPlan, d *draft) error {
	drift, err := intent.Diff(spec, rows, c.AcquiredAt)
	if err != nil {
		return err
	}
	lines, send, err := intent.PreviewLines(spec, da.MemberCount, drift, intent.MaxChunkBytes)
	if err != nil {
		return err
	}
	backlog, err := intent.BacklogReconciles(drift, int(spec.Reconcile.MaxLinesPerReconcile), intent.MaxChunkBytes)
	if err != nil {
		return err
	}
	doc, err := json.Marshal(drift.Counts)
	if err != nil {
		return err
	}
	plan.Counts, plan.DriftCount = string(doc), int32(len(drift.Lines))
	plan.BacklogReconciles = sql.NullInt32{Int32: int32(backlog), Valid: true}
	if !send {
		return nil
	}
	tokens := make([]string, len(lines))
	for i, l := range lines {
		tokens[i] = l.Token
	}
	pa, err := callSeam(ctx, 0, func() (PreviewAnswer, error) {
		return e.Observer.Preview(ctx, spec.Point.ConfigKey, spec.Value, tokens)
	})
	if err != nil {
		d.fail(failureCode(err))
		return nil
	}
	if pa.AdmittedCount+pa.RefusedCount != int64(len(tokens)) {
		d.fail(FailInconsistent)
		return nil
	}
	sample, err := json.Marshal(tokens[:min(len(tokens), PlanSampleSize)])
	if err != nil {
		return err
	}
	plan.PlannedLines = int32(len(lines))
	plan.RequestDigest, plan.PlanDigest, plan.ContractDigest = pa.RequestDigest, pa.PlanDigest, pa.ContractDigest
	plan.Sample = sql.NullString{String: string(sample), Valid: true}
	return nil
}
