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
	tenant := f.b.TenantId
	const s = `"device-management".`
	exec := func(query string, args ...any) {
		require.NoError(t, sys.Exec(query, args...).Error)
	}
	var statements []string
	queries := f.api.RDB.Database.Callback().Query()
	require.NoError(t, queries.After("gorm:query").Register("test:capture", func(tx *gorm.DB) {
		if !tx.DryRun {
			statements = append(statements, tx.Dialector.Explain(tx.Statement.SQL.String(), tx.Statement.Vars...))
		}
	}))
	// The statements do not depend on the size of the data: take them now.
	f.read(t, f.member)
	require.NoError(t, queries.Remove("test:capture"))
	require.Len(t, statements, 2)
	// 100,000 devices; the first 2,000 get an area of their own, a room, a pin,
	// and the two tracked edges that let the customer see both.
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
		FROM `+s+`building_spaces r, generate_series(1, 1999) n
		JOIN `+s+`areas a ON a.token = 'bulk' || n
		WHERE r.tenant_id = ? AND a.tenant_id = r.tenant_id AND r.space_key = 'b'
			AND r.version = (SELECT published_version FROM `+s+`buildings WHERE id = r.building_id)`, tenant)
	exec(`INSERT INTO `+s+`placements (created_at, tenant_id, updated_at, building_id, device_id, device_token,
			floor_key, space_key, x_mm, y_mm, z_mm, updated_by)
		SELECT now(), d.tenant_id, now(), ?, d.id, d.token, 'upper', d.token, 2500, 3000, 100, 'editor'
		FROM `+s+`devices d, generate_series(1, 1999) n WHERE d.tenant_id = ? AND d.token = 'bulk' || n`, f.b.ID, tenant)
	for _, edge := range []struct{ like, name, target, token string }{
		{"reaches", "reaches-", "area", "d.token"},
		{"owner", "owner-", "customer", "'one'"},
	} {
		exec(`INSERT INTO `+s+`entity_relationships (created_at, updated_at, tenant_id, token, source_type, source_id,
				target_type, target_id, relationship_type_id, target_token)
			SELECT now(), now(), d.tenant_id, '`+edge.name+`' || n, r.source_type, d.id, r.target_type, r.target_id,
				r.relationship_type_id, `+edge.token+`
			FROM `+s+`entity_relationships r, generate_series(1, 1999) n
			JOIN `+s+`devices d ON d.token = 'bulk' || n
			WHERE r.tenant_id = ? AND r.token = ? AND d.tenant_id = r.tenant_id`, tenant, edge.like)
	}
	for _, table := range []string{"devices", "areas", "building_spaces", "placements", "entity_relationships",
		"entity_relationship_types", "buildings"} {
		exec(`ANALYZE ` + s + table)
	}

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
