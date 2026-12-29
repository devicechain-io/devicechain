// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"github.com/stretchr/testify/require"
)

func buildingsMigration(t *testing.T) *gormigrate.Migration {
	t.Helper()
	for _, migration := range Migrations {
		if migration.ID == "20270701000001" {
			return migration
		}
	}
	t.Fatal("building storage missing from the migration chain")
	return nil
}

func TestBuildingTenantColumns(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, buildingsMigration(t).Migrate(db))
	for range 2 {
		require.NoError(t, NewBuildingPictureDeletionsSchema().Migrate(db))
	}
	require.True(t, db.Migrator().HasColumn("building_picture_deletions", "size_bytes"))
	for _, table := range []string{"building_picture_deletions", "buildings", "building_versions", "building_spaces", "placements", "building_pictures"} {
		var count int
		require.NoError(t, db.Raw(`SELECT count(*) FROM pragma_table_info(?) WHERE name = 'tenant_id'
			AND "notnull" AND lower(type) IN ('text','varchar','varchar(128)')`, table).Scan(&count).Error)
		require.Equal(t, 1, count, table)
	}
}

func TestBuildingsReplay(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	m := buildingsMigration(t)
	require.NoError(t, m.Migrate(db))
	const insert = `INSERT INTO buildings (tenant_id,created_at,updated_at,token,name,frame_id,draft)
		VALUES (?,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP,'office','Office',1,'{}')`
	require.NoError(t, db.Exec(insert, "a").Error)
	require.NoError(t, db.Exec("DROP INDEX uix_buildings_token").Error)
	require.NoError(t, db.Migrator().DropTable("building_pictures"))
	for range 2 {
		require.NoError(t, m.Migrate(db))
	}
	require.True(t, db.Migrator().HasTable("building_pictures"))
	require.NoError(t, db.Exec(insert, "b").Error)
	require.Error(t, db.Exec(insert, "a").Error)
	var count int
	require.NoError(t, db.Raw("SELECT count(*) FROM buildings").Scan(&count).Error)
	require.Equal(t, 2, count)
	require.NoError(t, m.Rollback(db))
	require.NoError(t, m.Rollback(db))
	require.NoError(t, m.Migrate(db))
}

func TestBuildingStorageChecks(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, buildingsMigration(t).Migrate(db))
	const place = `INSERT INTO placements
		(tenant_id,created_at,updated_at,updated_by,building_id,device_id,device_token,floor_key,space_key,x_mm,y_mm,z_mm)
		VALUES (?,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP,'user',1,7,'sensor','ground',?,?,?,?)`
	require.Error(t, db.Exec(place, "a", "hall", 0, nil, 0).Error)
	require.NoError(t, db.Exec(place, "a", "hall", 0, 0, 0).Error)
	require.Error(t, db.Exec(place, "a", nil, nil, nil, nil).Error)
	require.NoError(t, db.Exec(place, "b", nil, nil, nil, nil).Error)
}
