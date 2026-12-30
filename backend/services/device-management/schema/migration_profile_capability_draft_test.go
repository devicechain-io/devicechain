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

func TestOutcomeHandoffReplay(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	require.Equal(t, "20270615000009", OutcomeHandoffSchema.ID)
	require.Contains(t, Migrations, OutcomeHandoffSchema)
	require.NoError(t, db.Exec("CREATE TABLE device_configuration_revisions (revision bigint)").Error)
	require.NoError(t, db.Exec("CREATE TABLE outcome_posts (line_id bigint)").Error)
	require.NoError(t, db.Exec("INSERT INTO device_configuration_revisions VALUES (1)").Error)
	require.NoError(t, OutcomeHandoffSchema.Migrate(db))
	require.NoError(t, db.Exec("INSERT INTO outcome_posts (line_id) VALUES (2)").Error)
	require.NoError(t, OutcomeHandoffSchema.Migrate(db))
	var n int64
	require.NoError(t, db.Raw("SELECT count(*) FROM device_configuration_revisions, outcome_posts WHERE outcome_sources IS NULL AND handed_at IS NULL").Scan(&n).Error)
	require.EqualValues(t, 1, n)
}

func TestOutcomeMigrationReplay(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, db.Exec("CREATE TABLE device_profiles (token TEXT NOT NULL)").Error)
	require.Equal(t, "20270615000008", OutcomeDeclarationSchema.ID)
	require.Contains(t, Migrations, OutcomeDeclarationSchema)
	migrate := OutcomeDeclarationSchema.Migrate
	require.NoError(t, migrate(db))
	require.NoError(t, db.Exec("INSERT INTO device_profiles (token) VALUES ('old')").Error)
	require.NoError(t, db.Exec("INSERT INTO device_profiles VALUES ('new', '{}')").Error)
	require.NoError(t, migrate(db))
	var count int64
	require.NoError(t, db.Raw("SELECT count(*) FROM device_profiles WHERE (token = 'old' AND outcome_declaration IS NULL) OR (token = 'new' AND outcome_declaration = '{}')").Scan(&count).Error)
	require.EqualValues(t, 2, count)
}
