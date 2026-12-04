// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"database/sql"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTheStatusEpochMigrationAddsANullableColumnAndReplays(t *testing.T) {
	db := migrated(t)
	// A row written before the column existed, as an earlier build's pod wrote it.
	require.NoError(t, db.Exec(`INSERT INTO intent_runtime (intent_id, tenant_id, status) VALUES (1, 'acme', 'BLOCKED')`).Error)
	require.False(t, db.Migrator().HasColumn(&intentRuntimeStatusEpochSnapshot{}, "StatusEpoch"), "premise: the column is this migration's")

	m := NewIntentStatusEpochSchema()
	for range 3 {
		require.NoError(t, m.Migrate(db), "the migration replays")
	}
	require.True(t, db.Migrator().HasColumn(&intentRuntimeStatusEpochSnapshot{}, "StatusEpoch"))

	// The existing row reads NULL (nothing is backfilled), and a write that does not name the
	// column, which is every write of an earlier build's pod, still succeeds and leaves it NULL.
	require.NoError(t, db.Exec(`INSERT INTO intent_runtime (intent_id, tenant_id) VALUES (2, 'acme')`).Error)
	require.NoError(t, db.Exec(`UPDATE intent_runtime SET status = 'SATISFIED' WHERE intent_id = 2`).Error)
	var epochs []sql.NullInt64
	require.NoError(t, db.Raw(`SELECT status_epoch FROM intent_runtime ORDER BY intent_id`).Scan(&epochs).Error)
	require.Equal(t, []sql.NullInt64{{}, {}}, epochs)

	require.NoError(t, db.Exec(`UPDATE intent_runtime SET status_epoch = 7 WHERE intent_id = 2`).Error)
	require.NoError(t, m.Migrate(db))
	require.NoError(t, db.Raw(`SELECT status_epoch FROM intent_runtime ORDER BY intent_id`).Scan(&epochs).Error)
	require.Equal(t, []sql.NullInt64{{}, {Int64: 7, Valid: true}}, epochs, "a replay over a populated database loses nothing")
}

func TestTheChainAppendsShadowStorageAfterStatusEpoch(t *testing.T) {
	require.Equal(t, ShadowStorageSchemaID, Migrations[len(Migrations)-1].ID)
	require.Equal(t, IntentStatusEpochSchemaID, Migrations[len(Migrations)-2].ID)
	require.Equal(t, IntentReconcileSchemaID, Migrations[len(Migrations)-3].ID)
}
