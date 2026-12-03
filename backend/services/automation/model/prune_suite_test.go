// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

// The prune suite: what the prune pass deletes from intent_plans and, above all, what it never
// does. It runs on SQLite here and, through runStorageSuite, against PostgreSQL as the area's
// runtime role, where the deletes meet the real grants and the real database clock.
//
// Plan rows are planted as the table's owner (st.raw), with the ages and the last_plan_id a test
// needs: no evaluation can be made to record a plan ninety days ago. Every "nothing was deleted"
// is paired with a control in which the same call deletes something, so the kept row is kept by
// the rule and not by a pass that does nothing.

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/stretchr/testify/require"
)

func runPruneSuite(t *testing.T, open storageOpener) {
	t.Run("prune: the build's limits", pruneLimitsOfTheBuild)
	t.Run("prune: by age, keeping the newest and the plan the status rests on", func(t *testing.T) { pruneByAge(t, open(t)) })
	t.Run("prune: by count, keeping the plan the status rests on", func(t *testing.T) { pruneByCount(t, open(t)) })
	t.Run("prune: one statement deletes at most a batch", func(t *testing.T) { pruneBatchBound(t, open(t)) })
	t.Run("prune: only the tenant's own intent", func(t *testing.T) { pruneTenantScope(t, open(t)) })
	t.Run("prune: the pass finds exactly what has something to prune", func(t *testing.T) { prunePass(t, open(t)) })
	t.Run("prune: an evaluated intent keeps its status", func(t *testing.T) { pruneKeepsStatus(t, open(t)) })
}

func pruneLimitsOfTheBuild(t *testing.T) {
	require.Equal(t, 90*24*time.Hour, PlanRetention)
	require.Equal(t, 5000, MaxPlansPerIntent)
	require.Equal(t, 1000, PruneBatchSize)
	require.Equal(t, PruneLimits{Retention: PlanRetention, Keep: MaxPlansPerIntent, Batch: PruneBatchSize}, PruneLimits{}.withDefaults())
	// A caller may ask for a smaller batch, never a larger one.
	require.Equal(t, 10, PruneLimits{Batch: 10}.withDefaults().Batch)
	require.Equal(t, PruneBatchSize, PruneLimits{Batch: PruneBatchSize + 1}.withDefaults().Batch)
	require.Equal(t, PruneBatchSize, PruneLimits{Batch: 1 << 30}.withDefaults().Batch)
}

const day = 24 * time.Hour

// plantPlans inserts one plan row per age (how long ago it was evaluated) for the intent, oldest
// id first in the order given, and returns their ids.
func plantPlans(t *testing.T, st storage, api *Api, tenant string, intentID int64, ages ...time.Duration) []int64 {
	t.Helper()
	before := len(plansOf(t, api, tenant, intentID))
	now := time.Now().UTC()
	const perStatement = 100
	for from := 0; from < len(ages); from += perStatement {
		chunk := ages[from:min(from+perStatement, len(ages))]
		args := make([]any, 0, 4*len(chunk))
		for i, age := range chunk {
			// claim_gen is unique per intent; planted rows count down from a range no evaluation reaches.
			args = append(args, tenant, intentID, int64(1_000_000+before+from+i), now.Add(-age))
		}
		stmt := `INSERT INTO intent_plans (tenant_id, intent_id, version, epoch, claim_gen, mode, evaluated_at,
 inputs_digest, observation_digest, compiler_build, counts) VALUES ` +
			strings.TrimSuffix(strings.Repeat(`(?, ?, 1, 1, ?, 'SHADOW', ?, 'd', 'o', 'b', '{}'),`, len(chunk)), ",")
		require.NoError(t, st.raw(stmt, args...))
	}
	all := plansOf(t, api, tenant, intentID)
	require.Len(t, all, before+len(ages))
	ids := make([]int64, 0, len(ages))
	for _, p := range all[before:] {
		ids = append(ids, int64(p.ID))
	}
	require.NoError(t, schedulePrune(api.RDB.DB(tenantCtx(tenant)), tenant, intentID, now))
	return ids
}

// restsOn makes the intent's runtime row name planID as its last plan, creating the row if needed.
func restsOn(t *testing.T, st storage, api *Api, tenant string, intentID, planID int64) {
	t.Helper()
	if !hasRuntime(t, api, tenant, intentID) {
		require.NoError(t, st.raw(`INSERT INTO intent_runtime (intent_id, tenant_id) VALUES (?, ?)`, intentID, tenant))
	}
	require.NoError(t, st.raw(`UPDATE intent_runtime SET last_plan_id = ? WHERE intent_id = ?`, planID, intentID))
}

func planIDs(t *testing.T, api *Api, tenant string, intentID int64) []int64 {
	t.Helper()
	var ids []int64
	for _, p := range plansOf(t, api, tenant, intentID) {
		ids = append(ids, int64(p.ID))
	}
	return ids
}

// pruneOnce is one PruneIntentPlans call that must not fail.
func pruneOnce(t *testing.T, api *Api, tenant string, intentID int64, limits PruneLimits) (int64, bool) {
	t.Helper()
	deleted, more, err := api.PruneIntentPlans(context.Background(), tenant, intentID, limits)
	require.NoError(t, err)
	return deleted, more
}

func pruneCandidates(t *testing.T, api *Api, _ PruneLimits) []TickCandidate {
	t.Helper()
	var cs []TickCandidate
	require.NoError(t, api.RDB.Database.Raw(`SELECT tenant_id, intent_id FROM intent_prune_queue
		WHERE due_at <= ? ORDER BY tenant_id, intent_id`, time.Now().UTC()).Scan(&cs).Error)
	return cs
}

func pruneByAge(t *testing.T, st storage) {
	api := st.api(newStoreSeam())

	// The ordinary case: the status rests on the newest plan. Everything past 90 days goes.
	a := plant(t, st, api, tenantA, "aged", intent.LifecycleShadow)
	ids := plantPlans(t, st, api, tenantA, a, 100*day, 95*day, 91*day, 89*day, time.Minute)
	restsOn(t, st, api, tenantA, a, ids[4])
	deleted, more := pruneOnce(t, api, tenantA, a, PruneLimits{})
	require.Equal(t, int64(3), deleted)
	require.False(t, more)
	require.Equal(t, ids[3:], planIDs(t, api, tenantA, a), "89 days and newer are kept")
	deleted, _ = pruneOnce(t, api, tenantA, a, PruneLimits{})
	require.Zero(t, deleted, "a second prune finds nothing")

	// 🔴 A QUIET INTENT: its only plan is 91 days old, because nothing has moved since. It is the
	// plan the status rests on and it is never deleted. It is no candidate either.
	q := plant(t, st, api, tenantA, "quiet", intent.LifecycleShadow)
	only := plantPlans(t, st, api, tenantA, q, 91*day)
	restsOn(t, st, api, tenantA, q, only[0])
	deleted, more = pruneOnce(t, api, tenantA, q, PruneLimits{})
	require.Zero(t, deleted)
	require.False(t, more)
	require.Equal(t, only, planIDs(t, api, tenantA, q))
	require.Empty(t, pruneCandidates(t, api, PruneLimits{}), "an intent with nothing to prune is not a candidate")

	// 🔴 THE PLAN THE STATUS RESTS ON IS NOT THE NEWEST (planted: an evaluation always names the
	// plan it just recorded). It is the oldest row there is, past retention, and it stays; the old
	// row between it and the newest is the control that the same call does delete.
	l := plant(t, st, api, tenantA, "last", intent.LifecycleShadow)
	ids = plantPlans(t, st, api, tenantA, l, 200*day, 150*day, 100*day, time.Minute)
	restsOn(t, st, api, tenantA, l, ids[0])
	require.Equal(t, []TickCandidate{{TenantID: tenantA, IntentID: l}}, pruneCandidates(t, api, PruneLimits{}))
	deleted, _ = pruneOnce(t, api, tenantA, l, PruneLimits{})
	require.Equal(t, int64(2), deleted, "control: the rows between are deleted")
	require.Equal(t, []int64{ids[0], ids[3]}, planIDs(t, api, tenantA, l), "the plan at last_plan_id and the newest are kept")

	// The newest is kept even when every plan is past retention and the runtime row names another.
	n := plant(t, st, api, tenantA, "allold", intent.LifecycleShadow)
	ids = plantPlans(t, st, api, tenantA, n, 300*day, 200*day, 100*day)
	restsOn(t, st, api, tenantA, n, ids[0])
	deleted, _ = pruneOnce(t, api, tenantA, n, PruneLimits{})
	require.Equal(t, int64(1), deleted)
	require.Equal(t, []int64{ids[0], ids[2]}, planIDs(t, api, tenantA, n))

	// No runtime row at all (planted: a plan is recorded beside one): the newest is still kept.
	o := plant(t, st, api, tenantA, "orphan", intent.LifecycleShadow)
	ids = plantPlans(t, st, api, tenantA, o, 300*day, 200*day)
	require.False(t, hasRuntime(t, api, tenantA, o))
	deleted, _ = pruneOnce(t, api, tenantA, o, PruneLimits{})
	require.Equal(t, int64(1), deleted)
	require.Equal(t, ids[1:], planIDs(t, api, tenantA, o))

	// An intent with no plan is nothing to prune.
	e := plant(t, st, api, tenantA, "empty", intent.LifecycleShadow)
	deleted, more = pruneOnce(t, api, tenantA, e, PruneLimits{})
	require.Zero(t, deleted)
	require.False(t, more)
}

func ages(n int, age time.Duration) []time.Duration {
	out := make([]time.Duration, n)
	for i := range out {
		out[i] = age
	}
	return out
}

func pruneByCount(t *testing.T, st storage) {
	api := st.api(newStoreSeam())
	keep4 := PruneLimits{Keep: 4}

	// Ten fresh plans, the status on the newest: the newest four stay.
	a := plant(t, st, api, tenantA, "counted", intent.LifecycleShadow)
	ids := plantPlans(t, st, api, tenantA, a, ages(10, time.Minute)...)
	restsOn(t, st, api, tenantA, a, ids[9])
	require.Zero(t, first(pruneOnce(t, api, tenantA, a, PruneLimits{Keep: 10})), "exactly the count is not beyond it")
	require.Empty(t, pruneCandidates(t, api, PruneLimits{Keep: 10}))
	deleted, more := pruneOnce(t, api, tenantA, a, keep4)
	require.Equal(t, int64(6), deleted)
	require.False(t, more)
	require.Equal(t, ids[6:], planIDs(t, api, tenantA, a))
	require.Empty(t, pruneCandidates(t, api, keep4))

	// 🔴 The plan the status rests on is far beyond the count, and stays: the newest four and it.
	b := plant(t, st, api, tenantA, "counted-last", intent.LifecycleShadow)
	ids = plantPlans(t, st, api, tenantA, b, ages(10, time.Minute)...)
	restsOn(t, st, api, tenantA, b, ids[1])
	deleted, _ = pruneOnce(t, api, tenantA, b, keep4)
	require.Equal(t, int64(5), deleted, "control: the others beyond the count are deleted")
	require.Equal(t, append([]int64{ids[1]}, ids[6:]...), planIDs(t, api, tenantA, b))

	// Count and age together: within the count but past retention goes too.
	c := plant(t, st, api, tenantA, "both", intent.LifecycleShadow)
	ids = plantPlans(t, st, api, tenantA, c, 100*day, time.Minute, 95*day, time.Minute, time.Minute)
	restsOn(t, st, api, tenantA, c, ids[4])
	deleted, _ = pruneOnce(t, api, tenantA, c, keep4)
	require.Equal(t, int64(2), deleted)
	require.Equal(t, []int64{ids[1], ids[3], ids[4]}, planIDs(t, api, tenantA, c))
}

func first(n int64, _ bool) int64 { return n }

func pruneBatchBound(t *testing.T, st storage) {
	api := st.api(newStoreSeam())

	// The build's own batch: 1,205 rows past retention, the status on the oldest. 1,203 may go
	// (not the newest, not the plan the status rests on), and one statement takes 1,000 of them.
	a := plant(t, st, api, tenantA, "deep", intent.LifecycleShadow)
	ids := plantPlans(t, st, api, tenantA, a, ages(1205, 100*day)...)
	restsOn(t, st, api, tenantA, a, ids[0])
	deleted, more := pruneOnce(t, api, tenantA, a, PruneLimits{})
	require.Equal(t, int64(PruneBatchSize), deleted, "one call deletes exactly a batch")
	require.True(t, more)
	require.Len(t, planIDs(t, api, tenantA, a), 205)
	// A caller asking for more than a batch gets a batch.
	deleted, more = pruneOnce(t, api, tenantA, a, PruneLimits{Batch: 100_000})
	require.Equal(t, int64(203), deleted)
	require.False(t, more)
	require.Equal(t, []int64{ids[0], ids[1204]}, planIDs(t, api, tenantA, a))

	// A smaller batch deletes oldest first, and says when more remain and when none do.
	b := plant(t, st, api, tenantA, "shallow", intent.LifecycleShadow)
	ids = plantPlans(t, st, api, tenantA, b, ages(8, 100*day)...)
	restsOn(t, st, api, tenantA, b, ids[7])
	three := PruneLimits{Batch: 3}
	deleted, more = pruneOnce(t, api, tenantA, b, three)
	require.Equal(t, []any{int64(3), true}, []any{deleted, more})
	require.Equal(t, ids[3:], planIDs(t, api, tenantA, b), "oldest first")
	deleted, more = pruneOnce(t, api, tenantA, b, three)
	require.Equal(t, []any{int64(3), true}, []any{deleted, more})
	deleted, more = pruneOnce(t, api, tenantA, b, three)
	require.Equal(t, []any{int64(1), false}, []any{deleted, more})
	require.Equal(t, ids[7:], planIDs(t, api, tenantA, b))

	// Exactly a batch remaining is not "more".
	c := plant(t, st, api, tenantA, "exact", intent.LifecycleShadow)
	ids = plantPlans(t, st, api, tenantA, c, ages(4, 100*day)...)
	restsOn(t, st, api, tenantA, c, ids[3])
	deleted, more = pruneOnce(t, api, tenantA, c, three)
	require.Equal(t, []any{int64(3), false}, []any{deleted, more})
}

func pruneTenantScope(t *testing.T, st storage) {
	api := st.api(newStoreSeam())
	a := plant(t, st, api, tenantA, "mine", intent.LifecycleShadow)
	b := plant(t, st, api, tenantB, "theirs", intent.LifecycleShadow)
	idsA := plantPlans(t, st, api, tenantA, a, 100*day, 95*day, time.Minute)
	idsB := plantPlans(t, st, api, tenantB, b, 100*day, 95*day, time.Minute)
	restsOn(t, st, api, tenantA, a, idsA[2])
	restsOn(t, st, api, tenantB, b, idsB[2])

	// Asked as another tenant, an intent's plans are not that tenant's to prune.
	require.Zero(t, first(pruneOnce(t, api, tenantB, a, PruneLimits{})))
	require.Equal(t, idsA, planIDs(t, api, tenantA, a))
	_, _, err := api.PruneIntentPlans(context.Background(), "", a, PruneLimits{})
	require.Error(t, err, "no tenant is refused")

	// Pruning one tenant's intent touches no other tenant's rows.
	require.Equal(t, int64(2), first(pruneOnce(t, api, tenantA, a, PruneLimits{})))
	require.Equal(t, idsA[2:], planIDs(t, api, tenantA, a))
	require.Equal(t, idsB, planIDs(t, api, tenantB, b))

	// A runtime row filed under another tenant protects nothing of this one's, and is not read:
	// the newest is still kept, by the rule that needs no runtime row.
	require.NoError(t, st.raw(`UPDATE intent_runtime SET tenant_id = ?, last_plan_id = ? WHERE intent_id = ?`, tenantA, idsB[0], b))
	require.Equal(t, int64(2), first(pruneOnce(t, api, tenantB, b, PruneLimits{})))
	require.Equal(t, idsB[2:], planIDs(t, api, tenantB, b))
}

func prunePass(t *testing.T, st storage) {
	api := st.api(newStoreSeam())
	three := PruneLimits{Batch: 3}
	quiet := plant(t, st, api, tenantA, "p-quiet", intent.LifecycleShadow)
	deep := plant(t, st, api, tenantA, "p-deep", intent.LifecycleShadow)
	other := plant(t, st, api, tenantB, "p-other", intent.LifecycleShadow)
	fresh := plant(t, st, api, tenantB, "p-fresh", intent.LifecycleShadow)

	q := plantPlans(t, st, api, tenantA, quiet, 91*day)
	restsOn(t, st, api, tenantA, quiet, q[0])
	// 3 batches of 3 and then some: more than one pass may spend on one intent.
	d := plantPlans(t, st, api, tenantA, deep, ages(3*MaxPruneBatchesPerIntent+4, 100*day)...)
	restsOn(t, st, api, tenantA, deep, d[len(d)-1])
	o := plantPlans(t, st, api, tenantB, other, 100*day, 95*day, time.Minute)
	restsOn(t, st, api, tenantB, other, o[0])
	f := plantPlans(t, st, api, tenantB, fresh, ages(5, time.Hour)...)
	restsOn(t, st, api, tenantB, fresh, f[4])

	// New evidence enqueues a maintenance check. A check with no work schedules its first expiry.
	require.Equal(t, []TickCandidate{{TenantID: tenantA, IntentID: quiet}, {TenantID: tenantA, IntentID: deep},
		{TenantID: tenantB, IntentID: other}, {TenantID: tenantB, IntentID: fresh}},
		pruneCandidates(t, api, three))

	var reported int64
	p := &Pruner{API: api, Limits: three, Report: func(n int64) { reported += n }}
	require.NoError(t, p.Pass(context.Background()))
	// One pass spends at most MaxPruneBatchesPerIntent batches on one intent.
	require.Equal(t, int64(3*MaxPruneBatchesPerIntent+1), reported, "15 of the deep intent's and the other tenant's 1")
	require.Len(t, planIDs(t, api, tenantA, deep), 4)
	require.Equal(t, []int64{o[0], o[2]}, planIDs(t, api, tenantB, other), "the plan the status rests on, and the newest")
	require.Equal(t, q, planIDs(t, api, tenantA, quiet))
	require.Equal(t, f, planIDs(t, api, tenantB, fresh))
	require.Equal(t, []TickCandidate{{TenantID: tenantA, IntentID: deep}}, pruneCandidates(t, api, three), "the backlog stays a candidate")

	// The next pass finishes the backlog; the one after finds nothing and deletes nothing.
	require.NoError(t, p.Pass(context.Background()))
	require.Equal(t, int64(3*MaxPruneBatchesPerIntent+4), reported)
	require.Equal(t, d[len(d)-1:], planIDs(t, api, tenantA, deep))
	require.Empty(t, pruneCandidates(t, api, three))
	require.NoError(t, p.Pass(context.Background()))
	require.Equal(t, int64(3*MaxPruneBatchesPerIntent+4), reported)

	// A cancelled pass deletes nothing.
	plantPlans(t, st, api, tenantA, deep, ages(2, 100*day)...)
	restsOn(t, st, api, tenantA, deep, d[len(d)-1])
	require.Len(t, pruneCandidates(t, api, three), 1)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.Error(t, p.Pass(ctx))
	require.Len(t, planIDs(t, api, tenantA, deep), 3)
}

func TestPruneCandidatesAreReservedAcrossReplicas(t *testing.T) {
	st := sqliteStorage(t)
	api := st.api(newStoreSeam())
	a := plant(t, st, api, tenantA, "prune-first", intent.LifecycleShadow)
	b := plant(t, st, api, tenantB, "prune-second", intent.LifecycleShadow)
	plantPlans(t, st, api, tenantA, a, 100*day, time.Minute)
	plantPlans(t, st, api, tenantB, b, 100*day, time.Minute)
	first, err := api.intentPruneCandidates(t.Context(), 1)
	require.NoError(t, err)
	require.Equal(t, []TickCandidate{{TenantID: tenantA, IntentID: a}}, first)
	second, err := st.api(newStoreSeam()).intentPruneCandidates(t.Context(), 1)
	require.NoError(t, err)
	require.Equal(t, []TickCandidate{{TenantID: tenantB, IntentID: b}}, second)
	none, err := api.intentPruneCandidates(t.Context(), 1)
	require.NoError(t, err)
	require.Empty(t, none)
}

// The end the rule exists for: an intent that was evaluated, went quiet, and was pruned still has
// its status, and its next evaluation still finds the plan it compares with.
func pruneKeepsStatus(t *testing.T, st storage) {
	fl := newFleet(lampsFrom(1, 3, "40")...)
	r := newRig(t, st, fl, "kept", spec{group: "g-kept"})
	require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
	fl.set(func(f *fleet) { f.lamps = lampsFrom(1, 3, "8") })
	require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
	plans := r.plans()
	require.Len(t, plans, 2)
	last := int64(plans[1].ID)
	require.Equal(t, sql.NullInt64{Int64: last, Valid: true}, r.runtime().LastPlanId)

	// Both plans age past retention: the intent has been quiet for a hundred days.
	require.NoError(t, st.raw(`UPDATE intent_plans SET evaluated_at = ? WHERE intent_id = ?`, time.Now().UTC().Add(-100*day), r.id))
	p := &Pruner{API: r.api}
	require.NoError(t, p.Pass(context.Background()))
	require.Equal(t, []int64{last}, planIDs(t, r.api, tenantA, r.id), "control: the older plan was pruned")

	s := served(t, r.api, tenantA, "kept")
	require.Equal(t, intent.StateConverging, s.State)
	require.NotNil(t, s.Plan)
	require.Equal(t, &intent.Counts{Drifted: 3}, s.Plan.Counts)
	calls := fl.count(opPage)
	require.Equal(t, intent.OutcomeUnchanged, r.run().Outcome, "the next evaluation compares with the kept plan")
	require.Equal(t, calls, fl.count(opPage), fmt.Sprintf("and walks nothing (%d pages before)", calls))
	require.NoError(t, p.Pass(context.Background()))
	require.Equal(t, []int64{last}, planIDs(t, r.api, tenantA, r.id))
}
