// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"crypto/rand"
	"errors"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/credbinding"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func channelPostgres(t *testing.T) (*Api, context.Context) {
	t.Helper()
	api, ctx := claimsPostgres(t)
	kek, err := secrets.NewInstanceKeyProvider(testRootKey)
	require.NoError(t, err)
	api.Secrets = secrets.NewStore(api.RDB.Database, kek)
	return api, core.WithTenant(ctx, "pair-"+rand.Text())
}

func TestChannelPairRowFailure(t *testing.T) {
	api, ctx := channelPostgres(t)
	original := rand.Text()
	createChannel(t, api, ctx, "sink", ChannelTypeWebhook, strPtr(bearerHookConfig), &original)
	fail := errors.New("channel update refused")
	require.NoError(t, api.RDB.Database.Callback().Update().Before("gorm:update").Register("test:fail_channel", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Model.(*NotificationChannel); ok {
			tx.AddError(fail)
		}
	}))
	_, err := api.UpdateNotificationChannel(ctx, "sink", &NotificationChannelUpdateRequest{
		Config: dcgraphql.OptionalStringOf(bearerHookConfig2), Secret: dcgraphql.OptionalStringOf(rand.Text()),
	})
	require.ErrorIs(t, err, fail)
	require.JSONEq(t, bearerHookConfig, string(*channelRow(t, api, ctx, "sink").Config))
	require.True(t, channelSecretValue(t, api, ctx, "sink") == original, "failed move changed the stored credential")
}

func TestChannelPairSecretFailure(t *testing.T) {
	api, ctx := channelPostgres(t)
	original := rand.Text()
	createChannel(t, api, ctx, "sink", ChannelTypeWebhook, strPtr(bearerHookConfig), &original)
	before := channelRow(t, api, ctx, "sink")
	// A different connection must never see an unsealed create, even if
	// compensation after a failed Put would eventually hide it.
	visible := true
	require.NoError(t, api.RDB.Database.Callback().Create().Before("gorm:create").Register("test:observe", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Model.(*secrets.Secret); ok {
			visible = channelCount(t, api, ctx, "fresh") != 0
		}
	}))
	failSecretWrites(t, api)
	_, err := api.CreateNotificationChannel(ctx, &NotificationChannelCreateRequest{
		Token: "fresh", ChannelType: ChannelTypeWebhook, Config: strPtr(bearerHookConfig), Secret: strPtr(rand.Text()),
	})
	require.ErrorIs(t, err, errBindingSecretWrite)
	require.False(t, visible, "create published a channel before sealing")
	require.Zero(t, channelCount(t, api, ctx, "fresh"))
	_, err = api.UpdateNotificationChannel(ctx, "sink", &NotificationChannelUpdateRequest{
		Name: dcgraphql.OptionalStringOf("renamed"), Secret: dcgraphql.OptionalStringOf(rand.Text()),
	})
	require.ErrorIs(t, err, errBindingSecretWrite)
	after := channelRow(t, api, ctx, "sink")
	require.Equal(t, before.Name, after.Name)
	require.True(t, before.UpdatedAt.Equal(after.UpdatedAt))
	require.True(t, channelSecretValue(t, api, ctx, "sink") == original)
}

func TestChannelPairWriterLock(t *testing.T) {
	api, ctx := channelPostgres(t)
	createChannel(t, api, ctx, "sink", ChannelTypeWebhook, strPtr(bearerHookConfig), strPtr(rand.Text()))
	row := channelRow(t, api, ctx, "sink")
	// Probe the lock on a second connection during both the resupply check
	// and a secret-only rotation, before either can rely on a stale address.
	probes := 0
	require.NoError(t, api.RDB.Database.Callback().Query().Before("gorm:query").Register("test:probe", func(tx *gorm.DB) {
		if tx.Statement.Table != "secrets" {
			return
		}
		probes++
		err := api.RDB.DB(ctx).Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).
			First(&NotificationChannel{}, row.ID).Error
		require.True(t, rdb.IsLockNotAvailable(err), "channel was not locked at credential lookup")
	}))
	_, err := api.UpdateNotificationChannel(ctx, "sink", &NotificationChannelUpdateRequest{
		Config: dcgraphql.OptionalStringOf(bearerHookConfig2),
	})
	var refusal *credbinding.ResupplyRequiredError
	require.ErrorAs(t, err, &refusal)
	require.Positive(t, probes)
	probes = 0
	_, err = api.UpdateNotificationChannel(ctx, "sink", &NotificationChannelUpdateRequest{
		Secret: dcgraphql.OptionalStringOf(rand.Text()),
	})
	require.NoError(t, err)
	require.Positive(t, probes)
}

func TestChannelPairDelivery(t *testing.T) {
	api, ctx := channelPostgres(t)
	original, replacement := rand.Text(), rand.Text()
	// Seed the released format with the two independent v1.18 statements.
	planned, err := api.CreateNotificationChannel(ctx, &NotificationChannelCreateRequest{
		Token: "sink", ChannelType: ChannelTypeSMTP, Enabled: true, Config: strPtr(`{"host":"one.example","from":"a@example"}`),
	})
	require.NoError(t, err)
	ref, err := ChannelSecretRef(ctx, planned.ID)
	require.NoError(t, err)
	require.NoError(t, api.Secrets.Put(ctx, ref, []byte(original)))

	// Move and rotate on a second connection between the snapshot's two reads.
	moved := false
	require.NoError(t, api.RDB.Database.Callback().Query().After("gorm:query").Register("test:move", func(tx *gorm.DB) {
		if moved || tx.Statement.Table != "notification_channels" {
			return
		}
		moved = true
		_, err := api.UpdateNotificationChannel(ctx, "sink", &NotificationChannelUpdateRequest{
			Config: dcgraphql.OptionalStringOf(`{"host":"two.example","from":"a@example"}`),
			Secret: dcgraphql.OptionalStringOf(replacement),
		})
		require.NoError(t, err)
	}))
	first, value, err := api.ResolveDeliveryChannel(ctx, planned)
	require.NoError(t, err)
	require.True(t, moved)
	require.JSONEq(t, string(*planned.Config), string(*first.Config))
	require.True(t, string(value) == original, "delivery mixed two committed versions")

	current, value, err := api.ResolveDeliveryChannel(ctx, planned)
	require.NoError(t, err)
	require.JSONEq(t, `{"host":"two.example","from":"a@example"}`, string(*current.Config))
	require.True(t, string(value) == replacement)
}

// Fail the reload after both writes have succeeded. A Put or Delete on the
// pool instead of the edit's transaction would survive the rollback.
func TestChannelPairRollback(t *testing.T) {
	api, ctx := channelPostgres(t)
	original := rand.Text()
	createChannel(t, api, ctx, "sink", ChannelTypeWebhook, strPtr(bearerHookConfig), &original)
	fail := errors.New("reload failed")
	require.NoError(t, api.RDB.Database.Callback().Query().Before("gorm:query").Register("test:reload", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*[]*NotificationChannel); ok {
			tx.AddError(fail)
		}
	}))
	for _, req := range []*NotificationChannelUpdateRequest{
		{Config: dcgraphql.OptionalStringOf(bearerHookConfig2), Secret: dcgraphql.OptionalStringOf(rand.Text())},
		{Config: dcgraphql.OptionalStringOf(noneHookConfig), Secret: dcgraphql.ClearedString()},
	} {
		_, err := api.UpdateNotificationChannel(ctx, "sink", req)
		require.ErrorIs(t, err, fail)
		var row NotificationChannel
		require.NoError(t, api.RDB.DB(ctx).Where("token = ?", "sink").First(&row).Error)
		require.JSONEq(t, bearerHookConfig, string(*row.Config))
		require.True(t, readChannelSecret(t, api, ctx, row.ID) == original, "credential escaped rollback")
	}
}
