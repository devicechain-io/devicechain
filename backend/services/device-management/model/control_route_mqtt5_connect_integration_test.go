// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// A CONNECT takes the MQTT5 route's fence: it waits behind a closure under way, is refused from
// CLOSING until the route is reopened, and never sees another tenant's closure.
func TestClaimsV20DMRouteMQTT5ConnectPostgres(t *testing.T) {
	api, ctx, tenant, sys, _ := routeExclusionPG(t)
	require.NoError(t, schema.NewControlRouteExclusionSchema().Migrate(sys))
	peer := attributeTestTenant(tenant + "-peer")
	require.NoError(t, api.CheckMQTT5Session(ctx), "premise: an open route admits a CONNECT")

	closure := sys.Begin()
	defer closure.Rollback()
	require.NoError(t, lockRoute(closure, tenant, RouteMQTT5, true))
	require.ErrorIs(t, api.CheckMQTT5Session(ctx), ErrDeviceRouteBusy, "a CONNECT passed a closure under way")
	require.NoError(t, api.CheckMQTT5Session(peer), "another tenant's CONNECT waited")
	require.NoError(t, closure.Rollback().Error)

	_, err := api.CloseDeviceRoute(ctx, RouteMQTT5, "ops", "retire MQTT 5 downlinks")
	require.NoError(t, err)
	require.ErrorIs(t, api.CheckMQTT5Session(ctx), ErrDeviceRouteExcluded, "a closing route admits no CONNECT")
	require.NoError(t, api.CheckMQTT5Session(peer))
	require.Eventually(t, func() bool {
		_, err = api.SettleDeviceRoute(ctx, RouteMQTT5)
		return err == nil
	}, mqtt5RouteDrainWait+10*time.Second, 200*time.Millisecond, "never settled: %v", err)
	require.ErrorIs(t, api.CheckMQTT5Session(ctx), ErrDeviceRouteExcluded, "a closed route admits no CONNECT")
	_, err = api.ReopenDeviceRoute(ctx, RouteMQTT5, "ops", "restore")
	require.NoError(t, err)
	require.NoError(t, api.CheckMQTT5Session(ctx), "a reopened route admits a CONNECT")
}

// With enforcement off a CONNECT check issues no statement and asks for no isolation level, as
// before the fence, so neither a closing record nor its lock can touch it.
func TestClaimsV20DMRouteMQTT5ConnectDormantPostgres(t *testing.T) {
	api, ctx, tenant, sys, _ := routeExclusionPG(t)
	require.NoError(t, schema.NewControlRouteExclusionSchema().Migrate(sys))
	_, err := api.CloseDeviceRoute(ctx, RouteMQTT5, "ops", "retire MQTT 5 downlinks")
	require.NoError(t, err)
	type countKey struct{}
	statements := 0
	count := func(tx *gorm.DB) {
		if tx.Statement.Context.Value(countKey{}) != nil {
			statements++
		}
	}
	callbacks := api.RDB.Database.Callback()
	require.NoError(t, callbacks.Query().Before("gorm:query").Register("test:connect_query", count))
	require.NoError(t, callbacks.Row().Before("gorm:row").Register("test:connect_row", count))
	require.NoError(t, callbacks.Raw().Before("gorm:raw").Register("test:connect_raw", count))
	t.Cleanup(func() {
		_ = callbacks.Query().Remove("test:connect_query")
		_ = callbacks.Row().Remove("test:connect_row")
		_ = callbacks.Raw().Remove("test:connect_raw")
	})
	counted := context.WithValue(ctx, countKey{}, true)
	require.ErrorIs(t, api.CheckMQTT5Session(counted), ErrDeviceRouteExcluded)
	require.NotZero(t, statements, "the control: an engaged fence is counted")

	// One build constant turns both off.
	enableRouteExclusion(t, false)
	enableAttributeClaims(t, false)
	closure := sys.Begin()
	defer closure.Rollback()
	require.NoError(t, lockRoute(closure, tenant, RouteMQTT5, true))
	statements = 0
	require.NoError(t, api.CheckMQTT5Session(counted))
	require.Zero(t, statements)
	require.Nil(t, fencedTxOptions(api.RDB.DB(ctx), attributeClaimsEnabled))
}
