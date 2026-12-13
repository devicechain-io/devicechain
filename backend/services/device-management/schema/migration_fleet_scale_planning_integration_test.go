// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package schema

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Exercise the DDL alongside a posting transaction and the final two deletes
// of retention. Retention must be able to reach the header while the migration
// waits on runtime. Holding both DDL locks in one transaction would deadlock.
func TestFleetExecutionV2PostgresScalePlanning(t *testing.T) {
	for _, replay := range []bool{false, true} {
		for _, writer := range []string{"posting", "retention"} {
			t.Run(fmt.Sprintf("%s/replay=%v", writer, replay), func(t *testing.T) {
				db := fleetExecutionV2Postgres(t)
				require.NoError(t, NewFleetSnapshotPlanningSchema().Migrate(db))
				require.NoError(t, NewFleetExecutionV2Schema().Migrate(db))
				require.NoError(t, db.Exec(fmt.Sprintf(protocolInsert, "old", "2")).Error)
				require.NoError(t, db.Exec(`INSERT INTO fleet_operation_runtime (tenant_id, operation_id) VALUES ('acme', 1)`).Error)
				run := func() error { return NewFleetScalePlanningSchema().Migrate(db) }
				if replay {
					require.NoError(t, run())
				}

				if writer == "posting" {
					require.NoError(t, db.Exec(`UPDATE fleet_operations SET dispatch = 'RUNNING' WHERE id = 1`).Error)
					require.NoError(t, insertLn(db, 1, 1, "1", "PLANNED"))
					requireMigrationOutlivesWriter(t, db, func(tx *gorm.DB) error {
						var id int64
						return tx.Raw(`SELECT id FROM fleet_operations WHERE id = 1 AND dispatch = 'RUNNING'`).Row().Scan(&id)
					}, func(tx *gorm.DB) error {
						return tx.Exec(`UPDATE fleet_operation_lines SET posting = 'POSTED'
							WHERE operation_id = 1 AND posting = 'PLANNED'`).Error
					}, run, false)
					var posted int64
					require.NoError(t, db.Raw(`SELECT posted FROM fleet_operation_counters WHERE operation_id = 1`).Scan(&posted).Error)
					require.EqualValues(t, 1, posted)
				} else {
					requireMigrationOutlivesWriter(t, db, func(tx *gorm.DB) error {
						return tx.Exec(`DELETE FROM fleet_operation_runtime WHERE operation_id = 1`).Error
					}, func(tx *gorm.DB) error {
						return tx.Exec(`DELETE FROM fleet_operations WHERE id = 1`).Error
					}, run, false)
					var remaining int64
					require.NoError(t, db.Table("fleet_operations").Count(&remaining).Error)
					require.Zero(t, remaining)
				}
				checkFleetScalePlanningOldWrite(t, db, 2, "after")
			})
		}
	}
}

// An old pod's whole-row read of either table is a cached `SELECT *`. After the
// migration it fails exactly once per pooled connection, then re-prepares and reads
// the row: the transient the migration's doc accepts. One connection, so the read
// before and after share a statement cache, as a pooled connection of an old pod does.
func TestFleetExecutionV2PostgresScalePlanningCachedRead(t *testing.T) {
	db := fleetExecutionV2Postgres(t)
	require.NoError(t, NewFleetSnapshotPlanningSchema().Migrate(db))
	require.NoError(t, NewFleetExecutionV2Schema().Migrate(db))
	require.NoError(t, db.Exec(fmt.Sprintf(protocolInsert, "old", "2")).Error)
	require.NoError(t, db.Exec(`INSERT INTO fleet_operation_runtime (tenant_id, operation_id) VALUES ('acme', 1)`).Error)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)

	reads := map[string]string{
		"header":  `SELECT * FROM fleet_operations WHERE id = $1`,
		"runtime": `SELECT * FROM fleet_operation_runtime WHERE operation_id = $1`,
	}
	read := func(query string) error {
		rows, err := db.Raw(query, 1).Rows()
		if err != nil {
			return err
		}
		defer rows.Close()
		require.True(t, rows.Next())
		return rows.Err()
	}
	for _, query := range reads {
		require.NoError(t, read(query)) // prepared and cached on the one connection
	}
	require.NoError(t, NewFleetScalePlanningSchema().Migrate(db))
	for name, query := range reads {
		err := read(query)
		require.Error(t, err, name)
		require.Contains(t, err.Error(), "cached plan must not change result type", name)
		require.NoError(t, read(query), "%s: the second read re-prepares", name)
	}
}
