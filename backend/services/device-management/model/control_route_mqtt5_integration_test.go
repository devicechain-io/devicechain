// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/stretchr/testify/require"
)

// The MQTT5 route's only opener is the answer a listener gets before it writes a downlink. A
// closing route refuses that answer for its tenant alone, settles only once every answer given
// before the closure has run out, and readiness counts it excluded only once it has settled.
func TestClaimsV20DMRouteMQTT5Postgres(t *testing.T) {
	api, ctx, tenant, sys, _ := routeExclusionPG(t)
	require.NoError(t, schema.NewControlRouteExclusionSchema().Migrate(sys))
	peer := attributeTestTenant(tenant + "-peer")

	mode, err := api.DownlinkMode(ctx)
	require.NoError(t, err)
	require.Equal(t, control.ModeShadow, mode, "premise: an open route answers SHADOW")
	require.False(t, deviceRoutes(t, api, ctx)[RouteMQTT5].Excluded)
	require.NotEmpty(t, deviceRoutes(t, api, ctx)[RouteMQTT5].Subject, "premise: the tenant has devices")

	// An answer read before the closure holds the route's shared lock until it is given; the
	// closure waits for it, so ClosingAt is never earlier than an answer it does not fence.
	reader := sys.WithContext(controlFactContext(ctx)).Begin()
	require.NoError(t, lockRoute(reader, tenant, RouteMQTT5, false))
	type closed struct {
		row DeviceRouteExclusion
		err error
	}
	done := make(chan closed, 1)
	go func() {
		row, err := api.CloseDeviceRoute(ctx, RouteMQTT5, "ops", "retire MQTT 5 downlinks")
		done <- closed{row, err}
	}()
	// The closure is queued behind the reader's shared lock before the reader answers.
	require.Eventually(t, func() bool {
		var waiting int64
		return sys.Raw(`SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND NOT granted`).Row().Scan(&waiting) == nil && waiting > 0
	}, 400*time.Millisecond, 5*time.Millisecond, "the closure did not wait for the reader")
	var answered time.Time
	require.NoError(t, reader.Raw("SELECT clock_timestamp()").Row().Scan(&answered))
	require.NoError(t, reader.Commit().Error)
	result := <-done
	require.NoError(t, result.err)
	closing := result.row
	require.Equal(t, RouteClosing, closing.State)
	require.False(t, closing.ClosingAt.Before(answered.Truncate(time.Microsecond)),
		"the closure began before an answer it did not fence was given")

	_, err = api.DownlinkMode(ctx)
	require.ErrorIs(t, err, ErrDeviceRouteExcluded, "a closing route answers no mode")
	mode, err = api.DownlinkMode(peer)
	require.NoError(t, err)
	require.Equal(t, control.ModeShadow, mode, "another tenant's route is not fenced")
	require.False(t, deviceRoutes(t, api, ctx)[RouteMQTT5].Excluded, "a closing route is not excluded")

	// Settling waits out every answer given before the closure, on the database clock.
	_, err = api.SettleDeviceRoute(ctx, RouteMQTT5)
	var draining *RouteLeaseDrainingError
	require.True(t, errors.As(err, &draining), "settled before the answers ran out: %v", err)
	require.True(t, closing.ClosingAt.Add(mqtt5RouteDrainWait).Equal(draining.Until), "%s", draining.Until)
	require.GreaterOrEqual(t, mqtt5RouteDrainWait, 4*time.Second, "the wait covers the listener's lease and the clock allowance")
	var settled DeviceRouteExclusion
	require.Eventually(t, func() bool {
		settled, err = api.SettleDeviceRoute(ctx, RouteMQTT5)
		return err == nil
	}, mqtt5RouteDrainWait+10*time.Second, 200*time.Millisecond, "never settled: %v", err)
	require.Equal(t, RouteClosed, settled.State)
	require.NotNil(t, settled.ClosedAt)
	require.False(t, settled.ClosedAt.Before(closing.ClosingAt.Add(mqtt5RouteDrainWait)), "settled before the wait ended")
	require.Equal(t, excludedOnly(RouteMQTT5), deviceRoutes(t, api, ctx)[RouteMQTT5])
	require.False(t, deviceRoutes(t, api, peer)[RouteMQTT5].Excluded, "another tenant's route is not excluded")
	_, err = api.DownlinkMode(ctx)
	require.ErrorIs(t, err, ErrDeviceRouteExcluded, "a closed route answers no mode")

	// Nothing reopens it while the tenant is staged; once it is back in SHADOW, it answers again.
	require.NoError(t, sys.Exec(`INSERT INTO "device-management".control_activation_stages (tenant_id, prepared_epoch, prepared_revision) VALUES (?, 2, 2)`, tenant).Error)
	_, err = api.ReopenDeviceRoute(ctx, RouteMQTT5, "ops", "restore")
	require.ErrorIs(t, err, ErrDeviceRouteFenced)
	require.NoError(t, sys.Exec(`DELETE FROM "device-management".control_activation_stages WHERE tenant_id = ?`, tenant).Error)
	_, err = api.ReopenDeviceRoute(ctx, RouteMQTT5, "ops", "restore")
	require.NoError(t, err)
	mode, err = api.DownlinkMode(ctx)
	require.NoError(t, err)
	require.Equal(t, control.ModeShadow, mode)
	require.NotEmpty(t, deviceRoutes(t, api, ctx)[RouteMQTT5].Subject, "a reopened route counts again")
}

// A build that cannot enforce answers as it did before route records existed: it takes no fence,
// so even a record left closing does not withhold the answer, and it cannot write one.
func TestClaimsV20DMRouteMQTT5DormantPostgres(t *testing.T) {
	api, ctx, _, sys, _ := routeExclusionPG(t)
	require.NoError(t, schema.NewControlRouteExclusionSchema().Migrate(sys))
	_, err := api.CloseDeviceRoute(ctx, RouteMQTT5, "ops", "retire MQTT 5 downlinks")
	require.NoError(t, err)
	enableRouteExclusion(t, false)
	mode, err := api.DownlinkMode(ctx)
	require.NoError(t, err)
	require.Equal(t, control.ModeShadow, mode)
	_, err = api.CloseDeviceRoute(ctx, RouteMQTT5, "ops", "again")
	require.ErrorIs(t, err, ErrDeviceRouteClosureUnavailable)
}
