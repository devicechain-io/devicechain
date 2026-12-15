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
	require.NoError(t, api.TouchSeverity(ctx, "a1", "MINOR", raised, raised.Add(time.Second)))
	rows, err := api.OpenNotificationStates(ctx)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "CRITICAL", rows[0].Severity)

	// A held page can finish after a de-escalation and still describe an older event.
	require.NoError(t, api.TouchSeverity(ctx, "a1", "MINOR", raised, later.Add(time.Second)))
	row, err := api.RecordPagedFrom(ctx, "a1", "k", "CRITICAL", raised, later.Add(time.Hour),
		nil, AlarmSource{}, later, later.Add(time.Hour))
	require.NoError(t, err)
	require.Equal(t, "MINOR", row.Severity)
	require.Equal(t, 2, row.NotifyCount)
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
