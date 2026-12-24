// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func settleEligibilityRoutes(t *testing.T, api *Api, ctx context.Context) DeviceRouteExclusion {
	t.Helper()
	for _, route := range []string{RouteHTTPPull, RouteMQTT5} {
		_, err := api.CloseDeviceRoute(ctx, route, "ops", "qualify for claims")
		require.NoError(t, err)
	}
	http, err := api.SettleDeviceRoute(ctx, RouteHTTPPull)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		_, err := api.SettleDeviceRoute(ctx, RouteMQTT5)
		return err == nil
	}, mqtt5RouteDrainWait+10*time.Second, 100*time.Millisecond)
	return http
}

func TestClaimsV20DMRouteEligibilityAdmissionPostgres(t *testing.T) {
	for _, route := range []string{RouteHTTPPull, RouteMQTT5} {
		t.Run(route, func(t *testing.T) {
			api, ctx, tenant, sys, _ := routeExclusionPG(t)
			http := settleEligibilityRoutes(t, api, ctx)
			binding := routeBinding{tenant: tenant, placement: api.RDB.EvidencePlacementOf(ctx), epoch: http.ErasureEpoch, known: true}
			admit := func() error { return api.CheckMQTT5Session(ctx) }
			if route == RouteHTTPPull {
				channel := CommandChannelHTTPPull
				admit = func() error {
					_, err := api.UpdateDeviceType(ctx, "sensor", &DeviceTypeUpdateRequest{
						CommandChannel: dcgraphql.OptionalString{Set: true, Value: &channel},
					})
					return err
				}
			}

			// Pause an in-flight admission at the row lock. The activation check must wait
			// for it, then pin both closures before a concurrent reopen can undo the check.
			barrier := sys.Begin()
			defer barrier.Rollback()
			var row DeviceRouteExclusion
			require.NoError(t, deviceRouteForLock(barrier, tenant, route, "UPDATE").Take(&row).Error)
			admitted := make(chan error, 1)
			go func() { admitted <- admit() }()
			waitForRowWaiter(t, sys, admitted, route+" admission", backendPID(t, barrier), "%control_route_exclusions%FOR SHARE%")
			pinned := make(chan error, 1)
			go func() {
				_, err := api.pinDeviceRoutesForEligibility(ctx, "activation", binding)
				pinned <- err
			}()
			waitForWaiterUnlessReturned(t, sys, pinned, "eligibility check")
			reopened := make(chan error, 1)
			go func() {
				_, err := api.ReopenDeviceRoute(ctx, route, "ops", "restore")
				reopened <- err
			}()
			waitForRouteWaiters(t, sys, 2)
			require.NoError(t, barrier.Commit().Error)
			require.ErrorIs(t, <-admitted, ErrDeviceRouteExcluded)
			require.NoError(t, <-pinned)

			// The window before the owner stage must still refuse an explicit reopen.
			require.ErrorIs(t, <-reopened, ErrDeviceRouteFenced)
			require.ErrorIs(t, admit(), ErrDeviceRouteExcluded)

			restarted := NewApi(api.RDB)
			again, err := restarted.pinDeviceRoutesForEligibility(ctx, "activation", binding)
			require.NoError(t, err)
			require.Len(t, again, 2)
			require.Equal(t, http.Generation, again[0].Generation)
			require.Equal(t, http.EvidenceDigest, again[0].EvidenceDigest)
			_, err = restarted.pinDeviceRoutesForEligibility(ctx, "other-request", binding)
			require.ErrorIs(t, err, ErrDeviceRouteFenced)
		})
	}
}

func TestClaimsV20DMRouteEligibilityPeerPostgres(t *testing.T) {
	api, ctx, tenant, _, _ := routeExclusionPG(t)
	http := settleEligibilityRoutes(t, api, ctx)
	binding := routeBinding{tenant: tenant, placement: api.RDB.EvidencePlacementOf(ctx), epoch: http.ErasureEpoch, known: true}
	_, err := api.pinDeviceRoutesForEligibility(ctx, "activation", binding)
	require.NoError(t, err)

	peer := attributeTestTenant(tenant + "-peer")
	type countKey struct{}
	counted := context.WithValue(peer, countKey{}, true)
	require.NoError(t, api.RDB.DB(peer).Create(&controljournal.Policy{TenantId: tenant + "-peer",
		Requested: control.ModeInherit, Effective: control.ModeShadow, SyncedAt: time.Now()}).Error)
	enableAttributeClaims(t, false)
	statements := 0
	count := func(tx *gorm.DB) {
		if tx.Statement.Context.Value(countKey{}) != nil {
			statements++
		}
	}
	c := api.RDB.Database.Callback()
	require.NoError(t, c.Query().Before("gorm:query").Register("test:eligibility_query", count))
	require.NoError(t, c.Row().Before("gorm:row").Register("test:eligibility_row", count))
	require.NoError(t, c.Raw().Before("gorm:raw").Register("test:eligibility_raw", count))
	t.Cleanup(func() {
		_ = c.Query().Remove("test:eligibility_query")
		_ = c.Row().Remove("test:eligibility_row")
		_ = c.Raw().Remove("test:eligibility_raw")
	})
	require.NoError(t, api.CheckMQTT5Session(counted))
	require.Equal(t, 3, statements, "the timeout read and set, advisory key, and one route read that restores the timeout")
	enableAttributeClaims(t, true)
	statements = 0
	require.NoError(t, api.CheckMQTT5Session(counted))
	require.Equal(t, 5, statements, "with claims: the same route fence, then the owner fence and one policy read")
	require.NoError(t, pullType(api, peer, "peer-pull"))
	enableRouteExclusion(t, false)
	enableAttributeClaims(t, false)
	statements = 0
	require.NoError(t, api.CheckMQTT5Session(counted))
	require.Zero(t, statements, "the dormant CONNECT still issues no statement")
}
