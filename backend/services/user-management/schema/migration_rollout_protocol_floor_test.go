// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
)

func TestRolloutFenceUsesOneAppendedMigrationAndLeavesServingSchemaUntouched(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	var ids []string
	for _, migration := range Migrations {
		if migration.ID >= "20261204000000" && migration.ID < "20261204090000" {
			ids = append(ids, migration.ID)
			require.NoError(t, migration.Migrate(db))
			require.NoError(t, migration.Migrate(db))
		}
	}
	require.Equal(t, []string{"20261204010000"}, ids)
	require.False(t, db.Migrator().HasTable("rollout_protocol_floors"))
	require.False(t, db.Migrator().HasTable("rollout_protocol_advertisements"))
}
