// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"github.com/stretchr/testify/require"
)

// A tenant whose configuration and MQTT 5 routes were closed on request gets its replacement
// through, and only then.
func TestClaimsV20DMReplacementNeedsClosedRoutesPostgres(t *testing.T) {
	api, ctx, tenant, sys, _ := routeExclusionPG(t)
	owner := newClaimsSwap(t, api)
	owner.routes = true
	d := seedReplacementDevice(t, api, ctx, "dozer")
	seedReplacementDevice(t, api, ctx, "spare")
	require.NoError(t, api.RDB.DB(ctx).Create(&DeviceConfigurationRevision{DeviceId: d.ID, Revision: 1, Digest: "x", Document: "{}"}).Error)
	settleEligibilityRoutes(t, api, ctx)
	activateFixture(t, api, ctx, 17, 3, control.ModeEnforce)
	swap := func(token string) error {
		_, err := api.ReplaceDevice(ctx, &DeviceReplaceRequest{DeviceToken: token}, "tech", time.Now())
		return err
	}
	refused := func(token, route string) {
		t.Helper()
		err := swap(token)
		require.ErrorIs(t, err, unitswap.ErrBlocked)
		require.ErrorContains(t, err, route)
		require.Empty(t, owner.steps)
	}

	refused("dozer", RouteDesiredConfiguration)
	_, err := api.CloseDeviceRoute(ctx, RouteDesiredConfiguration, "ops", "replace units")
	require.NoError(t, err)
	refused("dozer", RouteDesiredConfiguration)
	_, err = api.SettleDeviceRoute(ctx, RouteDesiredConfiguration)
	require.NoError(t, err)

	// A closure whose record no longer matches its digest is no evidence.
	flip := func() {
		t.Helper()
		res := sys.Exec(`UPDATE control_route_exclusions SET evidence_digest =
			set_byte(evidence_digest, 0, get_byte(evidence_digest, 0) # 1) WHERE tenant_id = ? AND route = ?`, tenant, RouteMQTT5)
		require.NoError(t, res.Error)
		require.EqualValues(t, 1, res.RowsAffected)
	}
	flip()
	refused("spare", RouteMQTT5)
	flip()

	tx := api.RDB.DB(ctx).Begin(readCommittedTx(api.RDB.DB(ctx))...)
	defer tx.Rollback()
	configuration, mqtt5, err := owner.ClosedRoutes(tx, tenant, true)
	require.NoError(t, err)
	require.True(t, configuration && mqtt5)
	for _, route := range []string{RouteDesiredConfiguration, RouteMQTT5} {
		reopen := sys.Begin()
		require.Error(t, reopen.Exec("SELECT 1 FROM control_route_exclusions WHERE tenant_id = ? AND route = ? FOR UPDATE NOWAIT", tenant, route).Error,
			"%s could reopen before the swap committed", route)
		require.NoError(t, reopen.Rollback().Error)
	}
	require.NoError(t, tx.Rollback().Error)

	for _, token := range []string{"dozer", "spare"} {
		require.NoError(t, swap(token))
		require.Equal(t, "FULL", lastSwap(t, api, ctx).Guarantee.String)
	}
}
