// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
)

func TestFleetMembershipPreviewDisabledAfterStart(t *testing.T) {
	// Registration lasts for the process lifetime. Let the enabled child leave
	// its database for the default-off parent, as on a restart.
	const key = "DC_TEST_FLEET_MEMBERSHIP_DB"
	path := os.Getenv(key)
	if path == "" {
		path = filepath.Join(t.TempDir(), "fleet.db")
		t.Setenv(key, path)
	}
	if inFleetMembershipPreview(t) {
		base, _ := membershipFixture(t)
		for _, token := range []string{"pending", "posted"} {
			e := startFacetFleet(t, base, membershipRequest(token, "ADD", base.dev.Token))
			if token == "posted" {
				require.Equal(t, FleetPosted, e.post(t).Outcome)
			}
			_, err := e.api.PauseFleetOperation(e.ctx, token, alice.Name)
			require.NoError(t, err)
		}
		readyOp(t, base.api, base.ctx, "config", FleetSafetyRequest{}, base.dev.Token)
		require.NoError(t, base.api.RDB.Database.Exec("VACUUM INTO ?", path).Error)
		return
	}

	armed(t)
	db := sqlitetest.OpenDSN(t, path, nil)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	api := NewApi(&rdb.RdbManager{Database: db})
	ctx := core.WithTenant(context.Background(), "acme")
	config, err := api.FleetOperationByToken(ctx, "config")
	require.NoError(t, err)
	require.NotNil(t, config)
	_, err = api.StartFleetOperation(ctx, config.Token, config.ContractDigest, alice)
	requireFleetCode(t, err, FleetCodeQuotaExceeded)
	pending, err := api.FleetOperationByToken(ctx, "pending")
	require.NoError(t, err)
	_, err = api.ResumeFleetOperation(ctx, pending.Token, pending.ContractDigest, nil, alice)
	requireFleetCode(t, err, FleetCodeNewerThanServer)
	aborted, err := api.AbortFleetOperation(ctx, pending.Token, alice.Name)
	require.NoError(t, err)
	require.Equal(t, FleetDispatchAborted, aborted.Dispatch)
	require.Equal(t, pending.ExecutionEpoch+1, aborted.ExecutionEpoch)
	var line FleetOperationLine
	require.NoError(t, api.RDB.DB(ctx).Where("operation_id = ?", aborted.ID).First(&line).Error)
	require.Equal(t, FleetPostingCancelled, line.Posting)
	_, err = api.StartFleetOperation(ctx, config.Token, config.ContractDigest, alice)
	require.NoError(t, err)

	posted, err := api.AbortFleetOperation(ctx, "posted", alice.Name)
	require.NoError(t, err)
	require.Equal(t, fleetEvidenceClosedText, posted.Evidence)
	require.NoError(t, api.RetainFleetOperations(ctx, posted.ClosedAt.Time))
	require.NoError(t, db.WithContext(ctx).First(aborted, aborted.ID).Error)
	require.True(t, aborted.LinesPurgedAt.Valid)
	var applied FleetOperationLine
	require.NoError(t, db.WithContext(ctx).Where("operation_id = ?", posted.ID).First(&applied).Error)
	require.Equal(t, string(ledger.SettlementServerApplied), applied.Settlement.String)
}

func TestFleetDormantMembershipExpiry(t *testing.T) {
	api, ctx := fleetFixture(t, 0)
	db := api.RDB.DB(ctx)
	for _, state := range []string{FleetDispatchReady, FleetDispatchPlanning} {
		op := seedExpiryOperation(t, api, ctx, state, state, time.Now())
		require.NoError(t, db.Model(op).Updates(map[string]any{"kind": FleetKindGroupsMembership, "driver_protocol": 2}).Error)
	}
	require.NoError(t, api.SweepExpiredFleetOperations(context.Background()))
	for state, reason := range map[string]string{FleetDispatchReady: FleetAbortExpiredUnstarted, FleetDispatchPlanning: FleetAbortPlanningDropped} {
		op, err := api.FleetOperationByToken(ctx, state)
		require.NoError(t, err)
		require.Equal(t, FleetDispatchAborted, op.Dispatch)
		require.Equal(t, reason, op.PauseReason)
	}
}
