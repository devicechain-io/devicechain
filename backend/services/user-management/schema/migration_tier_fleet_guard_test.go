// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/governance"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// Exercise registration and the Postgres branch even in the SQLite suite.
// TestPostgresLegacyTierSavePreservesFleetCeilings runs the actual interleaving.
func TestTierFleetGuardMigration(t *testing.T) {
	pool, err := newMigratedDB(t).DB()
	require.NoError(t, err)
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: pool}), &gorm.Config{DryRun: true})
	require.NoError(t, err)
	var ddl strings.Builder
	require.NoError(t, db.Callback().Raw().After("gorm:raw").Register("test:capture", func(tx *gorm.DB) {
		ddl.WriteString(tx.Statement.SQL.String())
	}))
	for _, m := range Migrations {
		if m.ID == "20270314120000" {
			require.NoError(t, m.Migrate(db))
		}
	}
	sql := ddl.String()
	require.Contains(t, sql, "CREATE OR REPLACE TRIGGER")
	require.Contains(t, sql, "BEFORE UPDATE OF config ON \"iam_tenant_tiers\"")
	require.Contains(t, sql, "NEW.revision = OLD.revision")
	require.NotContains(t, strings.ToUpper(sql), "SECURITY DEFINER")
	for key := range governance.FleetCeilingMaxima() {
		require.Contains(t, sql, "'"+key+"'")
	}
}
