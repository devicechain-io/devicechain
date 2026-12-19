// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

// The claim machinery's suite. It runs on SQLite here and, through runStorageSuite, against
// PostgreSQL as the area's runtime role, so the same assertions cover the real grants, the real
// share lock and the database clock. Tests cannot move the database clock, so a test that needs
// time to pass REWRITES next_due_at and claim_until as the table's owner (st.raw), exactly as the
// plan says; no test sleeps for the clock.

import (
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/partialupdatetest"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func runTickSuite(t *testing.T, open storageOpener) {
	t.Run("tick: a lifecycle write makes an old runtime immediately due", func(t *testing.T) {
		st := open(t)
		api := st.api(newStoreSeam())
		ctx := tenantCtx(tenantA)
		in := mustPublish(t, api, tenantA, create(t, api, tenantA, "new-epoch-due", spec{}))
		id := int64(in.ID)
		claim := mustAcquire(t, api, tenantA, id)
		_, err := api.CompleteEvaluation(ctx, claim, recorded(1))
		require.NoError(t, err)
		require.NoError(t, st.raw(`UPDATE intent_runtime SET next_due_at = ? WHERE intent_id = ?`, time.Now().UTC().Add(time.Hour), id))
		require.Empty(t, candidateIDs(t, api, 20))
		// The v1.11 writer changes the intent row without touching runtime.
		require.NoError(t, st.raw(`UPDATE intents SET epoch = epoch + 1 WHERE id = ?`, id))
		require.Equal(t, []TickCandidate{{TenantID: tenantA, IntentID: id}}, candidateIDs(t, api, 20))
		newClaim := mustAcquire(t, api, tenantA, id)
		require.Equal(t, claim.Epoch+1, newClaim.Epoch)
		require.Empty(t, candidateIDs(t, api, 20), "the new epoch's live claim suppresses discovery")
	})
	t.Run("tick: candidates are the reconciled lifecycles that are due and unclaimed", func(t *testing.T) { tickCandidates(t, open(t)) })
	t.Run("tick: candidates are ranked per tenant", func(t *testing.T) { tickFairness(t, open(t)) })
	t.Run("tick: acquire takes a due claim once and never a live one", func(t *testing.T) { tickAcquire(t, open(t)) })
	t.Run("tick: acquire parks an intent whose lifecycle is not reconciled", func(t *testing.T) { tickPark(t, open(t)) })
	t.Run("tick: renew extends a held claim only", func(t *testing.T) { tickRenew(t, open(t)) })
	t.Run("tick: a taken-over worker writes nothing", func(t *testing.T) { tickTakeover(t, open(t)) })
	t.Run("tick: complete writes what each outcome owns", func(t *testing.T) { tickOutcomes(t, open(t)) })
	t.Run("tick: a completion consumes the claim and a replay moves nothing", func(t *testing.T) { tickReplay(t, open(t)) })
	t.Run("tick: A then B then A records three plans", func(t *testing.T) { tickABA(t, open(t)) })
	t.Run("tick: a moved epoch or lifecycle writes no plan", func(t *testing.T) { tickEpochMoved(t, open(t)) })
	t.Run("tick: a rollback before commit leaves nothing", func(t *testing.T) { tickCrashBeforeCommit(t, open(t)) })
	t.Run("tick: a fenced tenant is refused", func(t *testing.T) { tickFenced(t, open(t)) })
	t.Run("tick: another tenant's intent is not found", func(t *testing.T) { tickIsolation(t, open(t)) })
}

func TestFullReconcilerSkipsCandidateDiscovery(t *testing.T) {
	r, err := NewReconciler(nil, nil, func() bool { return true })
	require.NoError(t, err)
	for range ReconcileWorkers {
		r.slots <- struct{}{}
	}
	require.NoError(t, r.Pass(t.Context()))
}

func TestOnlyBoundedPrefixesEnterDueCandidateRanking(t *testing.T) {
	require.Equal(t, 2, strings.Count(dueSampleSQL, "LIMIT ?"),
		"both due indexes are capped before their results are merged and ranked")
}

const insertPlanned = `INSERT INTO intents (created_at, updated_at, tenant_id, token, name, owner, lifecycle, epoch)
 VALUES (?, ?, ?, ?, 'n', 'u', ?, 1)`

// plant writes an intent directly in lifecycle l and returns its id: the claim machinery reads an
// intent's id, epoch and lifecycle and nothing of its spec, so volume does not need the Api.
func plant(t *testing.T, st storage, api *Api, tenant, token string, l intent.Lifecycle) int64 {
	t.Helper()
	now := time.Now().UTC()
	require.NoError(t, st.raw(insertPlanned, now, now, tenant, token, string(l)))
	return int64(reread(t, api, tenant, token).ID)
}

func runtimeOf(t *testing.T, api *Api, tenant string, id int64) IntentRuntime {
	t.Helper()
	var rows []IntentRuntime
	require.NoError(t, api.RDB.DB(tenantCtx(tenant)).Where("intent_id = ?", id).Find(&rows).Error)
	require.Len(t, rows, 1, "the intent has exactly one runtime row")
	return rows[0]
}

func hasRuntime(t *testing.T, api *Api, tenant string, id int64) bool {
	t.Helper()
	var n int64
	require.NoError(t, api.RDB.DB(tenantCtx(tenant)).Model(&IntentRuntime{}).Where("intent_id = ?", id).Count(&n).Error)
	return n == 1
}

func plansOf(t *testing.T, api *Api, tenant string, id int64) []IntentPlan {
	t.Helper()
	var rows []IntentPlan
	require.NoError(t, api.RDB.DB(tenantCtx(tenant)).Where("intent_id = ?", id).Order("id").Find(&rows).Error)
	return rows
}

func eventsByID(t *testing.T, api *Api, tenant string, id int64) []IntentEvent {
	t.Helper()
	var rows []IntentEvent
	db := api.RDB.DB(tenantCtx(tenant))
	require.NoError(t, db.Where("intent_id = ?", id).Order("id").Find(&rows).Error)
	var evaluations []IntentEvent
	require.NoError(t, db.Raw(`SELECT * FROM intent_evaluation_events WHERE tenant_id = ? AND intent_id = ? ORDER BY id`,
		tenant, id).Scan(&evaluations).Error)
	rows = append(rows, evaluations...)
	// At can tie across the two tables. Within a timestamp, each lifecycle transition
	// precedes its own evaluations but follows every evaluation of the preceding epoch;
	// within an epoch, claim generation then the stable table/ID order decide.
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if !a.At.Equal(b.At) {
			return a.At.Before(b.At)
		}
		if a.Epoch.Int64 != b.Epoch.Int64 {
			return a.Epoch.Int64 < b.Epoch.Int64
		}
		return a.ClaimGen.Int64 < b.ClaimGen.Int64
	})
	return rows
}

// due makes the runtime row due now and its claim expired, as the owner.
func due(t *testing.T, st storage, id int64) {
	t.Helper()
	past := time.Now().UTC().Add(-time.Minute)
	require.NoError(t, st.raw(`UPDATE intent_runtime SET next_due_at = ?, claim_until = NULL WHERE intent_id = ?`, past, id))
}

func digest(n int) string { return fmt.Sprintf("sha256:%064d", n) }

func recorded(n int) Completion {
	return Completion{
		Outcome: intent.OutcomeRecorded, MinIntervalSeconds: 60, Wall: time.Second, InputsDigest: digest(n),
		Plan:   &IntentPlan{ObservationDigest: digest(n), Counts: "{}", TargetCount: 3},
		Status: string(intent.StateSatisfied),
	}
}

func outcome(o intent.Outcome) Completion {
	return Completion{Outcome: o, MinIntervalSeconds: 60, Wall: time.Second, Status: string(intent.StateBlocked)}
}

func mustAcquire(t *testing.T, api *Api, tenant string, id int64) *Claim {
	t.Helper()
	c, out, err := api.AcquireIntent(tenantCtx(tenant), tenant, id, "pass-1")
	require.NoError(t, err)
	require.Equal(t, AcquireClaimed, out)
	return c
}

func candidateIDs(t *testing.T, api *Api, limit int) []TickCandidate {
	t.Helper()
	cs, err := api.intentTickCandidates(tenantCtx(tenantA), limit)
	require.NoError(t, err)
	return cs
}

func TestIndexedTickCandidatesFilterLifecycles(t *testing.T) {
	db := partialupdatetest.NewSQLiteDB(t)
	// Run the indexed path's actual SQL, adapting only the due-time expression for SQLite.
	require.NoError(t, db.Callback().Row().Before("gorm:row").Register("test:sqlite_due_time", func(tx *gorm.DB) {
		query := strings.NewReplacer("GREATEST(", "max(", "TIMESTAMPTZ '", "'").Replace(tx.Statement.SQL.String())
		tx.Statement.SQL.Reset()
		tx.Statement.SQL.WriteString(query)
	}))
	require.NoError(t, db.Exec(`CREATE TABLE intents (
		id INTEGER PRIMARY KEY, tenant_id TEXT, lifecycle TEXT, deleted_at TEXT, epoch_due_at TEXT)`).Error)
	require.NoError(t, db.Exec(`CREATE TABLE intent_runtime (
		intent_id INTEGER PRIMARY KEY, tenant_id TEXT, claim_epoch INTEGER, next_due_at TEXT, claim_until TEXT)`).Error)
	require.NoError(t, db.Exec(`INSERT INTO intents VALUES
		(1, 'acme', 'SHADOW', NULL, NULL),
		(2, 'acme', 'SHADOW', NULL, '2002-01-01'),
		(3, 'acme', 'SHADOW', '2001-01-01', '2001-01-01')`).Error)
	// Stale work fills each queue's sampled prefix if eligibility is checked after sampling.
	const sampleSize = 4 * MaxCandidatesPerPass
	require.NoError(t, db.Exec(`WITH RECURSIVE stale(id) AS (
		SELECT 4 UNION ALL SELECT id + 1 FROM stale WHERE id < ?
	) INSERT INTO intents SELECT id, 'acme', 'SUSPENDED', NULL, '2001-01-01' FROM stale`, sampleSize+3).Error)
	require.NoError(t, db.Exec(`INSERT INTO intent_runtime
		SELECT id, tenant_id, NULL, '2001-01-01', NULL FROM intents WHERE id >= 3
		UNION ALL SELECT 1, 'acme', NULL, '2002-01-01', NULL`).Error)

	api := &Api{}
	got, err := api.indexedTickCandidates(db, 2, nil)
	require.NoError(t, err)
	require.Equal(t, []TickCandidate{{TenantID: tenantA, IntentID: 1}, {TenantID: tenantA, IntentID: 2}}, got)
}

func tickCandidates(t *testing.T, st storage) {
	api := st.api(newStoreSeam())
	shadow := plant(t, st, api, tenantA, "c-shadow", intent.LifecycleShadow)
	for _, l := range []intent.Lifecycle{intent.LifecycleDraft, intent.LifecycleSuspended, intent.LifecycleRetired} {
		plant(t, st, api, tenantA, "c-"+string(l), l)
	}
	// A SHADOW intent with no runtime row is a candidate; no other lifecycle is, however due.
	require.Equal(t, []TickCandidate{{TenantID: tenantA, IntentID: shadow}}, candidateIDs(t, api, 20))
	other := reread(t, api, tenantA, "c-SUSPENDED")
	require.NoError(t, st.raw(`INSERT INTO intent_runtime (intent_id, tenant_id, next_due_at) VALUES (?, ?, ?)`,
		int64(other.ID), tenantA, time.Now().UTC().Add(-time.Hour)))
	require.Equal(t, []TickCandidate{{TenantID: tenantA, IntentID: shadow}}, candidateIDs(t, api, 20),
		"a due row does not make a suspended intent a candidate")

	// A live claim hides it, a future due time hides it, an expired claim or a past due time shows it.
	claim := mustAcquire(t, api, tenantA, shadow)
	require.Empty(t, candidateIDs(t, api, 20), "a live claim")
	_, err := api.CompleteEvaluation(tenantCtx(tenantA), claim, recorded(1))
	require.NoError(t, err)
	require.Empty(t, candidateIDs(t, api, 20), "not due yet")
	due(t, st, shadow)
	require.Len(t, candidateIDs(t, api, 20), 1)
	require.NoError(t, st.raw(`UPDATE intent_runtime SET claim_until = ? WHERE intent_id = ?`, time.Now().UTC().Add(time.Hour), shadow))
	require.Empty(t, candidateIDs(t, api, 20), "due, but a live claim")
	require.NoError(t, st.raw(`UPDATE intent_runtime SET claim_until = ? WHERE intent_id = ?`, time.Now().UTC().Add(-time.Minute), shadow))
	require.Len(t, candidateIDs(t, api, 20), 1, "an expired claim is takeable")
	// A parked row (NULL due) of a reconciled intent is scheduled again.
	require.NoError(t, st.raw(`UPDATE intent_runtime SET next_due_at = NULL, claim_until = NULL WHERE intent_id = ?`, shadow))
	require.Len(t, candidateIDs(t, api, 20), 1)
}

// Tenant A has twenty-five due intents and tenant B one: B is in the first pass, and A cannot fill
// it. The pass takes the first-ranked intent of every tenant before the second-ranked of any.
func tickFairness(t *testing.T, st storage) {
	api := st.api(newStoreSeam())
	for i := 0; i < 25; i++ {
		id := plant(t, st, api, tenantA, fmt.Sprintf("fair-%02d", i), intent.LifecycleShadow)
		require.NoError(t, st.raw(`INSERT INTO intent_runtime (intent_id, tenant_id, next_due_at) VALUES (?, ?, ?)`,
			id, tenantA, time.Now().UTC().Add(-time.Duration(100-i)*time.Minute)))
	}
	b := plant(t, st, api, tenantB, "fair-b", intent.LifecycleShadow)
	require.NoError(t, st.raw(`INSERT INTO intent_runtime (intent_id, tenant_id, next_due_at) VALUES (?, ?, ?)`,
		b, tenantB, time.Now().UTC().Add(-time.Minute)))
	cs := candidateIDs(t, api, MaxCandidatesPerPass)
	require.Len(t, cs, MaxCandidatesPerPass)
	var fromA, fromB int
	for _, c := range cs {
		switch c.TenantID {
		case tenantA:
			fromA++
		case tenantB:
			fromB++
			require.Equal(t, b, c.IntentID)
		}
	}
	require.Equal(t, 1, fromB, "the other tenant's one intent is in the first pass")
	require.Equal(t, MaxCandidatesPerPass-1, fromA)
	// Within a tenant the longest-overdue comes first.
	require.Equal(t, tenantA, cs[0].TenantID)
}

func tickAcquire(t *testing.T, st storage) {
	api := st.api(newStoreSeam())
	in := mustPublish(t, api, tenantA, create(t, api, tenantA, "acq", spec{}))
	id := int64(in.ID)

	c, out, err := api.AcquireIntent(tenantCtx(tenantA), tenantA, id, "pass-1")
	require.NoError(t, err)
	require.Equal(t, AcquireClaimed, out)
	require.Equal(t, int64(1), c.Gen)
	require.Equal(t, in.Epoch, c.Epoch)
	require.Equal(t, intent.LifecycleShadow, c.Lifecycle)
	require.Equal(t, in.PublishedVersion.Int32, c.Version)
	require.Equal(t, intent.ModeShadow, c.Mode, "the mode comes from the lifecycle")
	row := runtimeOf(t, api, tenantA, id)
	require.Equal(t, int64(1), row.ClaimGen)
	require.Equal(t, "pass-1", row.ClaimedBy)
	require.True(t, row.ClaimUntil.Valid)
	require.True(t, row.ClaimUntil.Time.After(c.AcquiredAt.Add(ClaimLease-5*time.Second)), "the lease is about a minute")

	// A live claim is never re-acquired, whoever asks.
	c2, out, err := api.AcquireIntent(tenantCtx(tenantA), tenantA, id, "pass-2")
	require.NoError(t, err)
	require.Equal(t, AcquireHeld, out)
	require.Nil(t, c2)
	require.Equal(t, int64(1), runtimeOf(t, api, tenantA, id).ClaimGen, "a refused acquisition bumps nothing")

	// A row that is not due is not acquired either, even with no claim.
	require.NoError(t, st.raw(`UPDATE intent_runtime SET claim_until = NULL, next_due_at = ? WHERE intent_id = ?`, time.Now().UTC().Add(time.Hour), id))
	_, out, err = api.AcquireIntent(tenantCtx(tenantA), tenantA, id, "pass-2")
	require.NoError(t, err)
	require.Equal(t, AcquireHeld, out)

	// Expired and due: taken over with the next generation.
	due(t, st, id)
	c3, out, err := api.AcquireIntent(tenantCtx(tenantA), tenantA, id, "pass-2")
	require.NoError(t, err)
	require.Equal(t, AcquireClaimed, out)
	require.Equal(t, int64(2), c3.Gen)

	_, out, err = api.AcquireIntent(tenantCtx(tenantA), tenantA, 987654, "pass-1")
	require.NoError(t, err)
	require.Equal(t, AcquireGone, out)
	_, _, err = api.AcquireIntent(tenantCtx(tenantA), tenantA, id, "")
	require.Error(t, err, "a claim names its pass")
}

func tickPark(t *testing.T, st storage) {
	api := st.api(newStoreSeam())
	for _, l := range []intent.Lifecycle{intent.LifecycleDraft, intent.LifecycleSuspended, intent.LifecycleRetired} {
		in := reach(t, st, api, "park-"+string(l), l)
		id := int64(in.ID)
		require.NoError(t, st.raw(`INSERT INTO intent_runtime (intent_id, tenant_id, next_due_at, claim_until, claim_gen) VALUES (?, ?, ?, ?, 4)`,
			id, tenantA, time.Now().UTC().Add(-time.Hour), time.Now().UTC().Add(-time.Minute)))
		for range 2 {
			c, out, err := api.AcquireIntent(tenantCtx(tenantA), tenantA, id, "pass-1")
			require.NoError(t, err)
			require.Equal(t, AcquireParked, out, l)
			require.Nil(t, c)
			row := runtimeOf(t, api, tenantA, id)
			require.False(t, row.NextDueAt.Valid, "%s: parked, no due time", l)
			require.False(t, row.ClaimUntil.Valid, l)
			require.Equal(t, int64(4), row.ClaimGen, "%s: a park claims nothing", l)
		}
	}
	// A lifecycle that never had a runtime row is not given one just to park it.
	in := reach(t, st, api, "park-none", intent.LifecycleSuspended)
	_, out, err := api.AcquireIntent(tenantCtx(tenantA), tenantA, int64(in.ID), "pass-1")
	require.NoError(t, err)
	require.Equal(t, AcquireParked, out)
	require.False(t, hasRuntime(t, api, tenantA, int64(in.ID)))
}

func tickRenew(t *testing.T, st storage) {
	api := st.api(newStoreSeam())
	id := plant(t, st, api, tenantA, "renew", intent.LifecycleShadow)
	c := mustAcquire(t, api, tenantA, id)
	before := runtimeOf(t, api, tenantA, id).ClaimUntil.Time
	require.NoError(t, st.raw(`UPDATE intent_runtime SET claim_until = ? WHERE intent_id = ?`, time.Now().UTC().Add(5*time.Second), id))
	require.NoError(t, api.RenewClaim(tenantCtx(tenantA), c))
	renewed := runtimeOf(t, api, tenantA, id).ClaimUntil.Time
	require.True(t, renewed.After(time.Now().UTC().Add(ClaimLease-10*time.Second)), "renewed to about a lease from now")
	require.False(t, renewed.Before(before.Add(-5*time.Second)))

	// A takeover: the old generation's renewal matches nothing.
	due(t, st, id)
	taker := mustAcquire(t, api, tenantA, id)
	require.Equal(t, c.Gen+1, taker.Gen)
	require.ErrorIs(t, api.RenewClaim(tenantCtx(tenantA), c), ErrClaimLost)
	require.NoError(t, api.RenewClaim(tenantCtx(tenantA), taker))
	// A completed evaluation cannot be renewed back to life.
	_, err := api.CompleteEvaluation(tenantCtx(tenantA), taker, outcome(intent.OutcomeUnchanged))
	require.NoError(t, err)
	require.ErrorIs(t, api.RenewClaim(tenantCtx(tenantA), taker), ErrClaimLost)
}

// Worker 1 stalls past its lease, worker 2 takes over and completes, worker 1 wakes: it writes
// nothing in runtime, plans or events.
func tickTakeover(t *testing.T, st storage) {
	api := st.api(newStoreSeam())
	id := plant(t, st, api, tenantA, "takeover", intent.LifecycleShadow)
	w1 := mustAcquire(t, api, tenantA, id)
	due(t, st, id)
	w2, out, err := api.AcquireIntent(tenantCtx(tenantA), tenantA, id, "pass-2")
	require.NoError(t, err)
	require.Equal(t, AcquireClaimed, out)
	require.Greater(t, w2.Gen, w1.Gen)

	// Worker 1 wakes while worker 2's claim is still LIVE: the generation, not the claim's mere
	// presence, is what refuses it, and worker 2's claim is untouched.
	live := runtimeOf(t, api, tenantA, id)
	require.True(t, live.ClaimUntil.Valid)
	_, err = api.CompleteEvaluation(tenantCtx(tenantA), w1, recorded(9))
	require.ErrorIs(t, err, ErrClaimLost)
	_, err = api.CompleteEvaluation(tenantCtx(tenantA), w1, outcome(intent.OutcomeUnchanged))
	require.ErrorIs(t, err, ErrClaimLost, "an outcome with no plan row has no second guard behind the fencing write")
	require.Equal(t, live, runtimeOf(t, api, tenantA, id))
	require.Empty(t, plansOf(t, api, tenantA, id))

	done := recorded(1)
	done.Events = []CompletionEvent{{Kind: "STATUS", Code: "SATISFIED"}}
	_, err = api.CompleteEvaluation(tenantCtx(tenantA), w2, done)
	require.NoError(t, err)
	settled := runtimeOf(t, api, tenantA, id)
	plans, events := len(plansOf(t, api, tenantA, id)), len(eventsByID(t, api, tenantA, id))

	late := recorded(2)
	late.Events = []CompletionEvent{{Kind: "STATUS", Code: "LATE"}}
	_, err = api.CompleteEvaluation(tenantCtx(tenantA), w1, late)
	require.ErrorIs(t, err, ErrClaimLost)
	require.Equal(t, settled, runtimeOf(t, api, tenantA, id), "the stalled worker moved nothing in runtime")
	require.Len(t, plansOf(t, api, tenantA, id), plans)
	require.Len(t, eventsByID(t, api, tenantA, id), events)
	require.Equal(t, digest(1), runtimeOf(t, api, tenantA, id).LastInputsDigest)

	// Control: the same late completion by the live holder is not refused.
	due(t, st, id)
	w3 := mustAcquire(t, api, tenantA, id)
	_, err = api.CompleteEvaluation(tenantCtx(tenantA), w3, late)
	require.NoError(t, err)
	require.Len(t, plansOf(t, api, tenantA, id), plans+1)
}

func tickOutcomes(t *testing.T, st storage) {
	api := st.api(newStoreSeam())
	ctx := tenantCtx(tenantA)
	id := plant(t, st, api, tenantA, "outcomes", intent.LifecycleShadow)

	// Recorded: the plan, the digest, the claim consumed, the due time one interval out.
	c := mustAcquire(t, api, tenantA, id)
	rec := recorded(1)
	rec.Events = []CompletionEvent{{Kind: "STATUS", Code: "SATISFIED"}}
	rec.ReplaceMembers, rec.MemberIDs = true, []byte{1, 2, 3}
	res, err := api.CompleteEvaluation(ctx, c, rec)
	require.NoError(t, err)
	require.NotZero(t, res.PlanID)
	row := runtimeOf(t, api, tenantA, id)
	require.False(t, row.ClaimUntil.Valid, "the claim is consumed")
	require.Equal(t, digest(1), row.LastInputsDigest)
	require.Equal(t, int64(res.PlanID), row.LastPlanId.Int64)
	require.Equal(t, []byte{1, 2, 3}, row.LastMemberIds)
	require.True(t, row.ObservedAt.Valid)
	require.True(t, row.OwnerCheckedAt.Valid)
	require.Equal(t, string(intent.StateSatisfied), row.Status)
	require.Equal(t, "", row.Health)
	require.Equal(t, int32(0), row.EffectiveIntervalSeconds, "10 x 1 s is under the 60 s asked")
	require.WithinDuration(t, row.StatusAt.Time.Add(60*time.Second), row.NextDueAt.Time, time.Millisecond)
	plans := plansOf(t, api, tenantA, id)
	require.Len(t, plans, 1)
	require.Equal(t, c.Gen, plans[0].ClaimGen)
	require.Equal(t, intent.ModeShadow, plans[0].Mode)
	require.Equal(t, c.Epoch, plans[0].Epoch)
	require.Equal(t, digest(1), plans[0].InputsDigest)
	evs := eventsByID(t, api, tenantA, id)
	require.Len(t, evs, 1)
	require.Equal(t, "STATUS", evs[0].Kind)
	require.False(t, evs[0].Actor.Valid, "the reconciler has no actor")
	require.Equal(t, c.Gen, evs[0].ClaimGen.Int64)

	// Unchanged: no plan; observed_at moves; the unchanged counters advance.
	due(t, st, id)
	c = mustAcquire(t, api, tenantA, id)
	u := outcome(intent.OutcomeUnchanged)
	u.Wall = 15 * time.Second
	_, err = api.CompleteEvaluation(ctx, c, u)
	require.NoError(t, err)
	row = runtimeOf(t, api, tenantA, id)
	require.Equal(t, int64(1), row.UnchangedEvaluations)
	require.True(t, row.LastUnchangedAt.Valid)
	require.Len(t, plansOf(t, api, tenantA, id), 1, "an unchanged evaluation records no plan")
	require.Equal(t, digest(1), row.LastInputsDigest)
	require.Equal(t, int32(150), row.EffectiveIntervalSeconds, "10 x 15 s stretches the 60 s asked")
	require.WithinDuration(t, row.StatusAt.Time.Add(150*time.Second), row.NextDueAt.Time, time.Millisecond)

	// Discarded x5: digest and observed_at untouched, the streak counts, five is unstable, and a
	// clean evaluation clears it.
	observed := row.ObservedAt
	for i := 1; i <= 5; i++ {
		due(t, st, id)
		c = mustAcquire(t, api, tenantA, id)
		res, err = api.CompleteEvaluation(ctx, c, outcome(intent.OutcomeDiscarded))
		require.NoError(t, err)
		row = runtimeOf(t, api, tenantA, id)
		require.Equal(t, int32(i), row.DiscardStreak)
		require.Equal(t, digest(1), row.LastInputsDigest)
		require.Equal(t, observed, row.ObservedAt, "a discarded evaluation observed nothing")
		if i < 5 {
			require.Equal(t, "", row.Health)
		} else {
			require.Equal(t, string(intent.HealthObservationUnstable), row.Health)
			require.Equal(t, intent.HealthObservationUnstable, res.Health)
		}
		require.WithinDuration(t, row.StatusAt.Time.Add(60*time.Second), row.NextDueAt.Time, time.Millisecond,
			"a discarded evaluation waits an interval, never the next tick")
	}
	due(t, st, id)
	c = mustAcquire(t, api, tenantA, id)
	_, err = api.CompleteEvaluation(ctx, c, outcome(intent.OutcomeUnchanged))
	require.NoError(t, err)
	row = runtimeOf(t, api, tenantA, id)
	require.Equal(t, int32(0), row.DiscardStreak)
	require.Equal(t, "", row.Health)

	// Dependency failure: backoff 30 s doubling to 600 s from the stored step, nothing else moves.
	want := []int64{30, 60, 120, 240, 480, 600, 600}
	for i, w := range want {
		due(t, st, id)
		c = mustAcquire(t, api, tenantA, id)
		failure := outcome(intent.OutcomeDependencyFailure)
		failure.Wall = 0
		res, err = api.CompleteEvaluation(ctx, c, failure)
		require.NoError(t, err)
		row = runtimeOf(t, api, tenantA, id)
		require.Equal(t, int32(i+1), row.BackoffStep)
		require.Equal(t, string(intent.HealthDependencyUnavailable), row.Health)
		require.WithinDuration(t, row.StatusAt.Time.Add(time.Duration(w)*time.Second), row.NextDueAt.Time, time.Millisecond, "failure %d", i+1)
		require.Equal(t, digest(1), row.LastInputsDigest)
		require.Equal(t, int32(0), row.DiscardStreak)
	}
	// The duty cycle covers a failing evaluation: a 20 s failure is next due no sooner than 200 s.
	due(t, st, id)
	c = mustAcquire(t, api, tenantA, id)
	slow := outcome(intent.OutcomeDependencyFailure)
	slow.Wall = 20 * time.Second
	_, err = api.CompleteEvaluation(ctx, c, slow)
	require.NoError(t, err)
	row = runtimeOf(t, api, tenantA, id)
	require.True(t, !row.NextDueAt.Time.Before(row.StatusAt.Time.Add(200*time.Second-time.Millisecond)))
	// Recovery resets the backoff.
	due(t, st, id)
	c = mustAcquire(t, api, tenantA, id)
	_, err = api.CompleteEvaluation(ctx, c, outcome(intent.OutcomeUnchanged))
	require.NoError(t, err)
	require.Equal(t, int32(0), runtimeOf(t, api, tenantA, id).BackoffStep)

	// Owner standing and readiness: left alone unless the completion carries an answer.
	due(t, st, id)
	c = mustAcquire(t, api, tenantA, id)
	answer := outcome(intent.OutcomeUnchanged)
	yes := nullBool(true)
	answer.OwnerQualifies, answer.Readiness = &yes, &yes
	_, err = api.CompleteEvaluation(ctx, c, answer)
	require.NoError(t, err)
	row = runtimeOf(t, api, tenantA, id)
	require.True(t, row.OwnerQualifies.Valid && row.OwnerQualifies.Bool)
	require.True(t, row.BulkChangeReady.Valid && row.BulkChangeReady.Bool)
	require.True(t, row.BulkChangeReadyCheckedAt.Valid)
	due(t, st, id)
	c = mustAcquire(t, api, tenantA, id)
	_, err = api.CompleteEvaluation(ctx, c, outcome(intent.OutcomeDependencyFailure))
	require.NoError(t, err)
	row = runtimeOf(t, api, tenantA, id)
	require.True(t, row.OwnerQualifies.Valid && row.OwnerQualifies.Bool, "a transport failure leaves the standing as it was")
	due(t, st, id)
	c = mustAcquire(t, api, tenantA, id)
	noAnswer := outcome(intent.OutcomeUnchanged)
	null := nullBool(false)
	null.Valid = false
	noAnswer.OwnerQualifies = &null
	_, err = api.CompleteEvaluation(ctx, c, noAnswer)
	require.NoError(t, err)
	require.False(t, runtimeOf(t, api, tenantA, id).OwnerQualifies.Valid, "an answered null writes NULL")

	// A malformed completion is refused before it touches the database. Every case is put by the
	// live holder of a freshly acquired claim, so nothing but validation stands between it and the
	// fencing write: the epoch matches and the claim is held. The same claim then completes, which
	// proves it was live all along.
	due(t, st, id)
	c = mustAcquire(t, api, tenantA, id)
	held := runtimeOf(t, api, tenantA, id)
	plansBefore, eventsBefore := len(plansOf(t, api, tenantA, id)), len(eventsByID(t, api, tenantA, id))
	touched := 0
	api.tick.beforeFence = func(*Claim) error { touched++; return nil }
	for name, bad := range map[string]Completion{
		"recorded with no plan":   {Outcome: intent.OutcomeRecorded, MinIntervalSeconds: 60, InputsDigest: digest(9)},
		"recorded with no digest": {Outcome: intent.OutcomeRecorded, MinIntervalSeconds: 60, Plan: &IntentPlan{Counts: "{}"}},
		"unchanged with a plan":   {Outcome: intent.OutcomeUnchanged, MinIntervalSeconds: 60, Plan: &IntentPlan{Counts: "{}"}},
		"unchanged with a digest": {Outcome: intent.OutcomeUnchanged, MinIntervalSeconds: 60, InputsDigest: digest(9)},
		"an unknown outcome":      {Outcome: "WHATEVER", MinIntervalSeconds: 60},
		"an empty event kind":     {Outcome: intent.OutcomeUnchanged, MinIntervalSeconds: 60, Events: []CompletionEvent{{Code: "X"}}},
		"an overlong event kind":  {Outcome: intent.OutcomeUnchanged, MinIntervalSeconds: 60, Events: []CompletionEvent{{Kind: strings.Repeat("K", 33)}}},
		"an overlong event code":  {Outcome: intent.OutcomeUnchanged, MinIntervalSeconds: 60, Events: []CompletionEvent{{Kind: "STATUS", Code: strings.Repeat("C", 65)}}},
		"a members on dependent":  {Outcome: intent.OutcomeDiscarded, MinIntervalSeconds: 60, ReplaceMembers: true},
	} {
		_, err = api.CompleteEvaluation(ctx, c, bad)
		require.Error(t, err, name)
		require.NotErrorIs(t, err, ErrClaimLost, name)
		require.Zero(t, touched, "%s: refused before the transaction opened", name)
		require.Equal(t, held, runtimeOf(t, api, tenantA, id), name)
	}
	api.tick.beforeFence = nil
	// An interval outside the spec's bounds is no delay: refused inside the transaction, which
	// rolls back and leaves the claim held.
	_, err = api.CompleteEvaluation(ctx, c, Completion{Outcome: intent.OutcomeUnchanged})
	require.Error(t, err, "an interval outside the spec's bounds is no delay")
	require.NotErrorIs(t, err, ErrClaimLost)
	require.Equal(t, held, runtimeOf(t, api, tenantA, id))
	require.Len(t, plansOf(t, api, tenantA, id), plansBefore)
	require.Len(t, eventsByID(t, api, tenantA, id), eventsBefore)
	// Control: the same claim, well formed, completes.
	_, err = api.CompleteEvaluation(ctx, c, outcome(intent.OutcomeUnchanged))
	require.NoError(t, err)
	require.False(t, runtimeOf(t, api, tenantA, id).ClaimUntil.Valid, "the control consumed the claim")
}

// A completion consumes the claim: replayed, it matches nothing and moves no counter, for a
// recorded outcome and an unchanged one alike. A direct duplicate plan for one evaluation is
// refused by the unique index.
func tickReplay(t *testing.T, st storage) {
	api := st.api(newStoreSeam())
	ctx := tenantCtx(tenantA)
	id := plant(t, st, api, tenantA, "replay", intent.LifecycleShadow)

	c := mustAcquire(t, api, tenantA, id)
	_, err := api.CompleteEvaluation(ctx, c, recorded(1))
	require.NoError(t, err)
	settled := runtimeOf(t, api, tenantA, id)
	_, err = api.CompleteEvaluation(ctx, c, recorded(1))
	require.ErrorIs(t, err, ErrClaimLost)
	require.Equal(t, settled, runtimeOf(t, api, tenantA, id))
	require.Len(t, plansOf(t, api, tenantA, id), 1)

	due(t, st, id)
	c = mustAcquire(t, api, tenantA, id)
	_, err = api.CompleteEvaluation(ctx, c, outcome(intent.OutcomeUnchanged))
	require.NoError(t, err)
	settled = runtimeOf(t, api, tenantA, id)
	require.Equal(t, int64(1), settled.UnchangedEvaluations)
	for range 3 {
		_, err = api.CompleteEvaluation(ctx, c, outcome(intent.OutcomeUnchanged))
		require.ErrorIs(t, err, ErrClaimLost)
	}
	require.Equal(t, settled, runtimeOf(t, api, tenantA, id), "the replay double-counted nothing")

	// Retry safety below the claim: the same (intent, claim_gen) twice is a unique violation.
	plan := plansOf(t, api, tenantA, id)[0]
	err = st.raw(`INSERT INTO intent_plans (tenant_id, intent_id, version, epoch, claim_gen, mode, evaluated_at, inputs_digest, observation_digest, compiler_build, counts)
 VALUES (?, ?, 1, 1, ?, 'SHADOW', ?, 'd', 'o', 'b', '{}')`, tenantA, id, plan.ClaimGen, time.Now().UTC())
	require.Error(t, err)
}

func tickABA(t *testing.T, st storage) {
	api := st.api(newStoreSeam())
	ctx := tenantCtx(tenantA)
	id := plant(t, st, api, tenantA, "aba", intent.LifecycleShadow)
	for _, n := range []int{1, 2, 1} {
		due(t, st, id)
		c := mustAcquire(t, api, tenantA, id)
		_, err := api.CompleteEvaluation(ctx, c, recorded(n))
		require.NoError(t, err)
	}
	plans := plansOf(t, api, tenantA, id)
	require.Len(t, plans, 3, "a recurrence is a new plan; only a consecutive repeat is suppressed")
	require.Equal(t, []string{digest(1), digest(2), digest(1)}, []string{plans[0].InputsDigest, plans[1].InputsDigest, plans[2].InputsDigest})
	require.Less(t, plans[0].ClaimGen, plans[1].ClaimGen)
	require.Less(t, plans[1].ClaimGen, plans[2].ClaimGen)
}

func tickEpochMoved(t *testing.T, st storage) {
	api := st.api(newStoreSeam())
	ctx := tenantCtx(tenantA)
	in := mustPublish(t, api, tenantA, create(t, api, tenantA, "moved", spec{}))
	id := int64(in.ID)

	// The epoch moves under the evaluation (a rollback republishes): nothing it found is written
	// and the claim is released for an immediate re-evaluation.
	c := mustAcquire(t, api, tenantA, id)
	in, err := api.ReplaceDraft(ctx, in.Token, string(doc(spec{value: "44"})), in.DraftDigest.String, person)
	require.NoError(t, err)
	_, err = api.Publish(ctx, in.Token, in.DraftDigest.String, person)
	require.NoError(t, err)
	res, err := api.CompleteEvaluation(ctx, c, recorded(1))
	require.NoError(t, err)
	require.True(t, res.EpochMoved)
	require.Empty(t, plansOf(t, api, tenantA, id))
	row := runtimeOf(t, api, tenantA, id)
	require.False(t, row.ClaimUntil.Valid)
	require.Equal(t, "", row.LastInputsDigest, "what the stale evaluation found is not remembered")
	require.Len(t, candidateIDsFor(t, api, tenantA), 1, "the intent is due again at once")
	c = mustAcquire(t, api, tenantA, id)
	require.Equal(t, int64(2), c.Epoch)

	// The lifecycle moves: the completion parks and writes nothing else.
	_, err = api.Suspend(ctx, in.Token, nil, person)
	require.NoError(t, err)
	res, err = api.CompleteEvaluation(ctx, c, recorded(2))
	require.NoError(t, err)
	require.True(t, res.Parked)
	require.Empty(t, plansOf(t, api, tenantA, id))
	row = runtimeOf(t, api, tenantA, id)
	require.False(t, row.NextDueAt.Valid)
	require.False(t, row.ClaimUntil.Valid)
}

func candidateIDsFor(t *testing.T, api *Api, tenant string) []TickCandidate {
	t.Helper()
	cs, err := api.intentTickCandidates(tenantCtx(tenant), 20)
	require.NoError(t, err)
	var out []TickCandidate
	for _, c := range cs {
		if c.TenantID == tenant {
			out = append(out, c)
		}
	}
	return out
}

func tickCrashBeforeCommit(t *testing.T, st storage) {
	api := st.api(newStoreSeam())
	id := plant(t, st, api, tenantA, "crash", intent.LifecycleShadow)
	c := mustAcquire(t, api, tenantA, id)
	before := runtimeOf(t, api, tenantA, id)
	api.tick.beforeCommit = func(*Claim) error { return fmt.Errorf("the pod died") }
	done := recorded(1)
	done.Events = []CompletionEvent{{Kind: "STATUS", Code: "SATISFIED"}}
	_, err := api.CompleteEvaluation(tenantCtx(tenantA), c, done)
	require.Error(t, err)
	require.Equal(t, before, runtimeOf(t, api, tenantA, id), "a crash before commit leaves the claim as it was")
	require.Empty(t, plansOf(t, api, tenantA, id))
	require.Empty(t, eventsByID(t, api, tenantA, id))

	// The claim then expires and the next holder's evaluation is whole.
	api.tick.beforeCommit = nil
	due(t, st, id)
	c = mustAcquire(t, api, tenantA, id)
	_, err = api.CompleteEvaluation(tenantCtx(tenantA), c, done)
	require.NoError(t, err)
	require.Len(t, plansOf(t, api, tenantA, id), 1)
}

func tickFenced(t *testing.T, st storage) {
	api := st.api(newStoreSeam())
	id := plant(t, st, api, tenantA, "fenced-tick", intent.LifecycleShadow)
	c := mustAcquire(t, api, tenantA, id)
	before := runtimeOf(t, api, tenantA, id)
	require.NoError(t, st.raw(`INSERT INTO purged_tenants (token, epoch, planted_at) VALUES (?, ?, ?)`,
		tenantA, time.Now().UTC(), time.Now().UTC()))
	_, err := api.CompleteEvaluation(tenantCtx(tenantA), c, recorded(1))
	require.ErrorIs(t, err, rdb.ErrTenantPurged)
	require.Equal(t, before, runtimeOf(t, api, tenantA, id))
	require.Empty(t, plansOf(t, api, tenantA, id))
	require.ErrorIs(t, api.RenewClaim(tenantCtx(tenantA), c), rdb.ErrTenantPurged)
	due(t, st, id)
	_, _, err = api.AcquireIntent(tenantCtx(tenantA), tenantA, id, "pass-1")
	require.ErrorIs(t, err, rdb.ErrTenantPurged)

	// The bystander tenant is untouched.
	other := plant(t, st, api, tenantB, "bystander", intent.LifecycleShadow)
	oc := mustAcquire(t, api, tenantB, other)
	_, err = api.CompleteEvaluation(tenantCtx(tenantB), oc, recorded(1))
	require.NoError(t, err)
}

func tickIsolation(t *testing.T, st storage) {
	api := st.api(newStoreSeam())
	id := plant(t, st, api, tenantA, "mine", intent.LifecycleShadow)
	_, out, err := api.AcquireIntent(tenantCtx(tenantB), tenantB, id, "pass-1")
	require.NoError(t, err)
	require.Equal(t, AcquireGone, out, "another tenant's intent is indistinguishable from none")
	require.False(t, hasRuntime(t, api, tenantA, id))
	// A claim cannot be replayed under another tenant either.
	c := mustAcquire(t, api, tenantA, id)
	forged := *c
	forged.TenantID = tenantB
	require.ErrorIs(t, api.RenewClaim(tenantCtx(tenantB), &forged), ErrClaimLost)
	_, err = api.CompleteEvaluation(tenantCtx(tenantB), &forged, recorded(1))
	require.Error(t, err)
	require.Empty(t, plansOf(t, api, tenantA, id))
}

func nullBool(b bool) sql.NullBool { return sql.NullBool{Bool: b, Valid: true} }
