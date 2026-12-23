// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"
	"testing"

	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

var errBindingSecretWrite = errors.New("simulated secret write failure")

func failSecretWrites(t *testing.T, api *Api) {
	t.Helper()
	fail := func(tx *gorm.DB) {
		if _, ok := tx.Statement.Model.(*secrets.Secret); ok {
			tx.AddError(errBindingSecretWrite)
		}
	}
	callbacks := api.RDB.Database.Callback()
	require.NoError(t, callbacks.Create().Before("gorm:create").Register("test:fail_create", fail))
	require.NoError(t, callbacks.Update().Before("gorm:update").Register("test:fail_put", fail))
	require.NoError(t, callbacks.Delete().Before("gorm:delete").Register("test:fail_delete", fail))
}

func TestChannelBindingMoveSecretFailureKeepsOldDestination(t *testing.T) {
	for _, mode := range []string{"null", "empty", "replace", "neutral"} {
		t.Run(mode, func(t *testing.T) {
			api := newTestApi(t)
			ctx := tenantCtx("A")
			before := `{"host":"mail.example","from":"a@example"}`
			createChannel(t, api, ctx, "sink", ChannelTypeSMTP, strPtr(before), strPtr("old"))
			row := channelRow(t, api, ctx, "sink")
			failSecretWrites(t, api)
			req := &NotificationChannelUpdateRequest{Config: dcgraphql.OptionalStringOf(`{"host":"other.example","from":"a@example"}`)}
			switch mode {
			case "null":
				req.Secret = dcgraphql.OptionalString{Set: true}
			case "empty":
				req.Secret = dcgraphql.OptionalStringOf("")
			case "replace":
				req.Secret = dcgraphql.OptionalStringOf("new")
			case "neutral":
				req = &NotificationChannelUpdateRequest{Name: dcgraphql.OptionalStringOf("renamed")}
			}
			_, updateErr := api.UpdateNotificationChannel(ctx, "sink", req)
			if mode == "neutral" {
				require.NoError(t, updateErr)
			} else {
				require.ErrorIs(t, updateErr, errBindingSecretWrite)
			}
			after := channelRow(t, api, ctx, "sink")
			require.Equal(t, before, string(*after.Config))
			if mode == "neutral" {
				require.Equal(t, "renamed", after.Name.String)
			} else {
				require.True(t, row.UpdatedAt.Equal(after.UpdatedAt))
			}
			require.True(t, channelSecretValue(t, api, ctx, "sink") == "old")
		})
	}
}
