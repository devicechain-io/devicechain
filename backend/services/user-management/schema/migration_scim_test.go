// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestScimMigrationResumes(t *testing.T) {
	db := newFKMigratedDBBefore(t, "20270622000201")
	m := NewScimMigration()
	require.Equal(t, "20270622000201", m.ID)
	require.NoError(t, m.Migrate(db))
	require.NoError(t, db.Exec("DROP TABLE iam_scim_tokens").Error)
	for range 2 {
		require.NoError(t, m.Migrate(db))
		require.True(t, db.Migrator().HasTable("iam_scim_directories"))
		require.True(t, db.Migrator().HasTable("iam_scim_tokens"))
	}
}

func TestScimGroupMigrationResumes(t *testing.T) {
	db := newFKMigratedDBBefore(t, "20270622000203")
	m := NewScimGroupMigration()
	require.Equal(t, "20270622000203", m.ID)
	require.NoError(t, m.Migrate(db))
	require.NoError(t, m.Migrate(db))
	require.True(t, db.Migrator().HasTable("iam_scim_groups"))
	require.True(t, db.Migrator().HasTable("iam_scim_group_members"))
}

func TestScimUserMigrationResumes(t *testing.T) {
	db := newFKMigratedDBBefore(t, "20270622000202")
	m := NewScimUserMigration()
	require.Equal(t, "20270622000202", m.ID)
	require.NoError(t, m.Migrate(db))
	require.NoError(t, m.Migrate(db))
	require.True(t, db.Migrator().HasTable("iam_scim_users"))
}

func TestScimGrantsMigrationResumes(t *testing.T) {
	db := newFKMigratedDBBefore(t, "20270622000204")
	m := NewScimGrantsMigration()
	require.NoError(t, m.Migrate(db))
	require.NoError(t, m.Migrate(db))
	require.True(t, db.Migrator().HasColumn(&scimGrantsDirectory{}, "grants_from_scim"))
}

func TestScimLeaverMigrationResumes(t *testing.T) {
	db := newFKMigratedDBBefore(t, "20270622000205")
	m := NewScimLeaverMigration()
	for range 2 {
		require.NoError(t, m.Migrate(db))
		require.True(t, db.Migrator().HasColumn(&scimLeaver{}, "deleted_at"))
	}
}
