// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/intent"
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
//   - that row's last plan exists, belongs to the intent, and was recorded in the intent's CURRENT
//     epoch (every new version is a new epoch, so that is its current version too). A plan row is
//     written in the same transaction as the status, and no completion of an earlier epoch can
//     commit once the epoch has moved, so a plan of the current epoch proves the status beside it
//     is of the current epoch too;
//   - every word of it is one this build knows (the states, the status codes, the six target codes,
//     the health values).
//
// The cost of the third rule is stated, not hidden: an evaluation of a new epoch that could not
// reach device-management records no plan, so the intent shows no status until one evaluation of
// that epoch succeeds, where it could have shown BLOCKED. The runtime row does not record which
// epoch its status belongs to, and without that an old SATISFIED and a new BLOCKED cannot be told
// apart for an intent with no plan in the epoch.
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
	Plan            ServedPlan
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
	db := api.RDB.DB(ctx)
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
		if rt == nil || !rt.LastPlanId.Valid {
			continue
		}
		st, err := servedStatus(in, rt, planOf[rt.LastPlanId.Int64])
		out[in.ID] = StatusAnswer{Status: st, Err: err}
	}
	return out, nil
}

// servedStatus applies the file comment's rules to one intent's rows. plan may be nil.
func servedStatus(in *Intent, rt *IntentRuntime, plan *IntentPlan) (*ServedStatus, error) {
	switch {
	case !rt.StatusAt.Valid:
		return nil, nil
	case plan == nil, plan.IntentId != int64(in.ID):
		return nil, nil
	case plan.Epoch != in.Epoch:
		// The plan describes another epoch: an earlier published version, or the same one before a
		// suspend. The status beside it is not this epoch's.
		return nil, nil
	case !servedStates[intent.State(rt.Status)], !servedCode(rt.StatusCode), !servedHealth(intent.Health(rt.Health)):
		// This is also the row of an evaluation that concluded nothing: its status is "".
		return nil, nil
	case plan.TargetRejectedCode != "" && !KnownTargetCode(plan.TargetRejectedCode):
		return nil, nil
	}
	sp := ServedPlan{
		Version: plan.Version, EvaluatedAt: plan.EvaluatedAt,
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
		sp.MemberCount = &plan.TargetCount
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
		sp.Counts, sp.PlannedLines = &counts, &plan.PlannedLines
	}
	st := &ServedStatus{
		Shadow: plan.Mode == intent.ModeShadow,
		State:  intent.State(rt.Status), Code: rt.StatusCode, Health: intent.Health(rt.Health),
		EvaluatedAt:     rt.StatusAt.Time,
		ObservedAt:      optTime(rt.ObservedAt.Time, rt.ObservedAt.Valid),
		OwnerQualifies:  optBool(rt.OwnerQualifies.Bool, rt.OwnerQualifies.Valid),
		OwnerCheckedAt:  optTime(rt.OwnerCheckedAt.Time, rt.OwnerCheckedAt.Valid),
		BulkChangeReady: optBool(rt.BulkChangeReady.Bool, rt.BulkChangeReady.Valid),
		Plan:            sp,
	}
	// 0 is the stored word for "not stretched", which is an absence, not an interval of zero.
	if rt.EffectiveIntervalSeconds > 0 {
		st.EffectiveIntervalSeconds = &rt.EffectiveIntervalSeconds
	}
	return st, nil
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
