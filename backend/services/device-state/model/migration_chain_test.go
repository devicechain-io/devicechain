// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"os"
	"slices"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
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
