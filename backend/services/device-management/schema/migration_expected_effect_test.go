// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
)

func TestExpectedEffectMigrationReplay(t *testing.T) {
	require.Equal(t, "20270715000101", ExpectedEffectSchema.ID)
	require.Contains(t, Migrations, ExpectedEffectSchema)
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, db.Exec("CREATE TABLE command_definitions (id integer PRIMARY KEY)").Error)
	require.NoError(t, db.Exec("INSERT INTO command_definitions (id) VALUES (1)").Error)
	require.NoError(t, ExpectedEffectSchema.Migrate(db))
	require.NoError(t, db.Exec("INSERT INTO command_definitions (id) VALUES (2)").Error)
	require.NoError(t, db.Exec(`UPDATE command_definitions SET expected_effect='{}' WHERE id=2`).Error)
	require.NoError(t, ExpectedEffectSchema.Migrate(db))
	var rows []commandEffectSnapshot
	require.NoError(t, db.Order("id").Find(&rows).Error)
	require.Len(t, rows, 2)
	require.Nil(t, rows[0].ExpectedEffect)
	require.Equal(t, "{}", string(*rows[1].ExpectedEffect))
}
