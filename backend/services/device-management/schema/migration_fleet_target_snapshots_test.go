// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

var fleetTargetSnapshotTables = []string{"fleet_target_snapshots", "fleet_target_snapshot_members"}

func insertFleetTargetSnapshot(db *gorm.DB, token string) error {
	return db.Exec(`INSERT INTO fleet_target_snapshots (tenant_id, token, group_id, group_token, expires_at)
 VALUES ('acme', ?, 7, 'fleet', '2027-01-07 12:00:00')`, token).Error
}

func insertFleetTargetMember(db *gorm.DB, snapshot, ordinal, device int) error {
	return db.Exec(`INSERT INTO fleet_target_snapshot_members (snapshot_id, ordinal, tenant_id, device_id, device_incarnation, device_token)
 VALUES (?, ?, 'acme', ?, ?, 'd')`, snapshot, ordinal, device, device).Error
}

func TestFleetTargetSnapshotsMigrationCreatesTheTablesAndReplays(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	migration := NewFleetTargetSnapshotsSchema()
	require.NoError(t, migration.Migrate(db))
	for _, table := range fleetTargetSnapshotTables {
		require.True(t, db.Migrator().HasTable(table), table)
	}
	require.NoError(t, insertFleetTargetSnapshot(db, "s1"))
	require.NoError(t, insertFleetTargetMember(db, 1, 1, 100))
	// A second run over a populated database changes nothing and loses nothing.
	require.NoError(t, migration.Migrate(db))
	var headers, members int64
	require.NoError(t, db.Raw(`SELECT count(*) FROM fleet_target_snapshots`).Scan(&headers).Error)
	require.NoError(t, db.Raw(`SELECT count(*) FROM fleet_target_snapshot_members`).Scan(&members).Error)
	require.Equal(t, int64(1), headers)
	require.Equal(t, int64(1), members)
}

// Migrations run without a transaction and replay from the top, so a failure after either table
// must leave a state the replay completes.
func TestFleetTargetSnapshotsMigrationRecoversFromAPartialFailure(t *testing.T) {
	for _, dropped := range fleetTargetSnapshotTables {
		t.Run(dropped, func(t *testing.T) {
			db := sqlitetest.OpenMemory(t, nil)
			migration := NewFleetTargetSnapshotsSchema()
			require.NoError(t, migration.Migrate(db))
			require.NoError(t, db.Migrator().DropTable(dropped))
			require.NoError(t, migration.Migrate(db))
			for _, table := range fleetTargetSnapshotTables {
				require.True(t, db.Migrator().HasTable(table), table)
			}
		})
	}
	t.Run("a dropped index", func(t *testing.T) {
		db := sqlitetest.OpenMemory(t, nil)
		migration := NewFleetTargetSnapshotsSchema()
		require.NoError(t, migration.Migrate(db))
		require.NoError(t, db.Exec(`DROP INDEX uix_fleet_target_snapshot_members_device`).Error)
		require.NoError(t, migration.Migrate(db))
		require.NoError(t, insertFleetTargetMember(db, 1, 1, 100))
		require.Error(t, insertFleetTargetMember(db, 1, 2, 100), "the replay must have rebuilt the one-device-once index")
	})
}

// The constraints the walk relies on are in the table, not only in the code that writes it.
func TestFleetTargetSnapshotsMigrationConstraints(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, NewFleetTargetSnapshotsSchema().Migrate(db))
	require.NoError(t, insertFleetTargetSnapshot(db, "s1"))
	require.Error(t, insertFleetTargetSnapshot(db, "s1"), "a token is unique within a tenant")
	require.NoError(t, db.Exec(`INSERT INTO fleet_target_snapshots (tenant_id, token, group_id, group_token, expires_at)
 VALUES ('globex', 's1', 7, 'fleet', '2027-01-07 12:00:00')`).Error, "and free in another")

	require.NoError(t, insertFleetTargetMember(db, 1, 1, 100))
	require.NoError(t, insertFleetTargetMember(db, 1, 2, 101), "distinct devices at distinct ordinals share a snapshot")
	require.Error(t, insertFleetTargetMember(db, 1, 1, 102), "an ordinal is used once in a snapshot")
	require.Error(t, insertFleetTargetMember(db, 1, 3, 100), "a device is in a snapshot once")
	require.NoError(t, insertFleetTargetMember(db, 2, 1, 100), "and may be in another")

	// Rolling back and forward again is clean.
	migration := NewFleetTargetSnapshotsSchema()
	require.NoError(t, migration.Rollback(db))
	require.NoError(t, migration.Rollback(db))
	for _, table := range fleetTargetSnapshotTables {
		require.False(t, db.Migrator().HasTable(table), table)
	}
	require.NoError(t, migration.Migrate(db))
}
