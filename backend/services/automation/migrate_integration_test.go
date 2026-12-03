// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

// The area's database wiring against a real PostgreSQL server, through the PRODUCTION entry points:
// the migration Job's migrate() and a serving pod's instance-document load, each given the
// documents and the environment the chart gives them.
//
// The fixture provisions what dcctl provisions: the instance's login owning its database, and the
// area's runtime login, `<instance>_automation`, with CONNECT and nothing else. Roles are
// cluster-wide and the server is shared with every other integration package, so names are unique
// per test and dropped at cleanup.
//
//	DC_IT_PGPORT=$PORT go test -tags integration -count=1 -run Integration . -v
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/devicechain-io/dc-automation/schema"
	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const (
	itOwnerPw   = "s2a3-instance-pw"
	itRuntimePw = "s2a3-runtime-pw"
)

type itFixture struct {
	host     string
	port     int
	instance string
	role     string
	docPath  string // the serving pods' runtime document
	jobPath  string // the migration Job's migrate document
	msDir    string
}

func itEnv(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}

func itOpen(t *testing.T, f *itFixture, user, password, database string) *gorm.DB {
	t.Helper()
	dsn := fmt.Sprintf("host=%s port=%d user='%s' password='%s' dbname='%s' sslmode=disable connect_timeout=10",
		f.host, f.port, user, password, database)
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	sqldb, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqldb.Close() })
	return db
}

func newITFixture(t *testing.T) *itFixture {
	t.Helper()
	port, err := strconv.Atoi(itEnv("DC_IT_PGPORT", "5432"))
	require.NoError(t, err)
	b := make([]byte, 4)
	_, err = rand.Read(b)
	require.NoError(t, err)
	instance := "it-s2a3-" + hex.EncodeToString(b)
	f := &itFixture{host: itEnv("DC_IT_PGHOST", "localhost"), port: port, instance: instance,
		role: rdb.AreaRoleName(instance, area)}

	superUser, superPw := itEnv("DC_IT_PGUSER", "postgres"), itEnv("DC_IT_PGPASSWORD", "postgres")
	admin := itOpen(t, f, superUser, superPw, "postgres")
	qi, qr := rdb.QuoteIdentifier(instance), rdb.QuoteIdentifier(f.role)
	for _, s := range []string{
		fmt.Sprintf(`CREATE ROLE %s LOGIN PASSWORD '%s'`, qi, itOwnerPw),
		fmt.Sprintf(`CREATE DATABASE %s OWNER %s`, qi, qi),
		fmt.Sprintf(`REVOKE CONNECT, TEMPORARY ON DATABASE %s FROM PUBLIC`, qi),
		fmt.Sprintf(`CREATE ROLE %s LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOINHERIT NOREPLICATION NOBYPASSRLS PASSWORD '%s'`, qr, itRuntimePw),
		fmt.Sprintf(`GRANT CONNECT ON DATABASE %s TO %s`, qi, qr),
	} {
		require.NoError(t, admin.Exec(s).Error, s)
	}
	t.Cleanup(func() {
		cleanup := itOpen(t, f, superUser, superPw, "postgres")
		_ = cleanup.Exec(fmt.Sprintf(`DROP DATABASE IF EXISTS %s WITH (FORCE)`, qi)).Error
		_ = cleanup.Exec(fmt.Sprintf(`DROP ROLE IF EXISTS %s`, qr)).Error
		_ = cleanup.Exec(fmt.Sprintf(`DROP ROLE IF EXISTS %s`, qi)).Error
	})

	// The instance document, carrying the instance's OWN credential, reduced as dcctl and the chart
	// reduce it: the serving pods mount the runtime document, the Job the migrate document.
	dir := t.TempDir()
	f.docPath = filepath.Join(dir, "instance")
	f.jobPath = filepath.Join(dir, "instance-migrate")
	doc := fmt.Sprintf(`{
  "infrastructure": {
    "nats": {"hostname": "dc-nats", "port": 4222},
    "userManagement": {"hostname": "user-management", "port": 8080}
  },
  "persistence": {"rdb": {"type": "postgres", "configuration": {"hostname": %q, "port": %d,
    "username": %q, "password": %q, "sslMode": "disable"}}}
}`, f.host, f.port, instance, itOwnerPw)
	runtimeDoc, err := mscfg.AreaDocument([]byte(doc), area, mscfg.PurposeRuntime)
	require.NoError(t, err)
	migrateDoc, err := mscfg.AreaDocument([]byte(doc), area, mscfg.PurposeMigrate)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(f.docPath, runtimeDoc, 0o600))
	require.NoError(t, os.WriteFile(f.jobPath, migrateDoc, 0o600))
	f.msDir = filepath.Join(dir, "dct-config")
	require.NoError(t, os.MkdirAll(f.msDir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(f.msDir, area), []byte(`{}`), 0o600))
	return f
}

// unsetEnv removes a variable for the rest of the test (t.Setenv can only set one).
func unsetEnv(t *testing.T, name string) {
	t.Helper()
	prev, had := os.LookupEnv(name)
	require.NoError(t, os.Unsetenv(name))
	t.Cleanup(func() {
		if had {
			_ = os.Setenv(name, prev)
		}
	})
}

// asJob is the migration Job's environment: the area and the instance, and NO runtime login.
func (f *itFixture) asJob(t *testing.T) *core.Microservice {
	t.Helper()
	t.Setenv(core.ENV_MS_FUNCTIONAL_AREA, area)
	t.Setenv(core.ENV_INSTANCE_ID, f.instance)
	unsetEnv(t, mscfg.EnvRdbUser)
	unsetEnv(t, mscfg.EnvRdbPassword)
	return &core.Microservice{InstanceId: f.instance, FunctionalArea: area}
}

// serve is one serving pod's start of its relational store: the document loaded as production
// loads it, with the runtime login in the environment, and the manager built from the production
// rdbSpec (with a short chain wait, the one thing a test cannot spend).
func (f *itFixture) serve(t *testing.T, user, password string) (*rdb.RdbManager, error) {
	t.Helper()
	t.Setenv(core.ENV_MS_FUNCTIONAL_AREA, area)
	t.Setenv(core.ENV_INSTANCE_ID, f.instance)
	t.Setenv(mscfg.EnvRdbUser, user)
	t.Setenv(mscfg.EnvRdbPassword, password)
	ms := &core.Microservice{InstanceId: f.instance, FunctionalArea: area}
	if err := ms.LoadInstanceConfigurationFrom(f.docPath); err != nil {
		return nil, err
	}
	cfg, err := loadConfiguration([]byte(`{}`))
	require.NoError(t, err)
	spec := rdbSpec(ms, cfg)
	m := rdb.NewRdbManager(ms, core.NewNoOpLifecycleCallbacks(), spec.Migrations, spec.Instance, spec.Config)
	m.Mode, m.RuntimeGrants, m.ChainWait = spec.Mode, spec.RuntimeGrants, 2*time.Second
	if err := m.ExecuteInitialize(context.Background()); err != nil {
		return nil, err
	}
	t.Cleanup(func() {
		if sqldb, err := m.Database.DB(); err == nil {
			_ = sqldb.Close()
		}
	})
	return m, nil
}

// 🔴 THE WHOLE ORDER, AS A RELEASE RUNS IT. A serving pod that starts before the Job is refused,
// naming what is missing. The Job, signed in as the instance, migrates and grants exactly the
// manifest and no executable routine. Then the serving pod starts as the area's
// own login, does real row work, and cannot issue DDL. A second Job run changes nothing.
func TestIntegrationTheJobMigratesAndThePodServesAsItsOwnLogin(t *testing.T) {
	f := newITFixture(t)
	ctx := context.Background()

	// Before the Job: refused, and refused for the right reason.
	_, err := f.serve(t, f.role, itRuntimePw)
	require.Error(t, err)
	require.Truef(t, errors.Is(err, rdb.ErrChainNotApplied), "before the Job the pod must wait and give up, naming the chain: %v", err)

	// The Job.
	require.NoError(t, migrate(ctx, f.asJob(t), f.jobPath, f.msDir))

	owner := itOpen(t, f, f.instance, itOwnerPw, f.instance)
	var tables []string
	require.NoError(t, owner.Raw(`SELECT c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = ? AND c.relkind IN ('r', 'p') ORDER BY 1`, area).Scan(&tables).Error)
	ungranted, unknown := schema.ManifestCoverage(tables, schema.RuntimeGrants)
	require.Emptyf(t, ungranted, "tables %v", tables)
	require.Emptyf(t, unknown, "tables %v", tables)
	var routines int64
	require.NoError(t, owner.Raw(`SELECT count(*) FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
		WHERE n.nspname = ? AND (p.prosecdef OR has_function_privilege(?, p.oid, 'EXECUTE'))`, area, f.role).Scan(&routines).Error)
	require.Zero(t, routines, "the runtime login must not inherit EXECUTE or fire a definer routine")

	// After the Job: the pod serves, as the area's own login and not the instance's.
	m, err := f.serve(t, f.role, itRuntimePw)
	require.NoError(t, err)
	var who string
	require.NoError(t, m.Database.Raw(`SELECT current_user`).Scan(&who).Error)
	require.Equal(t, f.role, who)
	var id int64
	require.NoError(t, m.Database.Raw(`INSERT INTO audit_events (occurred_time, category, operation)
		VALUES (now(), 'test', 'create') RETURNING id`).Scan(&id).Error, "the runtime login writes the audit journal")
	require.NotZero(t, id)
	err = m.Database.Exec(`CREATE TABLE automation.planted (id int)`).Error
	require.Error(t, err, "the runtime login must not be able to issue DDL")
	err = m.Database.Exec(`DELETE FROM audit_events`).Error
	require.Error(t, err, "the runtime login must not delete from the journal")

	// A second Job run, as an upgrade that adds nothing would run it, succeeds and changes nothing a
	// serving pod depends on.
	require.NoError(t, migrate(ctx, f.asJob(t), f.jobPath, f.msDir))
	_, err = f.serve(t, f.role, itRuntimePw)
	require.NoError(t, err)
}

// 🔴 THE POD NEVER FALLS BACK TO THE INSTANCE'S LOGIN, even when that login would connect: given
// the instance's own credential as its "area login", the load refuses it by name, before a
// connection is opened. The control is the area's real login, which serves.
func TestIntegrationAServingPodRefusesTheInstancesLogin(t *testing.T) {
	f := newITFixture(t)
	require.NoError(t, migrate(context.Background(), f.asJob(t), f.jobPath, f.msDir))

	_, err := f.serve(t, f.instance, itOwnerPw)
	require.Error(t, err)
	require.Contains(t, err.Error(), f.role)

	_, err = f.serve(t, f.role, "not-its-password")
	require.Error(t, err, "a wrong password must not connect")

	_, err = f.serve(t, f.role, itRuntimePw)
	require.NoError(t, err, "control: the area's own login serves")
}

// The Job refuses an environment that carries the runtime login, before it reads the document, and
// so never migrates as anything but the instance. The control is the same Job without it.
func TestIntegrationTheJobRefusesTheRuntimeLogin(t *testing.T) {
	f := newITFixture(t)
	ms := f.asJob(t)
	t.Setenv(mscfg.EnvRdbUser, f.role)
	t.Setenv(mscfg.EnvRdbPassword, itRuntimePw)
	err := migrate(context.Background(), ms, f.jobPath, f.msDir)
	require.Error(t, err)
	require.Contains(t, err.Error(), mscfg.EnvRdbUser)

	require.NoError(t, migrate(context.Background(), f.asJob(t), f.jobPath, f.msDir))
}

// 🔴 THE JOB REFUSES A LOGIN THAT DOES NOT EXIST, AND SAYS WHAT CREATES IT. An instance upgraded by
// Helm alone, with nothing that provisioned the area's login, reaches the Job with no login to grant
// to; the refusal names the login and `dcctl upgrade`, before the chain runs. The control is the same
// Job once the login exists.
func TestIntegrationTheJobRefusesAMissingLoginNamingWhatCreatesIt(t *testing.T) {
	f := newITFixture(t)
	admin := itOpen(t, f, itEnv("DC_IT_PGUSER", "postgres"), itEnv("DC_IT_PGPASSWORD", "postgres"), "postgres")
	qi, qr := rdb.QuoteIdentifier(f.instance), rdb.QuoteIdentifier(f.role)
	require.NoError(t, admin.Exec(fmt.Sprintf(`REVOKE CONNECT ON DATABASE %s FROM %s`, qi, qr)).Error)
	require.NoError(t, admin.Exec(fmt.Sprintf(`DROP ROLE %s`, qr)).Error)

	err := migrate(context.Background(), f.asJob(t), f.jobPath, f.msDir)
	require.Error(t, err)
	for _, want := range []string{f.role, "does not exist", "dcctl upgrade"} {
		require.Containsf(t, err.Error(), want, "the refusal: %v", err)
	}
	owner := itOpen(t, f, f.instance, itOwnerPw, f.instance)
	// The schema itself is created as the connection opens; the refusal comes before the core
	// tables and the chain, so no migration is recorded.
	var applied int64
	require.NoError(t, owner.Raw(`SELECT count(*) FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = ? AND c.relname = ?`, area, rdb.MigrationTableName(area)).Scan(&applied).Error)
	require.Zero(t, applied, "the Job refused before it ran the chain")

	require.NoError(t, admin.Exec(fmt.Sprintf(`CREATE ROLE %s LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOINHERIT NOREPLICATION NOBYPASSRLS PASSWORD '%s'`, qr, itRuntimePw)).Error)
	require.NoError(t, admin.Exec(fmt.Sprintf(`GRANT CONNECT ON DATABASE %s TO %s`, qi, qr)).Error)
	require.NoError(t, migrate(context.Background(), f.asJob(t), f.jobPath, f.msDir), "control: with the login, the Job runs")
}
