// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package affinitytest provisions an affinity instance on a real PostgreSQL server for tests:
// the three logins an affinity instance has and the bootstrap job's run. It is imported only by
// integration tests.
//
// The logins are what an affinity instance is provisioned with:
//
//   - the LEGACY login, named after the instance and owning its database, as dcctl provisions
//     every instance — the login v1.12 and `off` pods sign in as;
//   - the schema OWNER (affinity.OwnerRoleName), with CONNECT and CREATE on the database, which
//     only the bootstrap job holds;
//   - the RUNTIME login (affinity.RuntimeRoleName), with CONNECT and nothing else until the job
//     grants it affinity.RuntimeGrants.
//
// Roles are cluster-wide and the server is shared with every other integration package, so each
// fixture's names are unique and dropped at cleanup.
package affinitytest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-state/affinity"
	"github.com/devicechain-io/dc-device-state/model"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Test-only passwords for the fixture's throwaway logins.
const (
	LegacyPassword  = "dsaff-legacy-pw"
	OwnerPassword   = "dsaff-owner-pw"
	RuntimePassword = "dsaff-runtime-pw"
)

// Fixture is one affinity instance's database and logins.
type Fixture struct {
	T        *testing.T
	Host     string
	Port     int
	Instance string
	Legacy   string
	Owner    string
	Runtime  string
}

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// New creates the instance database and its three logins. Nothing is migrated.
func New(t *testing.T) *Fixture {
	t.Helper()
	port, err := strconv.Atoi(env("DC_IT_PGPORT", "5432"))
	require.NoError(t, err, "DC_IT_PGPORT must be numeric")
	b := make([]byte, 4)
	_, err = rand.Read(b)
	require.NoError(t, err)
	instance := "it-dsaff-" + hex.EncodeToString(b)
	f := &Fixture{T: t, Host: env("DC_IT_PGHOST", "localhost"), Port: port, Instance: instance, Legacy: instance,
		Owner: affinity.OwnerRoleName(instance), Runtime: affinity.RuntimeRoleName(instance)}
	qi, qo, qr := rdb.QuoteIdentifier(f.Legacy), rdb.QuoteIdentifier(f.Owner), rdb.QuoteIdentifier(f.Runtime)
	f.Exec(f.Super("postgres"),
		fmt.Sprintf(`CREATE ROLE %s LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOINHERIT NOREPLICATION PASSWORD '%s'`, qi, LegacyPassword),
		fmt.Sprintf(`CREATE DATABASE %s OWNER %s`, qi, qi),
		fmt.Sprintf(`REVOKE CONNECT, TEMPORARY ON DATABASE %s FROM PUBLIC`, qi),
		fmt.Sprintf(`CREATE ROLE %s LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOINHERIT NOREPLICATION NOBYPASSRLS PASSWORD '%s'`, qo, OwnerPassword),
		fmt.Sprintf(`GRANT CONNECT, CREATE ON DATABASE %s TO %s`, qi, qo),
		fmt.Sprintf(`CREATE ROLE %s LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOINHERIT NOREPLICATION NOBYPASSRLS PASSWORD '%s'`, qr, RuntimePassword),
		fmt.Sprintf(`GRANT CONNECT ON DATABASE %s TO %s`, qi, qr),
	)
	t.Cleanup(func() {
		admin := f.Super("postgres")
		_ = admin.Exec(fmt.Sprintf(`DROP DATABASE IF EXISTS %s WITH (FORCE)`, qi)).Error
		for _, r := range []string{qr, qo, qi} {
			_ = admin.Exec(`DROP ROLE IF EXISTS ` + r).Error
		}
	})
	return f
}

// Open connects as user to database, with search_path set when given.
func (f *Fixture) Open(user, password, database, searchPath string) *gorm.DB {
	f.T.Helper()
	dsn := fmt.Sprintf("host=%s port=%d user='%s' password='%s' dbname='%s' sslmode=disable connect_timeout=10",
		f.Host, f.Port, user, password, database)
	if searchPath != "" {
		dsn += " search_path=" + searchPath
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Discard})
	require.NoError(f.T, err)
	sqldb, err := db.DB()
	require.NoError(f.T, err)
	sqldb.SetMaxOpenConns(4)
	f.T.Cleanup(func() { _ = sqldb.Close() })
	return db
}

// Super connects as the server's superuser to database.
func (f *Fixture) Super(database string) *gorm.DB {
	return f.Open(env("DC_IT_PGUSER", "postgres"), env("DC_IT_PGPASSWORD", "postgres"), database, "")
}

// AsLegacy, AsOwner and AsRuntime connect to the instance database as each login.
func (f *Fixture) AsLegacy() *gorm.DB {
	return f.Open(f.Legacy, LegacyPassword, f.Instance, rdb.QuoteIdentifier(affinity.Schema))
}

func (f *Fixture) AsOwner() *gorm.DB {
	return f.Open(f.Owner, OwnerPassword, f.Instance, rdb.QuoteIdentifier(affinity.Schema))
}

func (f *Fixture) AsRuntime() *gorm.DB {
	return f.Open(f.Runtime, RuntimePassword, f.Instance, rdb.QuoteIdentifier(affinity.Schema))
}

// Exec runs each statement, failing the test on the first error.
func (f *Fixture) Exec(db *gorm.DB, stmts ...string) {
	f.T.Helper()
	for _, s := range stmts {
		require.NoError(f.T, db.Exec(s).Error, s)
	}
}

// Datastore is the instance document's relational store, signed in as user.
func (f *Fixture) Datastore(user, password string) config.DatastoreConfiguration {
	return config.DatastoreConfiguration{Type: "postgres", Configuration: map[string]interface{}{
		"hostname": f.Host, "port": f.Port, "username": user, "password": password, "sslMode": "disable",
	}}
}

// Manager is device-state's relational manager signed in as user, in mode.
func (f *Fixture) Manager(user, password string, mode rdb.Mode) *rdb.RdbManager {
	return &rdb.RdbManager{
		Microservice:   &core.Microservice{InstanceId: f.Instance, FunctionalArea: affinity.Schema},
		Migrations:     model.Migrations,
		InstanceConfig: f.Datastore(user, password),
		Mode:           mode,
		RuntimeGrants:  affinity.RuntimeGrants,
		ChainWait:      3 * time.Second,
	}
}

// Marker is the marker the fixture's bootstrap writes.
func (f *Fixture) Marker() affinity.Marker {
	return affinity.Marker{Instance: f.Instance, Topology: json.RawMessage(`{"sources":["resolved-events"]}`),
		SourcePositions: json.RawMessage(`{"resolved-events":0}`)}
}

// Migrate runs only the job's chain and grants, as the owner: an instance with no marker.
func (f *Fixture) Migrate(ctx context.Context) error {
	return f.Manager(f.Owner, OwnerPassword, rdb.ModeOwner).RunMigrate(ctx)
}

// OpenOwner is the bootstrap job's second connection: an owner-mode manager over the applied chain.
func (f *Fixture) OpenOwner(ctx context.Context) (*gorm.DB, func(), error) {
	m := f.Manager(f.Owner, OwnerPassword, rdb.ModeOwner)
	if err := m.ExecuteInitialize(ctx); err != nil {
		return nil, nil, err
	}
	return m.Database, func() {
		if sqldb, err := m.Database.DB(); err == nil {
			_ = sqldb.Close()
		}
	}, nil
}

// Bootstrap runs the affinity bootstrap job as the owner.
func (f *Fixture) Bootstrap(ctx context.Context) error {
	return affinity.Bootstrap(ctx, f.Migrate, f.OpenOwner, f.Marker(), f.Owner, f.Legacy)
}

// Serve initializes an `on` pod's relational manager: the runtime login, verify-only.
func (f *Fixture) Serve(ctx context.Context) (*rdb.RdbManager, error) {
	m := f.Manager(f.Runtime, RuntimePassword, rdb.ModeVerifyOnly)
	if err := m.ExecuteInitialize(ctx); err != nil {
		return nil, err
	}
	f.T.Cleanup(func() {
		if sqldb, err := m.Database.DB(); err == nil {
			_ = sqldb.Close()
		}
	})
	return m, nil
}
