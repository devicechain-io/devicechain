// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration && claimsfixture

package model

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"github.com/stretchr/testify/require"
)

// The activation Qualify read must stand until the swap commits: no step of another activation
// can take its lock or change the policy row before that.
func TestClaimsV20DMReplacementPinsActivationPostgres(t *testing.T) {
	api, ctx, tenant := controlPG(t)
	owner := newClaimsSwap(t, api)
	activateFixture(t, api, ctx, 17, 3, control.ModeEnforce)
	sys := api.RDB.DB(core.WithSystemContext(ctx))
	free := func() (locked bool) {
		step := sys.Begin()
		defer step.Rollback()
		require.NoError(t, step.Raw("SELECT pg_try_advisory_xact_lock(hashtextextended('dm:control:' || ?, 0))", tenant).Scan(&locked).Error)
		if row := step.Exec("SELECT 1 FROM control_admission_policies WHERE tenant_id = ? FOR UPDATE NOWAIT", tenant); locked {
			require.NoError(t, row.Error)
		} else {
			require.Error(t, row.Error)
		}
		return locked
	}
	require.True(t, free())
	swap := api.RDB.DB(ctx).Begin(readCommittedTx(api.RDB.DB(ctx))...)
	defer swap.Rollback()
	want := control.PolicyStamp{Tenant: tenant, Epoch: 17, Revision: 3}
	require.NoError(t, owner.Qualify(swap, unitswap.Binding{}, want))
	require.False(t, free(), "the activation could change before the swap committed")
	want.Revision++
	require.ErrorIs(t, owner.Qualify(swap, unitswap.Binding{}, want), unitswap.ErrBlocked)
	require.NoError(t, swap.Rollback().Error)
	require.True(t, free())
}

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
