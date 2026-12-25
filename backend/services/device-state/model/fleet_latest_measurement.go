// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

// MaxFleetLatestMembers is the largest measured roster within the local read budget.
const MaxFleetLatestMembers = 20000

type FleetLatestTarget struct {
	GroupToken      *string `json:"groupToken,omitempty"`
	DeviceTypeToken *string `json:"deviceTypeToken,omitempty"`
	CustomerToken   *string `json:"customerToken,omitempty"`
}

type FleetMembershipReader interface {
	Members(ctx context.Context, target FleetLatestTarget) (map[string]uint64, error)
}

type FleetLatestError struct{ Code, Message string }

func (e *FleetLatestError) Error() string              { return e.Message }
func (e *FleetLatestError) Extensions() map[string]any { return map[string]any{"code": e.Code} }

func FleetLatestLimitError() *FleetLatestError {
	return &FleetLatestError{
		Code:    fmt.Sprintf("FLEET_LIMIT_%d", MaxFleetLatestMembers),
		Message: fmt.Sprintf("target exceeds the cap of %d visible devices", MaxFleetLatestMembers),
	}
}

type FleetLatestMeasurement struct {
	Sum, Average, Min, Max *float64
	Unit                   *string
	AsOf                   time.Time
	VisibleMembers         int32
	Contributing           int32
	Stale                  int32
	Missing                int32
}

type fleetLatestStats struct {
	Sum, Average, Min, Max  sql.NullFloat64
	MinUnit, MaxUnit        sql.NullString
	Count, Stale, UnitCount int32
}

func (api *Api) FleetLatestMeasurement(ctx context.Context, target FleetLatestTarget, name string, maxAgeSeconds int32) (*FleetLatestMeasurement, error) {
	if _, err := auth.AuthorizeScoped(ctx, auth.StateRead); err != nil {
		return nil, err
	}
	if _, err := auth.AuthorizeScoped(ctx, auth.DeviceRead); err != nil {
		return nil, err
	}
	tenant, ok := core.TenantFromContext(ctx)
	claims, verified := auth.ClaimsFromContext(ctx)
	if !ok || tenant == "" || core.IsSystemContext(ctx) || !verified || claims.TokenType == auth.TokenTypeService {
		return nil, auth.ErrForbidden
	}
	selectors := 0
	for _, token := range []*string{target.GroupToken, target.DeviceTypeToken, target.CustomerToken} {
		if token != nil {
			if strings.TrimSpace(*token) == "" {
				return nil, &FleetLatestError{"INVALID_REQUEST", "a target token must be non-empty"}
			}
			selectors++
		}
	}
	if selectors != 1 || strings.TrimSpace(name) == "" || maxAgeSeconds <= 0 {
		return nil, &FleetLatestError{"INVALID_REQUEST", "provide exactly one target, a measurement name and a positive maximum age"}
	}
	if api.FleetMembership == nil {
		return nil, &FleetLatestError{"FLEET_MEMBERSHIP_UNVERIFIED", "could not verify the visible fleet membership"}
	}

	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var result *FleetLatestMeasurement
	read := func(db *gorm.DB) error {
		var err error
		result, err = api.readFleetLatestMeasurement(ctx, db, target, name, time.Duration(maxAgeSeconds)*time.Second)
		return err
	}
	// Resolve once and take admission on the projection's own database.
	// Every replica uses the tenant's placement. ReadSnapshotDB checks that
	// placement again and never waits for a second pool slot under the lock.
	placement := api.RDB.EvidencePlacementOf(ctx)
	db := api.RDB.DB(ctx)
	var err error
	if db.Dialector.Name() == "postgres" {
		store := &rdb.RdbManager{Database: db}
		err = store.SingletonPassSession(ctx, "device-state/fleet-latest/"+tenant, read)
	} else {
		err = read(db) // SQLite test fixtures have no PostgreSQL advisory locks.
	}
	switch {
	case errors.Is(err, core.ErrPassSkipped):
		return nil, &FleetLatestError{"FLEET_BUSY", "a fleet total is already running for this tenant"}
	case ctx.Err() != nil:
		return nil, &FleetLatestError{"FLEET_READ_UNAVAILABLE", "the fleet total did not complete within its read budget"}
	case err != nil:
		var refusal *FleetLatestError
		if errors.As(err, &refusal) {
			return nil, refusal
		}
		return nil, &FleetLatestError{"FLEET_READ_UNAVAILABLE", "could not read the fleet total"}
	}
	// The second roster read can span a move between databases even with identical members.
	// It cannot fire until a service routes tenants to databases, and none does yet: with one
	// database the placement is constant. Stream placement moves no rows, so it is not asked.
	if placement.Group < 0 || api.RDB.EvidencePlacementOf(ctx) != placement {
		return nil, &FleetLatestError{"FLEET_READ_UNAVAILABLE", "tenant placement changed while reading the fleet total"}
	}
	return result, nil
}

func (api *Api) readFleetLatestMeasurement(ctx context.Context, session *gorm.DB, target FleetLatestTarget, name string, maxAge time.Duration) (*FleetLatestMeasurement, error) {
	members, err := api.FleetMembership.Members(ctx, target)
	if err != nil {
		return nil, err
	}
	if members == nil {
		return nil, &FleetLatestError{"FLEET_MEMBERSHIP_UNVERIFIED", "could not verify the visible fleet membership"}
	}
	if len(members) > MaxFleetLatestMembers {
		return nil, FleetLatestLimitError()
	}
	result := &FleetLatestMeasurement{VisibleMembers: int32(len(members))}
	var stats fleetLatestStats
	err = rdb.ReadSnapshotDB(ctx, session, rdb.SnapshotOptions{}, func(db *gorm.DB) error {
		asOf, err := rdb.WallNow(db, time.Now)
		if err != nil {
			return err
		}
		result.AsOf = asOf.UTC()
		if len(members) == 0 {
			return nil
		}
		return readFleetLatestStats(db, members, name, asOf.UTC().Add(-maxAge), &stats)
	})
	if err != nil {
		return nil, err
	}

	// Check again after the projection read, before returning even a unit
	// refusal. A move or token reuse during the read invalidates the answer. A device
	// that leaves and rejoins between the two reads with the same incarnation leaves
	// the rosters equal and is accepted; the contract states this.
	current, err := api.FleetMembership.Members(ctx, target)
	if err != nil {
		return nil, err
	}
	if current == nil || !maps.Equal(members, current) {
		return nil, &FleetLatestError{"FLEET_MEMBERSHIP_UNVERIFIED", "could not verify unchanged visible fleet membership"}
	}

	result.Contributing, result.Stale = stats.Count, stats.Stale
	result.Missing = result.VisibleMembers - result.Contributing - result.Stale
	if stats.Count == 0 {
		return result, nil
	}
	if stats.UnitCount != stats.Count || strings.TrimSpace(stats.MinUnit.String) == "" || strings.TrimSpace(stats.MaxUnit.String) == "" {
		return nil, &FleetLatestError{"FLEET_UNKNOWN_UNIT", "a contributing reading has no known stored unit"}
	}
	if stats.MinUnit.String != stats.MaxUnit.String {
		return nil, &FleetLatestError{"FLEET_MIXED_UNITS", "contributing readings have different stored units"}
	}
	for _, value := range []sql.NullFloat64{stats.Sum, stats.Average, stats.Min, stats.Max} {
		if !value.Valid || math.IsNaN(value.Float64) || math.IsInf(value.Float64, 0) {
			return nil, &FleetLatestError{"FLEET_INVALID_VALUE", "a fleet statistic is outside the finite numeric range"}
		}
	}
	result.Sum, result.Average = &stats.Sum.Float64, &stats.Average.Float64
	result.Min, result.Max, result.Unit = &stats.Min.Float64, &stats.Max.Float64, &stats.MinUnit.String
	return result, nil
}

func readFleetLatestStats(db *gorm.DB, members map[string]uint64, name string, cutoff time.Time, stats *fleetLatestStats) error {
	// One bound value avoids PostgreSQL's parameter ceiling at large rosters.
	roster, err := json.Marshal(members)
	if err != nil {
		return err
	}
	identities := "SELECT key, CAST(value AS bigint) FROM jsonb_each_text(CAST(? AS jsonb))"
	if db.Dialector.Name() == "sqlite" {
		identities = "SELECT key, CAST(value AS bigint) FROM json_each(?)"
	}
	return db.Model(&LatestMeasurement{}).
		Joins("JOIN device_states ON device_states.tenant_id = latest_measurements.tenant_id AND device_states.device_token = latest_measurements.device_token AND device_states.deleted_at IS NULL").
		Where("(latest_measurements.device_token, device_states.incarnation) IN ("+identities+")", string(roster)).
		Where("latest_measurements.name = ? AND latest_measurements.value IS NOT NULL AND latest_measurements.text_value IS NULL AND COALESCE(length(latest_measurements.text_digest), 0) = 0", name).
		Where("(latest_measurements.data_type IS NULL OR latest_measurements.data_type IN ('INT', 'DOUBLE'))").
		Select(`
			SUM(latest_measurements.value) FILTER (WHERE latest_measurements.occurred_time >= ?) AS sum,
			AVG(latest_measurements.value) FILTER (WHERE latest_measurements.occurred_time >= ?) AS average,
			MIN(latest_measurements.value) FILTER (WHERE latest_measurements.occurred_time >= ?) AS min,
			MAX(latest_measurements.value) FILTER (WHERE latest_measurements.occurred_time >= ?) AS max,
			COUNT(*) FILTER (WHERE latest_measurements.occurred_time >= ?) AS count,
			COUNT(*) FILTER (WHERE latest_measurements.occurred_time < ?) AS stale,
			COUNT(NULLIF(TRIM(latest_measurements.unit), '')) FILTER (WHERE latest_measurements.occurred_time >= ?) AS unit_count,
			MIN(latest_measurements.unit) FILTER (WHERE latest_measurements.occurred_time >= ?) AS min_unit,
			MAX(latest_measurements.unit) FILTER (WHERE latest_measurements.occurred_time >= ?) AS max_unit`,
			cutoff, cutoff, cutoff, cutoff, cutoff, cutoff, cutoff, cutoff, cutoff).
		Find(stats).Error
}
