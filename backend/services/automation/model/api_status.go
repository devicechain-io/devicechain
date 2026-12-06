// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/intent"
	"gorm.io/gorm"
)

// This file is the READ side of the reconciler: what an intent's served status is, given the
// runtime row and the plan row an evaluation wrote. It writes nothing.
//
// 🔴 NO STATUS IS BETTER THAN A PLAUSIBLE ONE. The runtime row is mutable bookkeeping that outlives
// the epoch it was written in: a publish, rollback, suspend or resume moves the intent's epoch and
// touches no runtime row, so until the next evaluation completes the row still says what the
// PREVIOUS published version would have been. A status is therefore served only when all of these
// hold, and is otherwise absent (nil), never defaulted:
//
//   - the intent is in a lifecycle the reconciler evaluates;
//   - its runtime row records a status;
//   - the row says the status was computed in the intent's CURRENT epoch (status_epoch; every new
//     version is a new epoch, so that is its current version too). The completion that writes a
//     status writes its epoch in the same statement, and no completion of an earlier epoch can
//     commit once the epoch has moved;
//   - every word of it is one this build knows (the states, the status codes, the six target codes,
//     the health values);
//   - it rests on a plan of the current epoch, OR it is one of the BLOCKED statuses that are true
//     with no plan at all (planlessCode).
//
// 🔴 A NULL STATUS EPOCH IS UNKNOWN, NEVER CURRENT. The column was added after the table, nullable,
// so that a pod of the earlier build goes on writing statuses during a rolling upgrade without
// naming it. Such a row's status may be of any epoch, and it has no status until a pod of this
// build completes an evaluation of the intent. That holds even when the row's last plan is of the
// current epoch: the reader has one rule for which epoch a status belongs to, not two.
//
// 🔴 A STATUS WITH NO PLAN IS SERVED ONLY WHEN IT NEEDS NONE. An epoch whose first evaluation could
// not reach device-management has recorded no plan, and its status is BLOCKED
// (DEPENDENCY_UNAVAILABLE): that is served, with a null plan, because it is true and says why
// nothing else is known. The same goes for the other statuses an evaluation concludes before any
// plan exists (the observation would not hold still, the tenant is not activated, the owner's
// standing). Any other state with no plan of the epoch beside it is a contradiction and is not
// served. A plan of an EARLIER epoch is never attached to a status: it describes another
// published version.
//
// 🔴 ONLY CODES ARE SERVED. Nothing here reads free text: not a suspend note, not a plan's sample
// of device tokens, not a digest. The fourth rule is what holds that for the status itself: a
// stored state or code outside the closed vocabulary (text a later release writes, or text that
// should never have been stored) is not passed through to a caller; the intent has no status.

// ServedPlan is the plan a served status rests on: the last one recorded in the intent's epoch.
// Every count in it is a count of the DESIRED RECORD (the configuration DeviceChain holds for each
// device), never of what a device reported.
type ServedPlan struct {
	// Version is the published version the plan was recorded for.
	Version int32
	// Epoch is the intent epoch the plan was recorded in.
	Epoch int64
	// Shadow is true for a plan of what the intent WOULD have done: the only kind this build records.
	Shadow bool
	// EvaluatedAt is when the evaluation that recorded it began.
	EvaluatedAt time.Time
	// TargetRejectedCode is device-management's refusal code for the target, "" when accepted.
	TargetRejectedCode string
	// CeilingExceeded: the target had more members than the intent's ceiling, so none was read.
	CeilingExceeded bool
	// MemberCount is the number of devices in the target; nil when the target was rejected, since
	// nothing was counted.
	MemberCount *int32
	// Counts is the diff by outcome; nil when the plan made no diff (a rejected or over-ceiling
	// target). It is never zeroes standing in for "not measured".
	Counts *intent.Counts
	// PlannedLines is the number of devices the next bulk change would carry; nil with Counts.
	PlannedLines *int32
	// Joined and Left are the devices that entered and left the target since the previous plan of
	// the epoch; nil when there was no previous member set to compare with.
	Joined, Left *int32
	// BacklogReconciles is how many reconciles the drift would take; nil when no walk was made.
	BacklogReconciles *int32
	// BulkChangeReady is whether a bulk change could start in the tenant when the plan was
	// recorded; nil when that was not known.
	BulkChangeReady *bool
}

// ServedStatus is an intent's status as served. See the file comment for when there is none.
type ServedStatus struct {
	// Shadow is true when the status is what the intent WOULD be if it acted, which is the only
	// kind this build records.
	Shadow bool
	State  intent.State
	// Code qualifies the state; "" when it has none.
	Code   string
	Health intent.Health
	// EvaluatedAt is when the status was last recomputed (every completed evaluation does).
	EvaluatedAt time.Time
	// ObservedAt is when the target was last observed in full; nil when it has not been.
	ObservedAt *time.Time
	// OwnerQualifies is the owner's standing; nil when device-management could not tell.
	OwnerQualifies *bool
	OwnerCheckedAt *time.Time
	// EffectiveIntervalSeconds is the stretched interval when the intent is evaluated less often
	// than it asked; nil when it is not stretched.
	EffectiveIntervalSeconds *int32
	// BulkChangeReady is the latest answer to whether a bulk change could start in the tenant.
	BulkChangeReady *bool
	// Plan is the plan the status rests on; nil when no evaluation of the intent's epoch has
	// recorded one yet, which only a BLOCKED status that needs no plan can be served with.
	Plan *ServedPlan
}

// StatusAnswer is one intent's answer from IntentStatuses: a status, none, or why the stored rows
// could not be read. Err names a row by id and never quotes what it holds.
type StatusAnswer struct {
	Status *ServedStatus
	Err    error
}

// servedStates are the states a status may be served with: the vocabulary, reserved states
// included, so a pod of this build can serve what a later one wrote.
var servedStates = map[intent.State]bool{
	intent.StateSatisfied: true, intent.StateConverging: true, intent.StatePartial: true, intent.StateBlocked: true,
	intent.StateDegraded: true, intent.StateOverridden: true, intent.StateHeld: true, intent.StateStuck: true,
	intent.StateOscillating: true,
}

// servedCode reports whether code is a status code of the closed vocabulary. It is an allow-list
// on purpose: a grammar would pass any upper-case text.
func servedCode(code string) bool {
	switch code {
	case "", intent.StatusDependencyUnavailable, intent.StatusObservationUnstable, intent.StatusCeilingExceeded,
		intent.StatusOwnerNotQualified, intent.StatusOwnerStandingUnknown, intent.StatusEmptyTarget,
		intent.StatusNotActivated, intent.StatusKeyUndeclared, intent.StatusDeclaredTypeMismatch:
		return true
	}
	if target, ok := strings.CutPrefix(code, intent.StatusTargetRejectedPrefix); ok {
		return KnownTargetCode(target)
	}
	return false
}

// planlessCode reports whether a BLOCKED status with code is one an evaluation concludes with no
// plan to rest on (intent.Status with nil facts): a dependency that did not answer, an observation
// that would not hold still, a tenant that cannot start a bulk change, or the owner's standing.
// Every other code is a statement about a target somebody read, and needs the plan that read it.
func planlessCode(code string) bool {
	switch code {
	case intent.StatusDependencyUnavailable, intent.StatusObservationUnstable, intent.StatusNotActivated,
		intent.StatusOwnerNotQualified, intent.StatusOwnerStandingUnknown:
		return true
	}
	return false
}

func servedHealth(h intent.Health) bool {
	switch h {
	case intent.HealthOK, intent.HealthDependencyUnavailable, intent.HealthObservationUnstable:
		return true
	}
	return false
}

// IntentStatuses answers the served status of each of the caller's tenant's intents, keyed by
// intent id, in two reads whatever the number of intents. An intent with no status has an answer
// whose Status is nil; every intent passed has an answer.
func (api *Api) IntentStatuses(ctx context.Context, ins []*Intent) (map[uint]StatusAnswer, error) {
	tenant, err := tenantOf(ctx)
	if err != nil {
		return nil, err
	}
	return intentStatuses(api.RDB.DB(ctx), tenant, ins)
}

func intentStatuses(db *gorm.DB, tenant string, ins []*Intent) (map[uint]StatusAnswer, error) {
	out := make(map[uint]StatusAnswer, len(ins))
	ids := make([]int64, 0, len(ins))
	for _, in := range ins {
		out[in.ID] = StatusAnswer{}
		// An intent the reconciler does not evaluate has no status, whatever its old rows say. An
		// intent of another tenant needs no check here: both reads below name the caller's tenant,
		// so they find none of its rows.
		if intent.Reconciled(intent.Lifecycle(in.Lifecycle)) {
			ids = append(ids, int64(in.ID))
		}
	}
	if len(ids) == 0 {
		return out, nil
	}
	var runtimes []IntentRuntime
	if err := db.Where("tenant_id = ? AND intent_id IN ?", tenant, ids).Find(&runtimes).Error; err != nil {
		return nil, err
	}
	runtimeOf := make(map[int64]*IntentRuntime, len(runtimes))
	planIDs := make([]int64, 0, len(runtimes))
	for i := range runtimes {
		rt := &runtimes[i]
		runtimeOf[rt.IntentId] = rt
		if rt.LastPlanId.Valid {
			planIDs = append(planIDs, rt.LastPlanId.Int64)
		}
	}
	planOf := make(map[int64]*IntentPlan, len(planIDs))
	if len(planIDs) > 0 {
		var plans []IntentPlan
		if err := db.Where("tenant_id = ? AND id IN ?", tenant, planIDs).Find(&plans).Error; err != nil {
			return nil, err
		}
		for i := range plans {
			planOf[int64(plans[i].ID)] = &plans[i]
		}
	}
	for _, in := range ins {
		rt := runtimeOf[int64(in.ID)]
		if rt == nil {
			continue
		}
		var plan *IntentPlan
		if rt.LastPlanId.Valid {
			plan = planOf[rt.LastPlanId.Int64]
		}
		st, err := servedStatus(in, rt, plan)
		out[in.ID] = StatusAnswer{Status: st, Err: err}
	}
	return out, nil
}

// servedStatus applies the file comment's rules to one intent's rows. plan is the row at the
// runtime row's last_plan_id, or nil.
func servedStatus(in *Intent, rt *IntentRuntime, plan *IntentPlan) (*ServedStatus, error) {
	switch {
	case !rt.StatusAt.Valid:
		return nil, nil
	case !rt.StatusEpoch.Valid:
		// Written by a pod that does not record the epoch: unknown, and unknown is not current.
		return nil, nil
	case rt.StatusEpoch.Int64 != in.Epoch:
		// The status is another epoch's: an earlier published version, or the same one before a
		// suspend.
		return nil, nil
	case !servedStates[intent.State(rt.Status)], !servedCode(rt.StatusCode), !servedHealth(intent.Health(rt.Health)):
		// This is also the row of an evaluation that concluded nothing: its status is "".
		return nil, nil
	}
	st := &ServedStatus{
		State: intent.State(rt.Status), Code: rt.StatusCode, Health: intent.Health(rt.Health),
		EvaluatedAt:     rt.StatusAt.Time,
		ObservedAt:      optTime(rt.ObservedAt.Time, rt.ObservedAt.Valid),
		OwnerQualifies:  optBool(rt.OwnerQualifies.Bool, rt.OwnerQualifies.Valid),
		OwnerCheckedAt:  optTime(rt.OwnerCheckedAt.Time, rt.OwnerCheckedAt.Valid),
		BulkChangeReady: optBool(rt.BulkChangeReady.Bool, rt.BulkChangeReady.Valid),
	}
	// 0 is the stored word for "not stretched", which is an absence, not an interval of zero.
	if rt.EffectiveIntervalSeconds > 0 {
		st.EffectiveIntervalSeconds = &rt.EffectiveIntervalSeconds
	}
	// The plan the status rests on is the last one only when it is this intent's and this epoch's.
	if plan != nil && (plan.IntentId != int64(in.ID) || plan.Epoch != in.Epoch) {
		plan = nil
	}
	if plan == nil {
		mode, err := intent.PlanMode(intent.Lifecycle(in.Lifecycle))
		if err != nil || st.State != intent.StateBlocked || !planlessCode(st.Code) {
			return nil, nil
		}
		// The epoch has observed nothing in full, and no completed evaluation of it has set a
		// stretch: what the row keeps of either is an earlier epoch's and is not served.
		st.Shadow, st.ObservedAt, st.EffectiveIntervalSeconds = mode == intent.ModeShadow, nil, nil
		return st, nil
	}
	sp, err := servePlan(plan)
	switch {
	case errors.Is(err, errUnknownTargetCode):
		return nil, nil
	case err != nil:
		return nil, err
	}
	st.Shadow, st.Plan = sp.Shadow, sp
	return st, nil
}

// errUnknownTargetCode is servePlan's answer for a plan whose target code this build does not
// know. A status resting on it is not served; a list of plans refuses to serve it at all.
var errUnknownTargetCode = errors.New("automation: a recorded plan holds a target code this build does not know")

// servePlan is one recorded plan as served. It reads codes, counts, flags and times only.
func servePlan(plan *IntentPlan) (*ServedPlan, error) {
	if plan.TargetRejectedCode != "" && !KnownTargetCode(plan.TargetRejectedCode) {
		return nil, fmt.Errorf("plan %d: %w", plan.ID, errUnknownTargetCode)
	}
	sp := &ServedPlan{
		Version: plan.Version, Epoch: plan.Epoch, Shadow: plan.Mode == intent.ModeShadow, EvaluatedAt: plan.EvaluatedAt,
		TargetRejectedCode: plan.TargetRejectedCode, CeilingExceeded: plan.CeilingExceeded,
		Joined:            optInt32(plan.JoinedCount.Int32, plan.JoinedCount.Valid),
		Left:              optInt32(plan.LeftCount.Int32, plan.LeftCount.Valid),
		BacklogReconciles: optInt32(plan.BacklogReconciles.Int32, plan.BacklogReconciles.Valid),
		BulkChangeReady:   optBool(plan.BulkChangeReady.Bool, plan.BulkChangeReady.Valid),
	}
	// 🔴 A PLAN WITH NO DIFF HAS NO COUNTS. A rejected or over-ceiling target stores the zero counts
	// document; serving it would say "0 drifted" of a fleet nobody read.
	rejected := plan.TargetRejectedCode != ""
	if !rejected {
		n := plan.TargetCount
		sp.MemberCount = &n
	}
	if !rejected && !plan.CeilingExceeded {
		var counts intent.Counts
		if err := json.Unmarshal([]byte(plan.Counts), &counts); err != nil {
			return nil, fmt.Errorf("automation: plan %d holds counts that do not parse", plan.ID)
		}
		if counts.KeyUndeclared < 0 || counts.DeclaredTypeMismatch < 0 || counts.InSync < 0 || counts.Drifted < 0 ||
			counts.Total() != int64(plan.TargetCount) {
			return nil, fmt.Errorf("automation: plan %d holds counts that do not total its member count", plan.ID)
		}
		lines := plan.PlannedLines
		sp.Counts, sp.PlannedLines = &counts, &lines
	}
	return sp, nil
}

func optInt32(v int32, valid bool) *int32 {
	if !valid {
		return nil
	}
	return &v
}

func optBool(v, valid bool) *bool {
	if !valid {
		return nil
	}
	return &v
}

func optTime(v time.Time, valid bool) *time.Time {
	if !valid {
		return nil
	}
	return &v
}
