// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"testing"
	"time"

	dmcontract "github.com/devicechain-io/dc-device-management/contract"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/deadletter"
	"github.com/devicechain-io/dc-notification-management/model"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestHeldReraiseAfterLegacyWriteToPreviousCycle(t *testing.T) {
	clock := insideQuiet
	n, api, adapter, ctx := quietFixture(t, "Europe/Berlin", quietSlots, "", &clock)
	old := clock.Add(-time.Hour)
	require.NoError(t, api.RecordNotification(ctx, "a1", "k", "MINOR", old, old))
	require.NoError(t, api.MarkCleared(ctx, "a1", "k", "MINOR", old, old.Add(time.Minute)))
	require.NoError(t, n.Notify(ctx, eventAt(dmcontract.AlarmEventRaised, "MAJOR", clock)))
	require.Len(t, heldRows(t, api, ctx), 1)
	res := api.RDB.DB(ctx).Model(&model.NotificationState{}).Where("alarm_token = ?", "a1").Update("severity", "MINOR")
	require.NoError(t, res.Error)
	require.EqualValues(t, 1, res.RowsAffected)

	policies := enabledPolicies(t, api, ctx)
	clock = quietEnds
	require.NoError(t, n.ReleaseHeld(ctx, policies, clock))
	require.Equal(t, 1, adapter.calls)
	row := mustOpen(t, api, ctx)
	require.True(t, row.NeedsSeverityCheck(), "the previous cycle cannot certify this release")
	n.SuppressionLookup = suppressionFunc(func(context.Context, []string) (map[string]SuppressionStatus, error) {
		return map[string]SuppressionStatus{"a1": {State: "ACTIVE", Severity: "MINOR"}}, nil
	})
	policies[0].EscalateAfterSeconds.Valid, policies[0].EscalateAfterSeconds.Int64 = true, 60
	clock = clock.Add(time.Minute)
	require.NoError(t, n.Escalate(ctx, row, policies, clock, 5))
	require.Equal(t, "MINOR", mustOpen(t, api, ctx).Severity)
	require.Equal(t, 1, adapter.calls)
}

func TestHeldReleaseStartsWindowAtDelivery(t *testing.T) {
	clock := insideQuiet
	n, api, _, ctx := quietFixture(t, "Europe/Berlin", quietSlots, "", &clock)
	holdOne(t, n, api, ctx, clock)
	policies := enabledPolicies(t, api, ctx)
	policies[0].EscalateAfterSeconds.Valid, policies[0].EscalateAfterSeconds.Int64 = true, 60
	clock = quietEnds
	n.adapters[model.ChannelTypeSMTP] = &funcAdapter{fn: func(int) error {
		clock = clock.Add(90 * time.Second)
		return nil
	}}
	require.NoError(t, n.ReleaseHeld(ctx, policies, clock))
	row := mustOpen(t, api, ctx)
	require.True(t, row.FirstNotifiedAt.Time.Equal(clock))
	require.True(t, row.LastNotifiedAt.Time.Equal(clock))
	require.True(t, row.EscalationBaseAt.Time.Equal(clock))
	require.False(t, escalationDue(row, policies[0], clock.Add(59*time.Second), 5))
	require.True(t, escalationDue(row, policies[0], clock.Add(time.Minute), 5))
}

func TestLateDeescalationCannotRegressSameCycleSeverity(t *testing.T) {
	clock := outsideQuiet
	n, api, adapter, ctx := quietFixture(t, "", "", "", &clock)
	raised := clock
	notify := func(kind dmcontract.AlarmEventType, severity string, offset time.Duration) {
		t.Helper()
		event := eventAt(kind, severity, raised.Add(offset))
		event.RaisedTime = raised
		require.NoError(t, n.Notify(ctx, event))
	}
	notify(dmcontract.AlarmEventRaised, "MAJOR", 0)
	notify(dmcontract.AlarmEventEscalated, "CRITICAL", 2*time.Second)
	notify(dmcontract.AlarmEventDeescalated, "MINOR", time.Second)
	states, err := api.OpenNotificationStates(ctx)
	require.NoError(t, err)
	require.Len(t, states, 1)
	require.Equal(t, "CRITICAL", states[0].Severity)
	require.Equal(t, 2, adapter.calls)

	clock = raised.Add(time.Minute)
	p := enabledPolicies(t, api, ctx)[0]
	p.Rules[0].Severity = "CRITICAL"
	p.EscalateAfterSeconds.Valid, p.EscalateAfterSeconds.Int64 = true, 10
	require.NoError(t, n.Escalate(ctx, states[0], []*model.NotificationPolicy{p}, clock, 5))
	require.Equal(t, 3, adapter.calls)

	// The scheduler's wall clock must not block a genuinely later transition.
	notify(dmcontract.AlarmEventDeescalated, "MINOR", 4*time.Second)
	notify(dmcontract.AlarmEventDeescalated, "MAJOR", 3*time.Second)
	states, err = api.OpenNotificationStates(ctx)
	require.NoError(t, err)
	require.Len(t, states, 1)
	require.Equal(t, "MINOR", states[0].Severity)
}

func TestEscalationReplansAfterSeverityChangesDuringSuppressionCheck(t *testing.T) {
	clock := outsideQuiet
	n, api, adapter, ctx := quietFixture(t, "", "", "", &clock)
	raised := clock
	require.NoError(t, api.RecordNotification(ctx, "a1", "k", "CRITICAL", raised, raised))
	policies := enabledPolicies(t, api, ctx)
	p := policies[0]
	p.Rules[0].Severity = "CRITICAL"
	p.EscalateAfterSeconds.Valid, p.EscalateAfterSeconds.Int64 = true, 10
	clock = clock.Add(time.Minute)
	open := func() *model.NotificationState {
		t.Helper()
		rows, err := api.OpenNotificationStates(ctx)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		return rows[0]
	}
	snapshot := open()
	n.SuppressionLookup = suppressionFunc(func(context.Context, []string) (map[string]SuppressionStatus, error) {
		require.NoError(t, api.TouchSeverity(ctx, "a1", "k", "MINOR", raised, raised.Add(time.Second)))
		return nil, nil
	})
	require.NoError(t, n.Escalate(ctx, snapshot, policies, clock, 5))
	current := open()
	require.Equal(t, "MINOR", current.Severity)
	require.Zero(t, current.EscalationLevel)
	require.Zero(t, adapter.calls)
	n.SuppressionLookup = nil
	p.Rules[0].Severity = "MINOR"
	require.NoError(t, n.Escalate(ctx, current, policies, clock, 5))
	require.Equal(t, 1, adapter.calls)
}

func TestHeldPoliciesShareOnlyTheirOwnDestinationResults(t *testing.T) {
	clock := insideQuiet
	n, api, recovered, ctx := quietFixture(t, "Europe/Berlin", quietSlots, "", &clock)
	n.attempts = 1
	other, err := api.CreateNotificationChannel(ctx, &model.NotificationChannelCreateRequest{
		Token: "smtp-2", ChannelType: model.ChannelTypeSMTP, Enabled: true,
		Config: strPointer(`{"host":"smtp2.example.com","from":"alarms@example.com"}`),
	})
	require.NoError(t, err)
	add := func(token, channel string) uint {
		t.Helper()
		p, err := api.CreateNotificationPolicy(ctx, &model.NotificationPolicyCreateRequest{
			Token: token, Enabled: true, QuietHoursTimezone: strPointer("Europe/Berlin"), QuietHoursSlots: &quietSlots,
			Rules: []*model.NotificationRuleCreateRequest{{
				Severity: model.SeverityAny, ChannelToken: channel, Recipients: strPointer(`["ops@x.com"]`),
			}},
		})
		require.NoError(t, err)
		return p.ID
	}
	add("shared", "smtp-1")
	skipped := add("skipped", "smtp-2")
	require.NoError(t, n.Notify(ctx, eventAt(dmcontract.AlarmEventRaised, "MAJOR", clock)))
	require.Len(t, heldRows(t, api, ctx), 3)
	require.NoError(t, api.RDB.DB(ctx).Model(&model.NotificationDeferral{}).
		Where("policy_id = ?", skipped).Update("attempts", maxReleaseAttempts-1).Error)
	timeout := &funcAdapter{fn: func(int) error { return context.DeadlineExceeded }}
	n.adapters[model.ChannelTypeSMTP] = timeout
	policies := enabledPolicies(t, api, ctx)
	clock = quietEnds
	pass := &tenantPass{deadline: time.Now().Add(time.Minute), timedOut: map[uint]bool{other.ID: true}}
	require.Error(t, n.ReleaseHeld(context.WithValue(ctx, tenantPassKey{}, pass), policies, clock))
	require.Equal(t, 1, timeout.calls)
	rows := heldRows(t, api, ctx)
	require.Len(t, rows, 3)
	for _, row := range rows {
		if row.PolicyId == skipped {
			require.Equal(t, maxReleaseAttempts-1, row.Attempts)
			require.False(t, row.LeaseUntil.Valid)
		} else {
			require.Equal(t, 1, row.Attempts, "both contributors share the failed send")
		}
	}
	n.adapters[model.ChannelTypeSMTP] = recovered
	require.NoError(t, n.ReleaseHeld(ctx, policies, clock.Add(time.Second)))
	require.Equal(t, 1, recovered.calls)
	require.Len(t, heldRows(t, api, ctx), 2)
}

// One policy's success must not delete another policy's held page that was skipped.
func TestHeldPolicyKeepsItsPageWhenAnotherPolicyDelivered(t *testing.T) {
	clock := insideQuiet
	n, api, ok, ctx := quietFixture(t, "Europe/Berlin", quietSlots, "", &clock)
	n.attempts = 1
	other, err := api.CreateNotificationChannel(ctx, &model.NotificationChannelCreateRequest{
		Token: "smtp-2", ChannelType: model.ChannelTypeSMTP, Enabled: true,
		Config: strPointer(`{"host":"smtp2.example.com","from":"alarms@example.com"}`),
	})
	require.NoError(t, err)
	skipped, err := api.CreateNotificationPolicy(ctx, &model.NotificationPolicyCreateRequest{
		Token: "skipped", Enabled: true, QuietHoursTimezone: strPointer("Europe/Berlin"), QuietHoursSlots: &quietSlots,
		Rules: []*model.NotificationRuleCreateRequest{{
			Severity: model.SeverityAny, ChannelToken: "smtp-2", Recipients: strPointer(`["ops@x.com"]`),
		}},
	})
	require.NoError(t, err)
	require.NoError(t, n.Notify(ctx, eventAt(dmcontract.AlarmEventRaised, "MAJOR", clock)))
	require.Len(t, heldRows(t, api, ctx), 2)
	policies := enabledPolicies(t, api, ctx)
	clock = quietEnds
	pass := &tenantPass{deadline: time.Now().Add(time.Minute), timedOut: map[uint]bool{other.ID: true}}
	require.NoError(t, n.ReleaseHeld(context.WithValue(ctx, tenantPassKey{}, pass), policies, clock))
	require.Equal(t, 1, ok.calls)
	rows := heldRows(t, api, ctx)
	require.Len(t, rows, 1, "only the policy that was skipped keeps its page")
	require.Equal(t, skipped.ID, rows[0].PolicyId)
	require.Zero(t, rows[0].Attempts)
	require.False(t, rows[0].LeaseUntil.Valid)
}

func TestLegacySeverityWriteRequiresRepairBeforeRouting(t *testing.T) {
	clock := outsideQuiet
	n, api, adapter, ctx := quietFixture(t, "", "", "", &clock)
	raised := clock
	latest := raised.Add(3 * time.Second)
	record := func() *model.NotificationState {
		t.Helper()
		row, err := api.RecordPagedFrom(ctx, "a1", "k", "CRITICAL", raised, latest, nil,
			model.AlarmSource{DeviceName: "pump"}, latest, latest)
		require.NoError(t, err)
		return row
	}
	record()
	legacy := func() *model.NotificationState {
		t.Helper()
		// Pre-ordering TouchSeverity only guarded the cycle.
		require.NoError(t, api.RDB.DB(ctx).Model(&model.NotificationState{}).Where("alarm_token = ?", "a1").
			Where("(cycle_raised_at IS NULL OR cycle_raised_at = ?)", raised).Update("severity", "MINOR").Error)
		rows, err := api.OpenNotificationStates(ctx)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.True(t, rows[0].NeedsSeverityCheck())
		return rows[0]
	}
	legacy()
	// A v1.16 pod's severity-only write may be a genuine newer de-escalation. Replaying the
	// older ordered event must not erase it; only the owner can settle which is current.
	replayed := record()
	require.Equal(t, "MINOR", replayed.Severity, "an older replay must not undo a legacy de-escalation")
	require.True(t, replayed.NeedsSeverityCheck(), "the disagreement stays visible until reconciled")
	dirty := legacy()
	clock = raised.Add(time.Minute)
	policies := enabledPolicies(t, api, ctx)
	policies[0].EscalateAfterSeconds.Valid, policies[0].EscalateAfterSeconds.Int64 = true, 10
	open := func() *model.NotificationState {
		t.Helper()
		rows, err := api.OpenNotificationStates(ctx)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		return rows[0]
	}
	// The owner cannot be asked: the reminder still goes out, routed at the stored severity
	// (an unavailable owner must not silence reminders), and the row stays unverified.
	policies[0].Rules[0].Severity = "MINOR"
	require.NoError(t, n.Escalate(ctx, dirty, policies, clock, 5))
	require.Equal(t, 1, adapter.calls)
	unverified := open()
	require.True(t, unverified.NeedsSeverityCheck(), "a failed lookup must not certify the stored severity")
	require.Equal(t, 1, unverified.EscalationLevel)

	// The owner answers: the row is reconciled and nothing is sent from the unverified plan.
	n.SuppressionLookup = suppressionFunc(func(context.Context, []string) (map[string]SuppressionStatus, error) {
		return map[string]SuppressionStatus{"a1": {State: "ACTIVE", Severity: "CRITICAL"}}, nil
	})
	policies[0].Rules[0].Severity = "CRITICAL"
	clock = clock.Add(time.Minute)
	require.NoError(t, n.Escalate(ctx, unverified, policies, clock, 5))
	require.Equal(t, 1, adapter.calls)
	settled := open()
	require.False(t, settled.NeedsSeverityCheck())
	require.Equal(t, "CRITICAL", settled.Severity)
	require.True(t, settled.SeverityCheckedAt.Time.Equal(clock.UTC().Truncate(time.Microsecond)), "checked at the lookup")
	require.True(t, settled.SeverityAt.Time.Equal(latest.UTC().Truncate(time.Microsecond)), "the event clock is not invented")
	require.NoError(t, n.Escalate(ctx, settled, policies, clock, 5))
	require.Equal(t, 2, adapter.calls)
}

func TestLegacyReleaseLeaseSurvivesCurrentPolicyEdit(t *testing.T) {
	clock := insideQuiet
	n, api, other, ctx := quietFixture(t, "Europe/Berlin", quietSlots, "", &clock)
	holdOne(t, n, api, ctx, clock)
	clock = time.Now().UTC().Add(time.Second)
	if clock.Before(quietEnds) {
		clock = quietEnds
	}
	due, err := v17DueDeferrals(api.RDB.DB(ctx), clock, releaseBatch)
	require.NoError(t, err)
	require.Len(t, due, 1)
	until := clock.Add(time.Minute)
	won, err := v17LeaseDeferral(api.RDB.DB(ctx), due[0], until)
	require.NoError(t, err)
	require.True(t, won)

	req := &model.NotificationPolicyUpdateRequest{}
	req.QuietHoursTimezone.Set, req.QuietHoursSlots.Set = true, true
	_, err = api.UpdateNotificationPolicy(ctx, "p1", req, nil)
	require.NoError(t, err)
	policies := enabledPolicies(t, api, ctx)
	clock = until.Add(-time.Second)
	require.NoError(t, n.ReleaseHeld(ctx, policies, clock))
	require.Zero(t, other.calls, "a second sender broke the legacy lease")
	require.Len(t, heldRows(t, api, ctx), 1)

	// The legacy sender crashed before finishing.
	clock = until
	require.NoError(t, n.ReleaseHeld(ctx, policies, clock))
	require.Equal(t, 1, other.calls)
	require.Empty(t, heldRows(t, api, ctx))
}

func TestMemoizedTimeoutDoesNotExhaustUnattemptedHeldPage(t *testing.T) {
	clock := insideQuiet
	n, api, recovered, ctx := quietFixture(t, "Europe/Berlin", quietSlots, "", &clock)
	n.attempts = 1
	ms := &core.Microservice{InstanceId: "test", FunctionalArea: "notification-management"}
	ms.UseMetricsRegistry(prometheus.NewRegistry())
	dead := &deadRecorder{}
	n.UseDeadLetters(deadletter.NewProducer(ms).NewSink(dead))

	probe := eventAt(dmcontract.AlarmEventRaised, "MAJOR", clock)
	probe.AlarmToken = "probe"
	require.NoError(t, n.Notify(ctx, probe))
	holdOne(t, n, api, ctx, clock)
	held := heldRows(t, api, ctx)[0]
	require.NoError(t, api.RDB.DB(ctx).Model(held).Update("attempts", maxReleaseAttempts-1).Error)

	timeout := &funcAdapter{fn: func(int) error { return context.DeadlineExceeded }}
	n.adapters[model.ChannelTypeSMTP] = timeout
	policies := enabledPolicies(t, api, ctx)
	clock = quietEnds
	pass := &tenantPass{deadline: time.Now().Add(time.Minute), timedOut: make(map[uint]bool)}
	require.Error(t, n.ReleaseHeld(context.WithValue(ctx, tenantPassKey{}, pass), policies, clock))
	require.Equal(t, 1, timeout.calls)
	require.Empty(t, dead.msgs)
	rows := heldRows(t, api, ctx)
	require.Len(t, rows, 1)
	require.Equal(t, maxReleaseAttempts-1, rows[0].Attempts)

	// The failed probe is in backoff. Only the skipped alarm should send.
	n.adapters[model.ChannelTypeSMTP] = recovered
	clock = clock.Add(time.Second)
	require.NoError(t, n.ReleaseHeld(ctx, policies, clock))
	require.Equal(t, 1, recovered.calls)
	require.Empty(t, heldRows(t, api, ctx))
	require.Empty(t, dead.msgs)
}

// Policy A delivers, policy B was skipped, and handing B's deferral back fails. A's page is
// out: its deferral must still be removed and the page recorded, or A is sent again when
// its lease ends, with no throttle or escalation basis kept for the first send.
func TestFailedRetryWriteStillSettlesTheDeliveredPolicy(t *testing.T) {
	clock := insideQuiet
	n, api, _, ctx := quietFixture(t, "Europe/Berlin", quietSlots, "", &clock)
	n.attempts = 1
	other, err := api.CreateNotificationChannel(ctx, &model.NotificationChannelCreateRequest{
		Token: "smtp-2", ChannelType: model.ChannelTypeSMTP, Enabled: true,
		Config: strPointer(`{"host":"smtp2.example.com","from":"alarms@example.com"}`),
	})
	require.NoError(t, err)
	skipped, err := api.CreateNotificationPolicy(ctx, &model.NotificationPolicyCreateRequest{
		Token: "skipped", Enabled: true, QuietHoursTimezone: strPointer("Europe/Berlin"), QuietHoursSlots: &quietSlots,
		Rules: []*model.NotificationRuleCreateRequest{{
			Severity: model.SeverityAny, ChannelToken: "smtp-2", Recipients: strPointer(`["ops@x.com"]`),
		}},
	})
	require.NoError(t, err)
	require.NoError(t, n.Notify(ctx, eventAt(dmcontract.AlarmEventRaised, "MAJOR", clock)))
	require.Len(t, heldRows(t, api, ctx), 2)

	// Every deferral write after the send fails, once.
	armed := false
	sent := &funcAdapter{fn: func(int) error { armed = true; return nil }}
	n.adapters[model.ChannelTypeSMTP] = sent
	require.NoError(t, api.RDB.DB(ctx).Callback().Update().Before("gorm:update").
		Register("test:fail-deferral-return", func(tx *gorm.DB) {
			if armed && tx.Statement.Table == "notification_deferrals" {
				armed = false
				_ = tx.AddError(errors.New("store unavailable"))
			}
		}))

	policies := enabledPolicies(t, api, ctx)
	clock = quietEnds
	pass := &tenantPass{deadline: time.Now().Add(time.Minute), timedOut: map[uint]bool{other.ID: true}}
	require.Error(t, n.ReleaseHeld(context.WithValue(ctx, tenantPassKey{}, pass), policies, clock))
	require.Equal(t, 1, sent.calls)
	rows := heldRows(t, api, ctx)
	require.Len(t, rows, 1, "the delivered policy's deferral is removed despite the other's failed write")
	require.Equal(t, skipped.ID, rows[0].PolicyId)
	states, err := api.OpenNotificationStates(ctx)
	require.NoError(t, err)
	require.Len(t, states, 1, "the page that went out is recorded")
	require.Equal(t, 1, states[0].NotifyCount)
}

// Every open row from before the upgrade is unverified, so a scheduler pass must check
// them from its batched owner lookup, not with one lookup per alarm.
func TestUnverifiedRowIsCheckedFromThePassBatch(t *testing.T) {
	clock := outsideQuiet
	n, api, adapter, ctx := quietFixture(t, "", "", "", &clock)
	require.NoError(t, api.RecordNotification(ctx, "a1", "k", "MAJOR", clock, clock))
	require.NoError(t, api.RDB.DB(ctx).Model(&model.NotificationState{}).Where("alarm_token = ?", "a1").
		Update("severity", "MINOR").Error) // v1.16 TouchSeverity
	row := mustOpen(t, api, ctx)
	require.True(t, row.NeedsSeverityCheck())
	n.SuppressionLookup = suppressionFunc(func(context.Context, []string) (map[string]SuppressionStatus, error) {
		t.Fatal("the pass already asked the owner")
		return nil, nil
	})
	p := enabledPolicies(t, api, ctx)[0]
	p.EscalateAfterSeconds.Valid, p.EscalateAfterSeconds.Int64 = true, 10
	clock = clock.Add(time.Minute)
	pass := &tenantPass{deadline: time.Now().Add(time.Minute),
		statuses: map[string]SuppressionStatus{"a1": {State: "ACTIVE", Severity: "WARNING"}}}
	require.NoError(t, n.Escalate(context.WithValue(ctx, tenantPassKey{}, pass), row,
		[]*model.NotificationPolicy{p}, clock, 5))
	require.Zero(t, adapter.calls)
	settled := mustOpen(t, api, ctx)
	require.False(t, settled.NeedsSeverityCheck())
	require.Equal(t, "WARNING", settled.Severity)
}

func TestLegacyWriteRestoringOrderedSeverityStillChecksOwner(t *testing.T) {
	clock := outsideQuiet
	n, api, adapter, ctx := quietFixture(t, "", "", "", &clock)
	raised := clock
	require.NoError(t, api.RecordNotification(ctx, "a1", "k", "MAJOR", raised, raised))
	// T3 restores T1's value before the T2 escalation reaches this writer.
	db := api.RDB.DB(ctx)
	res := db.Model(&model.NotificationState{}).Where("alarm_token = ?", "a1").Update("severity", "MAJOR")
	require.NoError(t, res.Error)
	require.EqualValues(t, 1, res.RowsAffected)
	require.NoError(t, api.RecordNotification(ctx, "a1", "k", "CRITICAL", raised, raised.Add(time.Second)))
	row := mustOpen(t, api, ctx)
	require.False(t, row.NeedsSeverityCheck(), "no local evidence of the T3 write")
	require.Equal(t, "CRITICAL", row.Severity)
	p := enabledPolicies(t, api, ctx)[0]
	require.NoError(t, db.Model(&model.NotificationPolicy{}).Where("id = ?", p.ID).Update("escalate_after_seconds", 10).Error)
	require.NoError(t, db.Model(&model.NotificationRule{}).Where("policy_id = ?", p.ID).Update("severity", "MAJOR").Error)
	calls := 0
	n.SuppressionLookup = suppressionFunc(func(_ context.Context, tokens []string) (map[string]SuppressionStatus, error) {
		calls++
		require.Equal(t, []string{"a1"}, tokens)
		return map[string]SuppressionStatus{"a1": {State: "ACTIVE", Severity: "MAJOR"}}, nil
	})
	clock = clock.Add(time.Minute)
	s := &EscalationScheduler{Api: api, Notifier: n, defaultMax: 5}
	require.False(t, s.serveTenant(ctx, "acme", nil).failed)
	require.Equal(t, 1, calls, "look up even when the stored severity matches no rule")
	require.Equal(t, "MAJOR", mustOpen(t, api, ctx).Severity)
	require.Zero(t, adapter.calls)
	require.False(t, s.serveTenant(ctx, "acme", nil).failed)
	require.Equal(t, 1, adapter.calls)
}

func TestBatchedClearPreventsReminderWhenLifecycleLookupFails(t *testing.T) {
	clock := outsideQuiet
	n, api, adapter, ctx := quietFixture(t, "", "", "", &clock)
	require.NoError(t, api.RecordNotification(ctx, "a1", "k", "MAJOR", clock, clock))
	n.AlarmLookup = &fakeAlarmLookup{err: context.DeadlineExceeded}
	policies := enabledPolicies(t, api, ctx)
	policies[0].EscalateAfterSeconds.Valid, policies[0].EscalateAfterSeconds.Int64 = true, 10
	clock = clock.Add(time.Minute)
	pass := &tenantPass{statuses: map[string]SuppressionStatus{"a1": {State: "CLEARED"}}}
	require.NoError(t, n.Escalate(context.WithValue(ctx, tenantPassKey{}, pass), mustOpen(t, api, ctx), policies, clock, 5))
	require.Zero(t, adapter.calls)
	rows, err := api.NotificationStatesByAlarmToken(ctx, []string{"a1"})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.True(t, rows[0].ClearedAt.Valid)
	require.Zero(t, rows[0].EscalationLevel)
}

func TestUnverifiedEscalationDecisionsAndClaims(t *testing.T) {
	for _, reason := range []string{"unavailable", "missing", "invalid"} {
		t.Run(reason, func(t *testing.T) {
			clock := outsideQuiet
			n, api, adapter, ctx := quietFixture(t, "", "", "", &clock)
			ms := &core.Microservice{InstanceId: "test", FunctionalArea: "notification-management"}
			ms.UseMetricsRegistry(prometheus.NewRegistry())
			n.unverified = NewNotifyMetrics(ms).unverified
			require.NoError(t, api.RecordNotification(ctx, "a1", "k", "MAJOR", clock, clock))
			require.NoError(t, api.RDB.DB(ctx).Model(&model.NotificationState{}).Where("alarm_token = ?", "a1").
				Update("severity", "MINOR").Error)
			row := mustOpen(t, api, ctx)
			policies := enabledPolicies(t, api, ctx)
			policies[0].EscalateAfterSeconds.Valid, policies[0].EscalateAfterSeconds.Int64 = true, 10
			clock = clock.Add(time.Minute)
			calls := 0
			n.SuppressionLookup = suppressionFunc(func(context.Context, []string) (map[string]SuppressionStatus, error) {
				calls++
				switch reason {
				case "unavailable":
					return nil, context.DeadlineExceeded
				case "missing":
					return nil, nil
				default:
					return map[string]SuppressionStatus{"a1": {State: "ACTIVE", Severity: "unknown"}}, nil
				}
			})
			// Two replicas read the same row. Both decide to page, only one wins.
			for range 2 {
				require.NoError(t, n.Escalate(ctx, row, policies, clock, 1))
			}
			require.Equal(t, 2, calls)
			require.Equal(t, 1, adapter.calls)
			require.Equal(t, 2.0, testutil.ToFloat64(n.unverified.WithLabelValues(reason, "decision")))
			require.Equal(t, 1.0, testutil.ToFloat64(n.unverified.WithLabelValues(reason, "claim")))
			clock = clock.Add(time.Minute)
			capped := mustOpen(t, api, ctx)
			require.True(t, capped.NeedsSeverityCheck())
			require.NoError(t, n.Escalate(ctx, capped, policies, clock, 1))
			require.Equal(t, 2, calls, "a capped alarm gets no next-pass verification")
			require.Equal(t, 1, adapter.calls)
		})
	}
}
