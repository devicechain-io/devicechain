// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// The prepared stamp lives in a table of its own: the policy table the previous release reads
// whole-row keeps exactly its columns, its SHADOW constraints and its old writes.
func TestControlActivationMigrationPreservesShadow(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.Exec(deviceControlPolicyDDL).Error)
	require.NoError(t, db.Exec("ALTER TABLE control_admission_policies ADD COLUMN activation_epoch bigint CHECK (activation_epoch IS NULL)").Error)
	columns := func() []string {
		var names []string
		require.NoError(t, db.Raw("SELECT name FROM pragma_table_info('control_admission_policies') ORDER BY cid").Scan(&names).Error)
		return names
	}
	oldShape := columns()
	const oldWrite = "INSERT INTO control_admission_policies (tenant_id, requested, effective, revision) VALUES (?, 'INHERIT', 'SHADOW', 2)"
	require.NoError(t, db.Exec(oldWrite, "before").Error)
	migrate := NewControlActivationSchema().Migrate
	require.NoError(t, migrate(db))
	require.Equal(t, oldShape, columns(), "the policy table an old pod reads keeps its shape")
	require.NoError(t, db.Exec(oldWrite, "after").Error)
	const stage = "INSERT INTO control_activation_stages (tenant_id, prepared_epoch, prepared_revision) VALUES (?, ?, ?)"
	for _, bad := range [][]any{{"before", nil, 2}, {"before", 1, nil}, {"before", 0, 2}, {"before", 1, 0}} {
		require.Error(t, db.Exec(stage, bad...).Error, "%v", bad)
	}
	checkControlActivationReplay(t, db)
	require.Error(t, db.Exec("UPDATE control_admission_policies SET activation_epoch = 1").Error)
	require.Error(t, db.Exec("UPDATE control_admission_policies SET effective = 'ENFORCE'").Error)
	var rows int64
	require.NoError(t, db.Raw(`SELECT count(*) FROM control_admission_policies
WHERE activation_epoch IS NULL AND effective = 'SHADOW' AND tenant_id IN ('before', 'after')`).Scan(&rows).Error)
	require.EqualValues(t, 2, rows)
}

func checkControlActivationReplay(t *testing.T, db *gorm.DB) {
	t.Helper()
	require.NoError(t, db.Exec(`INSERT INTO control_activation_stages
(tenant_id, prepared_epoch, prepared_revision) VALUES ('acme', 1, 7)`).Error)
	require.NoError(t, NewControlActivationSchema().Migrate(db), "the migration replays")
	var rows int64
	require.NoError(t, db.Raw(`SELECT count(*) FROM control_activation_stages
WHERE tenant_id = 'acme' AND prepared_epoch = 1 AND prepared_revision = 7`).Scan(&rows).Error)
	require.EqualValues(t, 1, rows, "a replayed migration keeps a prepared stamp")
}
