// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"os"
	"slices"
	"testing"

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

func TestBoardReportCSVReplay(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = pool.Close() })
	i := slices.IndexFunc(Migrations, func(m *gormigrate.Migration) bool { return m.ID == "20270622000501" })
	require.NotEqual(t, -1, i)
	for _, table := range []string{"board_reports", "board_report_runs"} {
		require.NoError(t, db.Exec("CREATE TABLE "+table+" (id INTEGER PRIMARY KEY)").Error)
		require.NoError(t, db.Exec("INSERT INTO "+table+" (id) VALUES (1)").Error)
	}
	require.NoError(t, Migrations[i].Migrate(db))
	for _, table := range []string{"board_reports", "board_report_runs"} {
		require.NoError(t, db.Exec("INSERT INTO "+table+" (id, csv_permission) VALUES (2, 'saved')").Error)
	}
	require.NoError(t, Migrations[i].Migrate(db))
	for _, table := range []string{"board_reports", "board_report_runs"} {
		var count int
		require.NoError(t, db.Raw("SELECT count(*) FROM "+table+" WHERE (id=1 AND csv_permission IS NULL) OR (id=2 AND csv_permission='saved')").Row().Scan(&count))
		require.Equal(t, 2, count, table)
	}
}

func TestDeferralLeaseMigrationIsReplayable(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = pool.Close() })
	require.NoError(t, db.Exec("CREATE TABLE notification_deferrals (id INTEGER PRIMARY KEY)").Error)
	require.NoError(t, db.Exec("INSERT INTO notification_deferrals (id) VALUES (1)").Error)
	i := slices.IndexFunc(Migrations, func(m *gormigrate.Migration) bool { return m.ID == "20270302000000" })
	require.NotEqual(t, -1, i)
	require.NoError(t, Migrations[i].Migrate(db))
	require.NoError(t, db.Exec("INSERT INTO notification_deferrals (id) VALUES (2)").Error)
	require.NoError(t, Migrations[i].Migrate(db))
	var count int
	require.NoError(t, db.Raw("SELECT count(*) FROM notification_deferrals WHERE lease_until IS NULL").Row().Scan(&count))
	require.Equal(t, 2, count)
}

func TestNotificationOrderingMigrationIsReplayable(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = pool.Close() })
	i := slices.IndexFunc(Migrations, func(m *gormigrate.Migration) bool { return m.ID == "20270311120000" })
	require.NotEqual(t, -1, i)
	require.NoError(t, db.Exec("CREATE TABLE notification_states (id INTEGER PRIMARY KEY)").Error)
	require.NoError(t, db.Exec("CREATE TABLE notification_deferrals (id INTEGER PRIMARY KEY)").Error)
	require.NoError(t, db.Exec("INSERT INTO notification_states (id) VALUES (1)").Error)
	require.NoError(t, db.Exec("INSERT INTO notification_deferrals (id) VALUES (1)").Error)
	for range 2 {
		require.NoError(t, Migrations[i].Migrate(db))
	}
	for _, query := range []string{
		"SELECT count(*) FROM notification_states WHERE severity_at IS NULL",
		"SELECT count(*) FROM notification_deferrals WHERE hold_until IS NULL",
	} {
		var count int
		require.NoError(t, db.Raw(query).Row().Scan(&count))
		require.Equal(t, 1, count)
	}
}

func TestOrderedSeverityUpgradeLeavesExistingWritersUnverified(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = pool.Close() })
	require.NoError(t, db.Exec("CREATE TABLE notification_states (severity text, severity_at datetime)").Error)
	i := slices.IndexFunc(Migrations, func(m *gormigrate.Migration) bool { return m.ID == "20270312120000" })
	require.NotEqual(t, -1, i)
	for range 2 {
		require.NoError(t, db.Exec("INSERT INTO notification_states (severity) VALUES ('MAJOR')").Error)
		require.NoError(t, Migrations[i].Migrate(db))
	}
	var count int
	require.NoError(t, db.Raw("SELECT count(*) FROM notification_states WHERE ordered_severity IS NULL AND severity_cycle IS NULL").Row().Scan(&count))
	require.Equal(t, 2, count)
}

// The verification columns are added without a backfill and replay cleanly. An insert that
// names neither column, as a v1.16 pod's does, still succeeds and reads as not flagged: such
// a row is recognized by its missing severity clock instead.
func TestSeverityVerificationMigrationIsReplayable(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = pool.Close() })
	require.NoError(t, db.Exec("CREATE TABLE notification_states (severity text, severity_at datetime)").Error)
	i := slices.IndexFunc(Migrations, func(m *gormigrate.Migration) bool { return m.ID == "20270313120000" })
	require.NotEqual(t, -1, i)
	for range 2 {
		require.NoError(t, db.Exec("INSERT INTO notification_states (severity) VALUES ('MAJOR')").Error)
		require.NoError(t, Migrations[i].Migrate(db))
	}
	require.NoError(t, db.Exec("INSERT INTO notification_states (severity) VALUES ('MINOR')").Error)
	var count int
	require.NoError(t, db.Raw("SELECT count(*) FROM notification_states WHERE severity_unverified = false AND severity_checked_at IS NULL").Row().Scan(&count))
	require.Equal(t, 3, count)
}

// The offline Go gate has no PostgreSQL server. Pin the rollout SQL here as well
// as exercising it in migrationdiff against actual PostgreSQL writers.
func TestPolicyScopeSyncMigrationSQL(t *testing.T) {
	migration := NewPolicyScopeSyncSchema()
	require.True(t, slices.ContainsFunc(Migrations, func(m *gormigrate.Migration) bool { return m.ID == migration.ID }))
	require.Contains(t, policyScopeSyncTrigger, "BEFORE INSERT OR UPDATE OF device_type_token, device_type_token_v2")
	require.Contains(t, policyScopeSyncFunction, `ELSIF NEW.device_type_token IS DISTINCT FROM OLD.device_type_token THEN`)
	require.Contains(t, policyScopeSyncFunction, `        NEW.device_type_token_v2 := NEW.device_type_token;
    ELSIF NEW.device_type_token_v2 IS DISTINCT FROM OLD.device_type_token_v2 THEN
        NEW.device_type_token := NEW.device_type_token_v2;`)
}

func TestPolicyScopeBackfillPreservesRawValues(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = pool.Close() })

	require.NoError(t, db.Exec(`ATTACH DATABASE ':memory:' AS "notification-management"`).Error)
	require.NoError(t, db.Exec(`CREATE TABLE "notification-management".notification_policies (device_type_token text, device_type_token_v2 text)`).Error)
	require.NoError(t, db.Exec(`INSERT INTO "notification-management".notification_policies VALUES
		(NULL, 'stale'), ('', NULL), ('  ', NULL), ('thermostat', 'stale')`).Error)
	require.NoError(t, db.Exec(policyScopeSyncBackfill).Error)
	var mismatches int
	require.NoError(t, db.Raw(`SELECT count(*) FROM "notification-management".notification_policies
		WHERE device_type_token IS DISTINCT FROM device_type_token_v2`).Row().Scan(&mismatches))
	require.Zero(t, mismatches)
	res := db.Exec(policyScopeSyncBackfill)
	require.NoError(t, res.Error)
	require.Zero(t, res.RowsAffected)
}
