// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration && claimsfixture

package model

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

// routePins reads each route's pin as the owner left it.
func routePins(t *testing.T, api *Api, tenant string) map[string]string {
	t.Helper()
	var rows []DeviceRouteExclusion
	require.NoError(t, api.RDB.DB(core.WithSystemContext(context.Background())).Where("tenant_id = ?", tenant).Find(&rows).Error)
	out := map[string]string{}
	for _, row := range rows {
		if row.EligibilityRequestID != nil {
			out[row.Route] = *row.EligibilityRequestID
		}
	}
	return out
}

func stageCount(t *testing.T, api *Api, tenant string) (n int64) {
	t.Helper()
	require.NoError(t, api.RDB.DB(core.WithSystemContext(context.Background())).Model(&controljournal.ActivationStage{}).Where("tenant_id = ?", tenant).Count(&n).Error)
	return n
}

// An ENFORCE PREPARE pins both closed routes to its request, in the stage's transaction.
// A route reopened since the scan refuses it, and a PREPARE that fails after the pin
// leaves neither stage nor pin.
func TestClaimsV20DMRoutePinsFollowThePrepare(t *testing.T) {
	api, ctx, tenant, _, _ := routeExclusionPG(t)
	settleEligibilityRoutes(t, api, ctx)
	op := ownerFixture(ctx, 17, 3, control.ModeEnforce)

	// Reopen between the scan and PREPARE: the route loses.
	_, err := api.ReopenDeviceRoute(ctx, RouteHTTPPull, "ops", "restore")
	require.NoError(t, err)
	require.ErrorIs(t, ownerStep(api, ctx, controljournal.ReceiptStaged, op), errControlDeferred)
	require.Zero(t, stageCount(t, api, tenant))
	require.Empty(t, routePins(t, api, tenant))
	_, err = api.CloseDeviceRoute(ctx, RouteHTTPPull, "ops", "again")
	require.NoError(t, err)
	_, err = api.SettleDeviceRoute(ctx, RouteHTTPPull)
	require.NoError(t, err)

	// A failure after the pin takes the pin and the stage with it.
	old := afterPrepareRoutePin
	afterPrepareRoutePin = func() error { return errors.New("planted") }
	require.ErrorContains(t, ownerStep(api, ctx, controljournal.ReceiptStaged, op), "planted")
	afterPrepareRoutePin = old
	require.Zero(t, stageCount(t, api, tenant))
	require.Empty(t, routePins(t, api, tenant), "a refused PREPARE leaves no pin")

	require.NoError(t, ownerStep(api, ctx, controljournal.ReceiptStaged, op))
	require.NoError(t, ownerStep(api, ctx, controljournal.ReceiptStaged, op), "a replay is a no-op")
	want := map[string]string{RouteHTTPPull: op.RequestID, RouteMQTT5: op.RequestID}
	require.Equal(t, want, routePins(t, api, tenant))
	_, err = api.ReopenDeviceRoute(ctx, RouteMQTT5, "ops", "restore")
	require.ErrorIs(t, err, ErrDeviceRouteFenced)

	// An abort clears its own request's pin and no other's.
	require.NoError(t, api.RDB.DB(core.WithSystemContext(ctx)).Model(&DeviceRouteExclusion{}).
		Where("tenant_id = ? AND route = ?", tenant, RouteMQTT5).Update("eligibility_request_id", "someone-else").Error)
	_, err = api.applyControlOwner(ctx, controljournal.ReceiptAborted, abortRequest(t, op, "change of plan"))
	require.NoError(t, err)
	require.Equal(t, map[string]string{RouteMQTT5: "someone-else"}, routePins(t, api, tenant))
	require.Zero(t, stageCount(t, api, tenant))
}

// A SHADOW step, and every step of a build that does not close routes, never touches a pin.
func TestClaimsV20DMRoutePinsOnlyForEnforceAndOnlyWhenRoutesClose(t *testing.T) {
	api, ctx, tenant, _, _ := routeExclusionPG(t)
	settleEligibilityRoutes(t, api, ctx)
	require.NoError(t, ownerStep(api, ctx, controljournal.ReceiptStaged, ownerFixture(ctx, 17, 3, control.ModeShadow)))
	require.Empty(t, routePins(t, api, tenant))
	require.NoError(t, ownerStep(api, ctx, controljournal.ReceiptStaged, ownerFixture(ctx, 17, 3, control.ModeShadow)))

	off, offCtx, offTenant := controlPG(t)
	enableRouteExclusion(t, false)
	require.NoError(t, ownerStep(off, offCtx, controljournal.ReceiptStaged, ownerFixture(offCtx, 17, 3, control.ModeEnforce)))
	require.Empty(t, routePins(t, off, offTenant))
}

// lockOrderWitness holds the route's lock in one transaction, runs step in another, and waits until
// that step is queued behind the route lock. The step's backend must then hold no owner lock: with
// the route lock taken after the owner lock, the two paths can wait on each other.
func lockOrderWitness(t *testing.T, api *Api, ctx context.Context, tenant, route string, step func() error) error {
	t.Helper()
	sys := api.RDB.DB(core.WithSystemContext(ctx))
	held := sys.Begin()
	require.NoError(t, held.Error)
	defer held.Rollback()
	require.NoError(t, lockRoute(held, tenant, route, true))
	const key = `(l.classid::bigint << 32) | l.objid::bigint`
	done := make(chan error, 1)
	go func() { done <- step() }()
	var waiter int
	require.Eventually(t, func() bool {
		return sys.Raw(`SELECT coalesce(max(l.pid), 0) FROM pg_locks l WHERE l.locktype = 'advisory' AND NOT l.granted
 AND `+key+` = hashtextextended(? || chr(31) || ?, 20270413000100)`, tenant, route).Scan(&waiter).Error == nil && waiter != 0
	}, 10*time.Second, 20*time.Millisecond, "the step never queued behind the route lock")
	var owners int
	require.NoError(t, sys.Raw(`SELECT count(*) FROM pg_locks l WHERE l.locktype = 'advisory' AND l.pid = ?
 AND `+key+` = hashtextextended('dm:control:' || ?, 0)`, waiter, tenant).Scan(&owners).Error)
	require.Zero(t, owners, "a step waiting for the route lock already holds the owner lock")
	require.NoError(t, held.Rollback().Error)
	select {
	case err := <-done:
		return err
	case <-time.After(30 * time.Second):
		t.Fatal("the step did not finish after the route lock was released")
		return nil
	}
}

// Route lock first, owner lock second, in every path that takes both.
func TestClaimsV20DMRouteLockComesBeforeTheOwnerLock(t *testing.T) {
	api, ctx, tenant, _, _ := routeExclusionPG(t)
	settleEligibilityRoutes(t, api, ctx)
	op := ownerFixture(ctx, 17, 3, control.ModeEnforce)
	t.Run("reopen", func(t *testing.T) {
		require.NoError(t, lockOrderWitness(t, api, ctx, tenant, RouteHTTPPull, func() error {
			_, err := api.ReopenDeviceRoute(ctx, RouteHTTPPull, "ops", "restore")
			return err
		}))
		_, err := api.CloseDeviceRoute(ctx, RouteHTTPPull, "ops", "again")
		require.NoError(t, err)
		_, err = api.SettleDeviceRoute(ctx, RouteHTTPPull)
		require.NoError(t, err)
	})
	t.Run("prepare", func(t *testing.T) {
		require.NoError(t, lockOrderWitness(t, api, ctx, tenant, RouteMQTT5, func() error {
			return ownerStep(api, ctx, controljournal.ReceiptStaged, op)
		}))
		require.Len(t, routePins(t, api, tenant), 2)
	})
	t.Run("abort", func(t *testing.T) {
		require.NoError(t, lockOrderWitness(t, api, ctx, tenant, RouteHTTPPull, func() error {
			_, err := api.applyControlOwner(ctx, controljournal.ReceiptAborted, abortRequest(t, op, "change of plan"))
			return err
		}))
		require.Empty(t, routePins(t, api, tenant))
	})
	t.Run("shadow commit", func(t *testing.T) {
		back := ownerFixture(ctx, 18, 4, control.ModeShadow)
		require.NoError(t, ownerStep(api, ctx, controljournal.ReceiptStaged, back))
		require.NoError(t, ownerStep(api, ctx, controljournal.ReceiptWritersIdle, back))
		require.NoError(t, lockOrderWitness(t, api, ctx, tenant, RouteHTTPPull, func() error {
			return ownerStep(api, ctx, ownerCommit, back)
		}))
	})
}

// The pin an ENFORCE activation set outlives its request. The SHADOW return that ends enforcement
// releases it in its own commit, so a route can reopen and a later ENFORCE stage with a new request
// can pin again.
func TestClaimsV20DMShadowReturnReleasesTheRoutePins(t *testing.T) {
	api, ctx, tenant, _, _ := routeExclusionPG(t)
	settleEligibilityRoutes(t, api, ctx)
	activateFixture(t, api, ctx, 17, 3, control.ModeEnforce)
	require.Len(t, routePins(t, api, tenant), 2, "an enforced tenant keeps its pins")
	_, err := api.ReopenDeviceRoute(ctx, RouteHTTPPull, "ops", "restore")
	require.ErrorIs(t, err, ErrDeviceRouteFenced)

	activateFixture(t, api, ctx, 18, 4, control.ModeShadow)
	require.Empty(t, routePins(t, api, tenant), "the SHADOW commit released the pins")
	_, err = api.ReopenDeviceRoute(ctx, RouteHTTPPull, "ops", "restore")
	require.NoError(t, err)
	_, err = api.CloseDeviceRoute(ctx, RouteHTTPPull, "ops", "again")
	require.NoError(t, err)
	_, err = api.SettleDeviceRoute(ctx, RouteHTTPPull)
	require.NoError(t, err)

	require.NoError(t, ownerStep(api, ctx, controljournal.ReceiptStaged, ownerFixture(ctx, 19, 5, control.ModeEnforce)))
	require.Len(t, routePins(t, api, tenant), 2)
}
