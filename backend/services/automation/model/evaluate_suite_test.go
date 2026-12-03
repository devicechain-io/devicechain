// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

// The evaluation's suite: one evaluation end to end, from a held claim to the completion it
// writes, over a fake of device-management's seam. Like the claim machinery's it runs on SQLite
// here and, through runStorageSuite, against PostgreSQL as the area's runtime role. No test sleeps
// for a clock: a test that needs time to pass rewrites next_due_at as the table's owner, and a
// test that needs an evaluation held open parks it in the fake seam.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func runEvaluateSuite(t *testing.T, open storageOpener) {
	t.Run("evaluate: the four outcomes write what each owns", func(t *testing.T) { evalOutcomes(t, open(t)) })
	t.Run("evaluate: every way a walk fails to hold still is a discard", func(t *testing.T) { evalDiscards(t, open(t)) })
	t.Run("evaluate: empty, satisfied, partial, rejected and over-ceiling targets", func(t *testing.T) { evalBranches(t, open(t)) })
	t.Run("evaluate: a new epoch records a plan whatever the digest says", func(t *testing.T) { evalEpochForced(t, open(t)) })
	t.Run("evaluate: standing is asked every time and moves the status alone", func(t *testing.T) { evalStanding(t, open(t)) })
	t.Run("evaluate: an epoch's first status is journalled even when it repeats the last", func(t *testing.T) { evalFirstStatusOfEpoch(t, open(t)) })
	t.Run("evaluate: readiness is three-valued", func(t *testing.T) { evalReadiness(t, open(t)) })
	t.Run("evaluate: only codes are stored", func(t *testing.T) { evalCodesOnly(t, open(t)) })
	t.Run("evaluate: the preview carries a chunk inside the planner's bounds", func(t *testing.T) { evalPreviewBounds(t, open(t)) })
	t.Run("evaluate: joined and left are between two walks of one epoch", func(t *testing.T) { evalJoinedLeft(t, open(t)) })
	t.Run("evaluate: a lost claim abandons the evaluation and writes nothing", func(t *testing.T) { evalLostClaim(t, open(t)) })
	t.Run("evaluate: the claim is renewed while an evaluation runs", func(t *testing.T) { evalRenewal(t, open(t)) })
	t.Run("evaluate: the whole evaluation has one deadline", func(t *testing.T) { evalDeadline(t, open(t)) })
	t.Run("evaluate: a cancelled evaluation writes nothing", func(t *testing.T) { evalCancelled(t, open(t)) })
	t.Run("evaluate: the duty cycle and the backoff set the next due time", func(t *testing.T) { evalSchedule(t, open(t)) })
	t.Run("evaluate: every write names its tenant", func(t *testing.T) { evalWritesNameTheirTenant(t, open(t)) })
	t.Run("reconciler: a pass begins at the boundary", func(t *testing.T) { passBoundary(t, open(t)) })
	t.Run("reconciler: two workers, and a claim only for a free one", func(t *testing.T) { passWorkers(t, open(t)) })
	t.Run("reconciler: stopping cancels the evaluations", func(t *testing.T) { passStop(t, open(t)) })
}

func mixedFleet() *fleet {
	return newFleet(append(lampsFrom(1, 3, "40"), lampsFrom(4, 2, "10")...)...)
}

func counts(t *testing.T, p IntentPlan) intent.Counts {
	t.Helper()
	var c intent.Counts
	require.NoError(t, json.Unmarshal([]byte(p.Counts), &c))
	return c
}

func evalOutcomes(t *testing.T, st storage) {
	fl := mixedFleet()
	r := newRig(t, st, fl, "outcomes", spec{})

	// Recorded: drift. The plan is the evidence; the status rests on it.
	ev := r.run()
	require.Equal(t, intent.OutcomeRecorded, ev.Outcome)
	require.Empty(t, ev.Code)
	plans := r.plans()
	require.Len(t, plans, 1)
	p := plans[0]
	require.Equal(t, int32(5), p.TargetCount)
	require.Equal(t, int32(2), p.DriftCount)
	require.Equal(t, int32(2), p.PlannedLines)
	require.Equal(t, intent.Counts{InSync: 3, Drifted: 2}, counts(t, p))
	require.Equal(t, []string{digest(101), digest(102), digest(103)}, []string{p.RequestDigest, p.PlanDigest, p.ContractDigest})
	require.Equal(t, `["lamp-4","lamp-5"]`, p.Sample.String)
	require.Equal(t, sql.NullInt32{Int32: 1, Valid: true}, p.BacklogReconciles)
	require.Equal(t, sql.NullBool{Bool: true, Valid: true}, p.BulkChangeReady)
	require.False(t, p.JoinedCount.Valid, "an epoch's first plan has no previous walk")
	require.Equal(t, intent.ModeShadow, p.Mode)
	require.False(t, p.OperationRef.Valid)
	require.Equal(t, "", p.TargetRejectedCode)
	require.Equal(t, [][]string{{"lamp-4", "lamp-5"}}, fl.previews)
	require.Equal(t, []string{person}, fl.principals, "standing is asked about the intent's owner")
	row := r.runtime()
	require.False(t, row.ClaimUntil.Valid)
	require.Equal(t, p.InputsDigest, row.LastInputsDigest)
	require.Equal(t, int64(p.ID), row.LastPlanId.Int64)
	require.Equal(t, []string{string(intent.StateConverging), "", ""}, []string{row.Status, row.StatusCode, row.Health})
	require.Equal(t, sql.NullBool{Bool: true, Valid: true}, row.OwnerQualifies)
	require.Equal(t, sql.NullBool{Bool: true, Valid: true}, row.BulkChangeReady)
	require.True(t, row.BulkChangeReadyCheckedAt.Valid)
	require.True(t, row.ObservedAt.Valid)
	require.Equal(t, 60.0, delay(row))
	require.Equal(t, []string{"STATUS CONVERGING", "OWNER_STANDING OWNER_QUALIFIES"}, r.journal())

	// Unchanged: the digest alone decides it. No walk, no preview, no plan, no journal entry; the
	// owner is asked again all the same.
	pages, previews := fl.count(opPage), fl.count(opPreview)
	ev = r.run()
	require.Equal(t, intent.OutcomeUnchanged, ev.Outcome)
	require.Len(t, r.plans(), 1)
	require.Equal(t, pages, fl.count(opPage))
	require.Equal(t, previews, fl.count(opPreview))
	require.Equal(t, 2, fl.count(opStanding))
	unchanged := r.runtime()
	require.Equal(t, int64(1), unchanged.UnchangedEvaluations)
	require.False(t, unchanged.ObservedAt.Time.Before(row.ObservedAt.Time))
	require.Equal(t, string(intent.StateConverging), unchanged.Status)
	require.Len(t, r.journal(), 2)

	// Discarded: the fleet moves between the digest and the walk, every time. Nothing is observed;
	// the fifth in a row is OBSERVATION_UNSTABLE.
	var moves atomic.Int64
	fl.set(func(f *fleet) {
		f.lamps[0].value = "99"
		f.hook[opPage] = func(context.Context) {
			n := moves.Add(1)
			f.set(func(f *fleet) { f.lamps[0].value = fmt.Sprintf("%d", 100+n) })
		}
	})
	for i := 1; i <= DiscardStreakUnstable; i++ {
		ev = r.run()
		require.Equal(t, intent.OutcomeDiscarded, ev.Outcome)
		require.Equal(t, DiscardObservationMoved, ev.Code)
		row = r.runtime()
		require.Equal(t, int32(i), row.DiscardStreak)
		require.Equal(t, p.InputsDigest, row.LastInputsDigest, "a discarded walk is not an observation")
		require.Equal(t, unchanged.ObservedAt, row.ObservedAt)
		require.Equal(t, 60.0, delay(row), "a discarded evaluation waits an interval, never the next tick")
		if i < DiscardStreakUnstable {
			require.Equal(t, []string{string(intent.StateConverging), "", ""}, []string{row.Status, row.StatusCode, row.Health})
		}
	}
	require.Equal(t, []string{string(intent.StateBlocked), intent.StatusObservationUnstable, string(intent.HealthObservationUnstable)},
		[]string{row.Status, row.StatusCode, row.Health})
	require.Len(t, r.plans(), 1)
	require.Equal(t, previews, fl.count(opPreview), "a discarded walk is not previewed")

	// A walk that holds still clears it and records what it found.
	fl.set(func(f *fleet) { delete(f.hook, opPage) })
	ev = r.run()
	require.Equal(t, intent.OutcomeRecorded, ev.Outcome)
	row = r.runtime()
	require.Equal(t, int32(0), row.DiscardStreak)
	require.Equal(t, []string{string(intent.StateConverging), "", ""}, []string{row.Status, row.StatusCode, row.Health})
	plans = r.plans()
	require.Len(t, plans, 2)
	require.Equal(t, int32(3), plans[1].DriftCount)
	recorded := row

	// Dependency failure: one attempt, no retry in place, nothing observed, the backoff advances.
	digests := fl.count(opDigest)
	fl.set(func(f *fleet) { f.fail[opDigest] = &SeamError{Code: SeamBusy, Message: canary} })
	for step := 1; step <= 2; step++ {
		ev = r.run()
		require.Equal(t, intent.OutcomeDependencyFailure, ev.Outcome)
		require.Equal(t, SeamBusy, ev.Code)
		row = r.runtime()
		require.Equal(t, int32(step), row.BackoffStep)
		require.Equal(t, float64(30*step), delay(row))
		require.Equal(t, []string{string(intent.StateBlocked), intent.StatusDependencyUnavailable, string(intent.HealthDependencyUnavailable)},
			[]string{row.Status, row.StatusCode, row.Health})
		require.Equal(t, recorded.LastInputsDigest, row.LastInputsDigest)
		require.Equal(t, recorded.ObservedAt, row.ObservedAt)
		require.Equal(t, recorded.LastPlanId, row.LastPlanId)
		require.Equal(t, int32(0), row.DiscardStreak)
		require.False(t, row.ClaimUntil.Valid, "a failed evaluation still completes and releases its claim")
	}
	require.Equal(t, digests+2, fl.count(opDigest), "SEAM_BUSY is not retried in place")
	require.Len(t, r.plans(), 2)

	// Recovery restores the status the last plan supports; nothing of the outage is a fact.
	fl.set(func(f *fleet) { delete(f.fail, opDigest) })
	ev = r.run()
	require.Equal(t, intent.OutcomeUnchanged, ev.Outcome)
	row = r.runtime()
	require.Equal(t, int32(0), row.BackoffStep)
	require.Equal(t, []string{string(intent.StateConverging), "", ""}, []string{row.Status, row.StatusCode, row.Health})
	require.Len(t, r.plans(), 2)
	require.Equal(t, []string{
		"STATUS CONVERGING", "OWNER_STANDING OWNER_QUALIFIES",
		"STATUS BLOCKED:OBSERVATION_UNSTABLE", "STATUS CONVERGING",
		"STATUS BLOCKED:DEPENDENCY_UNAVAILABLE", "STATUS CONVERGING",
	}, r.journal())
}

func evalDiscards(t *testing.T, st storage) {
	fl := mixedFleet()
	r := newRig(t, st, fl, "discards", spec{})
	require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
	before := r.runtime()
	for i, tc := range []struct {
		name string
		code string
		move func(f *fleet)
	}{
		{"a member joined", DiscardCountMoved, func(f *fleet) { f.lamps = append(f.lamps, lampsFrom(900, 1, "40")...) }},
		{"a member left", DiscardCountMoved, func(f *fleet) { f.lamps = f.lamps[:len(f.lamps)-1] }},
		{"the target was rejected under the walk", DiscardRejectedMidWalk, func(f *fleet) { f.rejectPage = TargetGroupVersionNotFound }},
		{"another version answered", DiscardVersionMoved, func(f *fleet) { f.version = 4 }},
	} {
		// Each case starts from a fleet the last plan does not describe, so the walk is taken.
		fl.set(func(f *fleet) {
			f.version, f.rejectPage = 3, ""
			f.lamps = append(lampsFrom(1, 3, "40"), lampsFrom(4, 2, fmt.Sprintf("%d", 20+i))...)
			f.hook[opPage] = func(context.Context) { f.set(tc.move); f.set(func(f *fleet) { delete(f.hook, opPage) }) }
		})
		before = r.runtime()
		ev := r.run()
		require.Equal(t, intent.OutcomeDiscarded, ev.Outcome, tc.name)
		require.Equal(t, tc.code, ev.Code, tc.name)
		row := r.runtime()
		require.Equal(t, before.LastInputsDigest, row.LastInputsDigest, tc.name)
		require.Equal(t, before.ObservedAt, row.ObservedAt, tc.name)
		require.Equal(t, before.LastMemberIds, row.LastMemberIds, "%s: a discarded walk replaces no member set", tc.name)
		require.Len(t, r.plans(), 1, tc.name)
		// The streak never reaches the limit here: each case is followed by a clean evaluation.
		fl.set(func(f *fleet) { f.version, f.rejectPage, f.lamps = 3, "", mixedFleet().lamps })
		require.Equal(t, intent.OutcomeUnchanged, r.run().Outcome, tc.name)
	}
	require.Equal(t, 1, fl.count(opPreview), "no discarded walk reached the planner")

	// A walk is never longer than the target its digest described: a fleet that grew tenfold under
	// it is given up at the first page past the count, not walked to its end.
	fl.set(func(f *fleet) {
		f.lamps = lampsFrom(1, 5, "30")
		f.pageCap = 2
		f.hook[opPage] = func(context.Context) {
			f.set(func(f *fleet) { f.lamps = lampsFrom(1, 50, "30"); delete(f.hook, opPage) })
		}
	})
	pages := fl.count(opPage)
	ev := r.run()
	require.Equal(t, []any{intent.OutcomeDiscarded, DiscardCountMoved}, []any{ev.Outcome, ev.Code})
	require.Equal(t, 3, fl.count(opPage)-pages, "five members were counted; the sixth row ends the walk")
}

func evalBranches(t *testing.T, st storage) {
	api := st.api(newFleet())
	serialise(t, api)

	t.Run("an empty target is recorded without a walk", func(t *testing.T) {
		fl := newFleet()
		api.Seam = fl
		r := publishRig(t, st, api, fl, "empty", spec{group: "g-empty"})
		require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
		p := r.plans()[0]
		require.Equal(t, []int32{0, 0, 0}, []int32{p.TargetCount, p.DriftCount, p.PlannedLines})
		require.Equal(t, []string{"", "", ""}, []string{p.RequestDigest, p.PlanDigest, p.ContractDigest})
		require.False(t, p.Sample.Valid)
		row := r.runtime()
		require.Equal(t, []string{string(intent.StateSatisfied), intent.StatusEmptyTarget}, []string{row.Status, row.StatusCode})
		require.Equal(t, []byte{1, 0}, row.LastMemberIds, "the empty set, not the absence of one")
		require.Zero(t, fl.count(opPage)+fl.count(opPreview))
		require.Equal(t, intent.OutcomeUnchanged, r.run().Outcome)
	})

	t.Run("a satisfied target is walked and never previewed", func(t *testing.T) {
		fl := newFleet(lampsFrom(1, 5, "40")...)
		fl.pageCap = 2
		api.Seam = fl
		r := publishRig(t, st, api, fl, "satisfied", spec{group: "g-satisfied"})
		require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
		p := r.plans()[0]
		require.Equal(t, intent.Counts{InSync: 5}, counts(t, p))
		require.Equal(t, int32(0), p.PlannedLines)
		require.Equal(t, sql.NullInt32{Valid: true}, p.BacklogReconciles)
		require.Equal(t, 3, fl.count(opPage), "five rows at the two the seam answered per page")
		require.Equal(t, []int{MaxSeamPageRows, 2, 2}, fl.limits, "a page that was answered smaller stays smaller for the rest of the walk")
		require.Zero(t, fl.count(opPreview), "the planner refuses an empty device list; nothing to create is recorded, not asked")
		row := r.runtime()
		require.Equal(t, []string{string(intent.StateSatisfied), ""}, []string{row.Status, row.StatusCode})
	})

	t.Run("members that cannot take the value make it partial", func(t *testing.T) {
		fl := newFleet(append(lampsFrom(1, 2, "40"), lamp{id: 9, token: "bare-9"})...)
		api.Seam = fl
		r := publishRig(t, st, api, fl, "partial", spec{group: "g-partial"})
		require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
		require.Equal(t, intent.Counts{KeyUndeclared: 1, InSync: 2}, counts(t, r.plans()[0]))
		row := r.runtime()
		require.Equal(t, []string{string(intent.StatePartial), intent.StatusKeyUndeclared}, []string{row.Status, row.StatusCode})
		require.Zero(t, fl.count(opPreview))
	})

	t.Run("a rejected target is recorded by its code, and A then B then A is three plans", func(t *testing.T) {
		fl := newFleet(lampsFrom(1, 2, "40")...)
		api.Seam = fl
		r := publishRig(t, st, api, fl, "rejected", spec{group: "g-rejected"})
		require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
		pages := fl.count(opPage)
		fl.set(func(f *fleet) { f.reject = TargetGroupNotFound })
		require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
		row := r.runtime()
		require.Equal(t, []string{string(intent.StateBlocked), "TARGET_REJECTED:GROUP_NOT_FOUND"}, []string{row.Status, row.StatusCode})
		require.Equal(t, pages, fl.count(opPage), "a rejected target is not walked")
		require.Equal(t, intent.OutcomeUnchanged, r.run().Outcome, "the same refusal is the same observation")
		fl.set(func(f *fleet) { f.reject = "" })
		require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
		plans := r.plans()
		require.Len(t, plans, 3)
		require.Equal(t, []string{"", TargetGroupNotFound, ""}, []string{plans[0].TargetRejectedCode, plans[1].TargetRejectedCode, plans[2].TargetRejectedCode})
		want, err := intent.RejectedObservationDigest(TargetGroupNotFound)
		require.NoError(t, err)
		require.Equal(t, want, plans[1].ObservationDigest)
		require.Equal(t, plans[0].InputsDigest, plans[2].InputsDigest)
		require.Equal(t, string(intent.StateSatisfied), r.runtime().Status)
	})

	t.Run("a rejection this build does not know is no answer", func(t *testing.T) {
		fl := newFleet(lampsFrom(1, 2, "40")...)
		api.Seam = fl
		r := publishRig(t, st, api, fl, "unknown-code", spec{group: "g-unknown"})
		for _, code := range []string{"SOMETHING_NEW", strings.Repeat("A", 49), "lower", ""} {
			fl.set(func(f *fleet) { f.reject = code })
			if code == "" {
				// A rejection with no code at all.
				fl.set(func(f *fleet) { f.reject = TargetGroupNotFound })
				api.Seam = codeless{fl}
			}
			ev := r.run()
			require.Equal(t, intent.OutcomeDependencyFailure, ev.Outcome, code)
			require.Equal(t, FailUnknownTargetCode, ev.Code, code)
			require.Empty(t, r.plans(), code)
			require.Equal(t, intent.StatusDependencyUnavailable, r.runtime().StatusCode, code)
		}
	})

	t.Run("a target over its ceiling is recorded and never walked", func(t *testing.T) {
		fl := newFleet(lampsFrom(1, 2, "10")...)
		api.Seam = fl
		r := publishRig(t, st, api, fl, "ceiling", spec{group: "g-ceiling", maxDevices: 2})
		fl.set(func(f *fleet) { f.lamps = lampsFrom(1, 3, "10") })
		require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
		p := r.plans()[0]
		require.True(t, p.CeilingExceeded)
		require.Equal(t, int32(3), p.TargetCount)
		require.False(t, p.BacklogReconciles.Valid, "no walk, so no backlog is known")
		row := r.runtime()
		require.Equal(t, []string{string(intent.StateBlocked), intent.StatusCeilingExceeded}, []string{row.Status, row.StatusCode})
		require.Zero(t, fl.count(opPage)+fl.count(opPreview))
	})

	t.Run("an answer that cannot be a correct observation is no answer", func(t *testing.T) {
		fl := newFleet(lampsFrom(1, 2, "40")...)
		api.Seam = fl
		r := publishRig(t, st, api, fl, "inconsistent", spec{group: "g-inconsistent"})
		fl.set(func(f *fleet) { f.version = 4 })
		ev := r.run()
		require.Equal(t, intent.OutcomeDependencyFailure, ev.Outcome)
		require.Equal(t, FailInconsistent, ev.Code)
		require.Empty(t, r.plans())
		require.Zero(t, fl.count(opPage))
	})

	t.Run("no seam is a dependency failure, loudly", func(t *testing.T) {
		fl := newFleet(lampsFrom(1, 2, "40")...)
		api.Seam = fl
		r := publishRig(t, st, api, fl, "no-seam", spec{group: "g-no-seam"})
		r.ev.Observer = nil
		ev := r.run()
		require.Equal(t, intent.OutcomeDependencyFailure, ev.Outcome)
		require.Equal(t, FailNoSeam, ev.Code)
		require.Zero(t, fl.total())
		require.Equal(t, intent.StatusDependencyUnavailable, r.runtime().StatusCode)
	})
}

// codeless answers every digest as a rejection that carries no code.
type codeless struct{ *fleet }

func (c codeless) Digest(ctx context.Context, t Target, key string) (DigestAnswer, error) {
	a, err := c.fleet.Digest(ctx, t, key)
	a.Code = nil
	return a, err
}

func evalEpochForced(t *testing.T, st storage) {
	fl := newFleet(lampsFrom(1, 3, "40")...)
	r := newRig(t, st, fl, "epoch", spec{})
	require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
	require.Equal(t, intent.OutcomeUnchanged, r.run().Outcome)
	first := r.plans()[0]

	// Suspend and resume: the epoch moves, the fleet does not.
	ctx := tenantCtx(tenantA)
	_, err := r.api.Suspend(ctx, r.in.Token, nil, person)
	require.NoError(t, err)
	resumed, err := r.api.Resume(ctx, r.in.Token, person)
	require.NoError(t, err)
	require.Greater(t, resumed.Epoch, first.Epoch)

	// The new epoch has no plan yet, and the last epoch's plan describes another one: an
	// evaluation that records nothing (here, a walk the fleet moved under) has no status to give.
	fl.set(func(f *fleet) {
		f.hook[opPage] = func(context.Context) { f.set(func(f *fleet) { f.lamps[0].value = "8"; delete(f.hook, opPage) }) }
	})
	require.Equal(t, intent.OutcomeDiscarded, r.run().Outcome, "the walk is taken although the digest did not move")
	row := r.runtime()
	require.Equal(t, []string{"", ""}, []string{row.Status, row.StatusCode}, "another epoch's plan is no basis for a status")
	require.Len(t, r.plans(), 1)
	fl.set(func(f *fleet) { f.lamps[0].value = "40" })

	ev := r.run()
	require.Equal(t, intent.OutcomeRecorded, ev.Outcome, "a new epoch's first evaluation records a plan whatever the digest says")
	plans := r.plans()
	require.Len(t, plans, 2)
	require.Equal(t, resumed.Epoch, plans[1].Epoch)
	require.Equal(t, first.InputsDigest, plans[1].InputsDigest, "nothing a plan is a function of moved")
	require.False(t, plans[1].JoinedCount.Valid, "an epoch's first plan compares with no earlier walk")
	require.False(t, plans[1].LeftCount.Valid)
	require.Equal(t, intent.OutcomeUnchanged, r.run().Outcome, "and only the first")
	require.Len(t, r.plans(), 2)

	// A new epoch whose first plan had no walk clears the member set it inherited, so a later walk
	// is not compared with another epoch's.
	_, err = r.api.Suspend(ctx, r.in.Token, nil, person)
	require.NoError(t, err)
	_, err = r.api.Resume(ctx, r.in.Token, person)
	require.NoError(t, err)
	fl.set(func(f *fleet) { f.reject = TargetGroupNotVersioned })
	require.NotEmpty(t, r.runtime().LastMemberIds)
	require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
	require.Empty(t, r.runtime().LastMemberIds)
	fl.set(func(f *fleet) { f.reject = ""; f.lamps = lampsFrom(1, 4, "40") })
	require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
	plans = r.plans()
	require.False(t, plans[len(plans)-1].JoinedCount.Valid)
}

func evalStanding(t *testing.T, st storage) {
	fl := newFleet(lampsFrom(1, 3, "40")...)
	r := newRig(t, st, fl, "standing", spec{})
	require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
	status := func() []string { row := r.runtime(); return []string{row.Status, row.StatusCode} }
	satisfied := []string{string(intent.StateSatisfied), ""}
	require.Equal(t, satisfied, status())

	// Revoked, with no device change: blocked within one evaluation, and still observed.
	fl.set(func(f *fleet) { f.qualifies = ptr(false) })
	observed := r.runtime().ObservedAt
	require.Equal(t, intent.OutcomeUnchanged, r.run().Outcome)
	require.Equal(t, []string{string(intent.StateBlocked), intent.StatusOwnerNotQualified}, status())
	require.Equal(t, sql.NullBool{Bool: false, Valid: true}, r.runtime().OwnerQualifies)
	require.False(t, r.runtime().ObservedAt.Time.Before(observed.Time))
	require.Len(t, r.plans(), 1)
	// An owner who does not qualify is still observed: a fleet that moves records its plan.
	fl.set(func(f *fleet) { f.lamps[0].value = "7" })
	require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
	require.Len(t, r.plans(), 2)
	require.Equal(t, []string{string(intent.StateBlocked), intent.StatusOwnerNotQualified}, status())
	fl.set(func(f *fleet) { f.lamps[0].value = "40" })
	require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)

	// Reinstated: the status the plan supports.
	fl.set(func(f *fleet) { f.qualifies = ptr(true) })
	require.Equal(t, intent.OutcomeUnchanged, r.run().Outcome)
	require.Equal(t, satisfied, status())

	// An ANSWERED "cannot tell" is recorded as unknown.
	fl.set(func(f *fleet) { f.qualifies = nil })
	require.Equal(t, intent.OutcomeUnchanged, r.run().Outcome)
	require.Equal(t, []string{string(intent.StateBlocked), intent.StatusOwnerStandingUnknown}, status())
	require.False(t, r.runtime().OwnerQualifies.Valid)
	fl.set(func(f *fleet) { f.qualifies = ptr(true) })
	require.Equal(t, intent.OutcomeUnchanged, r.run().Outcome)
	require.Equal(t, []string{
		"STATUS SATISFIED", "OWNER_STANDING OWNER_QUALIFIES",
		"STATUS BLOCKED:OWNER_NOT_QUALIFIED", "OWNER_STANDING OWNER_NOT_QUALIFIED",
		"STATUS SATISFIED", "OWNER_STANDING OWNER_QUALIFIES",
		"STATUS BLOCKED:OWNER_STANDING_UNKNOWN", "OWNER_STANDING OWNER_STANDING_UNKNOWN",
		"STATUS SATISFIED", "OWNER_STANDING OWNER_QUALIFIES",
	}, r.journal())

	// 🔴 A CALL THAT FAILED IS NOT AN ANSWERED NULL. Three outages: the stored answer stands, no
	// standing entry is journalled, nothing is observed and nothing else is asked.
	plans, digests, entries := len(r.plans()), fl.count(opDigest), len(r.journal())
	fl.set(func(f *fleet) { f.fail[opStanding] = errors.New(canary) })
	for i := 0; i < 3; i++ {
		ev := r.run()
		require.Equal(t, intent.OutcomeDependencyFailure, ev.Outcome)
		require.Equal(t, FailNoAnswer, ev.Code)
		require.Equal(t, sql.NullBool{Bool: true, Valid: true}, r.runtime().OwnerQualifies, "the last answer stands")
		require.Equal(t, []string{string(intent.StateBlocked), intent.StatusDependencyUnavailable}, status())
	}
	require.Equal(t, digests, fl.count(opDigest), "an evaluation that cannot ask the owner's standing asks nothing else")
	fl.set(func(f *fleet) { delete(f.fail, opStanding) })
	require.Equal(t, intent.OutcomeUnchanged, r.run().Outcome)
	require.Equal(t, satisfied, status(), "the pre-outage status")
	require.Len(t, r.plans(), plans)
	for _, e := range r.journal()[entries:] {
		require.NotContains(t, e, EventOwnerStanding, "an outage is not a standing answer")
	}

	// Quiet evaluations: no plan rows, and both freshness stamps move every time.
	before := r.runtime()
	for i := 0; i < 20; i++ {
		require.Equal(t, intent.OutcomeUnchanged, r.run().Outcome)
	}
	after := r.runtime()
	require.Len(t, r.plans(), plans)
	require.Equal(t, before.UnchangedEvaluations+20, after.UnchangedEvaluations)
	require.True(t, after.ObservedAt.Time.After(before.ObservedAt.Time))
	require.True(t, after.OwnerCheckedAt.Time.After(before.OwnerCheckedAt.Time))
	require.Equal(t, fl.count(opDigest), fl.count(opStanding)-3, "standing was asked on every evaluation, whatever the digest said")
}

func evalReadiness(t *testing.T, st storage) {
	fl := newFleet(lampsFrom(1, 3, "40")...)
	fl.ready = ptr(false)
	r := newRig(t, st, fl, "readiness", spec{})
	status := func() []string { row := r.runtime(); return []string{row.Status, row.StatusCode} }

	// An answered false blocks the status and stamps the evidence; the evaluation goes on observing.
	ev := r.run()
	require.Equal(t, intent.OutcomeRecorded, ev.Outcome)
	require.Equal(t, []string{string(intent.StateBlocked), intent.StatusNotActivated}, status())
	require.Equal(t, sql.NullBool{Bool: false, Valid: true}, r.plans()[0].BulkChangeReady)
	row := r.runtime()
	require.Equal(t, sql.NullBool{Bool: false, Valid: true}, row.BulkChangeReady)
	require.True(t, row.BulkChangeReadyCheckedAt.Valid)
	require.Equal(t, 1, fl.count(opPage), "not activated does not stop the observation")

	// Recovery clears it on the next evaluation, with no device change.
	fl.set(func(f *fleet) { f.ready = ptr(true) })
	require.Equal(t, intent.OutcomeUnchanged, r.run().Outcome)
	require.Equal(t, []string{string(intent.StateSatisfied), ""}, status())
	require.Equal(t, sql.NullBool{Bool: true, Valid: true}, r.runtime().BulkChangeReady)

	// 🔴 UNKNOWN IS NEVER READY AND NEVER NOT-ACTIVATED. Every way of not knowing is a dependency
	// that did not answer: the evaluation stops before it observes anything, and backs off.
	for i, tc := range []struct {
		name string
		code string
		set  func(f *fleet)
	}{
		{"an answered null", FailReadinessUnknown, func(f *fleet) { f.ready = nil }},
		{"a busy seam", SeamBusy, func(f *fleet) { f.fail[opReadiness] = &SeamError{Code: SeamBusy, Message: canary} }},
		{"a seam timeout", SeamTimeout, func(f *fleet) { f.fail[opReadiness] = &SeamError{Code: SeamTimeout, Message: canary} }},
		{"an older device-management", FailSeamUnserved, func(f *fleet) { f.fail[opReadiness] = fmt.Errorf("%s: %w", canary, ErrSeamUnserved) }},
		{"a transport failure", FailNoAnswer, func(f *fleet) { f.fail[opReadiness] = errors.New(canary) }},
	} {
		fl.set(func(f *fleet) { f.ready = ptr(true); delete(f.fail, opReadiness); tc.set(f) })
		digests := fl.count(opDigest)
		ev := r.run()
		require.Equal(t, intent.OutcomeDependencyFailure, ev.Outcome, tc.name)
		require.Equal(t, tc.code, ev.Code, tc.name)
		require.Equal(t, []string{string(intent.StateBlocked), intent.StatusDependencyUnavailable}, status(), tc.name)
		row := r.runtime()
		require.False(t, row.BulkChangeReady.Valid, "%s: unknown is stored as unknown", tc.name)
		require.Equal(t, int32(i+1), row.BackoffStep, tc.name)
		require.Equal(t, digests, fl.count(opDigest), "%s: nothing is observed", tc.name)
		require.Len(t, r.plans(), 1, tc.name)
	}
	fl.set(func(f *fleet) { f.ready = ptr(true); delete(f.fail, opReadiness) })
	require.Equal(t, intent.OutcomeUnchanged, r.run().Outcome)
	require.Equal(t, []string{string(intent.StateSatisfied), ""}, status())

	// Within its lifetime one answer serves every evaluation of the tenant.
	r.ev.Readiness = NewReadinessCache()
	asked := fl.count(opReadiness)
	for i := 0; i < 4; i++ {
		require.Equal(t, intent.OutcomeUnchanged, r.run().Outcome)
	}
	require.Equal(t, asked+1, fl.count(opReadiness))
}

var codeShape = regexp.MustCompile(`^[A-Z0-9_:]*$`)

// 🔴 NOTHING AN EVALUATION STORES IS ANOTHER SERVICE'S FREE TEXT. The fake seam plants a canary in
// every reason and every error message it can hand back; after every kind of evaluation no column
// of the runtime row, a plan or the journal contains it, and every code is from the closed
// alphabet.
func evalCodesOnly(t *testing.T, st storage) {
	fl := mixedFleet()
	r := newRig(t, st, fl, "codes", spec{})
	var seen []Evaluation
	step := func(set func(f *fleet)) {
		fl.set(func(f *fleet) {
			f.reject, f.rejectPage, f.fail = "", "", map[string]error{}
			set(f)
		})
		seen = append(seen, r.run())
	}
	step(func(*fleet) {})
	step(func(f *fleet) { f.reject = TargetTooLarge })
	step(func(f *fleet) { f.reject = "NOT_A_KNOWN_CODE" })
	for i, op := range []string{opStanding, opReadiness, opDigest, opPage, opPreview} {
		step(func(f *fleet) { f.lamps[0].value = fmt.Sprintf("%d", 50+i); f.fail[op] = errors.New(canary) })
		step(func(f *fleet) {
			f.lamps[1].value = fmt.Sprintf("%d", 70+i)
			f.fail[op] = &SeamError{Code: SeamTimeout, Message: canary}
		})
	}
	step(func(f *fleet) { f.lamps[2].value = "9"; f.rejectPage = TargetGroupNotFound })
	step(func(*fleet) {})
	require.Len(t, r.plans(), 3)

	stored := []string{fmt.Sprintf("%+v", r.runtime())}
	for _, p := range r.plans() {
		stored = append(stored, fmt.Sprintf("%+v", p))
	}
	events := eventsByID(t, r.api, tenantA, r.id)
	require.Greater(t, len(events), 4)
	for _, e := range events {
		stored = append(stored, fmt.Sprintf("%+v", e))
	}
	for _, s := range stored {
		require.NotContains(t, s, canary)
		require.NotContains(t, s, "NOT_A_KNOWN_CODE")
	}
	for _, ev := range seen {
		require.NotContains(t, ev.Code, canary)
		require.Regexp(t, codeShape, ev.Code)
	}
	for _, e := range eventsByID(t, r.api, tenantA, r.id) {
		require.Regexp(t, codeShape, e.Code)
		require.False(t, e.Note.Valid, "the reconciler writes no note")
	}
	for _, p := range r.plans() {
		require.Regexp(t, codeShape, p.TargetRejectedCode)
	}
	row := r.runtime()
	require.Regexp(t, codeShape, row.StatusCode)
}

func bigSpec(group string, maxLines int) string {
	return fmt.Sprintf(`{"target":{"groupToken":%q,"groupVersion":3},"point":{"configKey":"dim"},`+
		`"value":{"valueType":"LONG","value":"40"},"class":"SCHEDULE","ceiling":{"maxDevices":%d},`+
		`"reconcile":{"minIntervalSeconds":60,"maxLinesPerReconcile":%d,"maxActuationsPerDevicePerDay":4,"manualDwellSeconds":3600}}`,
		group, intent.MaxDevicesPerIntent, maxLines)
}

func evalPreviewBounds(t *testing.T, st storage) {
	api := st.api(newFleet())
	serialise(t, api)
	publishBig := func(fl *fleet, token string, maxLines int) *rig {
		api.Seam = fl
		in, err := api.Create(tenantCtx(tenantA), CreateRequest{Token: token, Name: token, Spec: bigSpec("g-"+token, maxLines)}, person)
		require.NoError(t, err)
		in = mustPublish(t, api, tenantA, in)
		ev := NewEvaluator(api, fl)
		return &rig{t: t, st: st, api: api, fleet: fl, ev: ev, in: in, id: int64(in.ID)}
	}
	bytesOf := func(tokens []string) int {
		n := 0
		for _, tok := range tokens {
			n += len(tok) + 1
		}
		return n
	}

	// 10,000 drifted devices with the longest token: 1,290,000 bytes as the planner counts them,
	// over its request bound. The preview carries the 8,128 lines that fit; the rest is backlog.
	wide := lampsFrom(1, 10000, "10")
	for i := range wide {
		wide[i].token = fmt.Sprintf("%0128d", wide[i].id)
	}
	fl := newFleet(wide...)
	r := publishBig(fl, "wide", intent.MaxLinesPerReconcile)
	require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
	p := r.plans()[0]
	require.Equal(t, []int32{10000, 10000, 8128}, []int32{p.TargetCount, p.DriftCount, p.PlannedLines})
	require.Equal(t, sql.NullInt32{Int32: 2, Valid: true}, p.BacklogReconciles)
	require.Len(t, fl.previews, 1)
	require.Len(t, fl.previews[0], 8128)
	require.LessOrEqual(t, bytesOf(fl.previews[0]), intent.MaxChunkBytes)
	require.Greater(t, bytesOf(fl.previews[0])+129, intent.MaxChunkBytes, "the chunk is as large as fits")
	require.Equal(t, wide[0].token, fl.previews[0][0], "ascending by device id")
	var sample []string
	require.NoError(t, json.Unmarshal([]byte(p.Sample.String), &sample))
	require.Len(t, sample, PlanSampleSize)
	require.Equal(t, 10, fl.count(opPage), "10,000 rows at 1,000 a page")
	require.Equal(t, string(intent.StateConverging), r.runtime().Status)

	// The spec's own line cap bounds the chunk the same way.
	fl = newFleet(lampsFrom(1, 600, "10")...)
	r = publishBig(fl, "capped", 500)
	require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
	p = r.plans()[0]
	require.Equal(t, []int32{600, 500}, []int32{p.DriftCount, p.PlannedLines})
	require.Equal(t, sql.NullInt32{Int32: 2, Valid: true}, p.BacklogReconciles)
	require.Len(t, fl.previews[0], 500)
}

func evalJoinedLeft(t *testing.T, st storage) {
	fl := newFleet(lampsFrom(1, 5, "40")...)
	r := newRig(t, st, fl, "members", spec{})
	require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
	members := func() []int64 {
		ids, err := intent.DecodeMemberSet(r.runtime().LastMemberIds)
		require.NoError(t, err)
		return ids
	}
	require.Equal(t, []int64{1, 2, 3, 4, 5}, members())

	// A walk that is thrown away replaces nothing.
	fl.set(func(f *fleet) {
		f.lamps = append(lampsFrom(1, 1, "40"), lampsFrom(3, 5, "40")...)
		f.hook[opPage] = func(context.Context) { f.set(func(f *fleet) { f.lamps[0].value = "8"; delete(f.hook, opPage) }) }
	})
	require.Equal(t, intent.OutcomeDiscarded, r.run().Outcome)
	require.Equal(t, []int64{1, 2, 3, 4, 5}, members())

	// The next completed walk compares with the last completed one: 2 left; 6 and 7 joined.
	require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
	plans := r.plans()
	require.Len(t, plans, 2)
	require.Equal(t, sql.NullInt32{Int32: 2, Valid: true}, plans[1].JoinedCount)
	require.Equal(t, sql.NullInt32{Int32: 1, Valid: true}, plans[1].LeftCount)
	require.Equal(t, []int64{1, 3, 4, 5, 6, 7}, members())
}

// park returns a hook that signals entered and then holds the call until its context ends, and
// fails the test if that takes longer than a test should.
func park(t *testing.T, entered chan<- struct{}) func(context.Context) {
	return func(ctx context.Context) {
		if entered != nil {
			entered <- struct{}{}
		}
		select {
		case <-ctx.Done():
		case <-time.After(20 * time.Second):
			t.Error("the evaluation was never abandoned")
		}
	}
}

func evalLostClaim(t *testing.T, st storage) {
	t.Run("noticed by the heartbeat, mid-walk", func(t *testing.T) {
		fl := mixedFleet()
		r := newRig(t, st, fl, "lost", spec{})
		r.ev.RenewEvery = 5 * time.Millisecond
		var successor *Claim
		fl.set(func(f *fleet) {
			f.hook[opPage] = func(ctx context.Context) {
				// Another pod takes the intent over while this walk is in flight.
				due(t, st, r.id)
				successor = mustAcquire(t, r.api, tenantA, r.id)
				park(t, nil)(ctx)
			}
		})
		c := r.claim()
		ev, err := r.ev.Evaluate(context.Background(), c)
		require.ErrorIs(t, err, ErrClaimLost)
		require.Equal(t, Evaluation{}, ev)
		row := r.runtime()
		require.Equal(t, successor.Gen, row.ClaimGen)
		require.True(t, row.ClaimUntil.Valid, "the successor's claim stands")
		require.Equal(t, []string{"", "", ""}, []string{row.Status, row.LastInputsDigest, row.Health})
		require.Equal(t, int32(0), row.BackoffStep)
		require.False(t, row.OwnerCheckedAt.Valid)
		require.Empty(t, r.plans())
		require.Empty(t, r.journal())
		require.Zero(t, fl.count(opPreview), "the abandoned walk went no further")

		// The successor is unharmed.
		fl.set(func(f *fleet) { delete(f.hook, opPage) })
		done, err := r.ev.Evaluate(context.Background(), successor)
		require.NoError(t, err)
		require.Equal(t, intent.OutcomeRecorded, done.Outcome)
		require.Len(t, r.plans(), 1)
		require.Equal(t, successor.Gen, r.plans()[0].ClaimGen)
	})

	t.Run("noticed at completion", func(t *testing.T) {
		fl := mixedFleet()
		r := newRig(t, st, fl, "lost-late", spec{})
		r.ev.RenewEvery = time.Hour
		fl.set(func(f *fleet) {
			f.hook[opPreview] = func(context.Context) {
				due(t, st, r.id)
				mustAcquire(t, r.api, tenantA, r.id)
			}
		})
		_, err := r.ev.Evaluate(context.Background(), r.claim())
		require.ErrorIs(t, err, ErrClaimLost)
		require.Empty(t, r.plans())
		require.Empty(t, r.journal())
		require.Equal(t, "", r.runtime().LastInputsDigest)
	})

	t.Run("renewals that fail for a whole lease abandon it", func(t *testing.T) {
		fl := mixedFleet()
		r := newRig(t, st, fl, "unrenewable", spec{})
		r.ev.RenewEvery, r.ev.Lease = 5*time.Millisecond, 20*time.Millisecond
		r.ev.renew = func(context.Context, *Claim) error { return errors.New("the database is away") }
		fl.set(func(f *fleet) { f.hook[opPage] = park(t, nil) })
		_, err := r.ev.Evaluate(context.Background(), r.claim())
		require.ErrorIs(t, err, ErrClaimLost)
		require.Empty(t, r.plans())
		require.Equal(t, "", r.runtime().Status)
	})
}

func evalRenewal(t *testing.T, st storage) {
	fl := mixedFleet()
	r := newRig(t, st, fl, "renew", spec{})
	r.ev.RenewEvery = 5 * time.Millisecond
	var renewals atomic.Int64
	renewed := make(chan struct{})
	var once sync.Once
	r.ev.renew = func(ctx context.Context, c *Claim) error {
		err := r.api.RenewClaim(ctx, c)
		if err == nil && renewals.Add(1) == 3 {
			once.Do(func() { close(renewed) })
		}
		return err
	}
	// The walk is held open until the claim has been renewed three times under it.
	fl.set(func(f *fleet) {
		f.hook[opPage] = func(context.Context) {
			select {
			case <-renewed:
			case <-time.After(20 * time.Second):
				t.Error("the claim was not renewed while the walk ran")
			}
		}
	})
	ev, err := r.ev.Evaluate(context.Background(), r.claim())
	require.NoError(t, err)
	require.Equal(t, intent.OutcomeRecorded, ev.Outcome)
	require.GreaterOrEqual(t, renewals.Load(), int64(3))
	// A finished evaluation's heartbeat has stopped: the consumed claim is not renewed back to life.
	require.False(t, r.runtime().ClaimUntil.Valid)
}

func evalDeadline(t *testing.T, st storage) {
	for _, tc := range []struct {
		name string
		arm  func(r *rig)
	}{
		// The fake answers in full once the deadline has passed: a late answer is no answer.
		{"during the walk", func(r *rig) { r.fleet.hook[opPage] = park(r.t, nil) }},
		{"during the preview", func(r *rig) { r.fleet.hook[opPreview] = park(r.t, nil) }},
		{"during the digest", func(r *rig) { r.fleet.hook[opDigest] = park(r.t, nil) }},
		{"after the last answer", func(r *rig) { r.ev.afterAsk = park(r.t, nil) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fl := mixedFleet()
			r := newRig(t, st, fl, "deadline-"+strings.ReplaceAll(tc.name, " ", "-"), spec{})
			r.t = t
			r.ev.Deadline = 100 * time.Millisecond
			fl.set(func(*fleet) { tc.arm(r) })
			ev, err := r.ev.Evaluate(context.Background(), r.claim())
			require.NoError(t, err, "a deadline is completed, not abandoned: the claim was still held")
			require.Equal(t, intent.OutcomeDependencyFailure, ev.Outcome)
			require.Equal(t, FailDeadline, ev.Code)
			row := r.runtime()
			require.False(t, row.ClaimUntil.Valid)
			require.Equal(t, int32(1), row.BackoffStep)
			require.Equal(t, []string{string(intent.StateBlocked), intent.StatusDependencyUnavailable, ""},
				[]string{row.Status, row.StatusCode, row.LastInputsDigest})
			require.False(t, row.ObservedAt.Valid)
			require.Empty(t, r.plans(), "nothing found after the bound is recorded")
			require.Equal(t, sql.NullBool{Bool: true, Valid: true}, row.OwnerQualifies, "the owner's answer arrived in time and is kept")
		})
	}
}

func evalCancelled(t *testing.T, st storage) {
	fl := mixedFleet()
	r := newRig(t, st, fl, "cancelled", spec{})
	ctx, cancel := context.WithCancel(context.Background())
	fl.set(func(f *fleet) { f.hook[opPage] = func(context.Context) { cancel() } })
	c := r.claim()
	ev, err := r.ev.Evaluate(ctx, c)
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, Evaluation{}, ev)
	row := r.runtime()
	require.Equal(t, c.Gen, row.ClaimGen)
	require.True(t, row.ClaimUntil.Valid, "the claim is left to expire")
	require.Equal(t, []string{"", ""}, []string{row.Status, row.LastInputsDigest})
	require.Equal(t, int32(0), row.BackoffStep)
	require.Empty(t, r.plans())
	require.Empty(t, r.journal())
	require.Zero(t, fl.count(opPreview))
}

// wallClock is an evaluator's clock on which every evaluation takes exactly wall.
func wallClock(wall *time.Duration) func() time.Time {
	var mu sync.Mutex
	at := time.Unix(1_700_000_000, 0)
	odd := false
	return func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		if odd {
			at = at.Add(*wall)
		}
		odd = !odd
		return at
	}
}

func evalSchedule(t *testing.T, st storage) {
	fl := mixedFleet()
	r := newRig(t, st, fl, "schedule", spec{})
	wall := time.Second
	r.ev.Clock = wallClock(&wall)

	// As asked, when ten times the wall time is under the interval.
	ev := r.run()
	require.Equal(t, time.Second, ev.Wall)
	row := r.runtime()
	require.Equal(t, 60.0, delay(row))
	require.Equal(t, int32(0), row.EffectiveIntervalSeconds)

	// Stretched, when it is not: an evaluation occupies the seam a tenth of the time at most.
	wall = 20 * time.Second
	r.run()
	row = r.runtime()
	require.Equal(t, 200.0, delay(row))
	require.Equal(t, int32(200), row.EffectiveIntervalSeconds)

	// A failing evaluation is under the same duty cycle: 20 s of failure is not retried in 30.
	fl.set(func(f *fleet) { f.fail[opDigest] = errors.New("down") })
	r.run()
	require.Equal(t, 200.0, delay(r.runtime()), "max(backoff 30 s, 10 x 20 s)")

	// The backoff itself: 30 s doubling to 600 s, from the stored step, and reset by an answer.
	wall = 0
	var delays []float64
	for i := 0; i < 6; i++ {
		r.run()
		delays = append(delays, delay(r.runtime()))
	}
	require.Equal(t, []float64{60, 120, 240, 480, 600, 600}, delays)
	fl.set(func(f *fleet) { delete(f.fail, opDigest) })
	r.run()
	require.Equal(t, []any{60.0, int32(0)}, []any{delay(r.runtime()), r.runtime().BackoffStep})
}

// Every statement an evaluation writes names its tenant ITSELF: the explicit tenant predicate on an
// UPDATE or DELETE and the tenant column of an INSERT row are bound to the tenant under evaluation.
//
// The automatic tenant scope is taken OFF for the measurement. With it on, the scope callback adds its
// own tenant predicate to every write, so a statement that dropped its explicit one would still be
// scoped and the assertion could not tell. Off, a write that does not name its tenant has none, and
// the assertion reads the BOUND value (never a substring) of that tenant in the statement's variables.
// The explicit tenant contexts stay, as in production.
func evalWritesNameTheirTenant(t *testing.T, st storage) {
	fl := mixedFleet()
	r := newRig(t, st, fl, "tenant-text", spec{})
	var mu sync.Mutex
	type write struct {
		sql  string
		vars []any
	}
	var writes []write
	capture := func(db *gorm.DB) {
		mu.Lock()
		defer mu.Unlock()
		writes = append(writes, write{db.Statement.SQL.String(), append([]any(nil), db.Statement.Vars...)})
	}
	cb := r.api.RDB.Database.Callback()
	// Take the automatic scope off the write paths. Every storage opener hands this test a database
	// of its own (a named in-memory database, a created Postgres database), so nothing is restored.
	for _, off := range []struct {
		name   string
		get    func(string) func(*gorm.DB)
		remove func(string) error
	}{
		{"dc:tenant_update", cb.Update().Get, cb.Update().Remove},
		{"dc:tenant_delete", cb.Delete().Get, cb.Delete().Remove},
		{"dc:tenant_create", cb.Create().Get, cb.Create().Remove},
	} {
		require.NotNil(t, off.get(off.name), "the fixture installs %s; without it this test measures nothing", off.name)
		require.NoError(t, off.remove(off.name))
	}
	require.NoError(t, cb.Create().After("gorm:create").Register("il5b:capture-create", capture))
	require.NoError(t, cb.Update().After("gorm:update").Register("il5b:capture-update", capture))
	require.NoError(t, cb.Delete().After("gorm:delete").Register("il5b:capture-delete", capture))
	require.NoError(t, cb.Raw().After("gorm:raw").Register("il5b:capture-raw", capture))
	t.Cleanup(func() {
		_ = cb.Create().Remove("il5b:capture-create")
		_ = cb.Update().Remove("il5b:capture-update")
		_ = cb.Delete().Remove("il5b:capture-delete")
		_ = cb.Raw().Remove("il5b:capture-raw")
	})

	// The harness's own rewrite of the due time names the tenant too, so that on SQLite, where it
	// shares the database handle, it passes the assertion it is not the subject of.
	run := func(want intent.Outcome) {
		t.Helper()
		if hasRuntime(t, r.api, tenantA, r.id) {
			require.NoError(t, st.raw(`UPDATE intent_runtime SET next_due_at = ?, claim_until = NULL WHERE tenant_id = ? AND intent_id = ?`,
				time.Now().UTC().Add(-time.Minute), tenantA, r.id))
		}
		ev, err := r.ev.Evaluate(context.Background(), mustAcquire(t, r.api, tenantA, r.id))
		require.NoError(t, err)
		require.Equal(t, want, ev.Outcome)
	}
	run(intent.OutcomeRecorded)
	run(intent.OutcomeUnchanged)
	fl.set(func(f *fleet) { f.fail[opDigest] = errors.New("down") })
	run(intent.OutcomeDependencyFailure)
	fl.set(func(f *fleet) {
		delete(f.fail, opDigest)
		f.lamps[0].value = "3"
		f.hook[opPage] = func(context.Context) { f.set(func(f *fleet) { f.lamps[1].value = "4"; delete(f.hook, opPage) }) }
	})
	run(intent.OutcomeDiscarded)

	mu.Lock()
	defer mu.Unlock()
	seen := map[string]int{}
	for _, w := range writes {
		text := strings.TrimSpace(w.sql)
		upper := strings.ToUpper(text)
		for _, verb := range []string{"INSERT", "UPDATE", "DELETE"} {
			if !strings.HasPrefix(upper, verb) {
				continue
			}
			for _, table := range []string{"intent_runtime", "intent_plans", "intent_evaluation_events"} {
				if strings.Contains(w.sql, table) {
					seen[verb+" "+table]++
				}
			}
			if verb == "INSERT" {
				requireInsertNamesTenant(t, w.sql, w.vars)
			} else {
				requirePredicateBindsTenant(t, w.sql, w.vars)
			}
		}
	}
	require.NotZero(t, seen["UPDATE intent_runtime"], "the capture saw the fencing write")
	require.NotZero(t, seen["INSERT intent_plans"])
	require.NotZero(t, seen["INSERT intent_evaluation_events"])
}

var tenantPredicate = regexp.MustCompile(`[\x60"]?tenant_id[\x60"]? = (\?|\$[0-9]+)`)

// requirePredicateBindsTenant requires the WHERE clause of an UPDATE or DELETE to compare tenant_id
// with a bound variable equal to tenantA.
func requirePredicateBindsTenant(t *testing.T, sqlText string, vars []any) {
	t.Helper()
	where := strings.Index(strings.ToUpper(sqlText), " WHERE ")
	require.GreaterOrEqual(t, where, 0, "a write with no WHERE: %s", sqlText)
	m := tenantPredicate.FindStringSubmatchIndex(sqlText[where:])
	require.NotNil(t, m, "no tenant_id predicate in the write: %s", sqlText)
	ph := sqlText[where+m[2] : where+m[3]]
	idx := strings.Count(sqlText[:where+m[2]], "?")
	if ph != "?" {
		n, err := strconv.Atoi(ph[1:])
		require.NoError(t, err)
		idx = n - 1
	}
	require.Less(t, idx, len(vars), "tenant_id placeholder %s has no bound value: %s", ph, sqlText)
	require.Equal(t, tenantA, vars[idx], "the tenant predicate is bound to another value: %s", sqlText)
}

// requireInsertNamesTenant requires every row of an INSERT to carry tenantA in its tenant_id column.
func requireInsertNamesTenant(t *testing.T, sqlText string, vars []any) {
	t.Helper()
	open, closeP := strings.Index(sqlText, "("), strings.Index(sqlText, ")")
	require.True(t, open >= 0 && closeP > open, "no column list: %s", sqlText)
	cols := strings.Split(sqlText[open+1:closeP], ",")
	ti := -1
	for i, c := range cols {
		if strings.Trim(strings.TrimSpace(c), "`\"") == "tenant_id" {
			ti = i
		}
	}
	require.GreaterOrEqual(t, ti, 0, "an INSERT with no tenant_id column: %s", sqlText)
	require.NotZero(t, len(vars))
	require.Zero(t, len(vars)%len(cols), "variables do not tile the column list: %s", sqlText)
	for row := 0; row*len(cols)+ti < len(vars); row++ {
		require.Equal(t, tenantA, vars[row*len(cols)+ti], "an INSERT row bound to another tenant: %s", sqlText)
	}
}

// ---- the reconciler's pass ----

func newPass(t *testing.T, r *rig, held func() bool) *Reconciler {
	t.Helper()
	rec, err := NewReconciler(r.api, r.ev, held)
	require.NoError(t, err)
	return rec
}

func claimed(t *testing.T, st storage, api *Api) int64 {
	t.Helper()
	var n int64
	require.NoError(t, api.RDB.DB(tenantCtx(tenantA)).Model(&IntentRuntime{}).
		Where("tenant_id = ? AND claim_until IS NOT NULL", tenantA).Count(&n).Error)
	return n
}

func passBoundary(t *testing.T, st storage) {
	fl := mixedFleet()
	r := newRig(t, st, fl, "boundary", spec{})
	fl.set(func(f *fleet) { f.calls = nil })

	// Not held, and no boundary at all: ten passes each, nothing acquired, nothing sent, and the
	// pass says it was skipped, never that it succeeded.
	for name, held := range map[string]func() bool{"not held": func() bool { return false }, "no boundary": nil} {
		rec := newPass(t, r, held)
		for i := 0; i < 10; i++ {
			err := rec.Pass(context.Background())
			require.ErrorIs(t, err, core.ErrPassSkipped, name)
		}
		rec.Wait()
		require.Zero(t, fl.total(), "%s: no outbound call", name)
		require.False(t, hasRuntime(t, r.api, tenantA, r.id), "%s: no acquisition", name)
	}

	// Control: the same intent, held. The pass runs and the intent is evaluated.
	rec := newPass(t, r, func() bool { return true })
	require.NoError(t, rec.Pass(context.Background()))
	rec.Wait()
	require.Len(t, r.plans(), 1)
	require.NotZero(t, fl.total())

	// Lost between acquisitions: two more intents are due, the boundary holds for the pass's own
	// check and the first acquisition, and the pass stops claiming the moment it does not.
	other := publishRig(t, st, r.api, fl, "boundary-2", spec{group: "g-boundary-2"})
	third := publishRig(t, st, r.api, fl, "boundary-3", spec{group: "g-boundary-3"})
	var asked atomic.Int64
	rec = newPass(t, r, func() bool { return asked.Add(1) <= 2 })
	require.NoError(t, rec.Pass(context.Background()))
	rec.Wait()
	touched := 0
	for _, x := range []*rig{other, third} {
		if hasRuntime(t, x.api, tenantA, x.id) {
			touched++
		}
	}
	require.Equal(t, 1, touched, "exactly one claim was taken before the boundary was lost")
}

func passWorkers(t *testing.T, st storage) {
	fl := mixedFleet()
	first := newRig(t, st, fl, "worker-0", spec{group: "g-worker-0"})
	rigs := []*rig{first}
	for i := 1; i < 5; i++ {
		rigs = append(rigs, publishRig(t, st, first.api, fl, fmt.Sprintf("worker-%d", i), spec{group: fmt.Sprintf("g-worker-%d", i)}))
	}
	entered := make(chan struct{}, 16)
	gate := make(chan struct{})
	var running, peak atomic.Int64
	fl.set(func(f *fleet) {
		f.hook[opStanding] = func(context.Context) {
			n := running.Add(1)
			for {
				p := peak.Load()
				if n <= p || peak.CompareAndSwap(p, n) {
					break
				}
			}
			entered <- struct{}{}
			<-gate
			running.Add(-1)
		}
	})
	var reports atomic.Int64
	rec := newPass(t, first, func() bool { return true })
	rec.Report = func(_ TickCandidate, ev Evaluation, err error) {
		if err == nil && ev.Outcome == intent.OutcomeRecorded {
			reports.Add(1)
		}
	}

	// Five due intents, two workers: a pass claims two and RETURNS while they run. It never waits
	// for a worker with a candidate in hand.
	returned := make(chan error, 1)
	go func() { returned <- rec.Pass(context.Background()) }()
	select {
	case err := <-returned:
		require.NoError(t, err)
	case <-time.After(20 * time.Second):
		t.Fatal("the pass waited for a busy worker instead of returning")
	}
	<-entered
	<-entered
	require.Equal(t, int64(ReconcileWorkers), claimed(t, st, first.api), "a claim is taken only for a free worker")
	// A pass with no free worker claims nothing more.
	require.NoError(t, rec.Pass(context.Background()))
	require.Equal(t, int64(ReconcileWorkers), claimed(t, st, first.api))
	require.Equal(t, 2, fl.count(opStanding))

	close(gate)
	rec.Wait()
	// The rest are still due; later passes drain them, never more than two at a time.
	for i := 0; i < 5 && reports.Load() < 5; i++ {
		require.NoError(t, rec.Pass(context.Background()))
		rec.Wait()
	}
	require.Equal(t, int64(5), reports.Load())
	require.Equal(t, int64(ReconcileWorkers), peak.Load())
	for _, r := range rigs {
		require.Len(t, r.plans(), 1, r.in.Token)
		require.Equal(t, int64(1), r.runtime().ClaimGen, "%s was claimed once", r.in.Token)
	}
}

func passStop(t *testing.T, st storage) {
	fl := mixedFleet()
	r := newRig(t, st, fl, "stop", spec{})
	entered := make(chan struct{}, 1)
	fl.set(func(f *fleet) { f.hook[opPage] = park(t, entered) })
	rec := newPass(t, r, func() bool { return true })
	errs := make(chan error, 1)
	rec.Report = func(_ TickCandidate, _ Evaluation, err error) { errs <- err }
	ctx, cancel := context.WithCancel(context.Background())
	require.NoError(t, rec.Pass(ctx))
	<-entered
	cancel()
	rec.Wait()
	require.ErrorIs(t, <-errs, context.Canceled)
	row := r.runtime()
	require.True(t, row.ClaimUntil.Valid, "the claim is left to expire")
	require.Equal(t, "", row.Status)
	require.Empty(t, r.plans())
	require.ErrorIs(t, rec.Pass(ctx), context.Canceled, "a stopped pass does not start")
}

// The journal is the shadow report's status timeline, so every epoch journals its first status.
func evalFirstStatusOfEpoch(t *testing.T, st storage) {
	fl := newFleet(lampsFrom(1, 3, "40")...)
	r := newRig(t, st, fl, "repeat", spec{group: "g-repeat"})
	ctx := tenantCtx(tenantA)
	require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
	require.Equal(t, []string{"STATUS SATISFIED", "OWNER_STANDING OWNER_QUALIFIES"}, r.journal())

	// Unchanged in the same epoch: nothing new to journal.
	require.Equal(t, intent.OutcomeUnchanged, r.run().Outcome)
	require.Len(t, r.journal(), 2)

	// A new epoch concluding exactly what the last one did still journals its first status: the
	// runtime row's old SATISFIED is another epoch's.
	_, err := r.api.Suspend(ctx, "repeat", nil, person)
	require.NoError(t, err)
	_, err = r.api.Resume(ctx, "repeat", person)
	require.NoError(t, err)
	require.Equal(t, string(intent.StateSatisfied), r.runtime().Status, "premise: the row still holds the old epoch's status")
	r.run()
	require.Equal(t, []string{"STATUS SATISFIED", "OWNER_STANDING OWNER_QUALIFIES", "STATUS SATISFIED"}, r.journal())
	evs := eventsByID(t, r.api, tenantA, r.id)
	last := evs[len(evs)-1]
	require.Equal(t, epochOf(t, r.api, "repeat"), last.Epoch.Int64, "the entry is the new epoch's")

	// And once journalled, the epoch's unchanged status is not journalled again.
	r.run()
	require.Len(t, r.journal(), 3)
}
