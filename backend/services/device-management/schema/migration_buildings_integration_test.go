// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package schema

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBuildingsPostgresTenantKeysAndReplay(t *testing.T) {
	// Use the existing disposable area database with a previous writer's tables.
	db := fleetExecutionV2Postgres(t)
	m := buildingsMigration(t)
	require.NoError(t, m.Migrate(db))
	const insert = `INSERT INTO buildings (tenant_id,created_at,updated_at,token,name,frame_id,draft)
		VALUES (?,now(),now(),'office','Office',1,?)`
	require.Error(t, db.Exec(insert, "a", "[]").Error)
	for _, tenant := range []string{"a", "b"} {
		require.NoError(t, db.Exec(insert, tenant, "{}").Error)
	}
	require.NoError(t, db.Exec("ALTER TABLE building_versions DROP CONSTRAINT fk_building_versions_building").Error)
	require.NoError(t, m.Migrate(db))
	require.NoError(t, m.Migrate(db))
	const publish = `INSERT INTO building_versions (tenant_id,building_id,created_at,version,document,published_by)
		SELECT ?,id,now(),1,'{}','user' FROM buildings WHERE tenant_id='a'`
	require.ErrorContains(t, db.Exec(publish, "b").Error, "fk_building_versions_building")
	require.NoError(t, db.Exec(publish, "a").Error)
	const room = `INSERT INTO building_spaces (tenant_id,building_id,created_at,version,floor_key,space_key)
		SELECT tenant_id,id,now(),1,'ground','hall' FROM buildings WHERE tenant_id=?`
	require.ErrorContains(t, db.Exec(room, "b").Error, "fk_building_spaces_version")
	require.NoError(t, db.Exec(room, "a").Error)
	require.Error(t, db.Exec("DELETE FROM buildings WHERE tenant_id='a'").Error)
	require.NoError(t, m.Migrate(db))
	require.NoError(t, m.Rollback(db))
}

func TestRoomIndexPostgresReplay(t *testing.T) {
	db := fleetExecutionV2Postgres(t)
	require.NoError(t, buildingsMigration(t).Migrate(db))
	checkRoomIndexResume(t, db)
}
