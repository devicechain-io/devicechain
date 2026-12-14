// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The behaviour runs on a real server in model/event_scope_version_integration_test.go
// (-tags integration). These pin the statements so a change to them is a deliberate one.
func TestEventScopeVersionMigrationStatements(t *testing.T) {
	var found bool
	for _, migration := range Migrations {
		if migration.ID == "20270211000000" {
			found = true
		}
	}
	require.True(t, found, "scope-version migration must be registered")

	require.Contains(t, eventScopeVersionsTable, "tenant_id varchar(128) PRIMARY KEY")
	require.Contains(t, bumpEventScopeVersion, "SECURITY INVOKER")
	require.NotContains(t, bumpEventScopeVersion, "SECURITY DEFINER")
	// A delete never creates a version row (the purge), an insert or update does.
	require.Contains(t, bumpEventScopeVersion, "IF TG_OP = 'DELETE' THEN\n            UPDATE")
	require.Contains(t, bumpEventScopeVersion, "ON CONFLICT (tenant_id) DO UPDATE SET version = EXCLUDED.version")
	require.Contains(t, bumpEventScopeVersion, "set_config('devicechain.event_scope_bumped', bumped, true)")

	require.Equal(t, []string{
		"entity_relationships", "entity_relationship_types", "entity_group_memberships",
		"entity_groups", "entity_group_facet_refs",
	}, eventScopeGraphTables)
	for _, table := range eventScopeGraphTables {
		ddl := eventScopeVersionTrigger(table)
		require.Len(t, ddl, 2)
		require.Equal(t, `DROP TRIGGER IF EXISTS event_scope_version ON "device-management".`+table, ddl[0])
		require.Contains(t, ddl[1], "CREATE CONSTRAINT TRIGGER event_scope_version AFTER INSERT OR UPDATE OR DELETE ON \"device-management\"."+table+"\n")
		require.Contains(t, ddl[1], "DEFERRABLE INITIALLY DEFERRED FOR EACH ROW")
		require.Contains(t, eventScopeVersionSeed, `SELECT tenant_id FROM "device-management".`+table+"\n")
	}
	require.True(t, strings.HasSuffix(eventScopeVersionSeed, "ON CONFLICT (tenant_id) DO NOTHING"))
}
