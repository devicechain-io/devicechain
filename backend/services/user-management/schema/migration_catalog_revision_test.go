// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCatalogRevisionMigration(t *testing.T) {
	db := newMigratedDB(t)
	// Old writers omit revision. Seeded tiers also predate the migration.
	require.NoError(t, db.Exec("INSERT INTO iam_tenants (token, enabled, tier_id) VALUES (?, ?, ?)", "legacy", true, seededTierID(t, db)).Error)
	for _, table := range []string{"iam_tenants", "iam_tenant_tiers"} {
		var revision int64
		require.NoError(t, db.Table(table).Select("revision").Limit(1).Scan(&revision).Error)
		require.Equal(t, int64(1), revision)
		require.Error(t, db.Exec("UPDATE "+table+" SET revision = NULL").Error)
		require.NoError(t, db.Exec("UPDATE "+table+" SET revision = 9").Error)
		require.NoError(t, NewCatalogRevisionMigration().Migrate(db))
		require.NoError(t, db.Table(table).Select("revision").Limit(1).Scan(&revision).Error)
		require.Equal(t, int64(9), revision)
	}
}
