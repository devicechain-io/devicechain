// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// A limited caller reads a building of 2,000 rooms and 2,000 placed devices in
// a tenant of 100,000 devices, within the snapshot's own timeout. Logs the plan
// of each statement BuildingView runs.
func TestBuildingViewPlanPostgres(t *testing.T) {
	f := postgresView(t)
	ctx := f.db.Statement.Context
	sys := f.api.RDB.Database.WithContext(core.WithSystemContext(ctx))
	seedPlanLoad(t, f, 1999, 1999)
	analyzeViewTables(t, sys)
	_, statements := captureLimitedView(t, f)

	for _, who := range []struct {
		name string
		ctx  context.Context
	}{{"limited", f.member}, {"tenant-wide", ctx}} {
		for range 3 {
			started := time.Now()
			got, err := f.api.BuildingView(who.ctx, f.b.Token)
			rooms, pins := 0, 0
			if got != nil {
				rooms = len(got.Rooms)
				for _, room := range got.Rooms {
					pins += len(room.Devices)
				}
			}
			t.Logf("%s caller: %s, %d rooms, %d pins", who.name, time.Since(started), rooms, pins)
			require.NoError(t, err)
			require.GreaterOrEqual(t, rooms, 2000)
			require.GreaterOrEqual(t, pins, 2000)
		}
	}
	for i, query := range statements {
		var lines []string
		require.NoError(t, sys.Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec("SET LOCAL statement_timeout = '300s'").Error; err != nil {
				return err
			}
			return tx.Raw("EXPLAIN (ANALYZE, BUFFERS) " + query).Scan(&lines).Error
		}))
		t.Logf("statement %d\n%s\n%s", i+1, query, strings.Join(lines, "\n"))
	}
}

// Capture the actual scoped reads, including the ownership rules added by the
// callbacks. Neither a tenant-wide read nor a hand-written approximation has
// the same joins. Remove the callback before running the controls or EXPLAIN.
func captureLimitedView(t *testing.T, f viewFixture) (*BuildingView, []string) {
	t.Helper()
	var statements []string
	queries := f.api.RDB.Database.Callback().Query()
	require.NoError(t, queries.After("gorm:query").Register("test:capture", func(tx *gorm.DB) {
		if !tx.DryRun {
			statements = append(statements, tx.Dialector.Explain(tx.Statement.SQL.String(), tx.Statement.Vars...))
		}
	}))
	got := f.read(t, f.member)
	require.NoError(t, queries.Remove("test:capture"))
	require.Len(t, statements, 2)
	return got, statements
}

// seedView already placed two devices in b. Each extra room gets one pin.
// Keep the device, area and edge populations fixed across the pair so a change
// in work can be attributed to the hidden rooms and placements.
func seedPlanLoad(t *testing.T, f viewFixture, extraRooms, extraOwned int) {
	t.Helper()
	ctx := f.db.Statement.Context
	sys := f.api.RDB.Database.WithContext(core.WithSystemContext(ctx))
	tenant := f.b.TenantId
	const s = `"device-management".`
	exec := func(query string, args ...any) {
		require.NoError(t, sys.Exec(query, args...).Error)
	}
	exec(`INSERT INTO `+s+`devices (created_at, updated_at, tenant_id, token, device_type_id)
		SELECT now(), now(), tenant_id, 'bulk' || n, device_type_id
		FROM `+s+`devices, generate_series(1, 99998) n WHERE tenant_id = ? AND token = 'mine'`, tenant)
	exec(`INSERT INTO `+s+`areas (created_at, updated_at, tenant_id, token, area_type_id)
		SELECT now(), now(), tenant_id, 'bulk' || n, area_type_id
		FROM `+s+`areas, generate_series(1, 1999) n WHERE tenant_id = ? AND token = 'west'`, tenant)
	exec(`INSERT INTO `+s+`building_spaces (created_at, tenant_id, building_id, version, floor_key, space_key,
			area_id, floor_order, origin_x_mm, origin_y_mm, outline_mm)
		SELECT now(), r.tenant_id, r.building_id, r.version, r.floor_key, 'bulk' || n, a.id,
			r.floor_order, r.origin_x_mm, r.origin_y_mm, r.outline_mm
		FROM `+s+`building_spaces r, generate_series(1, ?) n
		JOIN `+s+`areas a ON a.token = 'bulk' || n
		WHERE r.tenant_id = ? AND a.tenant_id = r.tenant_id AND r.space_key = 'b'
			AND r.version = (SELECT published_version FROM `+s+`buildings WHERE id = r.building_id)`, extraRooms, tenant)
	exec(`INSERT INTO `+s+`placements (created_at, tenant_id, updated_at, building_id, device_id, device_token,
			floor_key, space_key, x_mm, y_mm, z_mm, updated_by)
		SELECT now(), d.tenant_id, now(), ?, d.id, d.token, 'upper', d.token, 2500, 3000, 100, 'editor'
		FROM `+s+`devices d, generate_series(1, ?) n WHERE d.tenant_id = ? AND d.token = 'bulk' || n`, f.b.ID, extraRooms, tenant)
	for _, edge := range []struct {
		like, name, target, token string
		count                     int
	}{
		{"reaches", "reaches-", "area", "d.token", 1999},
		{"owner", "owner-", "customer", "'one'", extraOwned},
	} {
		exec(`INSERT INTO `+s+`entity_relationships (created_at, updated_at, tenant_id, token, source_type, source_id,
				target_type, target_id, relationship_type_id, target_token)
			SELECT now(), now(), d.tenant_id, '`+edge.name+`' || n, r.source_type, d.id, r.target_type, r.target_id,
				r.relationship_type_id, `+edge.token+`
			FROM `+s+`entity_relationships r, generate_series(1, ?) n
			JOIN `+s+`devices d ON d.token = 'bulk' || n
			WHERE r.tenant_id = ? AND r.token = ? AND d.tenant_id = r.tenant_id`, edge.count, tenant, edge.like)
	}
}

func analyzeViewTables(t *testing.T, sys *gorm.DB) {
	t.Helper()
	const s = `"device-management".`
	for _, table := range []string{"devices", "areas", "building_spaces", "placements", "entity_relationships",
		"entity_relationship_types", "buildings"} {
		require.NoError(t, sys.Exec("ANALYZE "+s+table).Error)
	}
}

// TestBuildingViewHiddenRoomsPostgres compares two customers with the very same
// view. Both buildings have the original unlinked room on the ground floor.
// Only the second has another 1,968 rooms, each pinned to a different area
// outside the customer's reach and containing a device they cannot read.
func TestBuildingViewHiddenRoomsPostgres(t *testing.T) {
	const visible = 32
	small := postgresView(t)
	pg := pgFixtureOn(t, small.api.RDB)
	b := seedReadyBuilding(t, pg.api, pg.ctx, buildingDocumentForTest(t, pg.api, pg.ctx))
	large := seedView(t, pg.api, pg.ctx, b)
	seedPlanLoad(t, small, visible-1, visible-1)
	seedPlanLoad(t, large, 1999, visible-1)

	// Both queries should use statistics collected after both seeds.
	sys := small.api.RDB.Database.WithContext(core.WithSystemContext(small.db.Statement.Context))
	analyzeViewTables(t, sys)

	// Positive controls: a bad join in the generator must not let two empty
	// projections or two equally small buildings pass the comparison.
	for _, pair := range []struct {
		f     viewFixture
		rooms int
	}{{small, visible + 1}, {large, 2001}} {
		all := pair.f.read(t, pair.f.db.Statement.Context)
		require.Len(t, all.Rooms, pair.rooms)
		pins := 0
		for _, room := range all.Rooms {
			pins += len(room.Devices)
		}
		require.Equal(t, pair.rooms, pins)
	}

	before, smallSQL := captureLimitedView(t, small)
	after, largeSQL := captureLimitedView(t, large)
	require.Len(t, before.Rooms, visible)
	for _, room := range before.Rooms {
		require.Len(t, room.Devices, 1, room.Key)
	}
	// Includes the scoped version, floor numbers, geometry and local pin positions.
	require.Equal(t, before, after)

	// Measure each statement separately. Sorting the same final rows or emitting
	// the same two SELECTs says nothing about work done underneath a nested loop.
	for i, statement := range []string{"rooms", "pins"} {
		t.Run(statement, func(t *testing.T) {
			left, _, _ := explainWork(t, sys, smallSQL[i])
			right, _, _ := explainWork(t, sys, largeSQL[i])
			t.Logf("small tenant\n%s\n%s", smallSQL[i], planOutline(left, ""))
			t.Logf("large tenant\n%s\n%s", largeSQL[i], planOutline(right, ""))
			require.Equal(t, float64(visible), left.Rows)
			require.Equal(t, left.Rows, right.Rows)

			// A pin is matched to the visible set in memory. Even one lookup
			// per pin would leak the room relation into the second statement.
			for _, root := range []planNode{left, right} {
				var rooms planWork
				root.tally("building_spaces", &rooms)
				if statement == "rooms" {
					require.GreaterOrEqual(t, rooms.scanRows, int64(visible))
				} else {
					require.Zero(t, rooms.scanRows, "per-pin room read")
				}
			}
			checkViewWork(t, left, right, largeSQL[i], visible)
		})
	}
}

// tenantEdges is a ceiling on the edges one tenant of the pair holds: 1,999
// "reaches", 31 "owner" and a few from the fixture.
const tenantEdges = 2100

// Count repeated visits, discarded rows and bitmap entries. The existing plan
// tally multiplies per-loop averages by the actual number of executions.
// Compare work by relation: a cheaper device lookup cannot pay for a room scan.
// No particular join order, scan method or index name is required.
func checkViewWork(t *testing.T, small, large planNode, query string, visible int64) {
	t.Helper()
	var bounds []workBound
	for _, table := range []string{"building_spaces", "placements", "devices", "areas", "buildings"} {
		var a, b planWork
		small.tally(table, &a)
		large.tally(table, &b)
		t.Logf("%s: rows %d -> %d, bitmap entries %d -> %d", table, a.scanRows, b.scanRows, a.bitmapEntries, b.bitmapEntries)
		// Allow two probes per visible row for rounding and changes of join
		// strategy. A single sweep of the extra rooms exceeds this by 30x.
		bounds = append(bounds,
			workBound{table + " rows", b.scanRows, a.scanRows + 2*visible},
			workBound{table + " bitmap entries", b.bitmapEntries, max(a.scanRows, a.bitmapEntries) + 2*visible})
	}
	// A scan of both tenants can cost the same in each half. Put an absolute
	// bound on both growing tables too. Budget one probe per visible row
	// with headroom for a second visit and for rounding on PG16 and PG17.
	for _, root := range []planNode{small, large} {
		t.Logf("shared blocks %d", root.Hit+root.Read)
		for _, table := range []string{"building_spaces", "placements"} {
			var w planWork
			root.tally(table, &w)
			requireWithin(t, root, query, []workBound{
				{table + " rows", w.scanRows, 4 * visible},
				{table + " bitmap entries", w.bitmapEntries, 4 * visible},
			})
		}
	}
	// Both tenants hold the same edges apart from their fixed fixture rows, so
	// the planner may sweep a tenant's whole edge set once in either half. What
	// it may not do is sweep it again for every pin.
	for _, root := range []planNode{small, large} {
		var w planWork
		root.tally("entity_relationships", &w)
		bounds = append(bounds, workBound{"entity_relationships rows", w.scanRows, 2 * tenantEdges})
	}
	requireWithin(t, large, query, bounds)
}
