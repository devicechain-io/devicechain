// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
)

func TestOutcomeMigrationReplays(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	m := NewOutcomesSchema()
	require.Equal(t, "20270615000003", m.ID)
	require.NoError(t, m.Migrate(db))
	require.NoError(t, db.Exec(`INSERT INTO outcome_versions
		(tenant_id, token, version, spec, spec_digest, compiler_build, published_by, published_at)
		VALUES ('a','room',1,'{}','d','build','author',CURRENT_TIMESTAMP)`).Error)
	require.NoError(t, m.Migrate(db))
	require.NoError(t, db.Exec("DROP INDEX idx_outcome_retention").Error)
	require.NoError(t, db.Exec("DROP TABLE outcome_approvals").Error)
	require.NoError(t, m.Migrate(db))
	require.True(t, indexExists(t, db, "idx_outcome_retention"))
	require.True(t, db.Migrator().HasTable("outcome_approvals"))
	require.True(t, db.Migrator().HasTable("outcome_runtime"))
	var count int64
	require.NoError(t, db.Table("outcome_versions").Count(&count).Error)
	require.EqualValues(t, 1, count)
}

func TestOutcomeTenantKeys(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, NewOutcomesSchema().Migrate(db))
	for _, table := range []string{"outcome_versions", "outcome_decisions", "outcome_approvals"} {
		var key []string
		require.NoError(t, db.Raw(`SELECT name FROM pragma_table_info(?) WHERE pk > 0 ORDER BY pk`, table).Scan(&key).Error)
		require.NotEmpty(t, key, table)
		require.Equal(t, "tenant_id", key[0], table)
		require.Greater(t, len(key), 1, table)
	}
}
