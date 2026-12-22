// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func historyPostgres(t *testing.T, database string) (*Api, context.Context, *gorm.DB) {
	t.Helper()
	api, ctx, sys := routeExclusionApi(t, database)
	if want := os.Getenv("DC_IT_PGMAJOR"); want != "" {
		var major int
		require.NoError(t, sys.Raw("SELECT current_setting('server_version_num')::int / 10000").Scan(&major).Error)
		require.Equal(t, want, strconv.Itoa(major))
	}
	require.NoError(t, sys.Exec("TRUNCATE control_external_route_history").Error)
	// Exercise the control checks an enforcing build runs even for a
	// SHADOW tenant, including the pull's UPDATE RETURNING path.
	api.commandBoundary = func(*controljournal.Row, control.Activation, control.PolicyStamp) control.Action {
		return control.ActionContinue
	}
	return api, ctx, sys
}

func historyKey(t *testing.T, api *Api, ctx context.Context) dispatchTenantEpoch {
	t.Helper()
	tenant, _ := core.TenantFromContext(ctx)
	inc, err := controljournal.EvidenceIncarnation(api.RDB.DB(ctx), tenant, time.Now())
	require.NoError(t, err)
	return dispatchEpoch(tenant, api.RDB.EvidencePlacementOf(ctx), inc)
}

func TestClaimsV20CDExternalHistoryPostgres(t *testing.T) {
	api, ctx, sys := historyPostgres(t, "dcclaimsexternal")
	db := api.RDB.DB(ctx)
	key := historyKey(t, api, ctx)
	routeCommand(t, api, ctx, "old")
	require.NoError(t, sys.Exec("DROP TABLE control_external_route_history").Error)
	busy := sys.Begin()
	defer busy.Rollback()
	require.NoError(t, busy.Exec("LOCK TABLE commands, command_batches, purged_tenants, control_route_exclusions IN ROW EXCLUSIVE MODE")
	// Writers hold ROW EXCLUSIVE all day. The migration reads these tables' catalog and must not wait on them..Error)
	for range 2 {
		require.NoError(t, NewControlExternalHistorySchema().Migrate(sys))
	}
	require.NoError(t, busy.Rollback().Error)
	state, err := externalHistoryState(db, key)
	require.NoError(t, err)
	require.Equal(t, "UNKNOWN", state)
	var n int64
	require.NoError(t, sys.Model(&externalRouteHistory{}).Count(&n).Error)
	require.Zero(t, n, "no migration backfill")
	require.NoError(t, initializeCleanHistory(db, key))
	nonce, won, err := api.MarkSentByToken(ctx, "old")
	require.NoError(t, err)
	require.True(t, won)
	checkExposure(t, db, 2)
	nonce, won, err = api.ConfirmDispatch(ctx, "old", nonce)
	require.NoError(t, err)
	require.True(t, won)
	checkExposure(t, db, 3)
	_, err = api.MarkResponse(ctx, "old", "pump-old", nonce, true, ReachAnswered, nil, nil)
	require.NoError(t, err)
	for _, route := range []string{RouteMarkCommandSent, RouteConfirmCommandDispatch} {
		_, err = api.CloseCommandRoute(ctx, route, "ops", "retire")
		require.NoError(t, err)
		_, err = api.SettleCommandRoute(ctx, route)
		require.NoError(t, err)
	}
	checkAdapters(t, db, key, true, false)
	require.NoError(t, NewControlExternalHistorySchema().Migrate(sys))
	checkExposure(t, db, 3)
	require.Error(t, initializeCleanHistory(db, key))

	peer := core.WithTenant(t.Context(), "peer")
	peerDB, peerKey := api.RDB.DB(peer), historyKey(t, api, peer)
	for _, route := range []string{RouteMarkCommandSent, RouteConfirmCommandDispatch} {
		_, err = api.CloseCommandRoute(peer, route, "ops", "retire")
		require.NoError(t, err)
		_, err = api.SettleCommandRoute(peer, route)
		require.NoError(t, err)
	}
	checkAdapters(t, peerDB, peerKey, true, false)
	require.NoError(t, initializeCleanHistory(peerDB, peerKey))
	checkAdapters(t, peerDB, peerKey, true, true)
	checkAdapters(t, db, key, true, false)

	// Even a well-formed replacement with a missing constraint must fail replay.
	require.NoError(t, sys.Exec("ALTER TABLE control_external_route_history DROP CONSTRAINT control_external_route_history_generation_check").Error)
	require.Error(t, NewControlExternalHistorySchema().Migrate(sys))
	_, err = externalHistoryState(peerDB, peerKey)
	require.Error(t, err, "readiness must reject CLEAN from a changed table")
	require.NoError(t, sys.Exec("ALTER TABLE control_external_route_history ADD CHECK (generation > 0)").Error)
	require.NoError(t, NewControlExternalHistorySchema().Migrate(sys))
}

func TestClaimsV20CDExternalPurgePostgres(t *testing.T) {
	api, ctx, sys := historyPostgres(t, "dcclaimsexternalpurge")
	db := api.RDB.DB(ctx)
	routeCommand(t, api, ctx, "before")
	_, won, err := api.MarkSentByToken(ctx, "before")
	require.NoError(t, err)
	require.True(t, won)
	var survivor externalRouteHistory
	require.NoError(t, db.Take(&survivor).Error)
	require.Equal(t, "EXPOSED", survivor.State)
	system := core.WithSystemContext(ctx)
	plan, err := tenantpurge.Classify(system, sys)
	require.NoError(t, err)
	var column string
	for _, entry := range plan.OfClass(tenantpurge.ClassDirect) {
		if entry.Table.String() == "command-delivery.control_external_route_history" {
			column = entry.Column
		}
	}
	require.Equal(t, "tenant_id", column)
	now := time.Now().UTC().Add(-time.Second).Truncate(time.Microsecond)
	_, err = tenantpurge.PlantFence(system, sys, plan, "acme", now, now, nil)
	require.NoError(t, err)
	_, err = tenantpurge.Sweep(system, sys, plan, "acme", now, nil)
	require.NoError(t, err)
	require.NoError(t, tenantpurge.LiftFence(system, sys, plan, "acme", now, nil))
	var left int64
	require.NoError(t, db.Model(&externalRouteHistory{}).Count(&left).Error)
	require.Zero(t, left)
	require.NoError(t, sys.Create(&survivor).Error)
	routeCommand(t, api, ctx, "after")
	key := historyKey(t, api, ctx)
	require.Equal(t, now.UnixMicro(), key.epoch)
	state, err := externalHistoryState(db, key)
	require.NoError(t, err)
	require.Equal(t, "UNKNOWN", state)
	_, won, err = api.MarkSentByToken(ctx, "after")
	require.NoError(t, err)
	require.True(t, won)
	state, err = externalHistoryState(db, key)
	require.NoError(t, err)
	require.Equal(t, "EXPOSED", state)
	require.NoError(t, db.Model(&externalRouteHistory{}).Count(&left).Error)
	require.EqualValues(t, 2, left)
}

func TestClaimsV20CDExternalRollbackPostgres(t *testing.T) {
	api, ctx, sys := historyPostgres(t, "dcclaimsexternalrollback")
	db := api.RDB.DB(ctx)
	routeCommand(t, api, ctx, "pull")
	for range 2 {
		cmds, err := api.PullCommands(ctx, "pump-pull", 1)
		require.NoError(t, err)
		require.Len(t, cmds, 1)
		ageSent(t, api, ctx, "pull", 2*PullAckWait)
	}
	checkExposure(t, db, 2)
	before := commandRow(t, api, ctx, "pull")
	routeCommand(t, api, ctx, "grant")
	// A real statement error on the upsert must undo the nonce rotation
	// and spent attempt, even though the UPDATE already returned its row.
	require.NoError(t, sys.Exec("ALTER TABLE control_external_route_history ADD CONSTRAINT fail_record CHECK (generation <= 2)").Error)
	defer func() {
		require.NoError(t, sys.Exec("ALTER TABLE control_external_route_history DROP CONSTRAINT fail_record").Error)
	}()
	cmds, err := api.PullCommands(ctx, "pump-pull", 1)
	require.ErrorContains(t, err, "fail_record")
	require.Empty(t, cmds)
	_, won, err := api.ConfirmDispatch(ctx, "pull", before.DispatchNonce.String)
	require.ErrorContains(t, err, "fail_record")
	require.False(t, won)
	after := commandRow(t, api, ctx, "pull")
	require.Equal(t, before.DispatchNonce, after.DispatchNonce)
	require.Equal(t, before.DeliveryAttempts, after.DeliveryAttempts)
	require.Equal(t, before.SentTime, after.SentTime)
	_, won, err = api.MarkSentByToken(ctx, "grant")
	require.ErrorContains(t, err, "fail_record")
	require.False(t, won)
	require.Equal(t, CommandQueued.String(), commandStatus(t, sys, "grant"))
	checkExposure(t, db, 2)
}
