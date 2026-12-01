// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
)

// The origin columns are added once, nullable, and a replay after a partial or complete first pass
// changes nothing. A previous-release insert, which names none of them, still succeeds and leaves
// them NULL.
func TestAttributeOriginMigrationReplay(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, NewAttributeGenerationsSchema().Migrate(db))
	migration := NewAttributeOriginSchema()
	// A partial first pass: one column already there.
	require.NoError(t, db.Migrator().AddColumn(&attributeOriginSnapshot{}, "OriginClass"))
	require.NoError(t, migration.Migrate(db))
	require.NoError(t, migration.Migrate(db))
	for _, column := range []string{"origin_class", "origin_writer", "origin_generation"} {
		require.True(t, db.Migrator().HasColumn(&attributeOriginSnapshot{}, column), column)
	}
	require.NoError(t, db.Exec("INSERT INTO entity_attribute_generations (tenant_id, device_id, scope, attr_key, generation) VALUES ('acme', 1, 'SHARED', 'k', 7)").Error)
	var nulls int64
	require.NoError(t, db.Raw("SELECT COUNT(*) FROM entity_attribute_generations WHERE origin_class IS NULL AND origin_writer IS NULL AND origin_generation IS NULL").Scan(&nulls).Error)
	require.Equal(t, int64(1), nulls)
	require.Error(t, migration.Rollback(db))
}
