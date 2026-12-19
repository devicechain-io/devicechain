// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

type fleetRosterFunc func() map[string]uint64

func (f fleetRosterFunc) Members(context.Context, FleetLatestTarget) (map[string]uint64, error) {
	return f(), nil
}

func fleetLatestFixture(t *testing.T) (*Api, context.Context, FleetLatestTarget) {
	t.Helper()
	api := newTestApi(t)
	require.NoError(t, api.RDB.Database.AutoMigrate(&LatestMeasurement{}))
	ctx := auth.WithClaims(core.WithTenant(t.Context(), "acme"), &auth.Claims{
		TokenType: auth.TokenTypeAccess, Tenant: "acme",
		Authorities: []string{string(auth.StateRead), string(auth.DeviceRead)},
	})
	typ := "sensor"
	return api, ctx, FleetLatestTarget{DeviceTypeToken: &typ}
}

func seedFleetLatest(t *testing.T, api *Api, tenant, token string, id int64, value float64, unit *string, age time.Duration) {
	t.Helper()
	db := api.RDB.DB(core.WithTenant(t.Context(), tenant))
	dataType := "INT"
	require.NoError(t, db.Create(&DeviceState{
		DeviceToken: token, Incarnation: sql.NullInt64{Int64: id, Valid: true},
		ScopeAnchors: ownerSet([]string{"customer:acme"}),
	}).Error)
	require.NoError(t, db.Create(&LatestMeasurement{
		DeviceToken: token, Name: "power", Value: sql.NullFloat64{Float64: value, Valid: true},
		Unit: unit, DataType: &dataType, OccurredTime: time.Now().UTC().Add(-age),
	}).Error)
}

func TestFleetLatestStaleAndMissing(t *testing.T) {
	api, ctx, target := fleetLatestFixture(t)
	unit, staleUnit := "kW", "W"
	seedFleetLatest(t, api, "acme", "fresh-1", 1, 4, &unit, 0)
	seedFleetLatest(t, api, "acme", "fresh-2", 2, 10, &unit, 0)
	seedFleetLatest(t, api, "acme", "stale", 3, 100, &staleUnit, time.Hour)
	api.FleetMembership = fleetRosterFunc(func() map[string]uint64 {
		return map[string]uint64{"fresh-1": 1, "fresh-2": 2, "stale": 3, "missing": 4}
	})
	got, err := api.FleetLatestMeasurement(ctx, target, "power", 60)
	require.NoError(t, err)
	require.Equal(t, int32(4), got.VisibleMembers)
	require.Equal(t, int32(2), got.Contributing)
	require.Equal(t, int32(1), got.Stale)
	require.Equal(t, int32(1), got.Missing)
	require.Equal(t, 14.0, *got.Sum)
	require.Equal(t, 7.0, *got.Average)
	require.Equal(t, 4.0, *got.Min)
	require.Equal(t, 10.0, *got.Max)
	require.Equal(t, unit, *got.Unit)
	require.False(t, got.AsOf.IsZero())
}

func TestFleetLatestCannotUseAnotherTenantsIncarnation(t *testing.T) {
	api, ctx, target := fleetLatestFixture(t)
	unit := "kW"
	seedFleetLatest(t, api, "acme", "same-token", 10, 400, &unit, 0)
	seedFleetLatest(t, api, "other", "same-token", 20, 600, &unit, 0)
	api.FleetMembership = fleetRosterFunc(func() map[string]uint64 { return map[string]uint64{"same-token": 20} })
	got, err := api.FleetLatestMeasurement(ctx, target, "power", 60)
	require.NoError(t, err)
	require.Zero(t, got.Contributing)
	require.Equal(t, int32(1), got.Missing)
	require.Nil(t, got.Sum)
}

func TestFleetLatestRefusesPreviousIncarnation(t *testing.T) {
	api, ctx, target := fleetLatestFixture(t)
	unit := "kW"
	seedFleetLatest(t, api, "acme", "reused", 10, 400, &unit, 0)
	api.FleetMembership = fleetRosterFunc(func() map[string]uint64 { return map[string]uint64{"reused": 20} })
	got, err := api.FleetLatestMeasurement(ctx, target, "power", 60)
	require.NoError(t, err)
	require.Zero(t, got.Contributing)
	require.Equal(t, int32(1), got.Missing)
	require.Nil(t, got.Sum)
	require.Nil(t, got.Average)
	require.Nil(t, got.Min)
	require.Nil(t, got.Max)
	require.Nil(t, got.Unit)
}

func TestFleetLatestReassignmentWhileProjectionStillShowsOldOwner(t *testing.T) {
	api, ctx, target := fleetLatestFixture(t)
	unit := "kW"
	seedFleetLatest(t, api, "acme", "moving", 1, 400, &unit, 0)
	// The owner commits a reassignment between the two authoritative reads.
	// The local projection remains unchanged throughout both fleet requests.
	calls := 0
	api.FleetMembership = fleetRosterFunc(func() map[string]uint64 {
		calls++
		if calls == 1 {
			return map[string]uint64{"moving": 1}
		}
		return map[string]uint64{}
	})
	got, err := api.FleetLatestMeasurement(ctx, target, "power", 60)
	require.Nil(t, got)
	var refusal *FleetLatestError
	require.ErrorAs(t, err, &refusal)
	require.Equal(t, "FLEET_MEMBERSHIP_UNVERIFIED", refusal.Code)

	got, err = api.FleetLatestMeasurement(ctx, target, "power", 60)
	require.NoError(t, err)
	require.Zero(t, got.VisibleMembers)
	require.Zero(t, got.Missing)
	require.Nil(t, got.Sum)
}

func TestFleetLatestUnitRefusals(t *testing.T) {
	kW, W, blank := "kW", "W", " "
	for _, tc := range []struct {
		unit *string
		code string
	}{
		{&W, "FLEET_MIXED_UNITS"},
		{nil, "FLEET_UNKNOWN_UNIT"},
		{&blank, "FLEET_UNKNOWN_UNIT"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			api, ctx, target := fleetLatestFixture(t)
			seedFleetLatest(t, api, "acme", "first", 1, 10, &kW, 0)
			seedFleetLatest(t, api, "acme", "second", 2, 20, tc.unit, 0)
			api.FleetMembership = fleetRosterFunc(func() map[string]uint64 { return map[string]uint64{"first": 1, "second": 2} })
			got, err := api.FleetLatestMeasurement(ctx, target, "power", 60)
			require.Nil(t, got)
			var refusal *FleetLatestError
			require.ErrorAs(t, err, &refusal)
			require.Equal(t, tc.code, refusal.Code)
		})
	}
}

func TestFleetLatestCapIsARefusal(t *testing.T) {
	api, ctx, target := fleetLatestFixture(t)
	members := make(map[string]uint64, MaxFleetLatestMembers+1)
	for i := 1; i <= MaxFleetLatestMembers+1; i++ {
		members[fmt.Sprint(i)] = uint64(i)
	}
	api.FleetMembership = fleetRosterFunc(func() map[string]uint64 { return members })
	got, err := api.FleetLatestMeasurement(ctx, target, "power", 60)
	require.Nil(t, got)
	require.Equal(t, FleetLatestLimitError(), err)
}

func TestFleetLatestRequiresAnAuthenticatedViewer(t *testing.T) {
	api, ctx, target := fleetLatestFixture(t)
	api.FleetMembership = fleetRosterFunc(func() map[string]uint64 {
		t.Fatal("a refused request reached device-management")
		return nil
	})
	for _, claims := range []*auth.Claims{
		nil,
		{TokenType: auth.TokenTypeAccess, Authorities: []string{string(auth.StateRead)}},
		{TokenType: auth.TokenTypeService, Authorities: []string{string(auth.StateRead), string(auth.DeviceRead)}},
	} {
		_, err := api.FleetLatestMeasurement(auth.WithClaims(ctx, claims), target, "power", 60)
		require.Error(t, err)
	}
}

// A reading stamped slightly ahead of the database clock (inside the ingest skew allowance)
// counts as fresh, exactly as it does for a single device's latest reading, and the cutoff
// itself is inclusive.
func TestFleetLatestCountsAReadingStampedSlightlyAhead(t *testing.T) {
	api, ctx, target := fleetLatestFixture(t)
	unit := "kW"
	seedFleetLatest(t, api, "acme", "ahead", 1, 7, &unit, -time.Minute)
	seedFleetLatest(t, api, "acme", "old", 2, 100, &unit, 2*time.Hour)
	api.FleetMembership = fleetRosterFunc(func() map[string]uint64 { return map[string]uint64{"ahead": 1, "old": 2} })
	got, err := api.FleetLatestMeasurement(ctx, target, "power", 60)
	require.NoError(t, err)
	require.Equal(t, int32(1), got.Contributing)
	require.Equal(t, int32(1), got.Stale)
	require.Equal(t, 7.0, *got.Sum)
}
