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
	"encoding/json"
	"errors"
	"testing"

	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/stretchr/testify/require"
)

func runStatusSuite(t *testing.T, open storageOpener) {
	t.Run("status: none before the first plan, never a default", func(t *testing.T) { statusNoneBeforeFirstPlan(t, open(t)) })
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

	// The first evaluation fails before it records anything: the runtime row now holds BLOCKED,
	// and there is still no plan of this epoch for it to rest on.
	fl.set(func(f *fleet) { f.fail[opDigest] = errors.New(canary) })
	ev, err := r.ev.Evaluate(context.Background(), c)
	require.NoError(t, err)
	require.Equal(t, intent.OutcomeDependencyFailure, ev.Outcome)
	require.Equal(t, string(intent.StateBlocked), r.runtime().Status, "premise: the row holds a status")
	require.Empty(t, r.plans(), "premise: and no plan")
	none(t, api, tenantA, "fresh", "a status with no plan of the epoch is not served")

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
	require.Equal(t, intent.OutcomeUnchanged, r.run().Outcome)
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

	// The new epoch's first evaluation cannot reach device-management: the row now says BLOCKED,
	// and the only plan is still the old epoch's.
	fl.set(func(f *fleet) { f.fail[opDigest] = errors.New(canary) })
	require.Equal(t, intent.OutcomeDependencyFailure, r.run().Outcome)
	require.Equal(t, string(intent.StateBlocked), r.runtime().Status)
	require.Equal(t, int64(first.ID), r.runtime().LastPlanId.Int64)
	none(t, r.api, tenantA, "epochs", "no plan of this epoch yet")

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
