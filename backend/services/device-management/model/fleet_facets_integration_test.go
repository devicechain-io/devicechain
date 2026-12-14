// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"testing"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestFleetPostgresFacetRefusesNULAtAdmission(t *testing.T) {
	p := newPostPG(t, "legacy")
	e := &postEnv{api: p.api, ctx: p.ctx}
	declareFleetFacet(t, e, "region", "STRING")
	requireFacetBulkAdmissionRefused(t, p.api, p.ctx, facetFleetRequest("nul", "region", "STRING", "north\x00west", p.devs[0].Token))
}

func TestFleetPostgresFacetDeclarationLockAndServerVerdict(t *testing.T) {
	p := newPostPG(t, "legacy")
	base := &postEnv{api: p.api, ctx: p.ctx, dev: p.devs[0], lease: p.lease}
	declareFleetFacet(t, base, "score", "LONG")
	e := startFacetFleet(t, base, facetFleetRequest("facet", "score", "LONG", "3", base.dev.Token))
	cleanupFleetTestOperation(t, e.api, e.ctx, e.op.Token)
	db := e.api.RDB.DB(e.ctx)
	locked := false
	fleetPostHook = func(stage string, _ *gorm.DB) {
		if stage != "locked" {
			return
		}
		var available bool
		require.NoError(t, db.Raw("SELECT pg_try_advisory_xact_lock(?)", facetImportLockID(p.tenant, "device", "score")).Scan(&available).Error)
		require.False(t, available, "a concurrent declaration change must wait while the poster owns the device lock")
		locked = true
	}
	t.Cleanup(func() { fleetPostHook = nil })
	require.Equal(t, FleetPosted, e.post(t).Outcome)
	require.True(t, locked)
	require.Equal(t, FleetPostLostRace, e.post(t).Outcome)
	line := e.reload(t)
	require.Equal(t, string(ledger.SettlementServerApplied), line.Settlement.String)
	require.False(t, line.SettleBy.Valid)
	require.False(t, line.PostedRevision.Valid)
	// Replay against a real committed verdict. Replacing the constraint preserves both vocabularies.
	require.NoError(t, schema.NewFleetServerAppliedSchema().Migrate(e.api.RDB.Database))
	require.True(t, e.api.RDB.Database.Migrator().HasIndex(&FleetOperationLine{}, "idx_fleet_operation_lines_settlement"))
	require.Equal(t, line.Settlement, e.reload(t).Settlement)
}
