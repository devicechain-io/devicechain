// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"slices"
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

var diagnosticTables = []string{"diagnostic_requests", "diagnostic_attempts", "diagnostic_quotas", "diagnostic_deletions", "diagnostic_consents"}

func diagnosticsMigration(t *testing.T) *gormigrate.Migration {
	t.Helper()
	i := slices.IndexFunc(Migrations, func(m *gormigrate.Migration) bool { return m.ID == "20270710000001" })
	require.Positive(t, i)
	require.Equal(t, "20270702000001", Migrations[i-1].ID)
	return Migrations[i]
}

const insertDiagnostic = `INSERT INTO diagnostic_requests
	(tenant_id,tenant_epoch,device_id,unit_generation,request_id,retry_id,kind,status,created_at,expires_at)
	VALUES (?,'2026-10-01',7,?,?, 'retry','crash','offered',CURRENT_TIMESTAMP,'2027-01-03')`

func TestDiagnosticRetryIsolation(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, diagnosticsMigration(t).Migrate(db))
	for _, tenant := range []string{"east", "west"} {
		require.NoError(t, db.Exec(insertDiagnostic, tenant, 0, "offer").Error, "independent tenant retry")
		require.Error(t, db.Exec(insertDiagnostic, tenant, 0, "duplicate").Error, "same retry, different request")
		require.NoError(t, db.Exec(insertDiagnostic, tenant, 1, "replacement").Error)
	}
}

func TestDiagnosticTenantColumns(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, diagnosticsMigration(t).Migrate(db))
	for _, row := range []any{&diagnosticRequest{}, &diagnosticAttempt{}, &diagnosticQuota{}, &diagnosticDeletion{}, &diagnosticConsent{}} {
		stmt := &gorm.Statement{DB: db}
		require.NoError(t, stmt.Parse(row))
		field := stmt.Schema.LookUpField("tenant_id")
		require.NotNil(t, field)
		require.True(t, field.NotNull)
		require.True(t, field.PrimaryKey)
		require.Equal(t, "varchar(128)", (&postgres.Dialector{}).DataTypeOf(field))
	}
}

func TestDiagnosticsOldDeviceDelete(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil, "_pragma=foreign_keys(1)")
	checkDiagnosticsOldDeviceDelete(t, db)
}

func checkDiagnosticsOldDeviceDelete(t *testing.T, db *gorm.DB) {
	t.Helper()
	require.NoError(t, db.Exec("CREATE TABLE devices (id bigint PRIMARY KEY, tenant_id varchar(128) NOT NULL)").Error)
	require.NoError(t, db.Exec("INSERT INTO devices VALUES (7,'east'),(8,'east')").Error)
	remove := func(id int) {
		result := db.Exec("DELETE FROM devices WHERE id = ?", id)
		require.NoError(t, result.Error, "legacy device delete")
		require.EqualValues(t, 1, result.RowsAffected)
	}
	remove(8)
	m := diagnosticsMigration(t)
	// Resume after just the request table, then after losing the retry index.
	require.NoError(t, db.Migrator().CreateTable(&diagnosticRequest{}))
	require.NoError(t, db.Exec(insertDiagnostic, "east", 0, "offer").Error)
	require.NoError(t, m.Migrate(db))
	require.NoError(t, db.Exec("DROP INDEX uix_diagnostic_retry").Error)
	require.NoError(t, db.Exec(`INSERT INTO diagnostic_attempts
		(tenant_id,tenant_epoch,device_id,unit_generation,attempt_id,request_id,credential_id,created_at,object_ref,secret_name,charged_bytes)
		VALUES ('east','2026-10-01',7,0,'try','offer',9,CURRENT_TIMESTAMP,'object','fixture',42)`).Error)
	require.NoError(t, db.Exec(`INSERT INTO diagnostic_quotas
		(tenant_id,tenant_epoch,charged_files,charged_bytes) VALUES ('east','2026-10-01',2,84)`).Error)
	require.NoError(t, db.Exec(`INSERT INTO diagnostic_deletions
		(tenant_id,tenant_epoch,attempt_id,object_ref,charged_bytes,next_attempt_at)
		VALUES ('east','2026-10-01','old','old-object',42,CURRENT_TIMESTAMP)`).Error)
	require.NoError(t, db.Exec(`INSERT INTO diagnostic_consents
		(tenant_id,device_id,tenant_epoch,unit_generation,enabled) VALUES ('east',7,'2026-10-01',0,true)`).Error)
	for range 2 {
		require.NoError(t, m.Migrate(db))
	}
	remove(7)
	require.Error(t, db.Exec(insertDiagnostic, "east", 0, "duplicate").Error)
	for _, table := range diagnosticTables {
		var count int64
		require.NoError(t, db.Table(table).Count(&count).Error)
		require.EqualValues(t, 1, count, table)
	}
}
