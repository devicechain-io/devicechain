// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build fleetpg

package main

import (
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/devicechain-io/dc-fleet/provider"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
)

// The installed verifier judges the pool the inventory mode really opens from
// its mounted file: the observer login passes, the console's and the owner's
// are refused before the credential bundle is read.
func TestFleetPGInventoryStartChecksTheServingPool(t *testing.T) {
	runtimeDSN, admin := consoleDatabase(t)
	u, err := url.Parse(runtimeDSN)
	require.NoError(t, err)
	q := u.Query()
	q.Set("search_path", "fleet")
	u.RawQuery = q.Encode()
	var name string
	require.NoError(t, admin.Raw("SELECT current_database()").Row().Scan(&name))
	login := func(user, pass string) string {
		target := *u
		target.User = url.UserPassword(user, pass)
		return target.String()
	}
	role, pass := provider.ObserverRole(name), name+"-observer"
	quoted := rdb.QuoteIdentifier(role)
	require.NoError(t, admin.Exec("CREATE ROLE "+quoted+" LOGIN PASSWORD '"+pass+"'").Error)
	t.Cleanup(func() {
		require.NoError(t, admin.Exec("DROP OWNED BY "+quoted).Error)
		require.NoError(t, admin.Exec("DROP ROLE "+quoted).Error)
	})
	require.NoError(t, admin.Exec("GRANT CONNECT ON DATABASE "+rdb.QuoteIdentifier(name)+" TO "+quoted).Error)
	owner, closeOwner, err := openDatabase(login(name, name+"-owner"))
	require.NoError(t, err)
	defer closeOwner()
	require.NoError(t, provider.ApplyObserverGrants(t.Context(), owner, name))

	file := filepath.Join(t.TempDir(), "dsn")
	t.Setenv("DC_PROVIDER_MODE", "inventory")
	t.Setenv("DC_PROVIDER_DB_DSN_FILE", file)
	t.Setenv("DC_PROVIDER_READER_DIR", t.TempDir())
	start := func(dsn string) error {
		require.NoError(t, os.WriteFile(file, []byte(dsn), 0600))
		return inventoryRevision(t.Context(), os.DirFS(os.Getenv("DC_PROVIDER_READER_DIR")), installedRuntime(), pollInventory)
	}
	const refused = "fleet observer database unverified"
	require.ErrorIs(t, start(login(role, pass)), errBundle, "the observer passes and meets the missing bundle")
	require.EqualError(t, start(login(rdb.AreaRoleName(name, "fleet"), name+"-runtime")), refused)
	require.EqualError(t, start(login(name, name+"-owner")), refused)
}
