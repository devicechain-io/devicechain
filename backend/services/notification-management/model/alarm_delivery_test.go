// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
)

func TestSeverityOrderWithoutDeviceFacts(t *testing.T) {
	api, ctx := newTestApi(t), tenantCtx("A")
	raised := time.Now().UTC().Truncate(time.Microsecond)
	later := raised.Add(time.Minute)
	require.NoError(t, api.RecordNotification(ctx, "a1", "k", "CRITICAL", raised, later))
	require.NoError(t, api.TouchSeverity(ctx, "a1", "k", "MINOR", raised, raised.Add(time.Second)))
	rows, err := api.OpenNotificationStates(ctx)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "CRITICAL", rows[0].Severity)

	// A held page can finish after a de-escalation and still describe an older event.
	require.NoError(t, api.TouchSeverity(ctx, "a1", "k", "MINOR", raised, later.Add(time.Second)))
	row, err := api.RecordPagedFrom(ctx, "a1", "k", "CRITICAL", raised, later.Add(time.Hour),
		nil, AlarmSource{}, later, later.Add(time.Hour))
	require.NoError(t, err)
	require.Equal(t, "MINOR", row.Severity)
	require.Equal(t, 2, row.NotifyCount)
}

func TestSeverityArrivesBeforePageAndSurvivesLegacyOverwrite(t *testing.T) {
	api, ctx := newTestApi(t), tenantCtx("A")
	at := testCycle.Add(3 * time.Second)
	touch := func(severity string, when time.Time) {
		t.Helper()
		require.NoError(t, api.TouchSeverity(ctx, "a", "k", severity, testCycle, when))
	}
	touch("MINOR", at)
	require.Empty(t, openTokens(t, api, ctx))
	require.NoError(t, api.RecordNotification(ctx, "a", "k", "MAJOR", testCycle, testCycle))
	row := mustState(t, api, ctx, "a")
	require.Equal(t, "MINOR", row.Severity)
	require.True(t, row.SeverityAt.Time.Equal(at))
	require.False(t, row.NeedsSeverityCheck())

	// A legacy writer doesn't advance the clock. An unrelated event in
	// the same database microsecond must not become the ordered value.
	require.NoError(t, api.RDB.DB(ctx).Model(&NotificationState{}).Where("alarm_token = ?", "a").
		Where("(cycle_raised_at IS NULL OR cycle_raised_at = ?)", testCycle).Update("severity", "WARNING").Error)
	dirty := mustState(t, api, ctx, "a")
	require.True(t, dirty.NeedsSeverityCheck())
	touch("MAJOR", at.Add(123*time.Nanosecond))
	require.Equal(t, "WARNING", mustState(t, api, ctx, "a").Severity)
	// Replaying the exact ordered event must NOT undo the legacy write: it may be a
	// genuine newer de-escalation, and only the owner can settle it.
	touch("MINOR", at)
	require.Equal(t, "WARNING", mustState(t, api, ctx, "a").Severity)
	require.True(t, mustState(t, api, ctx, "a").SeverityUnverified, "the evidence is kept")
	// The touches recorded that evidence, so the snapshot read before them is refused.
	require.NoError(t, api.ReconcileSeverity(ctx, dirty, "MINOR", at.Add(time.Second)))
	require.Equal(t, "WARNING", mustState(t, api, ctx, "a").Severity)
	// A current one settles it. The answer's time is kept apart from the event clock.
	observed := at.Add(10 * time.Second)
	require.NoError(t, api.ReconcileSeverity(ctx, mustState(t, api, ctx, "a"), "WARNING", observed))
	settled := mustState(t, api, ctx, "a")
	require.Equal(t, "WARNING", settled.Severity)
	require.False(t, settled.NeedsSeverityCheck())
	require.True(t, settled.SeverityAt.Time.Equal(at))
	require.True(t, settled.SeverityCheckedAt.Time.Equal(observed))
	// An event from before the answer may or may not be reflected in it: ask again.
	touch("MAJOR", at.Add(5*time.Second))
	require.True(t, mustState(t, api, ctx, "a").NeedsSeverityCheck())
	require.NoError(t, api.ReconcileSeverity(ctx, mustState(t, api, ctx, "a"), "WARNING", observed.Add(time.Second)))
	touch("MAJOR", observed.Add(2*time.Second))
	after := mustState(t, api, ctx, "a")
	require.Equal(t, "MAJOR", after.Severity)
	require.False(t, after.NeedsSeverityCheck())
}

func TestPruneKeepsAPendingSeverityForANewCycle(t *testing.T) {
	api, ctx := newTestApi(t), tenantCtx("A")
	require.NoError(t, api.RecordNotification(ctx, "a", "k", "MAJOR", testCycle, testCycle))
	require.NoError(t, api.MarkCleared(ctx, "a", "k", "MAJOR", testCycle, testCycle.Add(time.Second)))
	raised := testCycle.Add(time.Hour)
	require.NoError(t, api.TouchSeverity(ctx, "a", "k", "MINOR", raised, raised.Add(time.Second)))
	cutoff := testCycle.Add(30 * time.Minute) // the clear is older than this, the pending severity is not
	n, err := api.PruneResolvedStates(ctx, cutoff)
	require.NoError(t, err)
	require.Zero(t, n, "the new cycle's pending severity must survive the sweep")
	require.Equal(t, "MINOR", mustState(t, api, ctx, "a").OrderedSeverity)
	// An abandoned pending severity (itself older than the cutoff) is still pruned.
	n, err = api.PruneResolvedStates(ctx, raised.Add(time.Hour))
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
}

func TestPendingCycleSeverityExcludesAnOpenPagedRow(t *testing.T) {
	api, ctx := newTestApi(t), tenantCtx("A")
	require.NoError(t, api.RecordNotification(ctx, "a", "k", "MAJOR", testCycle, testCycle))
	require.Equal(t, []string{"a"}, openTokens(t, api, ctx))
	// The clear has not arrived, yet a later cycle's de-escalation did: the row is not an
	// escalation candidate until that cycle's first page is recorded.
	raised := testCycle.Add(time.Minute)
	require.NoError(t, api.TouchSeverity(ctx, "a", "k", "MINOR", raised, raised.Add(time.Second)))
	require.Empty(t, openTokens(t, api, ctx))
}

func TestClaimChecksSeveritySnapshot(t *testing.T) {
	for _, change := range []string{"value", "time", "null-to-time", "unchanged-null"} {
		t.Run(change, func(t *testing.T) {
			api, ctx := newTestApi(t), tenantCtx("A")
			require.NoError(t, api.RecordNotification(ctx, "a", "k", "MAJOR", testCycle, testCycle))
			update := func(column string, value any) {
				t.Helper()
				require.NoError(t, api.RDB.DB(ctx).Model(&NotificationState{}).
					Where("alarm_token = ?", "a").Update(column, value).Error)
			}
			if change == "null-to-time" || change == "unchanged-null" {
				update("severity_at", nil)
			}
			read := mustState(t, api, ctx, "a")
			switch change {
			case "value":
				update("severity", "MINOR")
			case "time", "null-to-time":
				update("severity_at", testCycle.Add(time.Second))
			}
			won, err := api.ClaimEscalation(ctx, read, testCycle.Add(time.Minute))
			require.NoError(t, err)
			require.Equal(t, change == "unchanged-null", won)
		})
	}
}

func TestDeescalationBeforeReraisePageKeepsThrottleAndDoesNotEscalate(t *testing.T) {
	api, ctx := newTestApi(t), tenantCtx("A")
	require.NoError(t, api.RecordNotification(ctx, "a", "k", "MAJOR", testCycle, testCycle))
	require.NoError(t, api.MarkCleared(ctx, "a", "k", "MAJOR", testCycle, testCycle.Add(time.Second)))
	raised := testCycle.Add(time.Minute)
	require.NoError(t, api.TouchSeverity(ctx, "a", "k", "MINOR", raised, raised.Add(time.Second)))
	before := mustState(t, api, ctx, "a")
	require.True(t, before.ClearedAt.Valid)
	require.True(t, before.LastNotifiedAt.Time.Equal(testCycle))
	require.Empty(t, openTokens(t, api, ctx))
	require.NoError(t, api.RecordNotification(ctx, "a", "k", "MAJOR", raised, raised))
	after := mustState(t, api, ctx, "a")
	require.Equal(t, "MINOR", after.Severity)
	require.True(t, after.SeverityAt.Time.Equal(raised.Add(time.Second)))
	require.False(t, after.NeedsSeverityCheck())
	require.Equal(t, 1, after.NotifyCount)
}

func TestReturnUnattemptedDeferralRequiresEventAndLease(t *testing.T) {
	for _, replace := range []bool{true, false} {
		name := "later lease"
		if replace {
			name = "replacement event"
		}
		t.Run(name, func(t *testing.T) {
			api, ctx := newTestApi(t), tenantCtx("A")
			now := testCycle
			hold := func(at time.Time) {
				t.Helper()
				require.NoError(t, api.DeferNotifications(ctx, []*NotificationDeferral{{
					AlarmToken: "alarm", PolicyId: 1, AlarmKey: "k", OccurredTime: at,
					ReleaseAt: at, Event: datatypes.JSON(`{}`),
				}}))
			}
			read := func() *NotificationDeferral {
				t.Helper()
				rows, err := api.NotificationDeferralsByAlarmToken(ctx, []string{"alarm"})
				require.NoError(t, err)
				require.Len(t, rows, 1)
				return rows[0]
			}
			lease := func(at time.Time, duration time.Duration) {
				t.Helper()
				won, err := api.LeaseNotificationDeferral(ctx, read(), duration, func() time.Time { return at })
				require.NoError(t, err)
				require.True(t, won)
			}
			hold(now)
			until := now.Add(time.Minute)
			lease(now, time.Minute)
			stale := read()
			if replace {
				// Same deadline isolates the event guard from the lease guard.
				hold(now.Add(time.Second))
				lease(now.Add(time.Second), time.Minute-time.Second)
			} else {
				lease(until, time.Minute)
			}
			current := read()
			require.Equal(t, stale.ID, current.ID)
			require.NoError(t, api.ReturnUnattemptedDeferral(ctx, stale, now))
			require.Equal(t, current, read())
		})
	}
}

func TestPolicyEditShortensOnlyKnownHolds(t *testing.T) {
	api, ctx := newTestApi(t), tenantCtx("A")
	p, err := api.CreateNotificationPolicy(ctx, &NotificationPolicyCreateRequest{Token: "ops", Enabled: true})
	require.NoError(t, err)
	now := time.Now().UTC().Truncate(time.Microsecond)
	for alarm, release := range map[string]time.Time{"leased": now, "waiting": now.Add(time.Hour)} {
		require.NoError(t, api.DeferNotifications(ctx, []*NotificationDeferral{{
			AlarmToken: alarm, PolicyId: p.ID, AlarmKey: "k", OccurredTime: now,
			ReleaseAt: release, Event: datatypes.JSON(`{}`),
		}}))
	}
	// A legacy sender writes only release_at.
	until := now.Add(time.Minute)
	require.NoError(t, api.RDB.DB(ctx).Model(&NotificationDeferral{}).
		Where("alarm_token = ?", "leased").Update("release_at", until).Error)
	req := &NotificationPolicyUpdateRequest{}
	req.QuietHoursTimezone.Set, req.QuietHoursSlots.Set = true, true
	_, err = api.UpdateNotificationPolicy(ctx, "ops", req, nil)
	require.NoError(t, err)
	due, err := api.DueNotificationDeferrals(ctx, until.Add(-time.Second), 10)
	require.NoError(t, err)
	require.Len(t, due, 1)
	require.Equal(t, "waiting", due[0].AlarmToken)
	due, err = api.DueNotificationDeferrals(ctx, until, 10)
	require.NoError(t, err)
	require.Len(t, due, 2)
}

func TestScopedPolicySearchIsolatesCountResultsAndPreloads(t *testing.T) {
	api := newTestApi(t)
	a, b := tenantCtx("A"), tenantCtx("B")
	seed := func(ctx context.Context, token, channel, recipients string) *NotificationPolicy {
		t.Helper()
		_, err := api.CreateNotificationChannel(ctx, &NotificationChannelCreateRequest{
			Token: channel, ChannelType: ChannelTypeSMTP, Enabled: true,
			Config: strPtr(`{"host":"smtp.example.com","from":"alarms@example.com"}`),
		})
		require.NoError(t, err)
		p, err := api.CreateNotificationPolicy(ctx, &NotificationPolicyCreateRequest{
			Token: token, Enabled: true, Rules: []*NotificationRuleCreateRequest{{
				Severity: "MAJOR", ChannelToken: channel, Recipients: &recipients,
			}},
		})
		require.NoError(t, err)
		// Scoped authoring is disabled. Seed the persisted scope directly.
		require.NoError(t, api.RDB.DB(ctx).Model(&NotificationPolicy{}).
			Where("id = ?", p.ID).Update("device_type_token_v2", "pump").Error)
		return p
	}
	own := seed(a, "ops", "local", `["a@example.com"]`)
	foreign := seed(b, "ops", "remote", `["b@example.com"]`)
	seed(b, "extra", "other", `["other@example.com"]`)
	_, err := api.CreateNotificationPolicy(a, &NotificationPolicyCreateRequest{Token: "unscoped", Enabled: true})
	require.NoError(t, err)

	// A foreign rule pointing at A must disappear. An A rule pointing at B
	// must survive without resolving B's channel.
	remote := foreign.Rules[0].ChannelId
	require.NoError(t, api.RDB.DB(b).Create(&NotificationRule{PolicyId: own.ID, ChannelId: remote, Severity: "MINOR"}).Error)
	require.NoError(t, api.RDB.DB(a).Create(&NotificationRule{PolicyId: own.ID, ChannelId: remote, Severity: "CRITICAL"}).Error)
	check := func(p *NotificationPolicy) {
		t.Helper()
		require.Equal(t, own.ID, p.ID)
		require.Equal(t, "A", p.TenantId)
		require.Len(t, p.Rules, 2)
		require.ElementsMatch(t, []uint{own.Rules[0].ChannelId, remote}, []uint{p.Rules[0].ChannelId, p.Rules[1].ChannelId})
		for _, rule := range p.Rules {
			require.Equal(t, "A", rule.TenantId)
			if rule.ChannelId == remote {
				require.Nil(t, rule.Channel)
				continue
			}
			require.NotNil(t, rule.Channel)
			require.Equal(t, "local", rule.Channel.Token)
			require.Equal(t, "A", rule.Channel.TenantId)
			require.NotNil(t, rule.Recipients)
			require.JSONEq(t, `["a@example.com"]`, string(*rule.Recipients))
		}
	}
	criteria := NotificationPolicySearchCriteria{DeviceTypeToken: strPtr("pump")}
	page, err := api.NotificationPolicies(a, criteria)
	require.NoError(t, err)
	require.EqualValues(t, 1, page.Pagination.TotalRecords)
	require.Len(t, page.Results, 1)
	check(&page.Results[0])
	byToken, err := api.NotificationPoliciesByToken(a, []string{"ops"})
	require.NoError(t, err)
	require.Len(t, byToken, 1)
	check(byToken[0])
	ids := []uint{own.ID, foreign.ID}
	byID, err := api.NotificationPoliciesById(a, ids)
	require.NoError(t, err)
	require.Len(t, byID, 1)
	check(byID[0])

	_, err = api.NotificationPolicies(context.Background(), criteria)
	require.Error(t, err)
	_, err = api.NotificationPoliciesByToken(context.Background(), []string{"ops"})
	require.Error(t, err)
	_, err = api.NotificationPoliciesById(context.Background(), ids)
	require.Error(t, err)
}
