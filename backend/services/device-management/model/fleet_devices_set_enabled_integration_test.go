// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm/clause"
)

func TestFleetPostgresEnabledLocksDeviceBeforeEffect(t *testing.T) {
	p := newPostPG(t, "legacy")
	base := &postEnv{api: p.api, ctx: p.ctx, dev: p.devs[0], lease: p.lease}
	e := startFacetFleet(t, base, enabledFleetRequest("disable", false, base.dev.Token))
	cleanupFleetTestOperation(t, e.api, e.ctx, e.op.Token)
	db := e.api.RDB.DB(e.ctx)
	checked := false
	fleetEffectHook = func() {
		var dev Device
		err := db.Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).First(&dev, e.dev.ID).Error
		require.Equal(t, "55P03", rdb.SQLState(err), "a concurrent edit must wait for the poster's row lock")
		checked = true
	}
	t.Cleanup(func() { fleetEffectHook = nil })
	require.Equal(t, FleetPosted, e.post(t).Outcome)
	require.True(t, checked)
	require.Equal(t, FleetPostLostRace, e.post(t).Outcome)
	require.Equal(t, "SERVER_APPLIED", e.reload(t).Settlement.String)
	var dev Device
	require.NoError(t, db.First(&dev, e.dev.ID).Error)
	require.True(t, dev.IsDisabled())
}
