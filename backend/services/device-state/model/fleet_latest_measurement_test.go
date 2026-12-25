// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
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

var fleetTenants = []string{"one", "two", "three", "four"}

// Hold both admissions at the first membership read. Neither can start a
// snapshot on another connection, even before the waiting tenants get a turn.
func checkFleetLatestPool(t *testing.T, api *Api) {
	t.Helper()
	pool, err := api.RDB.Database.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(2)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	var calls atomic.Int32
	ready := make(chan struct{})
	api.FleetMembership = fleetRosterFunc(func() map[string]uint64 {
		if calls.Add(1) == 2 {
			close(ready)
		}
		select {
		case <-ready:
			return map[string]uint64{"meter": 1}
		case <-ctx.Done():
			return nil
		}
	})
	typ := "sensor"
	var wg sync.WaitGroup
	for _, tenant := range fleetTenants {
		wg.Go(func() {
			viewer := auth.WithClaims(core.WithTenant(ctx, tenant), &auth.Claims{
				TokenType: auth.TokenTypeAccess, Tenant: tenant,
				Authorities: []string{string(auth.StateRead), string(auth.DeviceRead)},
			})
			got, err := api.FleetLatestMeasurement(viewer, FleetLatestTarget{DeviceTypeToken: &typ}, "power", 60)
			if assert.NoError(t, err, tenant) {
				assert.Equal(t, int32(1), got.Contributing)
				assert.Equal(t, 7.0, *got.Sum)
			}
		})
	}
	wg.Wait()
	require.Equal(t, int32(2*len(fleetTenants)), calls.Load())
	require.Zero(t, pool.Stats().InUse)
}

func TestFleetLatestTwoConnections(t *testing.T) {
	pool, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = pool.Close() })
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: pool}))
	require.NoError(t, err)
	mock.MatchExpectationsInOrder(false)
	for _, tenant := range fleetTenants {
		key := rdb.AdvisoryLockKey("device-state/fleet-latest/" + tenant)
		mock.ExpectQuery("SELECT pg_try_advisory_lock").WithArgs(key).
			WillReturnRows(sqlmock.NewRows([]string{"locked", "timeout"}).AddRow(true, "0"))
		mock.ExpectBegin()
		mock.ExpectQuery("SELECT clock_timestamp").WillReturnRows(sqlmock.NewRows([]string{"now"}).AddRow(time.Now()))
		mock.ExpectQuery("SELECT .*jsonb_each_text").WillReturnRows(sqlmock.NewRows(
			[]string{"sum", "average", "min", "max", "count", "unit_count", "min_unit", "max_unit"}).
			AddRow(7, 7, 7, 7, 1, 1, "W", "W"))
		mock.ExpectCommit()
		mock.ExpectQuery(`SELECT pg_advisory_unlock\(\$1\), current_setting\('statement_timeout'\)`).WithArgs(key).
			WillReturnRows(sqlmock.NewRows([]string{"released", "timeout"}).AddRow(true, "0"))
	}
	checkFleetLatestPool(t, NewApi(&rdb.RdbManager{Database: db}))
	require.NoError(t, mock.ExpectationsWereMet())
}

type fleetShard int

func (s fleetShard) ShardGroup(string) (int, error) { return int(s), nil }

type movingFleetShard struct{ generation uint64 }

func (s *movingFleetShard) ShardGroup(string) (int, error)             { return 0, nil }
func (s *movingFleetShard) ShardPlacement(string) (int, uint64, error) { return 0, s.generation, nil }

func TestFleetLatestPlacementChanged(t *testing.T) {
	api, ctx, target := fleetLatestFixture(t)
	other, _, _ := fleetLatestFixture(t)
	shard := &movingFleetShard{generation: 1}
	require.NoError(t, api.RDB.EnableSharding(shard, map[int]*gorm.DB{1: other.RDB.Database}))
	calls := 0
	api.FleetMembership = fleetRosterFunc(func() map[string]uint64 {
		calls++
		if calls == 2 {
			shard.generation++
		}
		return map[string]uint64{}
	})
	got, err := api.FleetLatestMeasurement(ctx, target, "power", 60)
	require.Equal(t, 2, calls)
	require.Nil(t, got)
	require.ErrorContains(t, err, "placement changed")
}

func TestFleetLatestRoutedAdmission(t *testing.T) {
	api, ctx, target := fleetLatestFixture(t)
	pool, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = pool.Close() })
	shard, err := gorm.Open(postgres.New(postgres.Config{Conn: pool}))
	require.NoError(t, err)
	require.NoError(t, api.RDB.EnableSharding(fleetShard(1), map[int]*gorm.DB{1: shard}))
	api.FleetMembership = fleetRosterFunc(func() map[string]uint64 {
		t.Fatal("a busy tenant reached the membership service")
		return nil
	})
	mock.ExpectQuery("SELECT pg_try_advisory_lock").WithArgs(rdb.AdvisoryLockKey("device-state/fleet-latest/acme")).
		WillReturnRows(sqlmock.NewRows([]string{"locked", "timeout"}).AddRow(false, "0"))
	got, err := api.FleetLatestMeasurement(ctx, target, "power", 60)
	require.Nil(t, got)
	var refusal *FleetLatestError
	require.ErrorAs(t, err, &refusal)
	require.Equal(t, "FLEET_BUSY", refusal.Code)
	require.NoError(t, mock.ExpectationsWereMet())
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
	require.Equal(t, 20000, MaxFleetLatestMembers)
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
