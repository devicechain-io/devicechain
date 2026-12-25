// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

// The history suite: an intent's recorded plans and its shadow report, read from rows the REAL
// evaluator and the real lifecycle writes produced. It runs on SQLite here and, through
// runStorageSuite, against PostgreSQL as the area's runtime role.
//
// The report's golden re-times the journal and the plans as the tables' owner (st.raw), so the
// expected durations are exact; it first asserts the premise that the journal holds the entries
// the scenario was built to produce, in that order. A duration that sums correctly proves nothing
// if the entries it was summed from were never there.

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestShadowReportReadsOneSnapshot(t *testing.T) {
	st := sqliteStorage(t)
	r := historyScenario(t, st)
	db := r.api.RDB.Database
	var snapshot gorm.ConnPool
	seen := map[string]bool{}
	check := func(tx *gorm.DB) {
		table := tx.Statement.Table
		if table != "intents" && table != "intent_events" {
			return
		}
		conn := tx.Statement.ConnPool
		require.NotSame(t, db.Statement.ConnPool, conn, "%s must use a transaction", table)
		if snapshot == nil {
			snapshot = conn
		}
		require.Same(t, snapshot, conn)
		seen[table] = true
	}
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:report_snapshot", check))
	report(t, r.api, minutes(45), minutes(85))
	require.Equal(t, map[string]bool{"intents": true, "intent_events": true}, seen)
}

func runHistorySuite(t *testing.T, open storageOpener) {
	t.Run("history: equal timestamps follow journal causality across tables", func(t *testing.T) {
		st := open(t)
		r := historyScenario(t, st)
		events := eventsByID(t, r.api, tenantA, r.id)
		// The first status has a lower independent ID than PUBLISHED.
		require.Less(t, events[2].ID, events[1].ID)
		retimeHistoryEvent(t, st, events[2], minutes(10))
		require.Equal(t, map[string]float64{"-": 10, "SATISFIED": 30}, times(report(t, r.api, minutes(0), minutes(40))))

		// A previous epoch's final status still precedes SUSPENDED on a tie.
		retimeHistoryEvent(t, st, events[5], minutes(60))
		tied := eventsByID(t, r.api, tenantA, r.id)
		require.Equal(t, EventStatus, tied[5].Kind)
		require.Equal(t, "SUSPENDED", tied[6].Kind)
	})
	t.Run("history: blocked previews and eligibility changes", func(t *testing.T) {
		for _, blocked := range []string{"readiness", "standing"} {
			t.Run(blocked, func(t *testing.T) {
				st := open(t)
				fl := newFleet(lampsFrom(1, 2, "8")...)
				if blocked == "readiness" {
					fl.ready = ptr(false)
				} else {
					fl.qualifies = ptr(false)
				}
				r := newRig(t, st, fl, "golden", spec{group: "g-golden"})
				require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
				require.Equal(t, int32(2), r.plans()[0].PlannedLines)
				from := r.plans()[0].EvaluatedAt.Add(-time.Minute)
				rep, err := r.api.ShadowReport(tenantCtx(tenantA), "golden", from, nil)
				require.NoError(t, err)
				require.Equal(t, []int64{1, 0, 0}, []int64{rep.PlansRecorded, rep.WouldBeBulkChanges, rep.WouldBeLines})
				fl.set(func(f *fleet) { f.ready, f.qualifies = ptr(true), ptr(true) })
				require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
				rep, err = r.api.ShadowReport(tenantCtx(tenantA), "golden", from, nil)
				require.NoError(t, err)
				require.Equal(t, []int64{2, 1, 2}, []int64{rep.PlansRecorded, rep.WouldBeBulkChanges, rep.WouldBeLines})
				require.Equal(t, intent.OutcomeUnchanged, r.run().Outcome)
			})
		}
	})
	t.Run("history: a discarded first observation clears blocked status", func(t *testing.T) {
		st := open(t)
		fl := newFleet(lampsFrom(1, 2, "8")...)
		r := newRig(t, st, fl, "golden", spec{group: "g-golden"})
		fl.set(func(f *fleet) { f.fail[opDigest] = errors.New(canary) })
		require.Equal(t, intent.OutcomeDependencyFailure, r.run().Outcome)
		fl.set(func(f *fleet) { delete(f.fail, opDigest) })
		// A changed digest cannot be substituted for the observation the walk actually read.
		r.api.Seam = seamWithWrongDigest{Seam: r.api.Seam}
		require.Equal(t, intent.OutcomeDiscarded, r.run().Outcome)
		require.Empty(t, r.runtime().Status)
		require.Contains(t, r.journal(), "STATUS CLEARED")
		events := eventsByID(t, r.api, tenantA, r.id)
		require.NoError(t, st.raw(`UPDATE intents SET created_at = ? WHERE id = ?`, minutes(0), r.id))
		for i, e := range events {
			retimeHistoryEvent(t, st, e, minutes(i*10))
		}
		require.Equal(t, map[string]float64{"BLOCKED:DEPENDENCY_UNAVAILABLE": 20, "-": 10}, times(report(t, r.api, minutes(20), minutes(50))))
		require.Equal(t, map[string]float64{"-": 10}, times(report(t, r.api, minutes(40), minutes(50))))
	})
	t.Run("history: retention preserves the opening status and exposes coverage", func(t *testing.T) {
		st := open(t)
		r := historyScenario(t, st)
		before := report(t, r.api, minutes(95), minutes(120))
		_, _, err := r.api.PruneIntentPlans(t.Context(), tenantA, r.id, PruneLimits{})
		require.NoError(t, err)
		after := report(t, r.api, minutes(0), minutes(120))
		require.True(t, after.JournalRetainedFrom.After(minutes(80)))
		require.Equal(t, map[string]float64{"BLOCKED:DEPENDENCY_UNAVAILABLE": 25}, times(before))
		require.Len(t, after.StatusTimes, 1)
		require.Equal(t, intent.StatusDependencyUnavailable, after.StatusTimes[0].Code)
		require.InDelta(t, after.To.Sub(after.From).Seconds(), after.StatusTimes[0].Seconds, 1e-6)
		require.Empty(t, after.Refusals, "the checkpoint supplies opening state only")
	})
	t.Run("history: plans are listed newest first, every epoch, codes and counts only", func(t *testing.T) { historyPlans(t, open(t)) })
	t.Run("history: tied journal timestamps preserve lifecycle and evaluation order", func(t *testing.T) {
		st := open(t)
		fl := newFleet(lampsFrom(1, 2, "40")...)
		r := newRig(t, st, fl, "tied-journal", spec{})
		require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
		ctx := tenantCtx(tenantA)
		_, err := r.api.Suspend(ctx, r.in.Token, nil, person)
		require.NoError(t, err)
		_, err = r.api.Resume(ctx, r.in.Token, person)
		require.NoError(t, err)
		require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)

		// The two tables have independent IDs, and consecutive writes can share a clock tick.
		for _, table := range []string{"intent_events", "intent_evaluation_events"} {
			require.NoError(t, st.raw("UPDATE "+table+" SET at = ? WHERE intent_id = ?", historyT0, r.id))
		}
		var journal []string
		for _, e := range eventsByID(t, r.api, tenantA, r.id) {
			require.True(t, e.At.Equal(historyT0))
			journal = append(journal, e.Kind+" "+e.Code)
		}
		require.Equal(t, []string{
			"CREATED ", "PUBLISHED ", "STATUS SATISFIED", "OWNER_STANDING OWNER_QUALIFIES",
			"SUSPENDED ", "RESUMED ", "STATUS SATISFIED",
		}, journal)
	})
	t.Run("history: the shadow report reconciles with the plans and the journal (A, B, A)", func(t *testing.T) { historyReportGolden(t, open(t)) })
	t.Run("history: shadow report scopes every evidence source", func(t *testing.T) { historyReportTenantScope(t, open(t)) })
	t.Run("history: the report refuses a window it cannot answer in full", func(t *testing.T) { historyReportRefusals(t, open(t)) })
}

func retimeHistoryEvent(t *testing.T, st storage, e IntentEvent, at time.Time) {
	t.Helper()
	table := "intent_events"
	if e.ClaimGen.Valid {
		table = "intent_evaluation_events"
	}
	require.NoError(t, st.raw("UPDATE "+table+" SET at = ? WHERE id = ?", at, e.ID))
}

type seamWithWrongDigest struct{ Seam }

func (s seamWithWrongDigest) Digest(ctx context.Context, target Target, key string) (DigestAnswer, error) {
	answer, err := s.Seam.Digest(ctx, target, key)
	answer.Digest = ptr(digest(999))
	return answer, err
}

var historyT0 = time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)

func minutes(n int) time.Time { return historyT0.Add(time.Duration(n) * time.Minute) }

func historyPlans(t *testing.T, st storage) {
	fl := newFleet(lampsFrom(1, 3, "40")...)
	r := newRig(t, st, fl, "plans", spec{group: "g-plans"})
	ctx := tenantCtx(tenantA)
	require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
	fl.set(func(f *fleet) { f.lamps = append(lampsFrom(1, 1, "8"), lampsFrom(2, 2, "40")...) })
	require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
	fl.set(func(f *fleet) { f.reject = TargetGroupNotFound })
	require.Equal(t, intent.OutcomeRecorded, r.run().Outcome)
	stored := r.plans()
	require.Len(t, stored, 3, "premise: three plans recorded")

	page, err := r.api.IntentPlans(ctx, "plans", rdb.Pagination{PageNumber: 1, PageSize: 2})
	require.NoError(t, err)
	require.Equal(t, int32(3), page.Pagination.TotalRecords)
	require.Equal(t, []int32{1, 2}, []int32{page.Pagination.PageStart, page.Pagination.PageEnd})
	require.Len(t, page.Results, 2)
	newest, second := page.Results[0], page.Results[1]
	require.True(t, newest.EvaluatedAt.Equal(stored[2].EvaluatedAt), "newest first")
	require.Equal(t, TargetGroupNotFound, newest.TargetRejectedCode)
	require.Nil(t, newest.MemberCount, "a rejected target counted nothing")
	require.Nil(t, newest.Counts)
	require.Nil(t, newest.PlannedLines)
	require.True(t, newest.Shadow)
	require.Equal(t, epochOf(t, r.api, "plans"), newest.Epoch)
	require.Equal(t, &intent.Counts{InSync: 2, Drifted: 1}, second.Counts)
	require.Equal(t, ptr(int32(1)), second.PlannedLines)

	page, err = r.api.IntentPlans(ctx, "plans", rdb.Pagination{PageNumber: 2, PageSize: 2})
	require.NoError(t, err)
	require.Len(t, page.Results, 1)
	require.True(t, page.Results[0].EvaluatedAt.Equal(stored[0].EvaluatedAt), "the oldest is last")
	require.Equal(t, &intent.Counts{InSync: 3}, page.Results[0].Counts)

	// A plan of an earlier epoch is still listed: the list is the intent's history, not its status.
	_, err = r.api.Suspend(ctx, "plans", nil, person)
	require.NoError(t, err)
	page, err = r.api.IntentPlans(ctx, "plans", rdb.Pagination{PageNumber: 1, PageSize: 10})
	require.NoError(t, err)
	require.Len(t, page.Results, 3)

	// Another tenant's caller sees no such intent.
	_, err = r.api.IntentPlans(tenantCtx(tenantB), "plans", rdb.Pagination{PageNumber: 1, PageSize: 10})
	require.Error(t, err)

	// A stored code this build does not know fails the read; it is never served or skipped.
	require.NoError(t, st.raw(`UPDATE intent_plans SET target_rejected_code = 'NOT_A_KNOWN_CODE' WHERE id = ?`, stored[2].ID))
	_, err = r.api.IntentPlans(ctx, "plans", rdb.Pagination{PageNumber: 1, PageSize: 10})
	require.ErrorIs(t, err, errUnknownTargetCode)
	require.NoError(t, st.raw(`UPDATE intent_plans SET target_rejected_code = ? WHERE id = ?`, TargetGroupNotFound, stored[2].ID))
	_, err = r.api.IntentPlans(ctx, "plans", rdb.Pagination{PageNumber: 1, PageSize: 10})
	require.NoError(t, err, "control: restored")
}

// historyScenario builds the golden history and re-times it: entry i of the journal at minute
// 10*i, each plan at its evaluation's STATUS entry, the intent created at minute 0.
//
//	 0 CREATED   10 PUBLISHED   20 STATUS SATISFIED (plan)   30 OWNER_STANDING OWNER_QUALIFIES
//	40 STATUS CONVERGING (plan, 2 lines)   50 STATUS SATISFIED (plan)   60 SUSPENDED   70 RESUMED
//	80 STATUS SATISFIED (plan; the new epoch's first)   90 STATUS BLOCKED:DEPENDENCY_UNAVAILABLE
func historyScenario(t *testing.T, st storage) *rig {
	fl := newFleet(lampsFrom(1, 4, "40")...)
	r := newRig(t, st, fl, "golden", spec{group: "g-golden"})
	ctx := tenantCtx(tenantA)
	require.Equal(t, intent.OutcomeRecorded, r.run().Outcome) // A
	fl.set(func(f *fleet) { f.lamps = append(lampsFrom(1, 2, "8"), lampsFrom(3, 2, "40")...) })
	require.Equal(t, intent.OutcomeRecorded, r.run().Outcome) // B
	fl.set(func(f *fleet) { f.lamps = lampsFrom(1, 4, "40") })
	require.Equal(t, intent.OutcomeRecorded, r.run().Outcome) // A again
	_, err := r.api.Suspend(ctx, "golden", nil, person)
	require.NoError(t, err)
	_, err = r.api.Resume(ctx, "golden", person)
	require.NoError(t, err)
	require.Equal(t, intent.OutcomeRecorded, r.run().Outcome) // A, in the new epoch
	fl.set(func(f *fleet) { f.fail[opDigest] = errors.New(canary) })
	require.Equal(t, intent.OutcomeDependencyFailure, r.run().Outcome)

	evs := eventsByID(t, r.api, tenantA, r.id)
	var shape []string
	for _, e := range evs {
		shape = append(shape, e.Kind+" "+e.Code)
	}
	require.Equal(t, []string{
		"CREATED ", "PUBLISHED ", "STATUS SATISFIED", "OWNER_STANDING OWNER_QUALIFIES",
		"STATUS CONVERGING", "STATUS SATISFIED", "SUSPENDED ", "RESUMED ",
		"STATUS SATISFIED", "STATUS BLOCKED:DEPENDENCY_UNAVAILABLE",
	}, shape, "premise: the journal the golden is built on")
	for i, e := range evs {
		retimeHistoryEvent(t, st, e, minutes(10*i))
	}
	plans := r.plans()
	require.Len(t, plans, 4, "premise: four plans recorded")
	require.Equal(t, int32(2), plans[1].PlannedLines, "premise: B would have carried two devices")
	for i, at := range []int{20, 40, 50, 80} {
		require.NoError(t, st.raw(`UPDATE intent_plans SET evaluated_at = ? WHERE id = ?`, minutes(at), plans[i].ID))
	}
	require.NoError(t, st.raw(`UPDATE intents SET created_at = ? WHERE id = ?`, historyT0, r.id))
	return r
}

func report(t *testing.T, api *Api, from, to time.Time) *ShadowReport {
	t.Helper()
	rep, err := api.ShadowReport(tenantCtx(tenantA), "golden", from, &to)
	require.NoError(t, err)
	return rep
}

// times renders a report's status times as "STATE:CODE" (or "-" for no status) to minutes.
func times(rep *ShadowReport) map[string]float64 {
	out := map[string]float64{}
	for _, s := range rep.StatusTimes {
		k := string(s.State)
		if k == "" {
			k = "-"
		}
		if s.Code != "" {
			k += ":" + s.Code
		}
		out[k] += s.Seconds / 60
	}
	return out
}

func sumMinutes(rep *ShadowReport) float64 {
	var n float64
	for _, s := range rep.StatusTimes {
		n += s.Seconds / 60
	}
	return n
}

func historyReportGolden(t *testing.T, st storage) {
	r := historyScenario(t, st)

	// The whole history and thirty minutes past its last entry.
	rep := report(t, r.api, minutes(0), minutes(120))
	require.True(t, rep.From.Equal(minutes(0)))
	require.True(t, rep.To.Equal(minutes(120)))
	require.Equal(t, map[string]float64{
		"-": 20 + 20, "SATISFIED": 20 + 10 + 10, "CONVERGING": 10, "BLOCKED:DEPENDENCY_UNAVAILABLE": 30,
	}, times(rep))
	require.InDelta(t, 120, sumMinutes(rep), 1e-9, "the times sum to the window")
	require.Equal(t, intent.State(""), rep.StatusTimes[0].State, "longest first; a tie breaks by state, no status first")
	require.Equal(t, []int64{4, 1, 2}, []int64{rep.PlansRecorded, rep.WouldBeBulkChanges, rep.WouldBeLines})
	require.Equal(t, []CodeCount{{Code: intent.StatusDependencyUnavailable, Count: 1}}, rep.Refusals)
	require.Equal(t, []CodeCount{{Code: OwnerStandingQualifies, Count: 1}}, rep.OwnerStandingChanges)
	require.NotNil(t, rep.ShadowDwellSeconds, "the intent is in SHADOW")
	require.GreaterOrEqual(t, *rep.ShadowDwellSeconds, 0.0)

	// A window opening mid-history starts in the status the journal says held then, and counts
	// only what it holds.
	rep = report(t, r.api, minutes(45), minutes(85))
	require.Equal(t, map[string]float64{"CONVERGING": 5, "SATISFIED": 10 + 5, "-": 20}, times(rep))
	require.InDelta(t, 40, sumMinutes(rep), 1e-9)
	require.Equal(t, []int64{2, 0, 0}, []int64{rep.PlansRecorded, rep.WouldBeBulkChanges, rep.WouldBeLines})
	require.Empty(t, rep.Refusals)
	require.Empty(t, rep.OwnerStandingChanges)

	// From is inclusive and to exclusive, for the plans and for the journal.
	rep = report(t, r.api, minutes(40), minutes(50))
	require.Equal(t, []int64{1, 1, 2}, []int64{rep.PlansRecorded, rep.WouldBeBulkChanges, rep.WouldBeLines})
	require.Equal(t, map[string]float64{"CONVERGING": 10}, times(rep))
	rep = report(t, r.api, minutes(30), minutes(40))
	require.Equal(t, []int64{0, 0, 0}, []int64{rep.PlansRecorded, rep.WouldBeBulkChanges, rep.WouldBeLines})
	require.Equal(t, map[string]float64{"SATISFIED": 10}, times(rep))

	// A window wholly inside the suspension: no status, nothing counted.
	rep = report(t, r.api, minutes(62), minutes(68))
	require.Equal(t, map[string]float64{"-": 6}, times(rep))

	// A window opening before the intent existed is measured from its creation.
	rep = report(t, r.api, minutes(-60), minutes(20))
	require.True(t, rep.From.Equal(minutes(0)))
	require.Equal(t, map[string]float64{"-": 20}, times(rep))

	// A window wholly before the intent existed measures nothing.
	rep = report(t, r.api, minutes(-60), minutes(-30))
	require.Empty(t, rep.StatusTimes)
	require.True(t, rep.From.Equal(rep.To))

	// The default end is now: the last status runs to the answer.
	open, err := r.api.ShadowReport(tenantCtx(tenantA), "golden", minutes(90), nil)
	require.NoError(t, err)
	require.Len(t, open.StatusTimes, 1)
	require.Equal(t, intent.StateBlocked, open.StatusTimes[0].State)
	require.InDelta(t, open.To.Sub(minutes(90)).Seconds(), open.StatusTimes[0].Seconds, 1e-6)

	// A suspended intent has no dwell.
	_, err = r.api.Suspend(tenantCtx(tenantA), "golden", nil, person)
	require.NoError(t, err)
	require.Nil(t, report(t, r.api, minutes(0), minutes(10)).ShadowDwellSeconds)
}

func historyReportTenantScope(t *testing.T, st storage) {
	r := historyScenario(t, st)
	// Suspend after the window so the live dwell clock cannot change between reads.
	_, err := r.api.Suspend(tenantCtx(tenantA), "golden", nil, person)
	require.NoError(t, err)
	read := func() *ShadowReport { return report(t, r.api, minutes(25), minutes(120)) }
	want := read()
	require.Equal(t, float64(35), times(want)["SATISFIED"])
	require.Equal(t, []int64{3, 1, 2}, []int64{want.PlansRecorded, want.WouldBeBulkChanges, want.WouldBeLines})
	require.NotEmpty(t, want.Refusals)
	require.NotEmpty(t, want.OwnerStandingChanges)

	// Both journal generations can supply the opening status and in-window changes.
	for _, table := range []string{"intent_events", "intent_evaluation_events"} {
		require.NoError(t, st.raw("INSERT INTO "+table+`
			(tenant_id, intent_id, at, kind, code, epoch, claim_gen, version) VALUES
			(?, ?, ?, 'STATUS', 'CONVERGING', 1, 101, 1),
			(?, ?, ?, 'STATUS', 'BLOCKED:DEPENDENCY_UNAVAILABLE', 1, 102, 1),
			(?, ?, ?, 'OWNER_STANDING', 'OWNER_QUALIFIES', 1, 102, 1)`,
			tenantB, r.id, minutes(24), tenantB, r.id, minutes(31), tenantB, r.id, minutes(32)))
	}
	// A newer foreign lifecycle entry must not select the opening epoch.
	require.NoError(t, st.raw(`INSERT INTO intent_events (tenant_id, intent_id, at, kind, epoch)
		VALUES (?, ?, ?, 'SUSPENDED', 99)`, tenantB, r.id, minutes(24).Add(time.Second)))
	plan := r.plans()[1]
	plan.ID, plan.TenantId, plan.ClaimGen = 0, tenantB, 103
	require.NoError(t, r.api.RDB.DB(tenantCtx(tenantB)).Create(&plan).Error)
	// The queue has a single row per intent ID, so replace its empty watermark.
	require.NoError(t, st.raw(`UPDATE intent_prune_queue SET tenant_id = ?, journal_from = ?
		WHERE tenant_id = ? AND intent_id = ?`, tenantB, minutes(65), tenantA, r.id))
	require.Equal(t, want, read())
}

func historyReportRefusals(t *testing.T, st storage) {
	r := historyScenario(t, st)
	ctx := tenantCtx(tenantA)
	to := minutes(10)
	_, err := r.api.ShadowReport(ctx, "golden", minutes(10), &to)
	require.Equal(t, CodeInvalidWindow, CodeOf(err), "an empty window")
	to = minutes(5)
	_, err = r.api.ShadowReport(ctx, "golden", minutes(10), &to)
	require.Equal(t, CodeInvalidWindow, CodeOf(err), "a window ending before it begins")
	_, err = r.api.ShadowReport(ctx, "golden", time.Now().Add(time.Hour), nil)
	require.Equal(t, CodeInvalidWindow, CodeOf(err), "an open window beginning after now")

	// More entries than one report reads: refused, never summed in part.
	saved := reportEntryCap
	t.Cleanup(func() { reportEntryCap = saved })
	reportEntryCap = 9
	to = minutes(120)
	_, err = r.api.ShadowReport(ctx, "golden", minutes(0), &to)
	require.Equal(t, CodeWindowTooLarge, CodeOf(err))
	reportEntryCap = 10
	_, err = r.api.ShadowReport(ctx, "golden", minutes(0), &to)
	require.NoError(t, err, "control: exactly the cap is read")

	// A journalled status this build does not know is an error, not a guess.
	evs := eventsByID(t, r.api, tenantA, r.id)
	require.NoError(t, st.raw(`UPDATE intent_evaluation_events SET code = 'SATISFIED:NOT_A_CODE' WHERE id = ?`, evs[2].ID))
	_, err = r.api.ShadowReport(ctx, "golden", minutes(0), &to)
	require.Error(t, err)
	require.Empty(t, CodeOf(err), "not a refusal: the stored row is wrong")
	require.NoError(t, st.raw(`UPDATE intent_evaluation_events SET code = 'SATISFIED' WHERE id = ?`, evs[2].ID))

	// Another tenant has no such intent.
	_, err = r.api.ShadowReport(tenantCtx(tenantB), "golden", minutes(0), &to)
	require.Error(t, err)
}
