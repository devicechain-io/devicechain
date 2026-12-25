// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"database/sql"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

func TestFleetLatestTwoConnectionsPostgres(t *testing.T) {
	api := newPostgresProjectionApi(t, "fleetpool")
	unit := "W"
	for _, tenant := range fleetTenants {
		seedFleetLatest(t, api, tenant, "meter", 1, 7, &unit, 0)
	}
	checkFleetLatestPool(t, api)
}

// The roster join, the FILTER aggregates and the unit checks are PostgreSQL SQL: jsonb_each_text,
// a row-value IN and timestamptz comparison, none of which the SQLite fixtures evaluate.
func TestFleetLatestOnPostgres(t *testing.T) {
	api := newPostgresProjectionApi(t, "fleetlatest")
	ctx := core.WithTenant(t.Context(), "acme")
	db := api.RDB.DB(ctx)
	kw, w, dataType := "kW", "W", "DOUBLE"
	seed := func(token string, id int64, value float64, unit *string, age time.Duration) {
		require.NoError(t, db.Create(&DeviceState{DeviceToken: token, Incarnation: sql.NullInt64{Int64: id, Valid: true}}).Error)
		require.NoError(t, db.Create(&LatestMeasurement{
			DeviceToken: token, Name: "power", Value: sql.NullFloat64{Float64: value, Valid: true},
			Unit: unit, DataType: &dataType, OccurredTime: time.Now().UTC().Add(-age),
		}).Error)
	}
	seed("fresh-1", 1, 4, &kw, 0)
	seed("fresh-2", 2, 10, &kw, 0)
	seed("stale", 3, 100, &w, time.Hour)
	roster := map[string]uint64{"fresh-1": 1, "fresh-2": 2, "stale": 3, "missing": 4, "moved": 9}
	api.FleetMembership = fleetRosterFunc(func() map[string]uint64 { return roster })
	typ := "sensor"
	got, err := api.readFleetLatestMeasurement(ctx, db, FleetLatestTarget{DeviceTypeToken: &typ}, "power", time.Minute)
	require.NoError(t, err)
	require.Equal(t, int32(5), got.VisibleMembers)
	require.Equal(t, int32(2), got.Contributing)
	require.Equal(t, int32(1), got.Stale)
	require.Equal(t, int32(2), got.Missing)
	require.Equal(t, 14.0, *got.Sum)
	require.Equal(t, 7.0, *got.Average)
	require.Equal(t, "kW", *got.Unit)

	// A reused token with another incarnation contributes nothing.
	roster = map[string]uint64{"fresh-1": 99, "fresh-2": 2}
	got, err = api.readFleetLatestMeasurement(ctx, db, FleetLatestTarget{DeviceTypeToken: &typ}, "power", time.Minute)
	require.NoError(t, err)
	require.Equal(t, int32(1), got.Contributing)
	require.Equal(t, 10.0, *got.Sum)

	// Mixed fresh units are refused.
	seed("fresh-w", 5, 1, &w, 0)
	roster = map[string]uint64{"fresh-1": 1, "fresh-w": 5}
	_, err = api.readFleetLatestMeasurement(ctx, db, FleetLatestTarget{DeviceTypeToken: &typ}, "power", time.Minute)
	var refusal *FleetLatestError
	require.ErrorAs(t, err, &refusal)
	require.Equal(t, "FLEET_MIXED_UNITS", refusal.Code)
}
