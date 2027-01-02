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

// Exercise the actual table DDL without the PostgreSQL cycle capture triggers.
func assignmentHistory(t *testing.T) (*gorm.DB, *gormigrate.Migration) {
	t.Helper()
	db := sqlitetest.OpenMemory(t, nil, "_pragma=foreign_keys(1)")
	require.NoError(t, db.Exec(`CREATE TABLE alarm_cycles (
		tenant_id varchar(128), cycle_id uuid, PRIMARY KEY (tenant_id, cycle_id))`).Error)
	require.NoError(t, db.Exec(`INSERT INTO alarm_cycles VALUES ('a','same'), ('b','same'), ('a','other')`).Error)
	index := slices.IndexFunc(Migrations, func(m *gormigrate.Migration) bool { return m.ID == "20270702000001" })
	require.Positive(t, index, "missing assignment migration")
	require.Equal(t, "20270701000004", Migrations[index-1].ID)
	migration := Migrations[index]
	require.NoError(t, migration.Migrate(db))
	return db, migration
}

const appendAssignment = `INSERT INTO alarm_assignment_changes
	(tenant_id, cycle_id, revision, actor_membership_id, previous_membership_id, new_membership_id, changed_at)
	VALUES (?, ?, ?, 11, ?, ?, CURRENT_TIMESTAMP)`

func TestAlarmAssignmentCycleCascade(t *testing.T) {
	db, _ := assignmentHistory(t)
	require.NoError(t, db.Exec(appendAssignment, "a", "same", 1, nil, 11).Error)
	require.NoError(t, db.Exec(appendAssignment, "a", "other", 1, nil, 12).Error)
	require.Error(t, db.Exec(appendAssignment, "b", "other", 1, nil, 12).Error)
	require.NoError(t, db.Exec("DELETE FROM alarm_cycles WHERE tenant_id = 'a' AND cycle_id = 'same'").Error)
	var cycles []string
	require.NoError(t, db.Raw("SELECT cycle_id FROM alarm_assignment_changes").Scan(&cycles).Error)
	require.Equal(t, []string{"other"}, cycles)
}

func TestAlarmAssignmentTenantRevision(t *testing.T) {
	db, migration := assignmentHistory(t)
	require.Error(t, db.Exec(appendAssignment, "a", "same", 0, nil, 11).Error)
	for _, tenant := range []string{"a", "b"} {
		require.NoError(t, db.Exec(appendAssignment, tenant, "same", 1, nil, 11).Error)
		require.Error(t, db.Exec(appendAssignment, tenant, "same", 1, nil, 12).Error)
		require.NoError(t, db.Exec(appendAssignment, tenant, "same", 2, 11, 12).Error)
		require.NoError(t, db.Exec(appendAssignment, tenant, "same", 3, 12, nil).Error)
	}
	require.NoError(t, migration.Migrate(db))
	var count int
	require.NoError(t, db.Raw("SELECT count(*) FROM alarm_assignment_changes").Scan(&count).Error)
	require.Equal(t, 6, count)
	stmt := &gorm.Statement{DB: db}
	require.NoError(t, stmt.Parse(&alarmAssignmentChange{}))
	field := stmt.Schema.LookUpField("tenant_id")
	require.NotNil(t, field)
	require.True(t, field.NotNull)
	require.Equal(t, "varchar(128)", (&postgres.Dialector{}).DataTypeOf(field))
}
