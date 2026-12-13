// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestControlActivationMigrationPreservesShadow(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.Exec(commandControlPolicyDDL).Error)
	require.NoError(t, db.Exec("ALTER TABLE control_admission_policies ADD COLUMN activation_epoch bigint CHECK (activation_epoch IS NULL)").Error)
	const oldWrite = "INSERT INTO control_admission_policies (tenant_id, requested, effective, revision) VALUES (?, 'INHERIT', 'SHADOW', 2)"
	require.NoError(t, db.Exec(oldWrite, "before").Error)
	migrate := NewControlActivationSchema().Migrate
	require.NoError(t, migrate(db))
	require.NoError(t, db.Exec(oldWrite, "after").Error)
	require.Error(t, db.Exec("UPDATE control_admission_policies SET prepared_epoch = 1").Error)
	require.Error(t, db.Exec("UPDATE control_admission_policies SET prepared_epoch = 0, prepared_revision = 2").Error)
	require.NoError(t, db.Exec("UPDATE control_admission_policies SET prepared_epoch = 1, prepared_revision = 2 WHERE tenant_id = 'before'").Error)
	require.NoError(t, migrate(db))
	require.Error(t, db.Exec("UPDATE control_admission_policies SET activation_epoch = 1").Error)
	require.Error(t, db.Exec("UPDATE control_admission_policies SET effective = 'ENFORCE'").Error)
	var rows int64
	require.NoError(t, db.Raw(`SELECT count(*) FROM control_admission_policies
WHERE activation_epoch IS NULL AND effective = 'SHADOW' AND
 ((tenant_id = 'before' AND prepared_epoch = 1 AND prepared_revision = 2) OR
  (tenant_id = 'after' AND prepared_epoch IS NULL AND prepared_revision IS NULL))`).Scan(&rows).Error)
	require.EqualValues(t, 2, rows)
}
