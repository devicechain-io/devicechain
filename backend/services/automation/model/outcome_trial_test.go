// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/ledger"
	o "github.com/devicechain-io/dc-microservice/outcome"
	"github.com/stretchr/testify/require"
)

type trialFeed struct {
	*storeSeam
	now      time.Time
	conflict bool
	settling bool
	during   func()
	after    uint64
	head     uint64
	reason   o.Reason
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
		row := o.Result{Token: target.Token, Version: target.Version, Window: o.Window{Binding: "bound"},
			Facts: o.Facts{Incarnation: 7, Value: 21, Revision: 1, ReportRevision: 1, Digest: "d", ReportDigest: "d", ReportStatus: "APPLIED", ReportedAt: f.now.Add(-time.Hour)}}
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
		a.Rows = append(a.Rows, row)
	}
	return a, nil
}

func trial(t *testing.T, st storage) (*Api, *trialFeed, func(string, int64) error) {
	f := &trialFeed{storeSeam: newStoreSeam(), now: time.Now().UTC()}
	api := st.api(f)
	api.Now = func() time.Time { return f.now }
	api.OutcomePreview = true
	const spec = `{"groupToken":"g","groupVersion":1,"deviceToken":"thermostat","profileVersion":"room@1",
	"measurement":"temp","unit":"C","scale":10,"plausibleMin":-400,"plausibleMax":600,
	"settingMeasurement":{"name":"setting","unit":"C","scale":1},"minProgress":2,"responseDeadlineSeconds":900,
	"configKey":"heat","settingUnit":"C","settingType":"LONG","direction":"DIRECT","low":200,"high":220,
	"minSetting":15,"maxSetting":25,"step":2,"maxAgeSeconds":300,"minIntervalSeconds":1800,
	"settleSeconds":60,"maxPosts":4,"maxMovement":8}`
	var p o.Profile
	require.NoError(t, json.Unmarshal([]byte(spec), &p))
	pub := func(token string, v int64) error {
		return api.PublishOutcome(tenantCtx(tenantA), o.Target{Token: token, Version: v, Spec: spec, Incarnation: 7}, p, person)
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

func TestOutcomeFifthPublication(t *testing.T) {
	_, _, pub := trial(t, sqliteStorage(t))
	for _, token := range []string{"b", "c", "d"} {
		require.NoError(t, pub(token, 1))
	}
	var refusal *Error
	require.ErrorAs(t, pub("e", 1), &refusal)
	require.Equal(t, CodeQuotaExceeded, refusal.Code)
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
