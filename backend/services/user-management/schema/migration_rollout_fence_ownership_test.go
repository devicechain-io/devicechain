// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestRolloutFenceOwnershipPostgres(t *testing.T) {
	dsn := os.Getenv("DCCTL_TEST_POSTGRES_URL")
	if dsn == "" {
		t.Skip("set DCCTL_TEST_POSTGRES_URL to exercise the PostgreSQL migration refusal")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })
	tx := db.WithContext(t.Context()).Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()

	migrate := NewRolloutFenceOwnershipMigration().Migrate
	migrateEpochs := NewRolloutFenceEpochsMigration().Migrate
	require.NoError(t, migrate(tx))
	require.NoError(t, migrateEpochs(tx))
	require.NoError(t, tx.Exec("CREATE SCHEMA dc_rollout_fence").Error)
	for _, name := range []string{"rollout_protocol_floors", "rollout_protocol_advertisements", "fence_state", "writer_generations"} {
		require.NoError(t, tx.Exec("CREATE TABLE dc_rollout_fence."+name+" (fixture int)").Error)
	}
	require.NoError(t, migrate(tx))
	require.ErrorContains(t, migrateEpochs(tx), "private table raise_operations")
	require.NoError(t, tx.Exec(`CREATE TABLE dc_rollout_fence.raise_operations
		(epoch bigint PRIMARY KEY, targets jsonb NOT NULL, state text NOT NULL)`).Error)
	require.NoError(t, tx.Exec(`CREATE TABLE dc_rollout_fence.write_guards
		(area text NOT NULL, name text NOT NULL, protected_table regclass NOT NULL, ack_epoch bigint)`).Error)
	require.NoError(t, migrateEpochs(tx))
	require.NoError(t, tx.Exec("ALTER TABLE dc_rollout_fence.write_guards ADD COLUMN future_column text").Error)
	require.NoError(t, migrateEpochs(tx))

	require.NoError(t, tx.Exec("CREATE ROLE dc_fence_migration_wrong_owner NOLOGIN").Error)
	require.NoError(t, tx.Exec("ALTER TABLE dc_rollout_fence.fence_state OWNER TO dc_fence_migration_wrong_owner").Error)
	require.ErrorContains(t, migrate(tx), "private tables must be created by the fence schema owner")
	require.NoError(t, tx.Exec("ALTER TABLE dc_rollout_fence.write_guards OWNER TO dc_fence_migration_wrong_owner").Error)
	require.ErrorContains(t, migrateEpochs(tx), "private table write_guards")
}
