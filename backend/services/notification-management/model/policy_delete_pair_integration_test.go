// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"crypto/rand"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
)

// A policy delete that finds its row changed after the token lookup must roll back the whole
// transaction, child deletes included: the rules and deferrals of the row it did not delete
// stay in place. On PostgreSQL the child deletes really are issued before the parent lock, so
// only a rollback keeps them.
func TestPolicyDeleteOfChangedRowKeepsRulesAndDeferrals(t *testing.T) {
	api, ctx := channelPostgres(t)
	_, err := api.CreateNotificationChannel(ctx, &NotificationChannelCreateRequest{
		Token: "sink", ChannelType: ChannelTypeSMTP, Secret: strPtr(rand.Text()),
	})
	require.NoError(t, err)
	policy, err := api.CreateNotificationPolicy(ctx, &NotificationPolicyCreateRequest{
		Token: "target", Enabled: true,
		Rules: []*NotificationRuleCreateRequest{{Severity: SeverityAny, ChannelToken: "sink"}},
	})
	require.NoError(t, err)
	at := time.Now().UTC()
	require.NoError(t, api.DeferNotifications(ctx, []*NotificationDeferral{{
		AlarmToken: "alarm", PolicyId: policy.ID, AlarmKey: "k", OccurredTime: at,
		ReleaseAt: at.Add(time.Hour), Event: datatypes.JSON(`{}`),
	}}))
	count := func(model any) int64 {
		t.Helper()
		var n int64
		require.NoError(t, api.RDB.DB(ctx).Model(model).Where("policy_id = ?", policy.ID).Count(&n).Error)
		return n
	}
	require.EqualValues(t, 1, count(&NotificationRule{}))
	require.EqualValues(t, 1, count(&NotificationDeferral{}))

	// Between the token lookup and the delete, the row the token named is given another token.
	interleaveNotificationQuery(t, api.RDB.Database, "notification_policies", false, 1, func() {
		require.NoError(t, api.RDB.DB(ctx).Model(&NotificationPolicy{}).Where("id = ?", policy.ID).
			Update("token", "moved").Error)
	})
	deleted, err := api.DeleteNotificationPolicy(ctx, "target")
	require.NoError(t, err)
	require.False(t, deleted)

	require.EqualValues(t, 1, count(&NotificationRule{}), "the refused delete took the policy's rules with it")
	require.EqualValues(t, 1, count(&NotificationDeferral{}), "the refused delete took the policy's deferrals with it")
	var n int64
	require.NoError(t, api.RDB.DB(ctx).Model(&NotificationPolicy{}).Where("id = ?", policy.ID).Count(&n).Error)
	require.EqualValues(t, 1, n)
}
