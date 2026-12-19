// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
	"github.com/devicechain-io/dc-user-management/config"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
)

// The whole provider startup against PostgreSQL: the marker is read from the server, a
// database without the right one is left untouched, and a marked one is migrated, survives
// a restart and serves a complete sign-in.
func TestProviderRuntimePostgres(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	host, port := "127.0.0.1", 5432
	if h := os.Getenv("DC_IT_PGHOST"); h != "" {
		host = h
	}
	if raw := os.Getenv("DC_IT_PGPORT"); raw != "" {
		n, err := strconv.Atoi(raw)
		require.NoError(t, err)
		port = n
	}
	database := fmt.Sprintf("provider%d", time.Now().UnixNano())
	require.NoError(t, rdbtest.EnsureDatabase(ctx, host, port, "postgres", "postgres", database, ""))
	coordinates := mscfg.DatastoreConfiguration{Type: "postgres", Configuration: map[string]any{
		"hostname": host, "port": port, "username": "postgres", "password": "postgres", "sslMode": "disable",
	}}
	guest := rdb.NewGuest(&core.Microservice{InstanceId: database, FunctionalArea: "user-management"},
		"provider-test", coordinates, mscfg.MicroserviceDatastoreConfiguration{})
	require.NoError(t, guest.Initialize(ctx))
	require.NoError(t, guest.Connect(ctx))
	defer guest.Close()

	realm := func() *providerRuntime {
		p, _, _ := newProviderRealm(t, ctx)
		p.ms.InstanceId = database
		p.ms.InstanceConfiguration.Persistence.Rdb = coordinates
		return p
	}
	sys := guest.DB(core.WithSystemContext(ctx))
	// A database may start with tables of its own, from an extension in the server's template.
	countTables := func() (tables int64) {
		require.NoError(t, sys.Raw(`SELECT count(*) FROM pg_catalog.pg_class c
			JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname NOT IN ('pg_catalog', 'information_schema', 'pg_toast')`).Row().Scan(&tables))
		return tables
	}
	before := countTables()
	for _, marker := range []string{"", "devicechain-provider-identity:v1:https://other.example"} {
		require.NoError(t, sys.Exec(fmt.Sprintf("COMMENT ON DATABASE %s IS '%s'", database, marker)).Error)
		require.ErrorContains(t, realm().initialize(ctx), "not marked for this provider identity realm")
		require.Equal(t, before, countTables(), "a refused database was changed")
	}
	require.NoError(t, sys.Exec(fmt.Sprintf("COMMENT ON DATABASE %s IS 'devicechain-provider-identity:v1:https://login.example'", database)).Error)

	// Two replicas open the empty database together. They share the broker and the root key,
	// and must agree on one schema and one signing key.
	first, peer := realm(), &providerRuntime{}
	*peer = *first
	peer.ms = &core.Microservice{
		InstanceId: database, FunctionalArea: first.ms.FunctionalArea, Deployed: true,
		InstanceConfiguration: first.ms.InstanceConfiguration, Readiness: core.NewReadinessGate(),
	}
	peer.ms.UseMetricsRegistry(prometheus.NewRegistry())
	started := make(chan error, 2)
	for _, p := range []*providerRuntime{first, peer} {
		go func() { started <- p.initialize(ctx) }()
	}
	require.NoError(t, errors.Join(<-started, <-started))
	keys, err := first.manager.JWKS(ctx)
	require.NoError(t, err)
	peerKeys, err := peer.manager.JWKS(ctx)
	require.NoError(t, err)
	require.JSONEq(t, string(keys), string(peerKeys))
	parsed, err := auth.ParseJWKS(keys)
	require.NoError(t, err)
	require.Len(t, parsed.Keys, 1)
	store := iam.NewStore(first.components[0].(*rdb.RdbManager))

	// Each realm above has its own root key. Another one cannot open this database's
	// signing key, and the restart uses the one that sealed it.
	require.ErrorContains(t, realm().initialize(ctx), "root key does not open")
	again := realm()
	again.ms.InstanceConfiguration.Infrastructure.Secrets = first.ms.InstanceConfiguration.Infrastructure.Secrets
	seedProviderClient(t, ctx, store)
	again.login = &config.ProviderLogin{ClientID: providerClientID, Callback: providerCallback}
	require.NoError(t, again.initialize(ctx))
	requireProviderSignIn(t, ctx, again, store)
}
