// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"database/sql"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/glebarez/sqlite"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// The chain this area runs starts with its frozen legacy prefix, byte-for-byte: the same IDs in
// the same order as testdata/frozen-migration-ids.txt, which was captured from the hand-written
// list the prefix replaced. That is what lets an existing database see exactly the pending
// sequence it saw before migrations registered themselves; anything registered since can only
// follow it. The file is never edited: a new migration registers itself instead.
func TestMigrationChainStartsWithItsFrozenPrefix(t *testing.T) {
	frozen, err := os.ReadFile("testdata/frozen-migration-ids.txt")
	require.NoError(t, err)
	require.NoError(t, MigrationChain.CheckFrozen(frozen, Migrations))
}

func TestPendingOwnershipMigrationReplaysAfterPartialAndCompleteRuns(t *testing.T) {
	i := slices.IndexFunc(Migrations, func(m *gormigrate.Migration) bool { return m.ID == "20270320120000" })
	require.Positive(t, i, "the released migration must be registered after the baseline")
	require.Equal(t, "20261210130000", Migrations[i-1].ID, "append after the previous device-state migration")
	migration := Migrations[i]

	// Run the migration DDL, with only the PostgreSQL schema qualifier removed for SQLite.
	// In particular, the CREATE guards and the index's uniqueness are exercised by the DB.
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, db.Callback().Raw().Before("gorm:raw").Register("test:pending_ownership_ddl", func(tx *gorm.DB) {
		stmt := tx.Statement.SQL.String()
		if strings.HasPrefix(stmt, "CREATE ") {
			require.Contains(t, stmt, `"device-state".pending_ownerships`)
			tx.Statement.SQL.Reset()
			tx.Statement.SQL.WriteString(strings.ReplaceAll(stmt, `"device-state".`, ""))
		}
	}))
	require.NoError(t, migration.Migrate(db))
	require.NoError(t, db.Exec("DROP INDEX idx_pending_ownership_tenant_token").Error)
	const insert = `INSERT INTO pending_ownerships
		(id, tenant_id, device_token, incarnation, scope_anchors, scope_anchors_at)
		VALUES (?, ?, 'shared', ?, '{customer:kept}', '2026-11-01T12:00:00Z')`
	require.NoError(t, db.Exec(insert, 1, "a", 23).Error)
	require.NoError(t, migration.Migrate(db), "retry after the table exists but the index is missing")
	require.NoError(t, migration.Migrate(db), "retry after both DDL statements completed")

	var tenantType, owners string
	require.NoError(t, db.Raw("SELECT type FROM pragma_table_info('pending_ownerships') WHERE name = 'tenant_id'").Scan(&tenantType).Error)
	require.Equal(t, "varchar(128)", strings.ToLower(tenantType))
	require.NoError(t, db.Raw("SELECT scope_anchors FROM pending_ownerships WHERE id = 1").Scan(&owners).Error)
	require.Equal(t, "{customer:kept}", owners, "replaying DDL preserves existing facts")
	require.NoError(t, db.Exec(insert, 2, "a", 31).Error)
	require.NoError(t, db.Exec(insert, 3, "b", 23).Error)
	require.ErrorContains(t, db.Exec(insert, 4, "a", 23).Error, "UNIQUE constraint failed")
}

func TestInactivityAlarmBridgeReplaysWithLegacyWrites(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })

	require.NoError(t, db.Exec(`CREATE TABLE device_states (id integer PRIMARY KEY, inactivity_alarm_time timestamptz)`).Error)
	at := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	require.NoError(t, db.Exec(`INSERT INTO device_states (id, inactivity_alarm_time) VALUES (1, ?)`, at).Error)
	i := slices.IndexFunc(Migrations, func(m *gormigrate.Migration) bool { return m.ID == "20261205120000" })
	require.NotEqual(t, -1, i)
	bridge := Migrations[i]
	require.NoError(t, bridge.Migrate(db))
	require.NoError(t, bridge.Migrate(db))
	require.NoError(t, db.Exec(`INSERT INTO device_states (id, inactivity_alarm_time) VALUES (2, ?)`, at).Error)
	var n int
	require.NoError(t, db.Raw(`SELECT count(*) FROM device_states WHERE inactivity_alarm_time IS NOT NULL
		AND inactivity_alarm_time_v2 IS NULL`).Scan(&n).Error)
	require.Equal(t, 2, n)
}

// The offline Go gate has no PostgreSQL server. Pin the rollout SQL here as well
// as exercising it in migrationdiff against actual PostgreSQL writers.
func TestInactivityAlarmSyncMigrationSQL(t *testing.T) {
	migration := NewInactivityAlarmTimeSyncSchema()
	require.True(t, slices.ContainsFunc(Migrations, func(m *gormigrate.Migration) bool { return m.ID == migration.ID }))
	require.Contains(t, inactivityAlarmSyncTrigger, "BEFORE INSERT OR UPDATE OF inactivity_alarm_time, inactivity_alarm_time_v2")
	require.Contains(t, inactivityAlarmSyncFunction, `ELSIF NEW.inactivity_alarm_time IS DISTINCT FROM OLD.inactivity_alarm_time THEN`)
	require.Contains(t, inactivityAlarmSyncFunction, `        NEW.inactivity_alarm_time_v2 := NEW.inactivity_alarm_time;
    ELSIF NEW.inactivity_alarm_time_v2 IS DISTINCT FROM OLD.inactivity_alarm_time_v2 THEN
        NEW.inactivity_alarm_time := NEW.inactivity_alarm_time_v2;`)
	require.Contains(t, inactivityAlarmSyncBackfill, "SET inactivity_alarm_time_v2 = inactivity_alarm_time\n    WHERE")
	require.Contains(t, inactivityAlarmSyncCandidates, "ORDER BY id LIMIT 1000")
	require.Contains(t, inactivityAlarmSyncBackfill, `ORDER BY tenant_id COLLATE "C", device_token COLLATE "C", id FOR UPDATE SKIP LOCKED`)
	require.Contains(t, inactivityAlarmSyncPending, "WHERE inactivity_alarm_time IS DISTINCT FROM inactivity_alarm_time_v2")
}

func TestInactivityAlarmTriggerGuardsMigrationSQL(t *testing.T) {
	migration := newInactivityAlarmTriggerGuards()
	require.True(t, slices.ContainsFunc(Migrations, func(m *gormigrate.Migration) bool { return m.ID == migration.ID }))
	require.Greater(t, migration.ID, NewInactivityAlarmTimeSyncSchema().ID)
	t.Run("insert", func(t *testing.T) {
		require.Contains(t, inactivityAlarmInsertTrigger, "BEFORE INSERT ON ")
		require.Contains(t, inactivityAlarmInsertTrigger,
			"WHEN (NEW.inactivity_alarm_time IS DISTINCT FROM NEW.inactivity_alarm_time_v2)")
	})
	t.Run("update", func(t *testing.T) {
		require.Contains(t, inactivityAlarmUpdateTrigger, "CREATE OR REPLACE TRIGGER sync_inactivity_alarm_time\nBEFORE UPDATE OF")
		require.Contains(t, inactivityAlarmUpdateTrigger,
			"WHEN (NEW.inactivity_alarm_time IS DISTINCT FROM OLD.inactivity_alarm_time\n"+
				"    OR NEW.inactivity_alarm_time_v2 IS DISTINCT FROM OLD.inactivity_alarm_time_v2)")
	})
}

func TestInactivityAlarmSyncRetriesBoundedBatches(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })

	// Let trigger installation and the first batch succeed. Simulate two transient
	// errors and a fatal one while opening the following batches.
	fatal := errors.New("fatal backfill error")
	results := []error{nil, nil, &pgconn.PgError{Code: "55P03"}, &pgconn.PgError{Code: "40P01"}, fatal}
	attempts := 0
	var timeoutTx *sql.Tx
	require.NoError(t, db.Callback().Raw().Before("gorm:raw").Register("test:alarm_sync", func(tx *gorm.DB) {
		switch tx.Statement.SQL.String() {
		case `SET LOCAL lock_timeout = '5s'`:
			require.IsType(t, (*sql.Tx)(nil), tx.Statement.ConnPool)
			timeoutTx = tx.Statement.ConnPool.(*sql.Tx)
			require.Less(t, attempts, len(results))
			_ = tx.AddError(results[attempts])
			attempts++
		case inactivityAlarmSyncFunction, inactivityAlarmSyncTrigger:
			require.Equal(t, 1, attempts, "install once before backfilling")
		default:
			t.Fatalf("unexpected migration statement %q", tx.Statement.SQL.String())
		}
		tx.Statement.SQL.Reset()
		tx.Statement.SQL.WriteString("SELECT 1")
	}))
	require.NoError(t, db.Callback().Row().Before("gorm:row").Register("test:alarm_sync", func(tx *gorm.DB) {
		require.Same(t, timeoutTx, tx.Statement.ConnPool, "the batch needs its own transaction-local timeout")
		require.Contains(t, tx.Statement.SQL.String(), "WITH candidates AS MATERIALIZED")
		tx.Statement.SQL.Reset()
		tx.Statement.SQL.WriteString("SELECT 1 WHERE ? = -1")
	}))

	require.ErrorIs(t, newInactivityAlarmTimeSync(5, 0).Migrate(db), fatal)
	require.Equal(t, len(results), attempts)
}
