// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestEventScopeVersionMigrationInstallsAllGraphTriggersOnReplay(t *testing.T) {
	db, err := gorm.Open(postgres.New(postgres.Config{DSN: "host=localhost"}), &gorm.Config{
		DryRun: true, DisableAutomaticPing: true,
	})
	require.NoError(t, err)
	var statements []string
	require.NoError(t, db.Callback().Raw().After("gorm:raw").Register("test:event-scope-ddl", func(tx *gorm.DB) {
		statements = append(statements, tx.Statement.SQL.String())
	}))
	var migrationIndex = -1
	for i, migration := range Migrations {
		if migration.ID == "20270211000000" {
			migrationIndex = i
		}
	}
	require.Greater(t, migrationIndex, 0, "scope-version migration must be registered")
	migration := Migrations[migrationIndex]
	for range 2 {
		statements = nil
		require.NoError(t, migration.Migrate(db))
		require.Len(t, statements, 17)
		require.Contains(t, statements[0], "tenant_id varchar(128) PRIMARY KEY")
		require.Contains(t, statements[1], "SECURITY INVOKER")
		for _, table := range []string{
			"entity_relationships", "entity_relationship_types", "entity_group_memberships",
			"entity_groups", "entity_group_facet_refs",
		} {
			for _, trigger := range []struct{ name, op, rows string }{
				{"insert", "INSERT", "NEW TABLE AS new_scope_rows"},
				{"update", "UPDATE", "OLD TABLE AS old_scope_rows NEW TABLE AS new_scope_rows"},
				{"delete", "DELETE", "OLD TABLE AS old_scope_rows"},
			} {
				require.Contains(t, statements, "CREATE OR REPLACE TRIGGER event_scope_"+trigger.name+
					" AFTER "+trigger.op+` ON "device-management".`+table+"\nREFERENCING "+trigger.rows+
					` FOR EACH STATEMENT EXECUTE FUNCTION "device-management".bump_event_scope_version();`)
			}
		}
	}
}
