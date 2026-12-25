// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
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

	// A real DownlinkMode, paused at its policy read: it has passed the fence and holds the
	// route's shared lock. The closure must queue behind exactly that lock, and the answer it
	// then gives is SHADOW. Every answer the closure does not fence is therefore read before
	// ClosingAt.
	type pauseKey struct{}
	entered, release := make(chan struct{}), make(chan struct{})
	var paused sync.Once
	pause := func(tx *gorm.DB) {
		if tx.Statement.Context.Value(pauseKey{}) != nil &&
			(tx.Statement.Table == "control_admission_policies" || strings.Contains(tx.Statement.SQL.String(), "control_admission_policies")) {
			paused.Do(func() { close(entered); <-release })
		}
	}
	// With claims compiled on, the policy read is the raw one of controljournal.ShadowTenant.
	require.NoError(t, api.RDB.Database.Callback().Query().Before("gorm:query").Register("test:mqtt5_answer_pause", pause))
	require.NoError(t, api.RDB.Database.Callback().Row().Before("gorm:row").Register("test:mqtt5_answer_pause", pause))
	t.Cleanup(func() {
		_ = api.RDB.Database.Callback().Query().Remove("test:mqtt5_answer_pause")
		_ = api.RDB.Database.Callback().Row().Remove("test:mqtt5_answer_pause")
	})
	type answer struct {
		mode control.Mode
		err  error
	}
	answered := make(chan answer, 1)
	go func() {
		mode, err := api.DownlinkMode(context.WithValue(ctx, pauseKey{}, true))
		answered <- answer{mode, err}
	}()
	select {
	case <-entered:
	case got := <-answered:
		t.Fatalf("the answer never reached its policy read: %+v", got)
	case <-time.After(20 * time.Second):
		t.Fatal("the answer never reached its policy read")
	}
	var key int64
	require.NoError(t, sys.Raw(`SELECT hashtextextended(? || chr(31) || ?, 20270413000100)`, tenant, RouteMQTT5).Row().Scan(&key))
	routeLocks := func(granted bool, mode string) int64 {
		var n int64
		require.NoError(t, sys.Raw(`SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND objsubid = 1
 AND ((classid::bigint << 32) | objid::bigint) = ? AND granted = ? AND mode = ?
 AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`, key, granted, mode).Row().Scan(&n))
		return n
	}
	require.EqualValues(t, 1, routeLocks(true, "ShareLock"), "the paused answer holds this tenant's MQTT5 route lock shared")
	type closed struct {
		row DeviceRouteExclusion
		err error
	}
	done := make(chan closed, 1)
	go func() {
		row, err := api.CloseDeviceRoute(ctx, RouteMQTT5, "ops", "retire MQTT 5 downlinks")
		done <- closed{row, err}
	}()
	require.Eventually(t, func() bool { return routeLocks(false, "ExclusiveLock") == 1 }, 400*time.Millisecond, 5*time.Millisecond,
		"the closure did not queue behind the answer's lock")
	close(release)
	got := <-answered
	require.NoError(t, got.err)
	require.Equal(t, control.ModeShadow, got.mode, "the answer read before the closure is SHADOW")
	result := <-done
	require.NoError(t, result.err)
	closing := result.row
	require.Equal(t, RouteClosing, closing.State)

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

	// A settled record stands on what it recorded, not on the clock now. One whose wait lies in
	// the future is what the database reads after its clock moved back: a repeated settle and
	// readiness still agree that it is closed. One that did not wait is no evidence to either.
	rewrite := func(closingAt, closedAt time.Time) {
		t.Helper()
		row := settled
		row.ClosingAt, row.ClosedAt = closingAt, &closedAt
		digest, err := row.closureDigest()
		require.NoError(t, err)
		res := sys.Exec(`UPDATE "device-management".control_route_exclusions SET closing_at = ?, closed_at = ?, evidence_digest = ? WHERE tenant_id = ? AND route = ?`,
			closingAt, closedAt, digest, tenant, RouteMQTT5)
		require.NoError(t, res.Error)
		require.EqualValues(t, 1, res.RowsAffected)
	}
	later := settled.ClosingAt.Add(time.Hour)
	rewrite(later, later.Add(mqtt5RouteDrainWait))
	again, err := api.SettleDeviceRoute(ctx, RouteMQTT5)
	require.NoError(t, err, "a repeated settle of a settled route")
	require.Equal(t, RouteClosed, again.State)
	require.Equal(t, excludedOnly(RouteMQTT5), deviceRoutes(t, api, ctx)[RouteMQTT5])
	rewrite(settled.ClosingAt, settled.ClosingAt.Add(mqtt5RouteDrainWait-time.Millisecond))
	_, err = api.SettleDeviceRoute(ctx, RouteMQTT5)
	require.ErrorIs(t, err, ErrDeviceRouteEvidenceInvalid, "a record that did not wait out the answers")
	require.False(t, deviceRoutes(t, api, ctx)[RouteMQTT5].Excluded, "a record that did not wait out the answers")
	rewrite(settled.ClosingAt, *settled.ClosedAt)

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
