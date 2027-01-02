// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"strconv"
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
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
		require.NoError(t, NewPlacementHistorySchema().Migrate(db))
	}
	require.True(t, db.Migrator().HasColumn("building_picture_deletions", "size_bytes"))
	for _, table := range []string{"building_picture_deletions", "buildings", "building_versions", "building_spaces", "placements", "building_placement_history", "building_pictures"} {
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

func TestRoomIndexResume(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, buildingsMigration(t).Migrate(db))
	checkRoomIndexResume(t, db)
}

func checkRoomIndexResume(t *testing.T, db *gorm.DB) {
	t.Helper()
	var migrate func(*gorm.DB) error
	for _, m := range Migrations {
		if m.ID == "20270701000003" {
			migrate = m.Migrate
		}
	}
	require.NotNil(t, migrate)
	const doc = `{"floors":[{"key":"top","order":7,"rooms":[{"key":"a","polygon":[[3,4],[3,5],[2,4]]}]}]}`
	for i, tenant := range []string{"east", "west", "east"} {
		id := i + 1
		require.NoError(t, db.Exec(`INSERT INTO buildings (id,tenant_id,created_at,updated_at,token,name,frame_id,draft,published_version)
			VALUES (?,?,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP,?,'Lab',1,'{}',2)`, id, tenant, tenant+strconv.Itoa(id)).Error)
		require.NoError(t, db.Exec(`INSERT INTO building_versions (tenant_id,building_id,created_at,version,document,published_by)
			VALUES (?,?,CURRENT_TIMESTAMP,1,'{}','old'),(?,?,CURRENT_TIMESTAMP,2,?,'active')`, tenant, id, tenant, id, doc).Error)
		require.NoError(t, db.Exec(`INSERT INTO building_spaces (tenant_id,building_id,created_at,version,floor_key,space_key)
			VALUES (?,?,CURRENT_TIMESTAMP,2,'top','a')`, tenant, id).Error)
	}
	if db.Dialector.Name() == "sqlite" {
		require.NoError(t, db.Exec(`CREATE TRIGGER halt BEFORE UPDATE ON building_spaces WHEN NEW.building_id = 2
			BEGIN SELECT RAISE(ABORT, 'pause'); END`).Error)
		require.ErrorContains(t, migrate(db), "pause")
		var first []int
		require.NoError(t, db.Raw("SELECT building_id FROM building_spaces WHERE outline_mm IS NOT NULL").Scan(&first).Error)
		require.Equal(t, []int{1}, first)
		require.NoError(t, db.Exec("DROP TRIGGER halt").Error)
		require.NoError(t, db.Exec(`CREATE TRIGGER replay BEFORE UPDATE ON building_spaces WHEN OLD.outline_mm IS NOT NULL
			BEGIN SELECT RAISE(ABORT, 'already filled'); END`).Error)
	}
	for range 2 {
		require.NoError(t, migrate(db))
		var rings []string
		require.NoError(t, db.Raw(`SELECT outline_mm FROM building_spaces WHERE floor_order = 7
			AND origin_x_mm = 2000 AND origin_y_mm = 4000 AND version = 2 ORDER BY id`).Scan(&rings).Error)
		require.Len(t, rings, 3)
		for _, ring := range rings {
			require.JSONEq(t, "[[1000,0],[1000,1000],[0,0]]", ring)
		}
	}
}
