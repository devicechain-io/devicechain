// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestFleetScalePlanningFreshInstall(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, NewFleetOperationsSchema().Migrate(db))
	require.NoError(t, NewFleetSnapshotPlanningSchema().Migrate(db))
	require.NoError(t, NewFleetExecutionV2Schema().Migrate(db))
	migration := NewFleetScalePlanningSchema()
	require.Greater(t, migration.ID, "20270218000000") // Delegated alarm decisions.
	for _, step := range Migrations {
		if step.ID == migration.ID {
			require.NoError(t, step.Migrate(db))
			require.Error(t, step.Rollback(db))
			checkFleetScalePlanningOldWrite(t, db, 1, "fresh")
			return
		}
	}
	t.Fatal("scale planning migration missing from chain")
}

func checkFleetScalePlanningOldWrite(t *testing.T, db *gorm.DB, id int, token string) {
	t.Helper()
	require.NoError(t, insertOp(db, token, "READY"))
	require.NoError(t, db.Exec(`INSERT INTO fleet_operation_runtime (tenant_id, operation_id) VALUES ('acme', ?)`, id).Error)
	var spec, digest sql.NullString
	var cursor sql.NullInt32
	var pending bool
	require.NoError(t, db.Raw(`SELECT planning_spec, verified_cursor, verified_digest, cleanup_pending
		FROM fleet_operations o JOIN fleet_operation_runtime r ON r.operation_id = o.id
		WHERE o.token = ?`, token).Row().Scan(&spec, &cursor, &digest, &pending))
	require.False(t, spec.Valid)
	require.False(t, cursor.Valid)
	require.False(t, digest.Valid)
	require.False(t, pending)
}

func TestFleetScalePlanningInterruptedReplay(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, NewFleetOperationsSchema().Migrate(db))
	require.NoError(t, NewFleetSnapshotPlanningSchema().Migrate(db))
	require.NoError(t, insertOp(db, "legacy", "PLANNING"))
	require.NoError(t, db.Exec(`UPDATE fleet_operations SET target_kind = 'SNAPSHOT', driver_protocol = 2,
		snapshot_id = 7, planning_cursor = 32, planning_copied = 32, planning_digest = 'legacy'`).Error)
	require.NoError(t, db.Exec(`INSERT INTO fleet_operation_runtime (tenant_id, operation_id, pace_issued)
		VALUES ('acme', 1, 5)`).Error)

	// Stop on the last runtime column. Only the header step should have committed.
	interrupted := errors.New("interrupted runtime expansion")
	require.NoError(t, db.Callback().Raw().Before("gorm:raw").Register("test:interrupt_scale", func(tx *gorm.DB) {
		ddl := tx.Statement.SQL.String()
		if strings.HasPrefix(ddl, "ALTER TABLE") && strings.Contains(ddl, "cleanup_pending") {
			_ = tx.AddError(interrupted)
		}
	}))
	migration := NewFleetScalePlanningSchema()
	require.ErrorIs(t, migration.Migrate(db), interrupted)
	require.NoError(t, db.Callback().Raw().Remove("test:interrupt_scale"))
	require.True(t, db.Migrator().HasColumn(&fleetScalePlanningHeader{}, "planning_spec"))
	for _, name := range []string{"verified_cursor", "verified_digest", "cleanup_pending"} {
		require.False(t, db.Migrator().HasColumn(&fleetScalePlanningRuntime{}, name), name)
	}

	require.NoError(t, migration.Migrate(db))
	checkFleetScalePlanningOldWrite(t, db, 2, "after")
	require.NoError(t, db.Exec(`UPDATE fleet_operations SET planning_spec = '{"v":2}' WHERE id = 2`).Error)
	require.NoError(t, db.Exec(`UPDATE fleet_operation_runtime SET verified_cursor = 100000,
		verified_digest = 'verified', cleanup_pending = true WHERE operation_id = 2`).Error)
	require.NoError(t, migration.Migrate(db))

	var count int64
	require.NoError(t, db.Raw(`SELECT count(*) FROM fleet_operations o JOIN fleet_operation_runtime r ON r.operation_id = o.id
		WHERE o.id = 1 AND dispatch = 'PLANNING' AND snapshot_id = 7 AND planning_cursor = 32 AND planning_copied = 32
		AND planning_digest = 'legacy' AND pace_issued = 5 AND planning_spec IS NULL AND verified_cursor IS NULL
		AND verified_digest IS NULL AND cleanup_pending = false`).Scan(&count).Error)
	require.EqualValues(t, 1, count, "legacy plan changed")
	require.NoError(t, db.Raw(`SELECT count(*) FROM fleet_operations o JOIN fleet_operation_runtime r ON r.operation_id = o.id
		WHERE o.id = 2 AND planning_spec = '{"v":2}' AND verified_cursor = 100000
		AND verified_digest = 'verified' AND cleanup_pending = true`).Scan(&count).Error)
	require.EqualValues(t, 1, count, "replay lost the new checkpoint")
}
