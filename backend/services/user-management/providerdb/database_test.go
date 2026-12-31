// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package providerdb

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/devicechain-io/dc-user-management/schema"
	"github.com/stretchr/testify/require"
)

func TestRuntimeIsNeverAnOwner(t *testing.T) {
	ms := &core.Microservice{InstanceId: "realm", FunctionalArea: Area}
	cfg := config.DatastoreConfiguration{Configuration: map[string]any{"username": "realm"}}
	_, err := Serving(ms, cfg)
	require.Error(t, err)
	cfg.Configuration["username"] = rdb.AreaRoleName("realm", Area)
	db, err := Serving(ms, cfg)
	require.NoError(t, err)
	require.Equal(t, rdb.ModeVerifyOnly, db.Mode)
	require.NoError(t, rdb.ValidateManifest(Area, db.RuntimeGrants))
	for _, g := range db.RuntimeGrants {
		switch g.Table {
		case "iam_oauth_clients", "provider_actions", "provider_realms", "iam_roles":
			require.Equal(t, []rdb.Priv{rdb.PrivSelect}, g.Privs)
			require.Empty(t, g.Columns)
		case "iam_identities":
			require.NotContains(t, g.Privs, rdb.PrivInsert)
			require.NotContains(t, g.Privs, rdb.PrivUpdate)
		}
	}
}

func TestProviderTablesAreDedicated(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	for _, migration := range schema.Migrations {
		require.NoError(t, migration.Migrate(db), migration.ID)
	}
	tables := []string{"provider_realms", "provider_enrollments", "provider_actions"}
	for _, name := range tables {
		require.False(t, db.Migrator().HasTable(name), name)
	}
	ms := &core.Microservice{InstanceId: "realm", FunctionalArea: Area}
	runtime, err := Serving(ms, config.DatastoreConfiguration{Configuration: map[string]any{"username": rdb.AreaRoleName("realm", Area)}})
	require.NoError(t, err)
	require.Len(t, runtime.Migrations, len(schema.Migrations)+1)
	extra := runtime.Migrations[len(schema.Migrations)]
	require.NoError(t, extra.Migrate(db))
	require.NoError(t, extra.Migrate(db))
	for _, name := range tables {
		require.True(t, db.Migrator().HasTable(name), name)
	}
}

// A database login that can make a table's owner run code is refused, and the console's login may
// write identities, which much of the schema hangs off. So no table whose rows go or change with
// another table's has a trigger.
// The full check needs PostgreSQL: TestProviderPublicationPostgres in dcctl.
func TestNoTriggerSitsBehindAReferentialAction(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	for _, migration := range Migrations {
		require.NoError(t, migration.Migrate(db), migration.ID)
	}
	var triggers []string
	require.NoError(t, db.Raw(`SELECT name || ' on ' || tbl_name FROM sqlite_master WHERE type = 'trigger' AND EXISTS
		(SELECT 1 FROM pragma_foreign_key_list(tbl_name) WHERE on_delete NOT IN ('NO ACTION', 'RESTRICT') OR on_update NOT IN ('NO ACTION', 'RESTRICT'))`).Scan(&triggers).Error)
	require.Empty(t, triggers)
}
