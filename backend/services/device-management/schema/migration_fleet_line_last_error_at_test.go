// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
)

func TestFleetLineLastErrorAtMigrationReplaysOverOldWrites(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, NewFleetOperationsSchema().Migrate(db))
	require.NoError(t, insertOp(db, "rollout", "READY"))
	require.NoError(t, insertLn(db, 1, 1, "NULL", "PLANNED"))

	// Simulate interruption just after the first column was added.
	stamp := &fleetLineLastErrorStamp{}
	require.NoError(t, db.Migrator().AddColumn(stamp, "LastErrorAt"))
	migration := NewFleetLineLastErrorAtSchema()
	require.NoError(t, migration.Migrate(db))
	require.NoError(t, migration.Migrate(db))

	require.NoError(t, insertLn(db, 1, 2, "NULL", "PLANNED"))
	var rows []fleetLineLastErrorStamp
	require.NoError(t, db.Find(&rows).Error)
	require.Len(t, rows, 2)
	for _, row := range rows {
		require.False(t, row.LastErrorAt.Valid)
		require.False(t, row.LastErrorAttempt.Valid)
	}
}
