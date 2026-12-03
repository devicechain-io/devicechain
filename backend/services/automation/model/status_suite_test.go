// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

// The served-status suite: what IntentStatuses answers from rows the REAL evaluator wrote. It runs
// on SQLite here and, through runStorageSuite, against PostgreSQL as the area's runtime role.
//
// Where a test needs a row no evaluation would write (text in a code column, a row filed under
// another tenant), it plants it as the table's owner (st.raw) and first asserts the premise: that
// the planted state is really there. A "no status" answer proves nothing if the rows that could
// have produced a status were never present.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/stretchr/testify/require"
)

func runStatusSuite(t *testing.T, open storageOpener) {
	t.Run("status: none before the first evaluation completes, never a default", func(t *testing.T) { statusNoneBeforeFirstPlan(t, open(t)) })
	t.Run("status: every completion stamps the epoch, and only the current one is served", func(t *testing.T) { statusEpochTagged(t, open(t)) })
	t.Run("status: a row with no status epoch is unknown (rolling upgrade)", func(t *testing.T) { statusNullEpoch(t, open(t)) })
	t.Run("status: with no plan only what needs none is served", func(t *testing.T) { statusPlanless(t, open(t)) })
	t.Run("status: served from what an evaluation recorded", func(t *testing.T) { statusServed(t, open(t)) })
	t.Run("status: a plan with no diff serves no counts", func(t *testing.T) { statusNoDiffNoCounts(t, open(t)) })
	t.Run("status: another epoch's plan is not served", func(t *testing.T) { statusStaleEpoch(t, open(t)) })
	t.Run("status: only the closed vocabulary is served", func(t *testing.T) { statusCodesOnly(t, open(t)) })
	t.Run("status: another tenant's rows are not read", func(t *testing.T) { statusTenantScope(t, open(t)) })
	t.Run("status: a plan that does not add up is an error, not a number", func(t *testing.T) { statusCorruptPlan(t, open(t)) })
}

// statusOf asks for one intent's status as its tenant and returns the answer.
func statusOf(t *testing.T, api *Api, tenant, token string) StatusAnswer {
	t.Helper()
	in := reread(t, api, tenant, token)
	answers, err := api.IntentStatuses(tenantCtx(tenant), []*Intent{in})
	require.NoError(t, err)
	a, ok := answers[in.ID]
	require.True(t, ok, "every intent asked about has an answer")
	return a
}

// served is statusOf for an intent that must have a status.
func served(t *testing.T, api *Api, tenant, token string) *ServedStatus {
	t.Helper()
	a := statusOf(t, api, tenant, token)
	require.NoError(t, a.Err)
	require.NotNil(t, a.Status, "the intent has a status")
	return a.Status
}

// none asserts the intent has no status and no error.
func none(t *testing.T, api *Api, tenant, token string, why string) {
	t.Helper()
	a := statusOf(t, api, tenant, token)
	require.NoError(t, a.Err, why)
	require.Nil(t, a.Status, why)
}

func mixedLamps() []lamp {
	// Three hold the value, two do not, one's profile does not declare the key.
	return append(append(lampsFrom(1, 3, "40"), lampsFrom(4, 2, "8")...), lamp{id: 9, token: "bare-9"})
}

func statusNoneBeforeFirstPlan(t *testing.T, st storage) {
	fl := newFleet(mixedLamps()...)
	api := st.api(fl)
	serialise(t, api)

	// A draft has no runtime row and no status.
	create(t, api, tenantA, "draft", spec{group: "g-draft"})
	none(t, api, tenantA, "draft", "a draft is not evaluated")

	// Published and never evaluated: no runtime row.
	r := publishRig(t, st, api, fl, "fresh", spec{group: "g-fresh"})
	require.False(t, hasRuntime(t, api, tenantA, r.id))
	none(t, api, tenantA, "fresh", "published, not yet evaluated")

	// Claimed, evaluation still running: a runtime row with no status in it.
	c := r.claim()
	require.True(t, hasRuntime(t, api, tenantA, r.id))
	none(t, api, tenantA, "fresh", "claimed, not yet completed")

	// The first evaluation fails before it records anything: there is no plan of this epoch, and
	// the status says so instead of saying nothing. It is BLOCKED on the dependency, with no plan
	// and no observation time, and it is this epoch's.
	fl.set(func(f *fleet) { f.fail[opDigest] = errors.New(canary) })
	ev, err := r.ev.Evaluate(context.Background(), c)
	require.NoError(t, err)
	require.Equal(t, intent.OutcomeDependencyFailure, ev.Outcome)
	require.Empty(t, r.plans(), "premise: no plan was recorded")
	require.Equal(t, sql.NullInt64{Int64: reread(t, api, tenantA, "fresh").Epoch, Valid: true}, r.runtime().StatusEpoch)
	s := served(t, api, tenantA, "fresh")
	require.Equal(t, []string{string(intent.StateBlocked), intent.StatusDependencyUnavailable}, []string{string(s.State), s.Code})
	require.Equal(t, intent.HealthDependencyUnavailable, s.Health)
	require.True(t, s.Shadow)
	require.Nil(t, s.Plan, "no plan is invented for a status that rests on none")
	require.Nil(t, s.ObservedAt, "nothing was observed")
	require.True(t, s.EvaluatedAt.Equal(r.runtime().StatusAt.Time))
	failed, err := json.Marshal(s)
	require.NoError(t, err)
	require.NotContains(t, string(failed), canary, "a failed call's text is not served")

	// The first plan: now there is one.
	fl.set(func(f *fleet) { delete(f.fail, opDigest) })
	require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
	require.Equal(t, intent.StatePartial, served(t, api, tenantA, "fresh").State)

	// A batch answers each intent its own.
	draft, fresh := reread(t, api, tenantA, "draft"), reread(t, api, tenantA, "fresh")
	answers, err := api.IntentStatuses(tenantCtx(tenantA), []*Intent{draft, fresh})
	require.NoError(t, err)
	require.Len(t, answers, 2)
	require.Nil(t, answers[draft.ID].Status)
	require.NotNil(t, answers[fresh.ID].Status)
}

func statusServed(t *testing.T, st storage) {
	fl := newFleet(mixedLamps()...)
	r := newRig(t, st, fl, "mixed", spec{group: "g-mixed"})
	require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
	row, plan := r.runtime(), r.plans()[0]

	s := served(t, r.api, tenantA, "mixed")
	require.True(t, s.Shadow)
	require.Equal(t, intent.StatePartial, s.State)
	require.Equal(t, intent.StatusKeyUndeclared, s.Code)
	require.Equal(t, intent.HealthOK, s.Health)
	require.True(t, s.EvaluatedAt.Equal(row.StatusAt.Time))
	require.NotNil(t, s.ObservedAt)
	require.True(t, s.ObservedAt.Equal(row.ObservedAt.Time))
	require.Equal(t, ptr(true), s.OwnerQualifies)
	require.NotNil(t, s.OwnerCheckedAt)
	require.Equal(t, ptr(true), s.BulkChangeReady)
	require.Nil(t, s.EffectiveIntervalSeconds, "an intent evaluated as often as it asked has no stretched interval")

	p := s.Plan
	require.Equal(t, r.in.PublishedVersion.Int32, p.Version)
	require.True(t, p.EvaluatedAt.Equal(plan.EvaluatedAt))
	require.Equal(t, "", p.TargetRejectedCode)
	require.False(t, p.CeilingExceeded)
	require.Equal(t, ptr(int32(6)), p.MemberCount)
	require.Equal(t, &intent.Counts{InSync: 3, Drifted: 2, KeyUndeclared: 1}, p.Counts)
	require.Equal(t, ptr(int32(2)), p.PlannedLines)
	require.Equal(t, ptr(int32(1)), p.BacklogReconciles)
	require.Nil(t, p.Joined, "an epoch's first plan compares with no earlier one")
	require.Nil(t, p.Left)
	require.Equal(t, ptr(true), p.BulkChangeReady)

	// The fleet moves: one device joins, one leaves, and the status follows the new plan.
	fl.set(func(f *fleet) { f.lamps = append(f.lamps[1:], lampsFrom(20, 1, "40")...) })
	require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
	p = served(t, r.api, tenantA, "mixed").Plan
	require.Equal(t, ptr(int32(1)), p.Joined)
	require.Equal(t, ptr(int32(1)), p.Left)
	require.Equal(t, &intent.Counts{InSync: 3, Drifted: 2, KeyUndeclared: 1}, p.Counts)

	// The owner loses standing and device-management stops answering whether a bulk change could
	// start: the standing shows, and the status is the dependency's.
	fl.set(func(f *fleet) { f.qualifies = ptr(false) })
	require.Equal(t, intent.OutcomeRecorded, r.run().Outcome, "the nonempty preview lost eligibility")
	s = served(t, r.api, tenantA, "mixed")
	require.Equal(t, []string{string(intent.StateBlocked), intent.StatusOwnerNotQualified}, []string{string(s.State), s.Code})
	require.Equal(t, ptr(false), s.OwnerQualifies)
	fl.set(func(f *fleet) { f.qualifies = nil })
	require.Equal(t, intent.OutcomeUnchanged, r.run().Outcome)
	s = served(t, r.api, tenantA, "mixed")
	require.Equal(t, intent.StatusOwnerStandingUnknown, s.Code)
	require.Nil(t, s.OwnerQualifies, "an answered null is unknown, never false")

	// A dependency failure after a plan: BLOCKED on the dependency, still resting on that plan, and
	// the observation time stays where the last full read left it.
	fl.set(func(f *fleet) { f.qualifies = ptr(true); f.fail[opDigest] = errors.New(canary) })
	observed := *s.ObservedAt
	require.Equal(t, intent.OutcomeDependencyFailure, r.run().Outcome)
	s = served(t, r.api, tenantA, "mixed")
	require.Equal(t, []string{string(intent.StateBlocked), intent.StatusDependencyUnavailable}, []string{string(s.State), s.Code})
	require.Equal(t, intent.HealthDependencyUnavailable, s.Health)
	require.True(t, s.ObservedAt.Equal(observed))
	require.Equal(t, &intent.Counts{InSync: 3, Drifted: 2, KeyUndeclared: 1}, s.Plan.Counts)
	doc, err := json.Marshal(s)
	require.NoError(t, err)
	require.NotContains(t, string(doc), canary, "a failed call's text is not served")

	// A stretched interval is served as stored; 0 is the stored word for none.
	require.NoError(t, st.raw(`UPDATE intent_runtime SET effective_interval_seconds = 150 WHERE intent_id = ?`, r.id))
	require.Equal(t, ptr(int32(150)), served(t, r.api, tenantA, "mixed").EffectiveIntervalSeconds)

	// A bulk change could not start: the readiness answer is served on the status.
	fl.set(func(f *fleet) { delete(f.fail, opDigest); f.ready = ptr(false) })
	r.run()
	s = served(t, r.api, tenantA, "mixed")
	require.Equal(t, intent.StatusNotActivated, s.Code)
	require.Equal(t, ptr(false), s.BulkChangeReady)
}

func statusNoDiffNoCounts(t *testing.T, st storage) {
	fl := newFleet(lampsFrom(1, 2, "8")...)
	r := newRig(t, st, fl, "nodiff", spec{group: "g-nodiff", maxDevices: 2})
	require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
	require.Equal(t, &intent.Counts{Drifted: 2}, served(t, r.api, tenantA, "nodiff").Plan.Counts)

	// Over the ceiling: the count is the evidence, and nothing was read to diff.
	fl.set(func(f *fleet) { f.lamps = lampsFrom(1, 5, "8") })
	require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
	s := served(t, r.api, tenantA, "nodiff")
	require.Equal(t, []string{string(intent.StateBlocked), intent.StatusCeilingExceeded}, []string{string(s.State), s.Code})
	require.True(t, s.Plan.CeilingExceeded)
	require.Equal(t, ptr(int32(5)), s.Plan.MemberCount)
	require.Nil(t, s.Plan.Counts, "zero drifted would be a claim about devices nobody read")
	require.Nil(t, s.Plan.PlannedLines)
	require.Nil(t, s.Plan.BacklogReconciles)

	// Rejected: no member was counted either, and the rejection is its code alone.
	fl.set(func(f *fleet) { f.reject = TargetGroupNotFound })
	require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
	s = served(t, r.api, tenantA, "nodiff")
	require.Equal(t, "TARGET_REJECTED:GROUP_NOT_FOUND", s.Code)
	require.Equal(t, TargetGroupNotFound, s.Plan.TargetRejectedCode)
	require.Nil(t, s.Plan.MemberCount)
	require.Nil(t, s.Plan.Counts)
	require.Nil(t, s.Plan.PlannedLines)
	doc, err := json.Marshal(s)
	require.NoError(t, err)
	require.NotContains(t, string(doc), canary, "the rejection's reason is not served")

	// An empty target IS a diff of nothing: its zeroes are measured.
	fl.set(func(f *fleet) { f.reject = ""; f.lamps = nil })
	require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
	s = served(t, r.api, tenantA, "nodiff")
	require.Equal(t, []string{string(intent.StateSatisfied), intent.StatusEmptyTarget}, []string{string(s.State), s.Code})
	require.Equal(t, ptr(int32(0)), s.Plan.MemberCount)
	require.Equal(t, &intent.Counts{}, s.Plan.Counts)
}

func statusStaleEpoch(t *testing.T, st storage) {
	fl := newFleet(lampsFrom(1, 3, "40")...)
	r := newRig(t, st, fl, "epochs", spec{group: "g-epochs"})
	ctx := tenantCtx(tenantA)
	require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
	require.Equal(t, intent.StateSatisfied, served(t, r.api, tenantA, "epochs").State)
	first := r.plans()[0]
	// premise holds through every "no status" below: the row keeps the old epoch's SATISFIED and
	// its plan until an evaluation of the new epoch completes.
	premise := func() {
		t.Helper()
		row := r.runtime()
		require.Equal(t, string(intent.StateSatisfied), row.Status, "premise: the runtime row still holds the old status")
		require.Equal(t, int64(first.ID), row.LastPlanId.Int64, "premise: and still names the old plan")
	}

	// Suspended: the reconciler does not evaluate it, and its old status is not its status.
	_, err := r.api.Suspend(ctx, "epochs", nil, person)
	require.NoError(t, err)
	premise()
	none(t, r.api, tenantA, "epochs", "a suspended intent has no status")

	// Resumed: SHADOW again, in a new epoch nothing has evaluated.
	resumed, err := r.api.Resume(ctx, "epochs", person)
	require.NoError(t, err)
	require.Greater(t, resumed.Epoch, first.Epoch)
	premise()
	none(t, r.api, tenantA, "epochs", "the old epoch's plan is no basis for the new epoch's status")

	// The new epoch's first evaluation cannot reach device-management. The status is the new
	// epoch's BLOCKED, served with NO plan: the only plan is the old epoch's, which describes
	// another epoch and is not attached, and neither is the time the old epoch last observed.
	fl.set(func(f *fleet) { f.fail[opDigest] = errors.New(canary) })
	require.Equal(t, intent.OutcomeDependencyFailure, r.run().Outcome)
	require.Equal(t, int64(first.ID), r.runtime().LastPlanId.Int64, "premise: the row still names the old epoch's plan")
	require.True(t, r.runtime().ObservedAt.Valid, "premise: and still holds the old epoch's observation time")
	require.Equal(t, resumed.Epoch, r.runtime().StatusEpoch.Int64)
	blocked := served(t, r.api, tenantA, "epochs")
	require.Equal(t, []string{string(intent.StateBlocked), intent.StatusDependencyUnavailable}, []string{string(blocked.State), blocked.Code})
	require.Nil(t, blocked.Plan, "another epoch's plan is not this status's evidence")
	require.Nil(t, blocked.ObservedAt)

	// Its first plan: served, and it is the new epoch's.
	fl.set(func(f *fleet) { delete(f.fail, opDigest) })
	require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
	s := served(t, r.api, tenantA, "epochs")
	require.Equal(t, intent.StateSatisfied, s.State)
	require.True(t, s.Plan.EvaluatedAt.Equal(r.plans()[1].EvaluatedAt))

	// A new version is published: the status of the version before it is not the new one's.
	in := reread(t, r.api, tenantA, "epochs")
	in, err = r.api.ReplaceDraft(ctx, "epochs", string(doc(spec{group: "g-epochs", value: "8"})), in.DraftDigest.String, person)
	require.NoError(t, err)
	none2 := func(why string) {
		t.Helper()
		require.Equal(t, string(intent.StateSatisfied), r.runtime().Status, "premise: the row still says SATISFIED")
		none(t, r.api, tenantA, "epochs", why)
	}
	require.Equal(t, intent.StateSatisfied, served(t, r.api, tenantA, "epochs").State, "a draft edit moves no epoch")
	_, err = r.api.Publish(ctx, "epochs", in.DraftDigest.String, person)
	require.NoError(t, err)
	none2("SATISFIED was true of value 40, and says nothing of value 8")
	require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
	s = served(t, r.api, tenantA, "epochs")
	require.Equal(t, intent.StateConverging, s.State)
	require.Equal(t, int32(2), s.Plan.Version)

	// A lifecycle the reconciler does not evaluate has no status even with a plan of its epoch
	// (planted: no transition leaves SHADOW without moving the epoch).
	require.NoError(t, st.raw(`UPDATE intents SET lifecycle = 'SUSPENDED' WHERE id = ?`, r.id))
	none(t, r.api, tenantA, "epochs", "not a reconciled lifecycle")
	require.NoError(t, st.raw(`UPDATE intents SET lifecycle = 'SHADOW' WHERE id = ?`, r.id))
	require.NotNil(t, served(t, r.api, tenantA, "epochs"), "control: the same rows are served once SHADOW again")
}

func statusCodesOnly(t *testing.T, st storage) {
	fl := newFleet(lampsFrom(1, 3, "40")...)
	r := newRig(t, st, fl, "codes", spec{group: "g-codes"})
	require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
	require.NotNil(t, served(t, r.api, tenantA, "codes"))

	// Text in a column that only ever holds codes is not passed on: the intent has no status.
	const text = "group lookup failed: no such group quay-lamps"
	for column, restore := range map[string]string{"status_code": "", "status": string(intent.StateSatisfied), "health": ""} {
		require.NoError(t, st.raw(`UPDATE intent_runtime SET `+column+` = ? WHERE intent_id = ?`, text[:16], r.id))
		a := statusOf(t, r.api, tenantA, "codes")
		require.NoError(t, a.Err)
		require.Nil(t, a.Status, "%s outside the vocabulary", column)
		require.NoError(t, st.raw(`UPDATE intent_runtime SET `+column+` = ? WHERE intent_id = ?`, restore, r.id))
		require.NotNil(t, served(t, r.api, tenantA, "codes"), "control: restored")
	}
	// The same for a rejection prefix carrying something that is not one of the six target codes,
	// and for an upper-case word that merely looks like a code.
	for _, code := range []string{"TARGET_REJECTED:no such group", "TARGET_REJECTED:", "SOMETHING_ELSE"} {
		require.NoError(t, st.raw(`UPDATE intent_runtime SET status_code = ? WHERE intent_id = ?`, code, r.id))
		require.Nil(t, statusOf(t, r.api, tenantA, "codes").Status, code)
	}
	require.NoError(t, st.raw(`UPDATE intent_runtime SET status_code = '' WHERE intent_id = ?`, r.id))
	require.NotNil(t, served(t, r.api, tenantA, "codes"), "control: restored")

	// A plan's rejection code is one of the six or the status is not served, and a status with no
	// time it was computed at is not one.
	require.NoError(t, st.raw(`UPDATE intent_plans SET target_rejected_code = ? WHERE intent_id = ?`, text, r.id))
	none(t, r.api, tenantA, "codes", "text in the plan's rejection code")
	require.NoError(t, st.raw(`UPDATE intent_plans SET target_rejected_code = '' WHERE intent_id = ?`, r.id))
	require.NotNil(t, served(t, r.api, tenantA, "codes"), "control: restored")
	require.NoError(t, st.raw(`UPDATE intent_runtime SET status_at = NULL WHERE intent_id = ?`, r.id))
	none(t, r.api, tenantA, "codes", "no time the status was computed at")

	// Every code the status vocabulary holds is served, each as itself.
	for _, code := range []string{intent.StatusDependencyUnavailable, intent.StatusObservationUnstable,
		intent.StatusCeilingExceeded, intent.StatusOwnerNotQualified, intent.StatusOwnerStandingUnknown,
		intent.StatusEmptyTarget, intent.StatusNotActivated, intent.StatusKeyUndeclared,
		intent.StatusDeclaredTypeMismatch, intent.StatusTargetRejectedPrefix + TargetTooLarge} {
		require.True(t, servedCode(code), code)
	}
}

func statusTenantScope(t *testing.T, st storage) {
	fl := newFleet(lampsFrom(1, 3, "40")...)
	r := newRig(t, st, fl, "mine", spec{group: "g-mine"})
	require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
	mine := reread(t, r.api, tenantA, "mine")
	require.NotNil(t, served(t, r.api, tenantA, "mine"))

	// Another tenant asking about this intent (by a row it could not have read) learns nothing.
	answers, err := r.api.IntentStatuses(tenantCtx(tenantB), []*Intent{mine})
	require.NoError(t, err)
	require.Nil(t, answers[mine.ID].Status, "tenant B is told nothing of tenant A's intent")
	require.NoError(t, answers[mine.ID].Err)

	// No tenant in the context is refused, not answered.
	_, err = r.api.IntentStatuses(context.Background(), []*Intent{mine})
	require.Error(t, err)

	// Rows filed under another tenant are not this tenant's, whatever intent id they carry. The
	// runtime row first, then (with it restored) the plan.
	require.NoError(t, st.raw(`UPDATE intent_runtime SET tenant_id = ? WHERE intent_id = ?`, tenantB, r.id))
	none(t, r.api, tenantA, "mine", "a runtime row of another tenant is not read")
	require.NoError(t, st.raw(`UPDATE intent_runtime SET tenant_id = ? WHERE intent_id = ?`, tenantA, r.id))
	require.NotNil(t, served(t, r.api, tenantA, "mine"), "control: restored")
	require.NoError(t, st.raw(`UPDATE intent_plans SET tenant_id = ? WHERE intent_id = ?`, tenantB, r.id))
	none(t, r.api, tenantA, "mine", "a plan row of another tenant is not read")
	require.NoError(t, st.raw(`UPDATE intent_plans SET tenant_id = ? WHERE intent_id = ?`, tenantA, r.id))
	require.NotNil(t, served(t, r.api, tenantA, "mine"), "control: restored")

	// A runtime row naming a plan of ANOTHER intent of the tenant rests on nothing.
	other := newFleet(lampsFrom(1, 2, "8")...)
	r.api.Seam = other
	r2 := publishRig(t, st, r.api, other, "other", spec{group: "g-other", key: "level"})
	require.Equal(t, intent.OutcomeRecorded, r2.run().Outcome)
	require.NoError(t, st.raw(`UPDATE intent_runtime SET last_plan_id = ? WHERE intent_id = ?`, int64(r2.plans()[0].ID), r.id))
	none(t, r.api, tenantA, "mine", "another intent's plan is not this intent's evidence")
}

func statusCorruptPlan(t *testing.T, st storage) {
	fl := newFleet(lampsFrom(1, 3, "40")...)
	r := newRig(t, st, fl, "sums", spec{group: "g-sums"})
	require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
	require.NotNil(t, served(t, r.api, tenantA, "sums"))
	for _, counts := range []string{`{"IN_SYNC":1}`, `not json ` + canary, `{"IN_SYNC":4,"DRIFTED":-1}`} {
		require.NoError(t, st.raw(`UPDATE intent_plans SET counts = ? WHERE intent_id = ?`, counts, r.id))
		a := statusOf(t, r.api, tenantA, "sums")
		require.Nil(t, a.Status, counts)
		require.Error(t, a.Err, "counts that do not total the members are refused, not served: %s", counts)
		require.NotContains(t, a.Err.Error(), canary, "the error names the row and quotes nothing it holds")
	}
}

// epochOf is the intent's current epoch.
func epochOf(t *testing.T, api *Api, token string) int64 {
	t.Helper()
	return reread(t, api, tenantA, token).Epoch
}

func statusEpochTagged(t *testing.T, st storage) {
	fl := newFleet(lampsFrom(1, 3, "40")...)
	r := newRig(t, st, fl, "tagged", spec{group: "g-tagged"})
	ctx := tenantCtx(tenantA)
	stamped := func(why string) {
		t.Helper()
		require.Equal(t, sql.NullInt64{Int64: epochOf(t, r.api, "tagged"), Valid: true}, r.runtime().StatusEpoch, why)
	}
	require.False(t, mustClaimAndAbandon(t, r).StatusEpoch.Valid, "a row no evaluation has completed on records no epoch")

	// Every outcome writes a status, and so every outcome stamps the epoch it was computed in.
	require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
	stamped("recorded")
	require.NoError(t, st.raw(`UPDATE intent_runtime SET status_epoch = NULL WHERE intent_id = ?`, r.id))
	require.Equal(t, intent.OutcomeUnchanged, r.run().Outcome)
	stamped("unchanged")
	require.NoError(t, st.raw(`UPDATE intent_runtime SET status_epoch = NULL WHERE intent_id = ?`, r.id))
	fl.set(func(f *fleet) { f.fail[opDigest] = errors.New(canary) })
	require.Equal(t, intent.OutcomeDependencyFailure, r.run().Outcome)
	stamped("dependency failure")
	require.NoError(t, st.raw(`UPDATE intent_runtime SET status_epoch = NULL WHERE intent_id = ?`, r.id))
	fl.set(func(f *fleet) {
		delete(f.fail, opDigest)
		f.lamps = lampsFrom(1, 3, "8")
		f.hook[opPage] = func(context.Context) {
			f.set(func(f *fleet) { f.lamps = append(f.lamps, lampsFrom(900, 1, "40")...); delete(f.hook, opPage) })
		}
	})
	require.Equal(t, intent.OutcomeDiscarded, r.run().Outcome)
	stamped("discarded")

	// The epoch's BLOCKED on a dependency, resting on the epoch's plan.
	fl.set(func(f *fleet) { f.fail[opDigest] = errors.New(canary) })
	require.Equal(t, intent.OutcomeDependencyFailure, r.run().Outcome)
	old := epochOf(t, r.api, "tagged")
	s := served(t, r.api, tenantA, "tagged")
	require.Equal(t, intent.StatusDependencyUnavailable, s.Code)
	require.NotNil(t, s.Plan)

	// The epoch moves (suspend, resume) and nothing has evaluated the new one. The row still says
	// BLOCKED(DEPENDENCY_UNAVAILABLE), which is exactly a status that needs no plan: only the epoch
	// stamp tells it from the new epoch's own.
	_, err := r.api.Suspend(ctx, "tagged", nil, person)
	require.NoError(t, err)
	_, err = r.api.Resume(ctx, "tagged", person)
	require.NoError(t, err)
	row := r.runtime()
	require.Equal(t, []string{string(intent.StateBlocked), intent.StatusDependencyUnavailable}, []string{row.Status, row.StatusCode},
		"premise: the row still holds the old epoch's BLOCKED")
	require.Equal(t, old, row.StatusEpoch.Int64, "premise: stamped with the old epoch")
	require.Greater(t, epochOf(t, r.api, "tagged"), old)
	none(t, r.api, tenantA, "tagged", "a BLOCKED of the epoch before is not this epoch's")

	// The new epoch's own failed first evaluation: the same words, now served, with no plan.
	require.Equal(t, intent.OutcomeDependencyFailure, r.run().Outcome)
	stamped("the new epoch")
	s = served(t, r.api, tenantA, "tagged")
	require.Equal(t, []string{string(intent.StateBlocked), intent.StatusDependencyUnavailable}, []string{string(s.State), s.Code})
	require.Nil(t, s.Plan)

	// A stamp ahead of the intent's epoch is no more current than one behind it.
	require.NoError(t, st.raw(`UPDATE intent_runtime SET status_epoch = ? WHERE intent_id = ?`, epochOf(t, r.api, "tagged")+1, r.id))
	none(t, r.api, tenantA, "tagged", "an epoch the intent is not in")
	require.NoError(t, st.raw(`UPDATE intent_runtime SET status_epoch = ? WHERE intent_id = ?`, epochOf(t, r.api, "tagged"), r.id))
	require.NotNil(t, served(t, r.api, tenantA, "tagged"), "control: restored")
}

// mustClaimAndAbandon claims the intent, completes nothing, and returns the row as that left it.
func mustClaimAndAbandon(t *testing.T, r *rig) IntentRuntime {
	t.Helper()
	r.claim()
	return r.runtime()
}

// A pod of the earlier build writes a status without naming status_epoch: the column keeps
// whatever it held, which for a row that pod created is NULL. NULL is "unknown", and unknown is
// never read as the current epoch, with a plan of the epoch or without one.
func statusNullEpoch(t *testing.T, st storage) {
	fl := newFleet(lampsFrom(1, 3, "40")...)
	r := newRig(t, st, fl, "rolling", spec{group: "g-rolling"})
	now := time.Now().UTC()
	// oldPod is the earlier build's completion: the status columns, and no epoch.
	oldPod := func(state, code, health string) {
		t.Helper()
		require.NoError(t, st.raw(`UPDATE intent_runtime SET status = ?, status_code = ?, health = ?, status_at = ?, claim_until = NULL WHERE intent_id = ?`,
			state, code, health, now, r.id))
	}

	// 1. A row the earlier build created and completed a failed first evaluation on.
	require.NoError(t, st.raw(`INSERT INTO intent_runtime (intent_id, tenant_id) VALUES (?, ?)`, r.id, tenantA))
	oldPod(string(intent.StateBlocked), intent.StatusDependencyUnavailable, string(intent.HealthDependencyUnavailable))
	row := r.runtime()
	require.False(t, row.StatusEpoch.Valid, "premise: a write that does not name the column leaves it NULL")
	require.Equal(t, string(intent.StateBlocked), row.Status, "premise: and the row holds a status")
	none(t, r.api, tenantA, "rolling", "a status of unknown epoch, with no plan")

	// 2. This build evaluates: served. Then the earlier build's pod completes the next evaluation
	// of the SAME epoch without touching the stamp, which is still true of what it wrote.
	require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
	require.Equal(t, intent.StateSatisfied, served(t, r.api, tenantA, "rolling").State)
	oldPod(string(intent.StateBlocked), intent.StatusDependencyUnavailable, string(intent.HealthDependencyUnavailable))
	require.Equal(t, intent.StateBlocked, served(t, r.api, tenantA, "rolling").State, "the same epoch: the stamp still holds")

	// 3. A row with a plan of the CURRENT epoch and no stamp: still unknown. One rule decides
	// which epoch a status belongs to.
	require.NoError(t, st.raw(`UPDATE intent_runtime SET status_epoch = NULL WHERE intent_id = ?`, r.id))
	require.Equal(t, epochOf(t, r.api, "rolling"), r.plans()[0].Epoch, "premise: the last plan is the current epoch's")
	none(t, r.api, tenantA, "rolling", "a status of unknown epoch, plan or no plan")

	// 4. The epoch moves and the earlier build's pod evaluates the new one: the stamp is the old
	// epoch's, so its status is not served until this build evaluates.
	require.NoError(t, st.raw(`UPDATE intent_runtime SET status_epoch = ? WHERE intent_id = ?`, epochOf(t, r.api, "rolling"), r.id))
	require.NotNil(t, served(t, r.api, tenantA, "rolling"), "control: stamped again, served again")
	ctx := tenantCtx(tenantA)
	_, err := r.api.Suspend(ctx, "rolling", nil, person)
	require.NoError(t, err)
	_, err = r.api.Resume(ctx, "rolling", person)
	require.NoError(t, err)
	oldPod(string(intent.StateBlocked), intent.StatusDependencyUnavailable, string(intent.HealthDependencyUnavailable))
	none(t, r.api, tenantA, "rolling", "the earlier build's status of the new epoch carries the old stamp")
	require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
	require.Equal(t, intent.StateSatisfied, served(t, r.api, tenantA, "rolling").State, "this build evaluates: served")
}

func statusPlanless(t *testing.T, st storage) {
	// A discarded first evaluation of a qualified owner concludes nothing: no status.
	fl := newFleet(lampsFrom(1, 3, "8")...)
	r := newRig(t, st, fl, "planless", spec{group: "g-planless"})
	moving := func(f *fleet) {
		f.hook[opPage] = func(context.Context) {
			f.set(func(f *fleet) {
				f.lamps = append(f.lamps, lampsFrom(900+int64(len(f.lamps)), 1, "40")...)
				delete(f.hook, opPage)
			})
		}
	}
	fl.set(moving)
	require.Equal(t, intent.OutcomeDiscarded, r.run().Outcome)
	require.Empty(t, r.plans())
	require.Equal(t, "", r.runtime().Status, "premise: the evaluation concluded no status")
	require.True(t, r.runtime().StatusEpoch.Valid, "premise: and stamped the epoch all the same")
	none(t, r.api, tenantA, "planless", "nothing was concluded")

	// The same discard for an owner who does not qualify: that is known without a plan, and served.
	fl.set(func(f *fleet) { f.qualifies = ptr(false); moving(f) })
	require.Equal(t, intent.OutcomeDiscarded, r.run().Outcome)
	require.Empty(t, r.plans())
	s := served(t, r.api, tenantA, "planless")
	require.Equal(t, []string{string(intent.StateBlocked), intent.StatusOwnerNotQualified}, []string{string(s.State), s.Code})
	require.Nil(t, s.Plan)
	require.Equal(t, ptr(false), s.OwnerQualifies)

	// Planted: a state or a code that speaks of a target somebody read, with no plan that read it,
	// is a contradiction and is not served. A stretched interval kept from elsewhere is not either.
	for _, bad := range [][2]string{
		{string(intent.StateSatisfied), ""}, {string(intent.StateConverging), ""},
		{string(intent.StatePartial), intent.StatusKeyUndeclared},
		{string(intent.StateBlocked), intent.StatusCeilingExceeded},
		{string(intent.StateBlocked), intent.StatusTargetRejectedPrefix + TargetGroupNotFound},
		{string(intent.StateBlocked), intent.StatusKeyUndeclared}, {string(intent.StateBlocked), ""},
	} {
		require.NoError(t, st.raw(`UPDATE intent_runtime SET status = ?, status_code = ? WHERE intent_id = ?`, bad[0], bad[1], r.id))
		none(t, r.api, tenantA, "planless", bad[0]+" "+bad[1]+" with no plan")
	}
	for _, code := range []string{intent.StatusDependencyUnavailable, intent.StatusObservationUnstable, intent.StatusNotActivated,
		intent.StatusOwnerNotQualified, intent.StatusOwnerStandingUnknown} {
		require.NoError(t, st.raw(`UPDATE intent_runtime SET status = 'BLOCKED', status_code = ?, effective_interval_seconds = 150 WHERE intent_id = ?`, code, r.id))
		s := served(t, r.api, tenantA, "planless")
		require.Equal(t, code, s.Code)
		require.Nil(t, s.Plan)
		require.Nil(t, s.EffectiveIntervalSeconds, "no completed evaluation of the epoch set a stretch")
	}
}
