// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/cmddownlink"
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

// beforeWriterEvidence returns a migrated database to the state in which the evidence tables' own
// migrations ran: no writer guard on them yet.
func beforeWriterEvidence(t *testing.T, db *gorm.DB) {
	t.Helper()
	for _, table := range strings.Fields(writerEvidenceRelations) {
		require.NoError(t, db.Exec(`DROP TRIGGER dc_admit_control_writer ON "command-delivery".`+table).Error)
	}
	require.NoError(t, db.Exec(`CREATE OR REPLACE FUNCTION "command-delivery".dc_preserve_writer_floor() RETURNS trigger LANGUAGE plpgsql SET search_path = pg_catalog AS $writer$`+writerFloorSource+`$writer$`).Error)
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
	beforeWriterEvidence(t, sys)
	require.NoError(t, sys.Exec("DROP TABLE control_external_route_history").Error)
	busy := sys.Begin()
	defer busy.Rollback()
	require.NoError(t, busy.Exec("LOCK TABLE commands, command_batches, purged_tenants, control_route_exclusions IN ROW EXCLUSIVE MODE").Error)
	// Writers hold ROW EXCLUSIVE all day. The migration reads these tables' catalog and must not wait on them.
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

func TestSparkplugRepairPostgres(t *testing.T) {
	api, ctx, sys := historyPostgres(t, "dcshadowrepair")
	db := api.RDB.DB(ctx)
	require.NoError(t, initializeCleanHistory(db, historyKey(t, api, ctx)))
	require.NoError(t, api.AuthorizeSparkplugRepair(ctx))
	checkExposure(t, db, 2)
	routeCommand(t, api, ctx, "read")
	mark, won, err := api.MarkSentByToken(ctx, "read")
	require.NoError(t, err)
	require.True(t, won)
	service := serviceClaims()
	service.Subject = "lwm2m-ingest"
	permit, won, err := api.ConfirmDispatch(auth.WithClaims(ctx, service), "read", mark)
	require.NoError(t, err)
	require.True(t, won)
	require.True(t, strings.HasPrefix(permit, cmddownlink.ShadowDispatchPrefix))
	checkExposure(t, db, 4)
	// A failed COMMIT must withhold the authorization even after a successful upsert.
	require.NoError(t, sys.Exec(`CREATE OR REPLACE FUNCTION refuse_grant() RETURNS trigger LANGUAGE plpgsql AS
		$$ BEGIN RAISE EXCEPTION 'grant_commit'; END $$;
		CREATE CONSTRAINT TRIGGER refuse_grant AFTER UPDATE ON control_external_route_history
		DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION refuse_grant()`).Error)
	require.ErrorContains(t, api.AuthorizeSparkplugRepair(ctx), "grant_commit")
	require.NoError(t, sys.Exec("DROP FUNCTION refuse_grant() CASCADE").Error)
	checkExposure(t, db, 4)
	for _, fence := range []string{
		`INSERT INTO control_activation_stages (tenant_id, prepared_epoch, prepared_revision) VALUES ('acme', 2, 2)`,
		`INSERT INTO control_delivery_holds VALUES ('acme', 1, 1, sha256('binding'), NULL)`,
		`INSERT INTO control_admission_policies (tenant_id, requested, effective, revision, activation_epoch) VALUES ('acme', 'ENFORCE', 'ENFORCE', 2, 2)`,
		`INSERT INTO control_activation_identities (tenant_id, incarnation, placement_group, placement_epoch, erasure_epoch,
			epoch, revision, request_id, target, binding_hash, state, prepared_at)
			VALUES ('acme', 1, 0, 0, 0, 2, 2, 'open', 'SHADOW', sha256('b'), 'PREPARED', now())`,
	} {
		require.NoError(t, sys.Exec(fence).Error)
		require.Error(t, api.AuthorizeSparkplugRepair(ctx), fence)
		require.NoError(t, sys.Exec("TRUNCATE control_activation_stages, control_delivery_holds, control_admission_policies, control_activation_identities").Error)
	}
	require.NoError(t, sys.Exec("ALTER TABLE control_external_route_history ADD CONSTRAINT fail_repair CHECK (generation <= 4)").Error)
	defer sys.Exec("ALTER TABLE control_external_route_history DROP CONSTRAINT fail_repair")
	require.ErrorContains(t, api.AuthorizeSparkplugRepair(ctx), "fail_repair")
	_, err = api.CloseCommandRoute(ctx, RouteConfirmCommandDispatch, "ops", "retire")
	require.NoError(t, err)
	require.ErrorIs(t, api.AuthorizeSparkplugRepair(ctx), ErrCommandRouteExcluded)
	checkExposure(t, db, 4)
}

// The SHADOW tag asks the LwM2M adapter for its ordinary exchange. No other transport's
// confirmation carries it.
func TestOnlyLwM2MConfirmationsAreTaggedPostgres(t *testing.T) {
	api, ctx, _ := historyPostgres(t, "dcshadowtag")
	require.NoError(t, initializeCleanHistory(api.RDB.DB(ctx), historyKey(t, api, ctx)))
	for _, tc := range []struct {
		subject string
		tagged  bool
	}{{"sparkplug-ingest", false}, {"outbound-connectors", false}, {"lwm2m-ingest", true}} {
		routeCommand(t, api, ctx, tc.subject)
		mark, won, err := api.MarkSentByToken(ctx, tc.subject)
		require.NoError(t, err)
		require.True(t, won)
		service := serviceClaims()
		service.Subject = tc.subject
		permit, won, err := api.ConfirmDispatch(auth.WithClaims(ctx, service), tc.subject, mark)
		require.NoError(t, err)
		require.True(t, won)
		require.Equal(t, tc.tagged, strings.HasPrefix(permit, cmddownlink.ShadowDispatchPrefix), tc.subject)
	}
}

func TestClaimsV20CDExternalRollbackPostgres(t *testing.T) {
	api, ctx, sys := historyPostgres(t, "dcclaimsexternalrollback")
	db := api.RDB.DB(ctx)
	routeCommand(t, api, ctx, "sent")
	nonce, won, err := api.MarkSentByToken(ctx, "sent")
	require.NoError(t, err)
	require.True(t, won)
	_, won, err = api.ConfirmDispatch(ctx, "sent", nonce)
	require.NoError(t, err)
	require.True(t, won)
	checkExposure(t, db, 2)
	before := commandRow(t, api, ctx, "sent")
	routeCommand(t, api, ctx, "grant")
	// A real statement error on the upsert must undo the nonce rotation
	// and spent attempt, even though the UPDATE already returned its row.
	require.NoError(t, sys.Exec("ALTER TABLE control_external_route_history ADD CONSTRAINT fail_record CHECK (generation <= 2)").Error)
	defer func() {
		require.NoError(t, sys.Exec("ALTER TABLE control_external_route_history DROP CONSTRAINT fail_record").Error)
	}()
	_, won, err = api.ConfirmDispatch(ctx, "sent", before.DispatchNonce.String)
	require.ErrorContains(t, err, "fail_record")
	require.False(t, won)
	after := commandRow(t, api, ctx, "sent")
	require.Equal(t, before.DispatchNonce, after.DispatchNonce)
	require.Equal(t, before.DeliveryAttempts, after.DeliveryAttempts)
	require.Equal(t, before.SentTime, after.SentTime)
	_, won, err = api.MarkSentByToken(ctx, "grant")
	require.ErrorContains(t, err, "fail_record")
	require.False(t, won)
	require.Equal(t, CommandQueued.String(), commandStatus(t, sys, "grant"))
	checkExposure(t, db, 2)
}
