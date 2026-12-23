// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func interleaveNotificationQuery(t *testing.T, db *gorm.DB, table string, before bool, nth int, run func()) {
	t.Helper()
	queries := db.Callback().Query()
	hook := queries.After("gorm:query")
	if before {
		hook = queries.Before("gorm:query")
	}
	const name = "test:notification_token_reuse"
	require.NoError(t, hook.Register(name, func(tx *gorm.DB) {
		_, inTx := tx.Statement.ConnPool.(gorm.TxCommitter)
		if !inTx && tx.Statement.Table == table {
			nth--
			if nth == 0 {
				run()
			}
		}
	}))
	t.Cleanup(func() { require.LessOrEqual(t, nth, 0, "interleaved caller did not run") })
}

func TestNotificationDeleteLeavesReplacement(t *testing.T) {
	for _, tc := range []struct {
		table  string
		row    any
		remove func(*Api, context.Context, string) (bool, error)
		create func(*testing.T, *Api, context.Context) uint
	}{
		{"notification_channels", &NotificationChannel{}, (*Api).DeleteNotificationChannel, func(t *testing.T, api *Api, ctx context.Context) uint {
			row, err := api.CreateNotificationChannel(ctx, &NotificationChannelCreateRequest{
				Token: "target", ChannelType: ChannelTypeSMTP, Secret: strPtr("delivery-key"),
			})
			require.NoError(t, err)
			return row.ID
		}},
		{"notification_policies", &NotificationPolicy{}, (*Api).DeleteNotificationPolicy, func(t *testing.T, api *Api, ctx context.Context) uint {
			row, err := api.CreateNotificationPolicy(ctx, &NotificationPolicyCreateRequest{Token: "target"})
			require.NoError(t, err)
			return row.ID
		}},
	} {
		t.Run(tc.table, func(t *testing.T) {
			api, db := staleTestApi(t)
			ctx := tenantCtx("A")
			original := tc.create(t, api, ctx)
			var replacement uint
			interleaveNotificationQuery(t, db, tc.table, false, 1, func() {
				ok, err := tc.remove(api, ctx, "target")
				require.NoError(t, err)
				require.True(t, ok)
				replacement = tc.create(t, api, ctx)
				require.NotEqual(t, original, replacement)
			})
			deleted, err := tc.remove(api, ctx, "target")
			require.NoError(t, err)
			require.NoError(t, db.WithContext(ctx).First(tc.row, replacement).Error, "the original request deleted the replacement")
			require.False(t, deleted)
			if tc.table == "notification_channels" {
				require.Equal(t, "delivery-key", channelSecretValue(t, api, ctx, "target"))
			}
		})
	}
}

func TestNotificationChannelRenameReloadLeavesReplacement(t *testing.T) {
	api, db := staleTestApi(t)
	ctx := tenantCtx("A")
	req := NotificationChannelCreateRequest{Token: "target", ChannelType: ChannelTypeSMTP}
	original, err := api.CreateNotificationChannel(ctx, &req)
	require.NoError(t, err)
	interleaveNotificationQuery(t, db, "notification_channels", true, 2, func() {
		_, err := api.RenameNotificationChannel(ctx, "renamed", "moved-again")
		require.NoError(t, err)
		req.Token = "renamed"
		_, err = api.CreateNotificationChannel(ctx, &req)
		require.NoError(t, err)
	})
	got, err := api.RenameNotificationChannel(ctx, "target", "renamed")
	require.NoError(t, err)
	require.Equal(t, original.ID, got.ID)
	require.Equal(t, "moved-again", got.Token)
}

func TestNotificationPolicyUpdateReloadLeavesReplacement(t *testing.T) {
	api, db := staleTestApi(t)
	ctx := tenantCtx("A")
	req := NotificationPolicyCreateRequest{Token: "target"}
	_, err := api.CreateNotificationPolicy(ctx, &req)
	require.NoError(t, err)
	interleaveNotificationQuery(t, db, "notification_policies", true, 2, func() {
		deleted, err := api.DeleteNotificationPolicy(ctx, "target")
		require.NoError(t, err)
		require.True(t, deleted)
		_, err = api.CreateNotificationPolicy(ctx, &req)
		require.NoError(t, err)
	})
	_, err = api.UpdateNotificationPolicy(ctx, "target", &NotificationPolicyUpdateRequest{}, nil)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
}
