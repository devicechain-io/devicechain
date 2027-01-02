// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"runtime/pprof"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
	"github.com/devicechain-io/dc-user-management/config"
	"github.com/devicechain-io/dc-user-management/providerdb"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// The whole provider startup against PostgreSQL: the marker is read from the server, a
// database without the right one is left untouched, and a marked one is migrated offline, survives
// a restart and serves a complete sign-in.
func TestProviderRuntimePostgres(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	t.Setenv("DC_AUDIT_STREAM_PREVIEW", "true")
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
		p.login = &config.ProviderLogin{ClientID: providerClientID, Callback: providerCallback}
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
	owner := realm()
	require.ErrorContains(t, owner.initialize(ctx), "runtime login")
	role := rdb.AreaRoleName(database, providerdb.Area)
	quoted := rdb.QuoteIdentifier(role)
	password := rand.Text()
	pool, err := sys.DB()
	require.NoError(t, err)
	_, err = pool.ExecContext(ctx, "CREATE ROLE "+quoted+" LOGIN NOINHERIT PASSWORD '"+password+"'")
	require.NoError(t, err)
	defer func() {
		_, _ = pool.ExecContext(ctx, "DROP OWNED BY "+quoted)
		_, _ = pool.ExecContext(ctx, "DROP ROLE "+quoted)
	}()
	require.NoError(t, sys.Exec("REVOKE ALL ON DATABASE "+database+" FROM PUBLIC").Error)
	require.NoError(t, sys.Exec("GRANT CONNECT ON DATABASE "+database+" TO "+quoted).Error)
	coordinates.Configuration = map[string]any{
		"hostname": host, "port": port, "username": role, "password": password, "sslMode": "disable",
	}
	before := countTables()
	for _, marker := range []string{"", "devicechain-provider-identity:v1:https://other.example"} {
		require.NoError(t, sys.Exec(fmt.Sprintf("COMMENT ON DATABASE %s IS '%s'", database, marker)).Error)
		require.ErrorContains(t, realm().initialize(ctx), "not marked for this provider identity realm")
		require.Equal(t, before, countTables(), "a refused database was changed")
	}
	require.NoError(t, sys.Exec(fmt.Sprintf("COMMENT ON DATABASE %s IS 'devicechain-provider-identity:v1:https://login.example'", database)).Error)

	checks := 0
	loseLease := func(context.Context) error {
		checks++
		if checks == 2 {
			return context.Canceled
		}
		return nil
	}
	require.ErrorIs(t, providerdb.MigrateFenced(ctx, owner.ms, owner.issuer, loseLease), context.Canceled)
	require.Equal(t, 2, checks)
	require.Equal(t, before, countTables(), "identity DDL survived lease loss")
	require.NoError(t, providerdb.MigrateFenced(ctx, owner.ms, owner.issuer, func(context.Context) error { return nil }))
	// The provider includes the instance chain. Recreate a provider
	// missing the policy epoch migration, retaining the provider tail.
	checkEpoch := func(installed bool) {
		t.Helper()
		var marker, version bool
		require.NoError(t, sys.Raw(`SELECT EXISTS (SELECT FROM "user-management".user_management_migrations
			WHERE id='20270410000011'), to_regclass('"user-management".iam_control_policy_epoch_version') IS NOT NULL`).
			Row().Scan(&marker, &version))
		require.Equal(t, installed, marker)
		require.Equal(t, installed, version)
	}
	checkEpoch(true)
	require.NoError(t, sys.Exec(`
		DROP TRIGGER guard_control_policy_epoch ON "user-management".iam_control_admission_policy_revisions;
		DROP TRIGGER mark_control_policy_epoch ON "user-management".iam_control_activation_requests;
		DROP FUNCTION "user-management".guard_control_policy_epoch();
		DROP FUNCTION "user-management".mark_control_policy_epoch();
		DROP TABLE "user-management".iam_control_policy_epoch_version;
		DELETE FROM "user-management".user_management_migrations WHERE id='20270410000011'`).Error)
	checkEpoch(false)
	checks = 0
	require.ErrorIs(t, providerdb.MigrateFenced(ctx, owner.ms, owner.issuer, loseLease), context.Canceled)
	require.Equal(t, 2, checks)
	checkEpoch(false)
	require.NoError(t, providerdb.MigrateFenced(ctx, owner.ms, owner.issuer, func(context.Context) error { return nil }))
	checkEpoch(true)
	first, peer := realm(), &providerRuntime{}
	// The seeding store needs a *sql.DB, so it gets its own pool whose every
	// connection starts in the area's schema.
	seedDB, err := gorm.Open(postgres.Open(fmt.Sprintf(
		"host=%s port=%d user=postgres password=postgres dbname=%s sslmode=disable search_path=user-management",
		host, port, database)), &gorm.Config{})
	require.NoError(t, err)
	seedSQL, err := seedDB.DB()
	require.NoError(t, err)
	defer seedSQL.Close()
	temporary := seedProviderClient(t, ctx, first, &rdb.RdbManager{Database: seedDB})

	// Two runtime replicas verify the same chain and open the same seeded key.
	*peer = *first
	peer.ms = &core.Microservice{
		InstanceId: database, FunctionalArea: first.ms.FunctionalArea, Deployed: true,
		InstanceConfiguration: first.ms.InstanceConfiguration, Readiness: core.NewReadinessGate(),
	}
	peer.ms.UseMetricsRegistry(prometheus.NewRegistry())
	started := make(chan error, 2)
	for name, p := range map[string]*providerRuntime{"first": first, "peer": peer} {
		go func() { started <- initializeNamed(ctx, t, name, p) }()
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
	for _, p := range []*providerRuntime{first, peer} {
		require.Equal(t, rdb.ModeVerifyOnly, p.components[0].(*rdb.RdbManager).Mode)
	}

	// Each realm above has its own root key. Another one cannot open this database's
	// signing key, and the restart uses the one that sealed it.
	require.ErrorContains(t, realm().initialize(ctx), "root key does not open")
	again := realm()
	again.ms.InstanceConfiguration.Infrastructure.Secrets = first.ms.InstanceConfiguration.Infrastructure.Secrets
	require.NoError(t, again.initialize(ctx))
	requireProviderSignIn(t, ctx, again, temporary)
	var dormant bool
	require.NoError(t, sys.Raw(`SELECT to_regclass('"user-management".audit_stream_pending') IS NULL
		AND to_regclass('"user-management".audit_stream_state') IS NULL
		AND NOT EXISTS (SELECT FROM pg_trigger WHERE tgrelid = '"user-management".audit_events'::regclass
			AND tgname = 'audit_stream_capture')`).Row().Scan(&dormant))
	require.True(t, dormant)
}

// initializeNamed runs one replica's initialize and, when it fails or runs past a second, says
// WHICH replica it was, how long it took and the stack it was in (the step), so a stall in a
// startup that two replicas share names itself instead of surfacing as a bare "context deadline
// exceeded". It changes no timeout and retries nothing.
func initializeNamed(ctx context.Context, t *testing.T, name string, p *providerRuntime) error {
	start := time.Now()
	var err error
	pprof.Do(ctx, pprof.Labels("replica", name), func(ctx context.Context) {
		done, exited := make(chan struct{}), make(chan struct{})
		go func() {
			defer close(exited)
			tick := time.NewTicker(time.Second)
			defer tick.Stop()
			for dumps := 0; dumps < 5; dumps++ {
				select {
				case <-done:
					return
				case <-tick.C:
				}
				var buf bytes.Buffer
				_ = pprof.Lookup("goroutine").WriteTo(&buf, 2)
				var mine []string
				for _, g := range strings.Split(buf.String(), "\n\n") {
					if strings.Contains(g, "{replica: "+name+"}") && !strings.Contains(g, "initializeNamed.func1.1") {
						mine = append(mine, g)
					}
				}
				t.Logf("replica %s: initialize still running after %v; its goroutines:\n%s",
					name, time.Since(start).Round(time.Millisecond), strings.Join(mine, "\n\n"))
			}
			<-done
		}()
		err = p.initialize(ctx)
		close(done)
		<-exited
	})
	if err != nil {
		return fmt.Errorf("replica %s: initialize failed after %v: %w", name, time.Since(start).Round(time.Millisecond), err)
	}
	return nil
}
