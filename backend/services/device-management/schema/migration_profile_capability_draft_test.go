// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"database/sql"
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
)

func TestProfileCapabilityDraftMigrationPreservesOldWritesOnReplay(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, db.Exec("CREATE TABLE device_profiles (token TEXT NOT NULL)").Error)
	require.NoError(t, db.Exec("INSERT INTO device_profiles (token) VALUES (?)", "before").Error)
	migrate := NewProfileCapabilityDraftSchema().Migrate
	require.NoError(t, migrate(db))
	require.NoError(t, db.Exec("INSERT INTO device_profiles (token) VALUES (?)", "old-writer").Error)
	require.NoError(t, migrate(db))

	rows, err := db.Raw("SELECT capability_binding_draft FROM device_profiles ORDER BY token").Rows()
	require.NoError(t, err)
	defer rows.Close()
	for range 2 {
		require.True(t, rows.Next())
		var draft sql.NullString
		require.NoError(t, rows.Scan(&draft))
		require.False(t, draft.Valid)
	}
	require.False(t, rows.Next())
	require.NoError(t, rows.Err())
}
