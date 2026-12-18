// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-state/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
)

func TestDeviceStateRefusesRemovedInactivityAlarmTime(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, db.AutoMigrate(&model.DeviceState{}))
	ctx := core.WithTenant(context.Background(), "acme")
	ctx = auth.WithClaims(ctx, &auth.Claims{Authorities: []string{string(auth.StateRead)}})
	ctx = context.WithValue(ctx, gqlcore.ContextApiKey, model.NewApi(&rdb.RdbManager{Database: db}))
	require.NoError(t, db.WithContext(ctx).Create(&model.DeviceState{
		TenantId:    "acme",
		DeviceToken: "pump",
		LastDisconnectTime: sql.NullTime{
			Time: time.Date(2026, 9, 1, 12, 5, 0, 0, time.UTC), Valid: true,
		},
	}).Error)

	schema := gqlcore.MustParseSchema(SchemaContent, &SchemaResolver{}, SchemaOptions()...)
	replacement := schema.Exec(ctx, `{
		deviceStatesByDeviceToken(deviceTokens: ["pump"]) { lastDisconnectTime inactivityTimeout }
	}`, "", nil)
	require.Empty(t, replacement.Errors)
	require.JSONEq(t, `{"deviceStatesByDeviceToken":[{"lastDisconnectTime":"2026-09-01T12:05:00Z","inactivityTimeout":600}]}`, string(replacement.Data))

	refusal := schema.Exec(ctx, `{
		deviceStatesByDeviceToken(deviceTokens: ["pump"]) { ...LegacyState }
	}
	fragment LegacyState on DeviceState { old: inactivityAlarmTime }
	`, "", nil)
	require.Empty(t, refusal.Data)
	require.Len(t, refusal.Errors, 1)
	require.Equal(t, `Cannot query field "inactivityAlarmTime" on type "DeviceState". Use "lastDisconnectTime" instead.`, refusal.Errors[0].Message)
}
