// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/ledger"
	o "github.com/devicechain-io/dc-microservice/outcome"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
)

type trialFeed struct {
	*storeSeam
	now      time.Time
	applied  time.Time
	conflict bool
	settling bool
	during   func()
	after    uint64
	head     uint64
	spec     string
	swapped  bool
	reason   o.Reason
	change   o.Reason
}

func (f *trialFeed) ObserveOutcomes(_ context.Context, b o.Batch) (o.Answer, error) {
	f.after = b.After.Sequence
	if f.during != nil {
		f.during()
	}
	if f.fail != nil {
		return o.Answer{}, f.fail
	}
	if f.reason != "" {
		return o.Answer{Position: b.After, Reason: f.reason}, nil
	}
	f.head = max(f.head, f.after+1)
	a := o.Answer{Complete: true, Position: o.Position{Subject: "s", Generation: time.Unix(1, 0).UTC(), Sequence: f.head}}
	for _, target := range b.Targets {
		row := o.Result{Token: target.Token, Version: target.Version, Window: o.Window{Binding: "bound", Frame: o.Frame{High: new(o.Watermarks)}},
			Facts: o.Facts{Incarnation: 7, Value: 21, Revision: 1, ReportRevision: 1, Digest: "d", ReportDigest: "d", ReportStatus: "APPLIED", ReportedAt: f.applied}}
		if b.After.Subject != "" {
			s := o.Sample{Exact: true, Reading: o.Reading{ID: "one", Value: 180, Unit: "C", At: f.now.Add(-time.Second), Received: f.now.Add(-time.Second)}}
			row.Window.Readings = []o.Sample{s}
			s.ID, s.At, s.Received = "two", f.now, f.now
			row.Window.Readings = append(row.Window.Readings, s)
			s.ID, s.Value = "actual", 21
			row.Window.Actual = s
			if f.settling {
				row.ReportedAt = f.now
				row.Window.Readings[0].At = f.now.Add(-time.Hour)
			}
			if f.conflict {
				row.Window.Conflict = new(row.Window.Frame)
				row.Window.Conflict.Actual.Value = 19
			}
		}
		if f.change != "" {
			row.Reason, row.Window = f.change, o.Window{}
			if f.change == o.Unavailable {
				row.Facts = o.Facts{}
			}
		}
		a.Rows = append(a.Rows, row)
	}
	return a, nil
}

func (f *trialFeed) InspectOutcomeTarget(_ context.Context, raw string) (o.Inspection, error) {
	x := o.Inspection{TrialAllowed: true, TargetDigest: "checked", Incarnation: 7}
	if f.swapped {
		x.Generation, x.TargetDigest = 1, "replacement"
	}
	return x, json.Unmarshal([]byte(raw), &x.Profile)
}

func TestOutcomeReplacementBeforePublish(t *testing.T) {
	api, f, _ := trial(t, sqliteStorage(t))
	ctx := tenantCtx(tenantA)
	x, err := api.CheckOutcome(ctx, "a", f.spec)
	require.NoError(t, err)
	require.EqualValues(t, 2, x.NextVersion)
	f.swapped = true
	_, err = api.PublishOutcome(ctx, "a", x.CanonicalSpec, x.NextVersion, x.TargetDigest, person)
	require.ErrorContains(t, err, "target changed")
}

func TestOutcomeStaleExpectedVersion(t *testing.T) {
	api, _, pub := trial(t, sqliteStorage(t))
	require.ErrorContains(t, pub("a", 1), "next outcome version")
	require.ErrorContains(t, pub("a", 3), "next outcome version")
	api.OutcomePreview = false
	require.ErrorIs(t, pub("b", 1), ErrSeamUnserved)
	require.NoError(t, api.RetireOutcome(tenantCtx(tenantA), "a", 1))
}

func trial(t *testing.T, st storage) (*Api, *trialFeed, func(string, int64) error) {
	f := &trialFeed{storeSeam: newStoreSeam(), now: time.Now().UTC()}
	f.applied = f.now.Add(-time.Hour)
	api := st.api(f)
	api.Now = func() time.Time { return f.now }
	api.OutcomePreview = true
	const spec = `{"groupToken":"g","groupVersion":1,"deviceToken":"thermostat","profileVersion":"room@1",
	"measurement":"temp","unit":"C","scale":10,"plausibleMin":-400,"plausibleMax":600,
	"settingMeasurement":{"name":"setting","unit":"C","scale":1},"minProgress":2,"responseDeadlineSeconds":900,
	"configKey":"heat","settingUnit":"C","settingType":"LONG","direction":"DIRECT","low":200,"high":220,
	"minSetting":15,"maxSetting":25,"step":2,"maxAgeSeconds":300,"minIntervalSeconds":1800,
	"settleSeconds":60,"maxPosts":4,"maxMovement":8}`
	f.spec = spec
	pub := func(token string, v int64) error {
		_, err := api.PublishOutcome(tenantCtx(tenantA), token, spec, int32(v), "checked", person)
		return err
	}
	require.NoError(t, pub("a", 1))
	return api, f, pub
}

func decisions(t *testing.T, api *Api) []OutcomeDecision {
	var rows []OutcomeDecision
	require.NoError(t, api.RDB.DB(tenantCtx(tenantA)).Order("evaluated_at, token").Find(&rows).Error)
	return rows
}

func TestOutcomeJournalBeforePosition(t *testing.T) {
	st := sqliteStorage(t)
	api, f, pub := trial(t, st)
	require.NoError(t, pub("b", 1))
	require.NoError(t, st.raw("CREATE TRIGGER reject_second BEFORE INSERT ON outcome_decisions WHEN NEW.token='b' BEGIN SELECT RAISE(ABORT,'stop'); END"))
	require.Error(t, api.tickOutcomes(tenantCtx(tenantA)))
	require.Empty(t, decisions(t, api))
	require.NoError(t, st.raw("DROP TRIGGER reject_second"))
	f.now = f.now.Add(ClaimLease)
	require.NoError(t, api.tickOutcomes(tenantCtx(tenantA)))
	require.EqualValues(t, 1, f.after)
	require.Len(t, decisions(t, api), 2)
}

func TestOutcomeOneReplicaPerMinute(t *testing.T) {
	st := sqliteStorage(t)
	api, f, _ := trial(t, st)
	other := st.api(f)
	other.Now, other.OutcomePreview = api.Now, true
	for _, pod := range []*Api{api, other} {
		require.NoError(t, pod.tickOutcomes(tenantCtx(tenantA)))
	}
	require.Len(t, decisions(t, api), 1)
}

func TestOutcomeShadowBaselineAndLatch(t *testing.T) {
	api, f, pub := trial(t, sqliteStorage(t))
	for i, action := range []string{"STEP", "STEP", "REFUSE", "REFUSE", "STEP"} {
		if i == 4 {
			require.NoError(t, pub("a", 2))
		}
		f.conflict = i == 2
		require.NoError(t, api.tickOutcomes(tenantCtx(tenantA)))
		row := decisions(t, api)[i]
		require.Equal(t, action, row.Action)
		if action == "STEP" {
			require.EqualValues(t, 23, *row.Next)
			var e trialEvidence
			require.NoError(t, json.Unmarshal([]byte(row.Evidence), &e))
			require.True(t, e.Complete)
			var profile o.Profile
			require.NoError(t, json.Unmarshal([]byte(e.Target.Spec), &profile))
			rule, err := o.Parse([]byte(e.Target.Spec), profile)
			require.NoError(t, err)
			d := o.Evaluate(rule, e.Publication.Baseline.Value, e.Result.Window.Evidence(e.Result.AppliedAt()), e.Posts, row.EvaluatedAt)
			require.Equal(t, o.Decision{Action: o.Step, Next: *row.Next}, d)
			digest := row.Digest
			row.Digest = ""
			want, err := ledger.Digest(row)
			require.NoError(t, err)
			require.Equal(t, want, digest)
		}
		f.now = f.now.Add(time.Minute)
	}
}

func TestOutcomeRefusalOutlastsTheWindow(t *testing.T) {
	api, f, pub := trial(t, sqliteStorage(t))
	ctx := tenantCtx(tenantA)
	read := func() *OutcomeEvidence {
		page, err := api.OutcomeIntents(ctx, OutcomeFilter{}, nil, 25)
		require.NoError(t, err)
		return page.Rows[0].Trial
	}
	require.NoError(t, api.tickOutcomes(ctx))
	require.Empty(t, read().Refusal)
	f.now, f.conflict = f.now.Add(time.Minute), true
	require.NoError(t, api.tickOutcomes(ctx))
	require.Equal(t, "CONFLICT", read().Refusal)
	// A day later only unanswered minutes are in the window.
	f.now, f.conflict, f.fail = f.now.Add(25*time.Hour), false, errors.New("down")
	require.NoError(t, api.tickOutcomes(ctx))
	got := read()
	require.Equal(t, map[string]int{"WAIT": 1}, got.Actions)
	require.Equal(t, "CONFLICT", got.Refusal)
	require.False(t, got.Counts)
	f.fail = nil
	require.NoError(t, pub("a", 2))
	require.Empty(t, read().Refusal)
}

func TestOutcomeFifthPublication(t *testing.T) {
	_, _, pub := trial(t, sqliteStorage(t))
	for _, token := range []string{"b", "c", "d"} {
		require.NoError(t, pub(token, 1))
	}
	var refusal *Error
	require.ErrorAs(t, pub("e", 1), &refusal)
	require.Equal(t, CodeQuotaExceeded, refusal.Code)
}

func TestOutcomeBaselineRestarts(t *testing.T) {
	api, f, _ := trial(t, sqliteStorage(t))
	for _, reason := range []o.Reason{"", "BASELINE_CHANGED", "", o.Unavailable, ""} {
		if reason == "BASELINE_CHANGED" {
			f.applied = f.applied.Add(time.Minute)
		}
		f.change = reason
		require.NoError(t, api.tickOutcomes(tenantCtx(tenantA)))
		f.now = f.now.Add(time.Minute)
	}
	rows := decisions(t, api)
	require.Equal(t, "WAIT", rows[1].Action)
	require.Equal(t, "BASELINE_CHANGED", rows[1].Reason)
	require.Equal(t, "STEP", rows[2].Action)
	require.Equal(t, "WAIT", rows[3].Action)
	require.Equal(t, "STEP", rows[4].Action)
	var changed, next trialEvidence
	require.NoError(t, json.Unmarshal([]byte(rows[1].Evidence), &changed))
	require.NoError(t, json.Unmarshal([]byte(rows[2].Evidence), &next))
	require.Equal(t, changed.Result.Facts, next.Publication.Baseline)
	require.Equal(t, changed.After, next.Publication.Head)
	require.Equal(t, changed.After.Sequence, next.Target.Start)
	require.Empty(t, next.Target.Window)
}

func TestOutcomeWaitPreservesPosition(t *testing.T) {
	api, f, _ := trial(t, sqliteStorage(t))
	f.fail = ErrSeamUnserved
	require.NoError(t, api.tickOutcomes(tenantCtx(tenantA)))
	row := decisions(t, api)[0]
	require.Equal(t, "WAIT", row.Action)
	require.Equal(t, FailSeamUnserved, row.Reason)
	f.fail, f.now = nil, f.now.Add(time.Minute)
	require.NoError(t, api.tickOutcomes(tenantCtx(tenantA)))
	require.EqualValues(t, 1, f.after)
}

func TestOutcomeStaleCompletion(t *testing.T) {
	api, f, pub := trial(t, sqliteStorage(t))
	f.during = func() {
		f.during = nil
		require.NoError(t, pub("a", 2))
	}
	require.ErrorIs(t, api.tickOutcomes(tenantCtx(tenantA)), ErrClaimLost)
	require.Empty(t, decisions(t, api))
}

func TestOutcomeGatedReset(t *testing.T) {
	api, f, _ := trial(t, sqliteStorage(t))
	held := false
	r, err := NewReconciler(api, nil, func() bool { return held })
	require.NoError(t, err)
	require.Error(t, r.Pass(t.Context()))
	held, api.OutcomePreview = true, false
	require.NoError(t, r.Pass(t.Context()))
	require.Empty(t, decisions(t, api))
	api.OutcomePreview = true
	for i, reason := range []o.Reason{o.Unavailable, o.ResetRequired, ""} {
		f.reason = reason
		require.NoError(t, r.Pass(t.Context()))
		row := decisions(t, api)[i]
		if reason != "" {
			require.Equal(t, string(reason), row.Reason)
			require.EqualValues(t, 1, f.after)
		} else {
			require.Zero(t, f.after)
		}
		f.now = f.now.Add(time.Minute)
	}
}

func TestOutcomeExpiredClaim(t *testing.T) {
	api, f, _ := trial(t, sqliteStorage(t))
	f.during = func() { f.now = f.now.Add(ClaimLease) }
	require.ErrorIs(t, api.tickOutcomes(tenantCtx(tenantA)), ErrClaimLost)
	require.Empty(t, decisions(t, api))
}

func TestOutcomeStaleDuringSettling(t *testing.T) {
	api, f, _ := trial(t, sqliteStorage(t))
	f.settling = true
	require.NoError(t, api.tickOutcomes(tenantCtx(tenantA)))
	row := decisions(t, api)[0]
	require.Equal(t, "SETTLE", row.Reason)
	var e trialEvidence
	require.NoError(t, json.Unmarshal([]byte(row.Evidence), &e))
	require.False(t, e.Complete)
}

func TestOutcomeRetire(t *testing.T) {
	api, f, publish := trial(t, sqliteStorage(t))
	ctx := tenantCtx(tenantA)
	require.NoError(t, api.tickOutcomes(ctx))
	for _, token := range []string{"b", "c", "d"} {
		require.NoError(t, publish(token, 1))
	}
	f.now = f.now.Add(time.Minute)
	f.during = func() { require.NoError(t, api.RetireOutcome(ctx, "a", 1)) }
	require.ErrorIs(t, api.tickOutcomes(ctx), ErrClaimLost)
	f.during = nil
	require.NoError(t, api.tickOutcomes(ctx))
	rows := decisions(t, api)
	require.Len(t, rows, 4)
	require.Equal(t, "a", rows[0].Token)
	require.Equal(t, "b", rows[1].Token)
	require.Error(t, publish("a", 1))
	require.NoError(t, publish("a", 2))
	require.Error(t, api.RetireOutcome(ctx, "a", 1))
	for _, token := range []string{"b", "c", "d"} {
		require.NoError(t, api.RetireOutcome(ctx, token, 1))
	}
	require.NoError(t, api.RetireOutcome(ctx, "a", 2))
	f.now = f.now.Add(time.Minute)
	f.during = func() { t.Fatal("observed after retirement") }
	require.NoError(t, api.tickOutcomes(ctx))
	f.during = nil
	require.NoError(t, publish("a", 3))
}

func TestOutcomeTrialReport(t *testing.T) {
	for _, tc := range []struct {
		name         string
		covered, gap int
		counts       bool
	}{
		{"90 percent", 1296, 1, true},
		{"89 percent", 1282, 2, false},
		{"30 minute gap", 1410, 30, true},
		{"31 minute gap", 1409, 31, false},
		{"earlier baseline", 1439, 1, true},
		{"incomplete", 1439, 1, true},
		{"last incomplete", 1439, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api, f, _ := trial(t, sqliteStorage(t))
			ctx := tenantCtx(tenantA)
			f.now = f.now.Add(24 * time.Hour)
			require.NoError(t, api.tickOutcomes(ctx))
			last := decisions(t, api)[0]
			var ev trialEvidence
			require.NoError(t, json.Unmarshal([]byte(last.Evidence), &ev))
			var rows []OutcomeDecision
			var digests []string
			for i := range 1440 {
				row, e := last, ev
				row.EvaluatedAt = f.now.Add(time.Duration(i-1439) * time.Minute)
				switch tc.name {
				case "90 percent", "89 percent":
					if i%10 == 0 || tc.name == "89 percent" && i%10 == 1 && i < 140 {
						continue
					}
				case "30 minute gap", "31 minute gap":
					if i >= 100 && i < 100+tc.gap {
						continue
					}
				case "earlier baseline":
					if i == 0 {
						e.Publication.Baseline.KeyGeneration++
					}
				case "incomplete", "last incomplete":
					if i == 0 && tc.name == "incomplete" || i == 1439 && tc.name == "last incomplete" {
						row.Action, row.Reason, row.Next, e.Complete = "WAIT", "TIME", nil, false
					}
				}
				e.Standing.Qualifies = new(i == 1439)
				raw, err := json.Marshal(e)
				require.NoError(t, err)
				row.Evidence, row.Digest = string(raw), ""
				row.Digest, err = ledger.Digest(row)
				require.NoError(t, err)
				rows = append(rows, row)
				if tc.name != "earlier baseline" || i != 0 {
					digests = append(digests, row.Digest)
				}
			}
			db := api.RDB.DB(ctx)
			require.NoError(t, db.Where("digest = ?", last.Digest).Delete(&OutcomeDecision{}).Error)
			require.NoError(t, rdb.CreateChunked(db, &rows).Error)
			rep, err := api.OutcomeTrialReport(ctx, "a", 1)
			require.NoError(t, err)
			require.Equal(t, tc.counts, rep.Counts)
			page, err := api.OutcomeIntents(ctx, OutcomeFilter{}, nil, 25)
			require.NoError(t, err)
			require.Equal(t, tc.counts, page.Rows[0].Trial.Counts)
			require.Equal(t, tc.covered, page.Rows[0].Trial.CoveredMinutes)
			require.Equal(t, tc.covered, rep.CoveredMinutes)
			require.Equal(t, tc.gap, rep.LongestGapMinutes)
			require.True(t, *rep.Standing.Qualifies)
			require.Equal(t, digests[0], rep.First.Digest)
			require.Equal(t, digests[len(digests)-1], rep.Last.Digest)
			digest, err := ledger.Digest(digests)
			require.NoError(t, err)
			require.Equal(t, digest, rep.DecisionsDigest)
			if tc.name == "incomplete" {
				require.EqualValues(t, 1, rep.Actions["WAIT"])
				require.EqualValues(t, 1, rep.Reasons["TIME"])
				again, err := api.OutcomeTrialReport(ctx, "a", 1)
				require.NoError(t, err)
				require.Equal(t, rep, again)
				f.now = f.now.Add(6 * time.Minute)
				stale, err := api.OutcomeTrialReport(ctx, "a", 1)
				require.NoError(t, err)
				require.False(t, stale.Counts)
				require.False(t, stale.Fresh)
			}
		})
	}
}

func TestOutcomeListTie(t *testing.T) { outcomeListTie(t, sqliteStorage(t)) }

func outcomeListTie(t *testing.T, st storage) {
	api, _, pub := trial(t, st)
	require.NoError(t, pub("a", 2))
	require.NoError(t, pub("b", 1))
	ctx := tenantCtx(tenantA)
	var cursor *string
	for i, want := range []outcomeKey{{"b", 1}, {"a", 2}, {"a", 1}} {
		page, err := api.OutcomeIntents(ctx, OutcomeFilter{}, cursor, 1)
		require.NoError(t, err)
		require.Len(t, page.Rows, 1)
		require.Equal(t, want, outcomeKey{page.Rows[0].Token, page.Rows[0].Version})
		require.Equal(t, i == 2, page.Rows[0].Trial == nil)
		cursor = page.NextCursor
	}
	require.Nil(t, cursor)
}

func TestOutcomeListTenant(t *testing.T) {
	api, _, _ := trial(t, sqliteStorage(t))
	page, err := api.OutcomeIntents(tenantCtx(tenantB), OutcomeFilter{}, nil, 25)
	require.NoError(t, err)
	require.Empty(t, page.Rows)
}

func TestOutcomeListFrozen(t *testing.T) {
	api, f, _, sender, last := approvedOutcome(t)
	ctx, digest := tenantCtx(tenantA), sender.got.ReviewDigest
	page, err := api.OutcomeIntents(ctx, OutcomeFilter{}, nil, 25)
	require.NoError(t, err)
	require.Equal(t, "outcome:"+digest, page.Rows[0].EvidenceDigest)
	require.NotNil(t, page.Rows[0].Approval)
	require.Equal(t, []string{"voter"}, page.Rows[0].Approval.Reviewers)
	f.now = f.now.Add(time.Minute)
	require.NoError(t, api.tickOutcomes(ctx))
	next, err := api.RequestOutcomeReview(ctx, "a", 1, "other")
	require.NoError(t, err)
	f.now, f.change = f.now.Add(time.Minute), o.BaselineChanged
	require.NoError(t, api.tickOutcomes(ctx))
	require.NoError(t, api.RevokeOutcomeApproval(ctx, digest, person))
	require.NoError(t, api.RDB.DB(ctx).Where("digest = ?", last.Digest).Delete(&OutcomeDecision{}).Error)
	api.OutcomePreview = false
	latest, err := api.OutcomeIntents(ctx, OutcomeFilter{}, nil, 25)
	require.NoError(t, err)
	require.Equal(t, "outcome:"+next.Digest, latest.Rows[0].Approval.Digest)
	old, err := api.OutcomeIntents(ctx, OutcomeFilter{ReviewDigest: &digest}, nil, 25)
	require.NoError(t, err)
	row := old.Rows[0]
	require.Equal(t, "outcome:"+digest, row.Approval.Digest)
	require.NotNil(t, row.Approval.RevokedAt)
	require.Equal(t, 0, row.Trial.CoveredMinutes)
	require.Equal(t, "BASELINE_CHANGED", row.Trial.ResetReason)
	require.Equal(t, trialMinutes, row.ReviewedEvidence.CoveredMinutes)
	require.Equal(t, page.Rows[0].ReviewedEvidence, row.ReviewedEvidence)
	wrong, err := api.OutcomeIntents(ctx, OutcomeFilter{ReviewDigest: &digest, Version: new(int32(2))}, nil, 25)
	require.NoError(t, err)
	require.Empty(t, wrong.Rows)
}
