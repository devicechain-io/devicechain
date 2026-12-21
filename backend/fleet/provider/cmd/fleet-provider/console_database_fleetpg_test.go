// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build fleetpg

package main

import (
	"net/http"
	"net/url"
	"strconv"
	"testing"

	"github.com/devicechain-io/dc-fleet/internal/pgtest"
	"github.com/devicechain-io/dc-fleet/provider"
	"github.com/devicechain-io/dc-fleet/schema"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// consoleDatabase migrates a Fleet database the way the bootstrap does, as
// its owner login granting the runtime login this release's manifest, and
// returns the runtime login's DSN and a superuser connection.
func consoleDatabase(t *testing.T) (string, *gorm.DB) {
	t.Helper()
	env := pgtest.Open(t)
	owner, runtime := env.Name, rdb.AreaRoleName(env.Name, "fleet")
	ownerPass, runtimePass := owner+"-owner", owner+"-runtime"
	db := env.Gorm
	for _, q := range []string{
		// CI's image puts this extension in template1.
		"DROP EXTENSION IF EXISTS timescaledb CASCADE",
		"CREATE ROLE " + owner + " LOGIN PASSWORD '" + ownerPass + "'",
		"CREATE ROLE " + rdb.QuoteIdentifier(runtime) + " LOGIN PASSWORD '" + runtimePass + "'",
		"ALTER DATABASE " + owner + " OWNER TO " + owner,
		"REVOKE ALL ON DATABASE " + owner + " FROM PUBLIC",
		"GRANT CONNECT ON DATABASE " + owner + " TO " + rdb.QuoteIdentifier(runtime),
	} {
		require.NoError(t, db.Exec(q).Error)
	}
	t.Cleanup(func() {
		for _, role := range []string{rdb.QuoteIdentifier(runtime), owner} {
			require.NoError(t, db.Exec("REASSIGN OWNED BY "+role+" TO CURRENT_USER").Error)
			require.NoError(t, db.Exec("DROP OWNED BY "+role).Error)
			require.NoError(t, db.Exec("DROP ROLE "+role).Error)
		}
	})
	u, err := url.Parse(env.DSN)
	require.NoError(t, err)
	port, err := strconv.Atoi(u.Port())
	require.NoError(t, err)
	ms := &core.Microservice{InstanceId: owner, FunctionalArea: "fleet"}
	cfg := config.DatastoreConfiguration{Type: "postgres", Configuration: map[string]any{
		"hostname": u.Hostname(), "port": port, "username": owner, "password": ownerPass, "sslMode": "disable"}}
	ms.InstanceConfiguration.Persistence.Rdb = cfg
	ms.InstanceConfiguration.ApplyDefaults()
	manager := rdb.NewRdbManager(ms, core.NewNoOpLifecycleCallbacks(), schema.Migrations, cfg, config.MicroserviceDatastoreConfiguration{})
	manager.RuntimeGrants = provider.RuntimeGrants()
	require.NoError(t, manager.RunMigrate(t.Context()))
	u.User = url.UserPassword(runtime, runtimePass)
	return u.String(), db
}

// The console's serving pool is checked before anything is served: a
// database at this release, or at a later one that only added migrations,
// opens; one missing a migration this release needs, or reached as another
// login, is refused, and serve never starts a listener.
func TestFleetPGConsoleStartChecksTheServingPool(t *testing.T) {
	runtimeDSN, admin := consoleDatabase(t)
	t.Setenv("DC_PROVIDER_ORIGIN", "https://console.example")
	opens := func() error {
		db, closeDB, err := openDatabase(runtimeDSN)
		if err == nil {
			require.NotNil(t, db)
			closeDB()
		}
		return err
	}
	const refused = "fleet provider migration chain or runtime privileges unverified"
	require.NoError(t, opens(), "this release")

	table := rdb.QuoteIdentifier("fleet") + "." + rdb.QuoteIdentifier(rdb.MigrationTableName("fleet"))
	require.NoError(t, admin.Exec("INSERT INTO "+table+" (id) VALUES ('zz-later')").Error)
	require.NoError(t, opens(), "a later release that only added migrations")
	require.NoError(t, admin.Exec("DELETE FROM "+table+" WHERE id = 'zz-later'").Error)

	u, err := url.Parse(runtimeDSN)
	require.NoError(t, err)
	pass, _ := u.User.Password()
	other := *u
	other.User = url.UserPassword(u.User.Username()+"x", pass)
	require.NoError(t, admin.Exec("CREATE ROLE "+rdb.QuoteIdentifier(other.User.Username())+" LOGIN PASSWORD '"+pass+"'").Error)
	var database string
	require.NoError(t, admin.Raw("SELECT current_database()").Row().Scan(&database))
	require.NoError(t, admin.Exec("GRANT CONNECT ON DATABASE "+database+" TO "+rdb.QuoteIdentifier(other.User.Username())).Error)
	// Another login is refused. The privilege check reads the session role's
	// own grants, so even a member of the runtime role would be refused there.
	t.Cleanup(func() {
		require.NoError(t, admin.Exec("DROP OWNED BY "+rdb.QuoteIdentifier(other.User.Username())).Error)
		require.NoError(t, admin.Exec("DROP ROLE "+rdb.QuoteIdentifier(other.User.Username())).Error)
	})
	_, _, err = openDatabase(other.String())
	require.EqualError(t, err, refused, "another login")

	middle := schema.Migrations[len(schema.Migrations)/2].ID
	require.NoError(t, admin.Exec("DELETE FROM "+table+" WHERE id = ?", middle).Error)
	require.EqualError(t, opens(), refused)

	t.Setenv("DC_PROVIDER_ISSUER", "https://login.example")
	t.Setenv("DC_PROVIDER_RELEASE", "v2.0.0")
	t.Setenv("DC_PROVIDER_DB_DSN", runtimeDSN)
	t.Setenv("DC_PROVIDER_TLS_CERT", "cert")
	t.Setenv("DC_PROVIDER_TLS_KEY", "key")
	listens := 0
	err = serve(serverRuntime{open: openDatabase, listen: func(*http.Server, string, string) error {
		listens++
		return nil
	}})
	require.EqualError(t, err, refused)
	require.Zero(t, listens)
}
