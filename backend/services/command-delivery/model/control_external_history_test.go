// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
)

func historyFixture(t *testing.T, fence bool) (*Api, context.Context, *gorm.DB, dispatchTenantEpoch) {
	t.Helper()
	api := newTestApi(t)
	ctx := as(tenantCtx(), personClaims())
	db := api.RDB.DB(ctx)
	require.NoError(t, db.WithContext(core.WithSystemContext(ctx)).AutoMigrate(&CommandRouteExclusion{}, &httpPullExclusion{}, &externalRouteHistory{}, &rdb.PurgedTenant{}, &dispatchReservation{}))
	if fence {
		require.NoError(t, rdb.RegisterTenantFence(api.RDB.Database))
	}
	enableRouteExclusion(t, true)
	return api, ctx, db, dispatchEpoch("acme", api.RDB.EvidencePlacementOf(ctx), rdb.TenantIncarnation{Known: true})
}

func closeForHistory(t *testing.T, db *gorm.DB, routes ...string) {
	t.Helper()
	now := time.Now().UTC()
	for _, route := range routes {
		r := CommandRouteExclusion{TenantId: "acme", Route: route, State: RouteClosed, Generation: 1, ClosingAt: now, ClosedAt: &now}
		digest, err := r.closureDigest()
		require.NoError(t, err)
		r.EvidenceDigest = digest
		require.NoError(t, db.Create(&r).Error)
	}
}

func adapterEvidence(key dispatchTenantEpoch, qualified bool) controljournal.ReadinessEvidence {
	return controljournal.ReadinessEvidence{Tenant: key.tenant, CanEnforce: qualified, WriterProtocol: controljournal.WriterProtocol,
		Transports: []string{"mqtt", "lpwan", "lwm2m", "sparkplug", "http_pull"}}
}

func checkAdapters(t *testing.T, db *gorm.DB, key dispatchTenantEpoch, qualified, excluded bool) {
	t.Helper()
	out := adapterEvidence(key, qualified)
	require.NoError(t, commandRouteEvidence(db, &out, key))
	for _, route := range []string{"LORAWAN", "LWM2M", "SPARKPLUG"} {
		require.Contains(t, out.Routes, controljournal.RouteEvidence{Route: route, Excluded: excluded})
	}
}

func TestTerminalizedExternalGrantStillBlocks(t *testing.T) {
	api, ctx, db, key := historyFixture(t, true)
	require.NoError(t, initializeCleanHistory(db, key))
	cmd := enqueueFor(t, api, ctx, "command", "pump")
	nonce, won, err := api.MarkSentByToken(ctx, cmd.Token)
	require.NoError(t, err)
	require.True(t, won)
	done, err := api.MarkResponse(ctx, cmd.Token, cmd.DeviceToken, nonce, true, ReachAnswered, nil, nil)
	require.NoError(t, err)
	require.Equal(t, CommandSuccessful.String(), done.Status)
	closeForHistory(t, db, RouteMarkCommandSent, RouteConfirmCommandDispatch)
	state, err := externalHistoryState(db, key)
	require.NoError(t, err)
	require.Equal(t, "EXPOSED", state)
	checkAdapters(t, db, key, true, false)
	require.Error(t, initializeCleanHistory(db, key), "creation must not reset an exposure")
	checkAdapters(t, db, key, true, false)
}

func TestUnknownHistoryBlocksAdapters(t *testing.T) {
	_, _, db, key := historyFixture(t, true)
	closeForHistory(t, db, RouteMarkCommandSent, RouteConfirmCommandDispatch)
	checkAdapters(t, db, key, true, false)
	state, err := externalHistoryState(db, key)
	require.NoError(t, err)
	require.Equal(t, "UNKNOWN", state)
	unknown := key.historyRow(externalUnknown)
	require.NoError(t, db.Create(&unknown).Error)
	require.Error(t, initializeCleanHistory(db, key))
	checkAdapters(t, db, key, true, false)
}

func TestAdapterHistoryRequiresBothClosuresAndQualifiedSenders(t *testing.T) {
	_, _, db, key := historyFixture(t, true)
	require.NoError(t, initializeCleanHistory(db, key))
	closeForHistory(t, db, RouteMarkCommandSent)
	checkAdapters(t, db, key, true, false)
	closeForHistory(t, db, RouteConfirmCommandDispatch)
	checkAdapters(t, db, key, false, false)
	checkAdapters(t, db, key, true, true)
	for _, change := range []func(*dispatchTenantEpoch){
		func(k *dispatchTenantEpoch) { k.placement.Group++ },
		func(k *dispatchTenantEpoch) { k.placement.Generation++ },
		func(k *dispatchTenantEpoch) { k.epoch++ },
		func(k *dispatchTenantEpoch) { k.known = false },
		func(k *dispatchTenantEpoch) { k.placement.Known = false },
	} {
		other := key
		change(&other)
		state, err := externalHistoryState(db, other)
		require.NoError(t, err)
		require.Equal(t, "UNKNOWN", state)
	}
	require.NoError(t, db.Where("route = ?", RouteMarkCommandSent).Delete(&CommandRouteExclusion{}).Error)
	checkAdapters(t, db, key, true, false)
}

func TestMissingEpochCannotLeaveCleanHistory(t *testing.T) {
	api, ctx, db, key := historyFixture(t, false)
	require.NoError(t, initializeCleanHistory(db, key))
	enqueueFor(t, api, ctx, "grant", "pump")
	_, won, err := api.MarkSentByToken(ctx, "grant")
	require.NoError(t, err)
	require.True(t, won)
	state, err := externalHistoryState(db, key)
	require.NoError(t, err)
	require.Equal(t, "UNKNOWN", state)
}

func checkExposure(t *testing.T, db *gorm.DB, generation int64) {
	t.Helper()
	var rows []externalRouteHistory
	require.NoError(t, db.Find(&rows).Error)
	require.Len(t, rows, 1)
	require.Equal(t, "EXPOSED", rows[0].State)
	require.Equal(t, generation, rows[0].Generation)
}

func TestExternalConfirmationOnlyRecordsWinners(t *testing.T) {
	api, ctx, db, key := historyFixture(t, true)
	cmd := enqueueFor(t, api, ctx, "publish", "pump")
	nonce, won, err := api.MarkSent(ctx, cmd.ID)
	require.NoError(t, err)
	require.True(t, won)
	state, err := externalHistoryState(db, key)
	require.NoError(t, err)
	require.Equal(t, "UNKNOWN", state, "broker claim")
	next, won, err := api.ConfirmDispatch(ctx, cmd.Token, nonce)
	require.NoError(t, err)
	require.True(t, won)
	checkExposure(t, db, 1)
	_, won, err = api.ConfirmDispatch(ctx, cmd.Token, nonce)
	require.NoError(t, err)
	require.False(t, won)
	checkExposure(t, db, 1)
	_, won, err = api.ConfirmDispatch(ctx, cmd.Token, next)
	require.NoError(t, err)
	require.True(t, won)
	checkExposure(t, db, 2)
}

// A pull and its reclaim are HTTP_PULL's to account for. Handing the same
// command to an adapter afterwards still exposes the tenant.
func TestDirectPullLeavesAdapterHistoryClean(t *testing.T) {
	api, ctx, db, key := historyFixture(t, true)
	require.NoError(t, initializeCleanHistory(db, key))
	enqueueFor(t, api, ctx, "retry", "pump")
	var nonce string
	for attempt := 1; attempt <= 2; attempt++ {
		got, err := api.PullCommands(ctx, "pump", 1)
		require.NoError(t, err)
		require.Len(t, got, 1)
		require.Equal(t, attempt, got[0].Attempt)
		nonce = got[0].Command.DispatchNonce.String
		row, err := externalHistory(db, key)
		require.NoError(t, err)
		require.Equal(t, key.historyRow(externalClean), row)
		ageSent(t, api, ctx, "retry", 2*PullAckWait)
	}
	_, won, err := api.ConfirmDispatch(ctx, "retry", nonce)
	require.NoError(t, err)
	require.True(t, won)
	checkExposure(t, db, 2)
}

func TestExternalHistoryFailureRollsBackClaim(t *testing.T) {
	api, ctx, db, _ := historyFixture(t, true)
	enqueueFor(t, api, ctx, "grant", "pump")
	require.NoError(t, db.Exec("DROP TABLE control_external_route_history").Error)
	nonce, won, err := api.MarkSentByToken(ctx, "grant")
	row := commandRow(t, api, ctx, "grant")
	require.Equal(t, CommandQueued.String(), row.Status)
	require.False(t, row.DispatchNonce.Valid)
	require.False(t, row.SentTime.Valid)
	require.Error(t, err)
	require.False(t, won)
	require.Empty(t, nonce)
}

func TestExternalHistoryDormantQueryCount(t *testing.T) {
	require.Equal(t, control.Enforced, routeExclusionEnabled, "shipped claim path")
	api, ctx, db, key := historyFixture(t, true)
	enableRouteExclusion(t, false)
	enqueueFor(t, api, ctx, "mark", "pump")
	enqueueFor(t, api, ctx, "pull", "meter")
	broker := enqueueFor(t, api, ctx, "broker", "motor")
	var queries []string
	api.RDB.Database.Logger = sqlRecorder{captured: &queries}
	// An enforcing build's claims also read the activation, the incarnation and the
	// route: enforced is the count there. Neither build may touch the history.
	check := func(name string, count, enforced int) {
		t.Helper()
		if control.Enforced {
			count = enforced
		}
		require.Len(t, queries, count, name)
		for _, q := range queries {
			require.NotContains(t, q, "control_external_route_history")
		}
		queries = nil
	}
	require.ErrorIs(t, initializeCleanHistory(db, key), ErrCommandRouteClosureUnavailable)
	check("initialize", 0, 0)
	_, won, err := api.MarkSent(ctx, broker.ID)
	require.NoError(t, err)
	require.True(t, won)
	check("broker", 2, 4)
	nonce, won, err := api.MarkSentByToken(ctx, "mark")
	require.NoError(t, err)
	require.True(t, won)
	check("mark", 2, 4)
	_, won, err = api.ConfirmDispatch(ctx, "mark", nonce)
	require.NoError(t, err)
	require.True(t, won)
	check("confirm", 2, 6)
	for _, name := range []string{"pull", "reclaim"} {
		rows, err := api.PullCommands(ctx, "meter", 1)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		check(name, 8, 9)
		ageSent(t, api, ctx, "pull", 2*PullAckWait)
		queries = nil
	}
	checkAdapters(t, api.RDB.DB(ctx), key, true, false)
	check("readiness", 2, 2)
	var count int64
	require.NoError(t, db.Model(&externalRouteHistory{}).Count(&count).Error)
	require.Zero(t, count)
}

func enableRouteExclusion(t *testing.T, on bool) {
	t.Helper()
	old := routeExclusionEnabled
	routeExclusionEnabled = on
	t.Cleanup(func() { routeExclusionEnabled = old })
}

func TestPullSecondClaimFailureKeepsFirstGrant(t *testing.T) {
	api, ctx, db, _ := historyFixture(t, true)
	enqueueFor(t, api, ctx, "first", "pump")
	enqueueFor(t, api, ctx, "second", "pump")
	require.NoError(t, db.Exec(`CREATE TRIGGER refuse_second BEFORE UPDATE ON commands WHEN NEW.token = 'second'
BEGIN SELECT RAISE(ABORT, 'planted claim failure'); END`).Error)
	pulled, err := api.PullCommands(ctx, "pump", 2)
	second := commandRow(t, api, ctx, "second")
	require.Equal(t, CommandQueued.String(), second.Status)
	require.False(t, second.DispatchNonce.Valid)
	require.False(t, second.SentTime.Valid)
	first := commandRow(t, api, ctx, "first")
	require.Equal(t, CommandSent.String(), first.Status)
	require.True(t, first.DispatchNonce.Valid)
	require.NoError(t, err)
	require.Len(t, pulled, 1)
	require.Equal(t, first.DispatchNonce, pulled[0].Command.DispatchNonce)
}

// Real CD policy lookup, without the test reservation participant. A v1.18
// SENT envelope and a PARKED row with a retained nonce can coexist in both
// tenants. Only the SHADOW tenant can win either legacy claim.
func TestSparkplugTenantClaims(t *testing.T) {
	api, ctx := commandActivationFixture(t)
	enableRouteExclusion(t, true)
	require.NoError(t, api.RDB.DB(core.WithSystemContext(ctx)).AutoMigrate(&externalRouteHistory{}))
	require.NoError(t, rdb.RegisterTenantFence(api.RDB.Database))
	for _, tenant := range []string{"acme", "shadow"} {
		ctx := gateCtx(tenant)
		active, err := api.BrokerDispatchEnforced(ctx)
		require.NoError(t, err)
		require.Equal(t, tenant == "acme", active)
		for _, wake := range []bool{false, true} {
			token, status := "live", CommandSent
			if wake {
				token, status = "wake", CommandParked
			}
			cmd := &Command{DeviceToken: "pump", Name: "sparkplug.write", Status: status.String()}
			cmd.Token = token
			cmd.DispatchNonce.String, cmd.DispatchNonce.Valid = "v118", true
			require.NoError(t, api.RDB.DB(ctx).Create(withOriginClass(cmd)).Error)
			prior := "v118"
			if wake {
				mark, won, err := api.MarkSentByToken(ctx, token)
				if active {
					require.ErrorIs(t, err, errControlDeferred)
					require.False(t, won)
					continue
				}
				require.NoError(t, err)
				require.True(t, won)
				require.NotEqual(t, prior, mark)
				prior = mark
			}
			next, won, err := api.ConfirmDispatch(ctx, token, prior)
			if active {
				require.ErrorIs(t, err, errControlDeferred)
				require.False(t, won)
				continue
			}
			require.NoError(t, err)
			require.True(t, won)
			require.NotEmpty(t, next)
			require.NotEqual(t, prior, next)
			require.Equal(t, next, commandRow(t, api, ctx, token).DispatchNonce.String)
			_, won, err = api.ConfirmDispatch(ctx, token, prior)
			require.NoError(t, err)
			require.False(t, won)
		}
	}
}

// An enforcing build proves the adapters of a tenant that is CLEAN from birth with its own
// capability. A build that cannot enforce reports none.
func TestAnEnforcingBuildNeedsNoAdapterTransport(t *testing.T) {
	require.Equal(t, capabilityOf(control.Enforced), buildCapability)
	require.Equal(t, control.Enforced, buildCapability.CanEnforce)
	_, _, db, key := historyFixture(t, true)
	require.NoError(t, initializeCleanHistory(db, key))
	closeForHistory(t, db, RouteMarkCommandSent, RouteConfirmCommandDispatch)
	for _, enforced := range []bool{false, true} {
		out := adapterEvidence(key, enforced)
		out.Transports = capabilityOf(enforced).Transports
		require.NoError(t, commandRouteEvidence(db, &out, key))
		for _, route := range []string{"LORAWAN", "LWM2M", "SPARKPLUG"} {
			require.Contains(t, out.Routes, controljournal.RouteEvidence{Route: route, Excluded: enforced})
		}
	}
}
