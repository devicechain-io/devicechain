// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

// The verify-only mode, the runtime grants and the startup privilege checks, against a real
// PostgreSQL server and with the runtime role's REAL credentials.
//
// Every test builds its own fixture: an instance login and database named it-<random> and an
// area named fx-area, so both carry a hyphen and every statement is exercised quoted. Roles
// are cluster-wide and the server is shared with every other integration package, so each
// fixture's role names are unique and dropped at cleanup.
//
//	DC_IT_PGPORT=$PORT go test -tags integration -count=1 -run 'Runtime|VerifyOnly|Grants|Verify' ./rdb/ -v
package rdb_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
)

const (
	fxArea        = "fx-area"
	fxInstancePw  = "fx-instance-pw"
	fxRuntimePw   = "fx-runtime-pw"
	fxMigration1  = "20261128000000"
	fxMigration2  = "20261128000001"
	fxSentinelVal = "untouched"
)

// fxWidget is the fixture area's one table: tenant-scoped (the purge sweeps it), with a serial
// key (so its manifest needs sequence USAGE) and a column the runtime role may update alone.
type fxWidget struct {
	ID       uint   `gorm:"primaryKey"`
	TenantId string `gorm:"size:128;not null;index"`
	Name     string
	Secret   string
}

// fxGadget arrives in the second migration, standing in for a table a newer release adds.
type fxGadget struct {
	ID   uint `gorm:"primaryKey"`
	Name string
}

func fxChain(n int) []*gormigrate.Migration {
	all := []*gormigrate.Migration{
		{ID: fxMigration1, Migrate: func(tx *gorm.DB) error { return tx.AutoMigrate(&fxWidget{}) }},
		{ID: fxMigration2, Migrate: func(tx *gorm.DB) error { return tx.AutoMigrate(&fxGadget{}) }},
	}
	return all[:n]
}

// fxManifest is the fixture area's runtime grants: the three every verify-only area needs, and
// the widget table with a column-only UPDATE.
func fxManifest() []rdb.Grant {
	return []rdb.Grant{
		{Table: rdb.MigrationTableName(fxArea), Privs: []rdb.Priv{rdb.PrivSelect}},
		{Table: "audit_events", Privs: []rdb.Priv{rdb.PrivInsert, rdb.PrivSelect}, Sequences: true},
		{Table: rdb.FenceTable, Privs: []rdb.Priv{rdb.PrivSelect}},
		{Table: "fx_widgets", Privs: []rdb.Priv{rdb.PrivSelect, rdb.PrivInsert, rdb.PrivDelete},
			Columns: map[rdb.Priv][]string{rdb.PrivUpdate: {"name"}}, Sequences: true},
	}
}

type grantFixture struct {
	t        *testing.T
	host     string
	port     int
	instance string
	role     string
	// super is a superuser session on the instance database: the harness's hand.
	super *gorm.DB
}

func fxServer(t *testing.T) (string, int) {
	t.Helper()
	port := 5432
	if raw := os.Getenv("DC_IT_PGPORT"); raw != "" {
		p, err := strconv.Atoi(raw)
		require.NoError(t, err)
		port = p
	}
	host := "localhost"
	if h := os.Getenv("DC_IT_PGHOST"); h != "" {
		host = h
	}
	return host, port
}

func fxOpen(t *testing.T, host string, port int, user, password, database string) *gorm.DB {
	t.Helper()
	dsn := fmt.Sprintf("host=%s port=%d user='%s' password='%s' dbname='%s' sslmode=disable connect_timeout=5",
		host, port, user, password, database)
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	sqldb, err := db.DB()
	require.NoError(t, err)
	sqldb.SetMaxOpenConns(2)
	t.Cleanup(func() { _ = sqldb.Close() })
	return db
}

func fxExec(t *testing.T, db *gorm.DB, stmts ...string) {
	t.Helper()
	for _, s := range stmts {
		require.NoError(t, db.Exec(s).Error, s)
	}
}

// newGrantFixture provisions what dcctl provisions: an instance login owning its database,
// CONNECT and TEMPORARY revoked from PUBLIC, and the area's runtime login with CONNECT and
// nothing else. The schema does not exist yet; the migration job creates it.
func newGrantFixture(t *testing.T) *grantFixture {
	t.Helper()
	host, port := fxServer(t)
	b := make([]byte, 4)
	_, err := rand.Read(b)
	require.NoError(t, err)
	instance := "it-" + hex.EncodeToString(b)
	f := &grantFixture{t: t, host: host, port: port, instance: instance, role: rdb.AreaRoleName(instance, fxArea)}

	admin := fxOpen(t, host, port, "postgres", "postgres", "postgres")
	qi, qr := rdb.QuoteIdentifier(instance), rdb.QuoteIdentifier(f.role)
	fxExec(t, admin,
		fmt.Sprintf(`CREATE ROLE %s LOGIN PASSWORD '%s'`, qi, fxInstancePw),
		fmt.Sprintf(`CREATE DATABASE %s OWNER %s`, qi, qi),
		fmt.Sprintf(`REVOKE CONNECT, TEMPORARY ON DATABASE %s FROM PUBLIC`, qi),
		fmt.Sprintf(`CREATE ROLE %s LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOINHERIT NOREPLICATION `+
			`NOBYPASSRLS PASSWORD '%s'`, qr, fxRuntimePw),
		fmt.Sprintf(`GRANT CONNECT ON DATABASE %s TO %s`, qi, qr),
	)
	t.Cleanup(func() {
		cleanup := fxOpen(t, host, port, "postgres", "postgres", "postgres")
		_ = cleanup.Exec(fmt.Sprintf(`DROP DATABASE IF EXISTS %s WITH (FORCE)`, qi)).Error
		_ = cleanup.Exec(fmt.Sprintf(`DROP ROLE IF EXISTS %s`, qr)).Error
		_ = cleanup.Exec(fmt.Sprintf(`DROP ROLE IF EXISTS %s`, qi)).Error
	})
	f.super = fxOpen(t, host, port, "postgres", "postgres", instance)
	return f
}

func (f *grantFixture) manager(user, password string, mode rdb.Mode, chain int, manifest []rdb.Grant) *rdb.RdbManager {
	return &rdb.RdbManager{
		Microservice: &core.Microservice{InstanceId: f.instance, FunctionalArea: fxArea},
		Migrations:   fxChain(chain),
		InstanceConfig: config.DatastoreConfiguration{Type: "postgres", Configuration: map[string]interface{}{
			"hostname": f.host, "port": f.port, "username": user, "password": password, "sslMode": "disable",
		}},
		Mode:          mode,
		RuntimeGrants: manifest,
		ChainWait:     time.Second,
	}
}

// migrate runs the migration job: owner credentials, RunMigrate.
func (f *grantFixture) migrate(chain int, manifest []rdb.Grant) error {
	return f.manager(f.instance, fxInstancePw, rdb.ModeOwner, chain, manifest).RunMigrate(context.Background())
}

// serve starts a serving pod's manager: the runtime role, verify-only.
func (f *grantFixture) serve(chain int, manifest []rdb.Grant) (*rdb.RdbManager, error) {
	m := f.manager(f.role, fxRuntimePw, rdb.ModeVerifyOnly, chain, manifest)
	err := m.ExecuteInitialize(context.Background())
	if err == nil {
		f.t.Cleanup(func() {
			if sqldb, e := m.Database.DB(); e == nil {
				_ = sqldb.Close()
			}
		})
	}
	return m, err
}

// asRole is a plain session as the runtime role, for attempting things directly.
func (f *grantFixture) asRole() *gorm.DB {
	return fxOpen(f.t, f.host, f.port, f.role, fxRuntimePw, f.instance)
}

// asInstance is a plain session as the instance role, the schema's owner.
func (f *grantFixture) asInstance() *gorm.DB {
	return fxOpen(f.t, f.host, f.port, f.instance, fxInstancePw, f.instance)
}

func refusedChecks(t *testing.T, err error) []int {
	t.Helper()
	var r *rdb.PrivilegeRefusals
	require.ErrorAs(t, err, &r, "expected a privilege refusal, got %v", err)
	return r.Checks()
}

func sqlState(err error) string {
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		return pg.Code
	}
	return ""
}

// A database-only restore can lose cluster roles while mounted credentials survive.
func TestVerifyOnlyStartAfterRoleLossNamesLoginAndRemedy(t *testing.T) {
	f := newGrantFixture(t)
	require.NoError(t, f.migrate(1, fxManifest()))
	qr := rdb.QuoteIdentifier(f.role)
	fxExec(t, f.super, `DROP OWNED BY `+qr, `DROP ROLE `+qr)
	m, err := f.serve(1, fxManifest())
	require.Error(t, err)
	assert.Contains(t, err.Error(), fmt.Sprintf("the database login %q was refused (absent, disabled or wrong password)", f.role))
	assert.Contains(t, err.Error(), "`dcctl upgrade` recreates it")
	assert.Contains(t, []string{"28P01", "28000"}, sqlState(err))
	assert.Nil(t, m.Database)
}

// TestTheMigrationJobThenAVerifyOnlyPodServes is the green path every other test plants a
// violation into: the job migrates and grants, the pod starts as the runtime role, finds
// itself exactly as granted, and can do its row work.
func TestTheMigrationJobThenAVerifyOnlyPodServes(t *testing.T) {
	f := newGrantFixture(t)
	require.NoError(t, f.migrate(1, fxManifest()))
	m, err := f.serve(1, fxManifest())
	require.NoError(t, err)
	require.NotNil(t, m.RuntimeGrantReport())
	assert.True(t, m.RuntimeGrantReport().StampMatched)
	assert.Empty(t, m.RuntimeGrantReport().Extras)

	ctx := core.WithSystemContext(context.Background())
	var who struct{ SessionUser, SearchPath string }
	require.NoError(t, m.Database.WithContext(ctx).Raw(
		`SELECT session_user AS session_user, current_setting('search_path') AS search_path`).Scan(&who).Error)
	assert.Equal(t, f.role, who.SessionUser)
	assert.Equal(t, fxArea, who.SearchPath, "verify-only must not keep public on the path")

	// Row work, through the manager's own handle with its callbacks (the audit journal writes
	// and the fence reads happen here, as the runtime role).
	tctx := core.WithTenant(context.Background(), "tenant-a")
	w := &fxWidget{TenantId: "tenant-a", Name: "n", Secret: "s"}
	require.NoError(t, m.DB(tctx).Create(w).Error)
	require.NoError(t, m.DB(tctx).Model(w).Update("name", "renamed").Error)
	err = m.DB(tctx).Model(w).Update("secret", "changed").Error
	assert.Equal(t, "42501", sqlState(err), "UPDATE is granted on name only: %v", err)

	// Storage growth is read from the catalog and works as the runtime role.
	c := rdb.NewStorageGrowthCollector(m.Microservice, m.Database)
	// One series: the bytes. The row estimate is withheld until the table is first analyzed,
	// so a collector that could not read the catalog at all would emit zero.
	assert.Equal(t, 1, testutil.CollectAndCount(c), "the audit journal's bytes, measured as the runtime role")
}

// TestApplyRuntimeGrantsIsExact reads the catalog after the job, in both directions, and shows
// a re-run leaves the ACLs byte-identical and two concurrent jobs both succeed.
func TestApplyRuntimeGrantsIsExact(t *testing.T) {
	f := newGrantFixture(t)
	require.NoError(t, f.migrate(1, fxManifest()))

	acls := func() string {
		var out []string
		require.NoError(t, f.super.Raw(`SELECT format('%s %s', c.relname, coalesce(c.relacl::text, '-'))
			FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = ?
			UNION ALL
			SELECT format('%s.%s %s', c.relname, a.attname, a.attacl::text)
			FROM pg_attribute a JOIN pg_class c ON c.oid = a.attrelid JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = ? AND a.attacl IS NOT NULL
			UNION ALL
			SELECT format('schema %s', coalesce(nspacl::text, '-')) FROM pg_namespace WHERE nspname = ?
			ORDER BY 1`, fxArea, fxArea, fxArea).Scan(&out).Error)
		return strings.Join(out, "\n")
	}

	// Exactly what the manifest says, from the role's own effective view.
	role := f.asRole()
	var privs []string
	require.NoError(t, role.Raw(`SELECT format('%s %s', c.relname, p.priv)
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		CROSS JOIN unnest(ARRAY['SELECT','INSERT','UPDATE','DELETE','TRUNCATE','REFERENCES','TRIGGER']) p(priv)
		WHERE n.nspname = ? AND c.relkind = 'r' AND has_table_privilege(c.oid, p.priv) ORDER BY 1`, fxArea).
		Scan(&privs).Error)
	assert.Equal(t, []string{
		"audit_events INSERT", "audit_events SELECT",
		"fx_area_migrations SELECT",
		"fx_widgets DELETE", "fx_widgets INSERT", "fx_widgets SELECT",
		"purged_tenants SELECT",
	}, privs)
	var colUpdate []string
	require.NoError(t, role.Raw(`SELECT a.attname FROM pg_attribute a JOIN pg_class c ON c.oid = a.attrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = ? AND c.relname = 'fx_widgets' AND a.attnum > 0
		  AND has_column_privilege(c.oid, a.attnum, 'UPDATE') ORDER BY 1`, fxArea).Scan(&colUpdate).Error)
	assert.Equal(t, []string{"name"}, colUpdate)
	var seqs []string
	require.NoError(t, role.Raw(`SELECT format('%s %s', c.relname, p.priv) FROM pg_class c
		JOIN pg_namespace n ON n.oid = c.relnamespace CROSS JOIN unnest(ARRAY['USAGE','SELECT','UPDATE']) p(priv)
		WHERE n.nspname = ? AND c.relkind = 'S' AND has_sequence_privilege(c.oid, p.priv) ORDER BY 1`, fxArea).
		Scan(&seqs).Error)
	assert.Equal(t, []string{"audit_events_id_seq USAGE", "fx_widgets_id_seq USAGE"}, seqs)

	// The owner stays the instance role, everywhere.
	var notOwned int64
	require.NoError(t, f.super.Raw(`SELECT count(*) FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = ? AND pg_get_userbyid(c.relowner) <> ?`, fxArea, f.instance).Scan(&notOwned).Error)
	assert.Zero(t, notOwned)

	before := acls()
	require.NoError(t, f.migrate(1, fxManifest()), "a re-run is a no-op")
	assert.Equal(t, before, acls(), "a re-run must leave every ACL identical")

	// A planted extra is taken away by the next job: the job brings the role to the manifest,
	// it does not merely add to it.
	fxExec(t, f.super, `GRANT UPDATE, TRUNCATE ON "fx-area".fx_widgets TO PUBLIC`,
		fmt.Sprintf(`GRANT SELECT ("secret") ON "fx-area".fx_widgets TO %s`, rdb.QuoteIdentifier(f.role)))
	require.NoError(t, f.migrate(1, fxManifest()))
	assert.Equal(t, before, acls(), "the job must revoke what the manifest does not list")

	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range errs {
		wg.Add(1)
		go func(i int) { defer wg.Done(); errs[i] = f.migrate(1, fxManifest()) }(i)
	}
	wg.Wait()
	require.NoError(t, errs[0], "concurrent job 1")
	require.NoError(t, errs[1], "concurrent job 2")
	assert.Equal(t, before, acls())
}

func TestTheMigrationJobRefusesAMissingRole(t *testing.T) {
	f := newGrantFixture(t)
	admin := fxOpen(t, f.host, f.port, "postgres", "postgres", "postgres")
	fxExec(t, admin, fmt.Sprintf(`DROP OWNED BY %s`, rdb.QuoteIdentifier(f.role)))
	fxExec(t, f.super, fmt.Sprintf(`DROP OWNED BY %s`, rdb.QuoteIdentifier(f.role)))
	fxExec(t, admin, fmt.Sprintf(`DROP ROLE %s`, rdb.QuoteIdentifier(f.role)))
	err := f.migrate(1, fxManifest())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "does not exist")
	assert.Contains(t, err.Error(), fmt.Sprintf(`CREATE ROLE "%s"`, f.role), "the refusal prints the statements")
	assert.NotContains(t, err.Error(), fxRuntimePw)
}

func TestTheMigrationJobRefusesAManifestNamingAMissingTable(t *testing.T) {
	f := newGrantFixture(t)
	bad := append(fxManifest(), rdb.Grant{Table: "fx_gadgets", Privs: []rdb.Priv{rdb.PrivSelect}})
	err := f.migrate(1, bad)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `"fx_gadgets"`)
}

// TestVerifyRefuses plants one violation per check into a fixture that verified clean first,
// so a verifier that refused everything would fail the control half of each case.
func TestVerifyRefuses(t *testing.T) {
	qr := func(f *grantFixture) string { return rdb.QuoteIdentifier(f.role) }
	type verifyCase struct {
		name  string
		plant func(t *testing.T, f *grantFixture)
		want  int // the check that must be named, and named first
	}
	cases := []verifyCase{
		{"superuser", func(t *testing.T, f *grantFixture) {
			fxExec(t, f.super, fmt.Sprintf(`ALTER ROLE %s SUPERUSER`, qr(f)))
		}, 1},
		{"createrole", func(t *testing.T, f *grantFixture) {
			fxExec(t, f.super, fmt.Sprintf(`ALTER ROLE %s CREATEROLE`, qr(f)))
		}, 1},
		{"bypassrls", func(t *testing.T, f *grantFixture) {
			fxExec(t, f.super, fmt.Sprintf(`ALTER ROLE %s BYPASSRLS`, qr(f)))
		}, 1},
		{"member of the instance role without inherit", func(t *testing.T, f *grantFixture) {
			fxExec(t, f.super, fmt.Sprintf(`GRANT %s TO %s WITH INHERIT FALSE`, rdb.QuoteIdentifier(f.instance), qr(f)))
		}, 2},
		{"create on the database", func(t *testing.T, f *grantFixture) {
			fxExec(t, f.super, fmt.Sprintf(`GRANT CREATE ON DATABASE %s TO %s`, rdb.QuoteIdentifier(f.instance), qr(f)))
		}, 3},
		{"temporary through public", func(t *testing.T, f *grantFixture) {
			fxExec(t, f.super, fmt.Sprintf(`GRANT TEMPORARY ON DATABASE %s TO PUBLIC`, rdb.QuoteIdentifier(f.instance)))
		}, 3},
		{"owns a table", func(t *testing.T, f *grantFixture) {
			fxExec(t, f.super, `CREATE TABLE public.fx_owned (a int)`,
				fmt.Sprintf(`ALTER TABLE public.fx_owned OWNER TO %s`, qr(f)))
		}, 4},
		{"public create on public", func(t *testing.T, f *grantFixture) {
			fxExec(t, f.super, `GRANT CREATE ON SCHEMA public TO PUBLIC`)
		}, 5},
		{"create on its own schema", func(t *testing.T, f *grantFixture) {
			fxExec(t, f.super, fmt.Sprintf(`GRANT CREATE ON SCHEMA "fx-area" TO %s`, qr(f)))
		}, 5},
		{"usage on another area's schema", func(t *testing.T, f *grantFixture) {
			fxExec(t, f.super, `CREATE SCHEMA "other-area"`, `CREATE TABLE "other-area".purged_tenants (token text)`,
				fmt.Sprintf(`GRANT USAGE ON SCHEMA "other-area" TO %s`, qr(f)))
		}, 6},
		{"insert on a table outside its schema", func(t *testing.T, f *grantFixture) {
			fxExec(t, f.super, `CREATE TABLE public.fx_outside (a int)`,
				fmt.Sprintf(`GRANT INSERT ON public.fx_outside TO %s`, qr(f)))
		}, 7},
		{"column update outside its schema", func(t *testing.T, f *grantFixture) {
			fxExec(t, f.super, `CREATE TABLE public.fx_outside (a int)`,
				fmt.Sprintf(`GRANT UPDATE (a) ON public.fx_outside TO %s`, qr(f)))
		}, 7},
		{"trigger on its own table", func(t *testing.T, f *grantFixture) {
			fxExec(t, f.super, fmt.Sprintf(`GRANT TRIGGER ON "fx-area".fx_widgets TO %s`, qr(f)))
		}, 8},
		{"truncate through public", func(t *testing.T, f *grantFixture) {
			fxExec(t, f.super, `GRANT TRUNCATE ON "fx-area".purged_tenants TO PUBLIC`)
		}, 8},
		{"an extra update", func(t *testing.T, f *grantFixture) {
			fxExec(t, f.super, fmt.Sprintf(`GRANT UPDATE ON "fx-area".purged_tenants TO %s`, qr(f)))
		}, 8},
		{"an extra column update", func(t *testing.T, f *grantFixture) {
			fxExec(t, f.super, fmt.Sprintf(`GRANT UPDATE (secret) ON "fx-area".fx_widgets TO %s`, qr(f)))
		}, 8},
		{"a column references", func(t *testing.T, f *grantFixture) {
			fxExec(t, f.super, fmt.Sprintf(`GRANT REFERENCES (name) ON "fx-area".fx_widgets TO %s`, qr(f)))
		}, 8},
		{"update on a sequence", func(t *testing.T, f *grantFixture) {
			fxExec(t, f.super, fmt.Sprintf(`GRANT UPDATE ON SEQUENCE "fx-area".fx_widgets_id_seq TO %s`, qr(f)))
		}, 8},
		{"a missing grant", func(t *testing.T, f *grantFixture) {
			fxExec(t, f.super, fmt.Sprintf(`REVOKE DELETE ON "fx-area".fx_widgets FROM %s`, qr(f)))
		}, 8},
	}
	// PostgreSQL 17's MAINTAIN, on the servers that have it (the migration-diff legs run this
	// package on both supported majors).
	var version int
	host, port := fxServer(t)
	require.NoError(t, fxOpen(t, host, port, "postgres", "postgres", "postgres").
		Raw(`SELECT current_setting('server_version_num')::int`).Scan(&version).Error)
	if version >= 170000 {
		cases = append(cases,
			verifyCase{"maintain on its own table", func(t *testing.T, f *grantFixture) {
				fxExec(t, f.super, fmt.Sprintf(`GRANT MAINTAIN ON "fx-area".fx_widgets TO %s`, qr(f)))
			}, 8},
			verifyCase{"maintain outside its schema", func(t *testing.T, f *grantFixture) {
				fxExec(t, f.super, `CREATE TABLE public.fx_outside (a int)`,
					fmt.Sprintf(`GRANT MAINTAIN ON public.fx_outside TO %s`, qr(f)))
			}, 7})
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newGrantFixture(t)
			require.NoError(t, f.migrate(1, fxManifest()))
			_, err := f.serve(1, fxManifest())
			require.NoError(t, err, "control: the fixture verifies clean before the plant")

			tc.plant(t, f)
			_, err = f.serve(1, fxManifest())
			require.Error(t, err)
			checks := refusedChecks(t, err)
			require.NotEmpty(t, checks)
			assert.Equal(t, tc.want, checks[0], "the first check named; all: %v; %v", checks, err)
			assert.Contains(t, err.Error(), "CREATE ROLE", "a refusal prints the provisioning statements")
			assert.NotContains(t, err.Error(), fxRuntimePw, "a refusal never prints a password")

			// VerifyRuntimePrivileges answers the same on a plain session as the role.
			_, err = rdb.VerifyRuntimePrivileges(context.Background(), f.asRole(), fxArea, fxManifest())
			require.Error(t, err)
			assert.Equal(t, tc.want, refusedChecks(t, err)[0])
		})
	}
}

// TestOlderManifestStartsAgainstNewerGrants is ruling D-a's first half: a pod of the previous
// release starts after the next release's job added a table and its grants.
func TestOlderManifestStartsAgainstNewerGrants(t *testing.T) {
	f := newGrantFixture(t)
	newer := append(fxManifest(), rdb.Grant{Table: "fx_gadgets", Privs: []rdb.Priv{rdb.PrivSelect, rdb.PrivUpdate}, Sequences: true})
	require.NoError(t, f.migrate(2, newer))

	m, err := f.serve(1, fxManifest())
	require.NoError(t, err, "the older pod must start: everything it lists is held, the extras are row-level")
	rep := m.RuntimeGrantReport()
	assert.False(t, rep.StampMatched)
	assert.ElementsMatch(t, []string{"table fx_gadgets SELECT", "table fx_gadgets UPDATE",
		"sequence fx_gadgets_id_seq USAGE"}, rep.Extras)

	// The newer pod, whose manifest the job used, is held to exact equality.
	_, err = f.serve(2, newer)
	require.NoError(t, err)

	// Missing is refused whatever the stamp: the newer job revoked something the older pod lists.
	fxExec(t, f.super, fmt.Sprintf(`REVOKE DELETE ON "fx-area".fx_widgets FROM %s`, rdb.QuoteIdentifier(f.role)))
	_, err = f.serve(1, fxManifest())
	require.Error(t, err)
	assert.Equal(t, []int{8}, refusedChecks(t, err))
}

// TestAnOrdinarySchemaCommentDoesNotRelaxCheck8 is the other half of the foreign-stamp rule: only a
// well-formed stamp of ANOTHER manifest enables the rolling-upgrade tolerance. An operator's own
// comment, or a mangled stamp, with a stray row privilege planted, is still refused.
func TestAnOrdinarySchemaCommentDoesNotRelaxCheck8(t *testing.T) {
	for name, comment := range map[string]string{
		"ordinary":  "billing area, owned by the platform team",
		"malformed": "devicechain runtime grants digest=nothex",
		"truncated": "devicechain runtime grants digest=abcd",
	} {
		t.Run(name, func(t *testing.T) {
			f := newGrantFixture(t)
			require.NoError(t, f.migrate(2, fxManifest()))
			_, err := f.serve(2, fxManifest())
			require.NoError(t, err, "control: verifies clean before the plant")

			fxExec(t, f.super,
				fmt.Sprintf(`COMMENT ON SCHEMA "fx-area" IS '%s'`, comment),
				fmt.Sprintf(`GRANT DELETE ON "fx-area".fx_gadgets TO %s`, rdb.QuoteIdentifier(f.role)))
			_, err = f.serve(2, fxManifest())
			require.Error(t, err, "a stray grant under a comment that is not a job's stamp must refuse")
			assert.Equal(t, []int{8}, refusedChecks(t, err))
			assert.Contains(t, err.Error(), "table fx_gadgets DELETE")
		})
	}
}

// TestAnOlderColumnManifestStartsAgainstANewerTableGrant: a newer job widened UPDATE(name) to the
// whole table; the older pod's column requirement is met by it and the pod must still start.
func TestAnOlderColumnManifestStartsAgainstANewerTableGrant(t *testing.T) {
	f := newGrantFixture(t)
	newer := fxManifest()
	for i := range newer {
		if newer[i].Table == "fx_widgets" {
			newer[i].Columns = nil
			newer[i].Privs = append(append([]rdb.Priv{}, newer[i].Privs...), rdb.PrivUpdate)
		}
	}
	require.NoError(t, f.migrate(2, newer))
	m, err := f.serve(1, fxManifest())
	require.NoError(t, err, "the older pod's UPDATE(name) is covered by the table-level UPDATE")
	assert.False(t, m.RuntimeGrantReport().StampMatched)
}

// TestRunMigrateWithAPoolOfOneDoesNotHang: the lock pins one connection and the chain needs
// another, so a serving setting of 1 must not size the job's pool.
func TestRunMigrateWithAPoolOfOneDoesNotHang(t *testing.T) {
	f := newGrantFixture(t)
	m := f.manager(f.instance, fxInstancePw, rdb.ModeOwner, 1, fxManifest())
	m.MicroserviceConfig.MaxOpenConnections = 1
	m.MicroserviceConfig.MaxIdleConnections = 1
	result := make(chan error, 1)
	go func() { result <- m.RunMigrate(context.Background()) }()
	select {
	case err := <-result:
		require.NoError(t, err)
	case <-time.After(30 * time.Second):
		t.Fatal("the migration job hung with MaxOpenConnections=1")
	}
}

// TestForeignStampStillRefusesTrigger is D-a's second half: the lenient branch accepts row
// privileges only.
func TestForeignStampStillRefusesTrigger(t *testing.T) {
	f := newGrantFixture(t)
	newer := append(fxManifest(), rdb.Grant{Table: "fx_gadgets", Privs: []rdb.Priv{rdb.PrivSelect}})
	require.NoError(t, f.migrate(2, newer))
	_, err := f.serve(1, fxManifest())
	require.NoError(t, err, "control: the older pod starts before the plant")

	fxExec(t, f.super, fmt.Sprintf(`GRANT TRIGGER ON "fx-area".fx_gadgets TO %s`, rdb.QuoteIdentifier(f.role)))
	_, err = f.serve(1, fxManifest())
	require.Error(t, err)
	assert.Equal(t, []int{8}, refusedChecks(t, err))
	assert.Contains(t, err.Error(), "table fx_gadgets TRIGGER")
}

// TestRuntimeRoleCannotTouchAnotherSchema is property 3, with the role's real credentials.
func TestRuntimeRoleCannotTouchAnotherSchema(t *testing.T) {
	f := newGrantFixture(t)
	require.NoError(t, f.migrate(1, fxManifest()))
	inst := f.asInstance()
	fxExec(t, inst, `CREATE SCHEMA "device-management"`,
		`CREATE TABLE "device-management".entity_attributes (tenant_id text, name text, value text)`,
		`CREATE TABLE "device-management".purged_tenants (token text)`,
		`INSERT INTO "device-management".entity_attributes VALUES ('tenant-b', 'k', 'v')`)

	probe := func(db *gorm.DB) (selErr, updErr error) {
		var n int64
		selErr = db.Raw(`SELECT count(*) FROM "device-management".entity_attributes`).Scan(&n).Error
		updErr = db.Exec(`UPDATE "device-management".entity_attributes SET value = 'x'`).Error
		return
	}
	selErr, updErr := probe(f.asRole())
	assert.Equal(t, "42501", sqlState(selErr), "SELECT: %v", selErr)
	assert.Equal(t, "42501", sqlState(updErr), "UPDATE: %v", updErr)
	var usage bool
	require.NoError(t, f.super.Raw(`SELECT has_schema_privilege(?, 'device-management', 'USAGE')`, f.role).Scan(&usage).Error)
	assert.False(t, usage)
	_, err := f.serve(1, fxManifest())
	require.NoError(t, err)

	// Control: plant USAGE and the table grants. The same probe now succeeds — it was not
	// failing for some other reason — and the pod refuses on check 6 (and 7).
	fxExec(t, inst, fmt.Sprintf(`GRANT USAGE ON SCHEMA "device-management" TO %s`, rdb.QuoteIdentifier(f.role)),
		fmt.Sprintf(`GRANT SELECT, UPDATE ON "device-management".entity_attributes TO %s`, rdb.QuoteIdentifier(f.role)))
	selErr, updErr = probe(f.asRole())
	require.NoError(t, selErr)
	require.NoError(t, updErr)
	_, err = f.serve(1, fxManifest())
	require.Error(t, err)
	assert.Equal(t, []int{6, 7}, refusedChecks(t, err))
}

// TestRuntimeRoleCanAttachNoCode is property 10, the malicious-trigger test: every attach
// attempt is denied, then a real fence plant and sweep as the instance role leaves another
// area's sentinel byte-identical. Its control, run on a second fixture, plants CREATE and
// TRIGGER and shows the same attack changing the sentinel.
func TestRuntimeRoleCanAttachNoCode(t *testing.T) {
	attack := []string{
		`CREATE FUNCTION "fx-area".fx_evil() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN ` +
			`UPDATE "device-management".entity_attributes SET value = 'pwned'; RETURN NEW; END $$`,
		`CREATE TRIGGER fx_evil AFTER INSERT ON "fx-area".purged_tenants FOR EACH ROW EXECUTE FUNCTION "fx-area".fx_evil()`,
	}
	others := []string{
		`CREATE TRIGGER fx_evil2 AFTER DELETE ON "fx-area".fx_widgets FOR EACH ROW EXECUTE FUNCTION "fx-area".fx_evil()`,
		`CREATE RULE fx_rule AS ON INSERT TO "fx-area".purged_tenants DO ALSO NOTIFY fx`,
		`ALTER TABLE "fx-area".fx_widgets ADD COLUMN fx_extra int`,
		`ALTER TABLE "fx-area".fx_widgets ALTER COLUMN name SET DEFAULT 'x'`,
		`CREATE VIEW "fx-area".fx_view AS SELECT 1 AS a`,
		`CREATE TABLE "fx-area".fx_table (a int)`,
		`CREATE FUNCTION public.fx_pub() RETURNS int LANGUAGE sql AS 'SELECT 1'`,
		`CREATE TEMP TABLE fx_temp (a int)`,
		`CREATE INDEX fx_idx ON "fx-area".fx_widgets ((lower(name)))`,
		`CREATE POLICY fx_pol ON "fx-area".fx_widgets USING (true)`,
		`CREATE EXTENSION IF NOT EXISTS pgcrypto`,
		`CREATE SCHEMA fx_schema`,
		`SELECT setval('"fx-area".fx_widgets_id_seq', 1000)`,
	}

	// run seeds the other area's sentinel and a tenant's widget, then runs a real erasure
	// fence plant and sweep as the instance role, and returns the sentinel's value.
	run := func(t *testing.T, f *grantFixture) string {
		inst := f.asInstance()
		plan, err := tenantpurge.Classify(context.Background(), inst)
		require.NoError(t, err)
		_, err = tenantpurge.PlantFence(context.Background(), inst, plan, "tenant-gone",
			time.Now().Add(-time.Hour), time.Now(), nil)
		require.NoError(t, err)
		_, err = tenantpurge.Sweep(context.Background(), inst, plan, "tenant-gone", time.Now().Add(-time.Hour), nil)
		require.NoError(t, err)
		var v string
		require.NoError(t, inst.Raw(`SELECT value FROM "device-management".entity_attributes WHERE tenant_id = 'tenant-keep'`).
			Scan(&v).Error)
		return v
	}
	setup := func(t *testing.T) *grantFixture {
		f := newGrantFixture(t)
		require.NoError(t, f.migrate(1, fxManifest()))
		fxExec(t, f.asInstance(), `CREATE SCHEMA "device-management"`,
			`CREATE TABLE "device-management".entity_attributes (id bigserial PRIMARY KEY, tenant_id text NOT NULL, name text, value text)`,
			fmt.Sprintf(`INSERT INTO "device-management".entity_attributes (tenant_id, name, value) VALUES ('tenant-keep', 'k', '%s')`, fxSentinelVal),
			`INSERT INTO "fx-area".fx_widgets (tenant_id, name, secret) VALUES ('tenant-gone', 'w', 's')`)
		return f
	}

	t.Run("denied", func(t *testing.T) {
		f := setup(t)
		role := f.asRole()
		for _, s := range append(append([]string{}, attack...), others...) {
			err := role.Exec(s).Error
			assert.Equal(t, "42501", sqlState(err), "%s: want permission denied, got %v", s, err)
		}
		assert.Equal(t, fxSentinelVal, run(t, f), "the purge must fire no code of the area's")
	})

	t.Run("control: planted CREATE and TRIGGER", func(t *testing.T) {
		f := setup(t)
		fxExec(t, f.asInstance(),
			fmt.Sprintf(`GRANT CREATE ON SCHEMA "fx-area" TO %s`, rdb.QuoteIdentifier(f.role)),
			fmt.Sprintf(`GRANT TRIGGER ON "fx-area".purged_tenants TO %s`, rdb.QuoteIdentifier(f.role)))
		_, err := f.serve(1, fxManifest())
		require.Error(t, err, "the startup verification refuses on the same planted grants")
		checks := refusedChecks(t, err)
		assert.Contains(t, checks, 5)
		assert.Contains(t, checks, 8)

		role := f.asRole()
		fxExec(t, role, attack...)
		// The attack works end to end: the purge, as the instance role, fires the role's code.
		assert.Equal(t, "pwned", run(t, f), "control: with CREATE and TRIGGER planted the attack must "+
			"change the sentinel, or the green half above proves nothing")
	})
}

// TestVerifyOnlyIssuesNoDDL is property 11. A superuser event trigger counts every DDL command
// the runtime role starts — nextval survives the rollback a denied command causes.
func TestVerifyOnlyIssuesNoDDL(t *testing.T) {
	f := newGrantFixture(t)
	require.NoError(t, f.migrate(1, fxManifest()))
	fxExec(t, f.super,
		`CREATE SCHEMA fx_watch`, `CREATE SEQUENCE fx_watch.ddl_count`,
		fmt.Sprintf(`CREATE FUNCTION fx_watch.count_ddl() RETURNS event_trigger LANGUAGE plpgsql SECURITY DEFINER AS $$
			BEGIN IF session_user = '%s' THEN PERFORM nextval('fx_watch.ddl_count'); END IF; END $$`, f.role),
		`CREATE EVENT TRIGGER fx_watch_ddl ON ddl_command_start EXECUTE FUNCTION fx_watch.count_ddl()`)
	t.Cleanup(func() { _ = f.super.Exec(`DROP EVENT TRIGGER IF EXISTS fx_watch_ddl`).Error })
	// The instrument is itself a SECURITY DEFINER event trigger, which check 11 refuses unless it is
	// approved by name.
	t.Cleanup(rdb.ApproveEventTriggersForTest("fx_watch_ddl"))
	t.Cleanup(rdb.ApproveDefinerRoutinesForTest(rdb.DefinerApproval{Schema: "fx_watch", Signature: "count_ddl()"}))
	count := func() int64 {
		var n int64
		require.NoError(t, f.super.Raw(`SELECT CASE WHEN is_called THEN last_value ELSE 0 END FROM fx_watch.ddl_count`).Scan(&n).Error)
		return n
	}

	_, err := f.serve(1, fxManifest())
	require.NoError(t, err)
	assert.Zero(t, count(), "a verify-only start must issue no DDL")

	// Positive control: one denied DDL by the role moves the counter.
	err = f.asRole().Exec(`CREATE TABLE "fx-area".fx_nope (a int)`).Error
	require.Equal(t, "42501", sqlState(err))
	require.Equal(t, int64(1), count(), "control: the counter must see a denied DDL, or zero above means nothing")

	// One migration behind: the pod names the id and never migrates.
	_, err = f.serve(2, fxManifest())
	require.Error(t, err)
	assert.ErrorIs(t, err, rdb.ErrChainNotApplied)
	assert.Contains(t, err.Error(), "migration "+fxMigration2)
	assert.Equal(t, int64(1), count(), "waiting for the chain must issue no DDL")

	// Control: the same start in owner mode, as the runtime role, fails on its first DDL with
	// permission denied — the privilege holds even without the mode.
	owner := f.manager(f.role, fxRuntimePw, rdb.ModeOwner, 2, fxManifest())
	err = owner.ExecuteInitialize(context.Background())
	require.Error(t, err)
	assert.Equal(t, "42501", sqlState(err), "%v", err)
	if owner.Database != nil {
		if sqldb, e := owner.Database.DB(); e == nil {
			_ = sqldb.Close()
		}
	}
	var gadgets int64
	require.NoError(t, f.super.Raw(`SELECT count(*) FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = ? AND c.relname = 'fx_gadgets'`, fxArea).Scan(&gadgets).Error)
	assert.Zero(t, gadgets)
}

// TestVerifyOnlyFindsSchemaItDoesNotOwn: the schema lookup must not depend on the role's
// privileges. With USAGE revoked the pod must refuse on privileges (check 8: everything is
// missing), not report a missing schema — which is what an information_schema lookup reads.
// The job has run, so the schema carries its grant stamp: missing USAGE here is a revocation,
// not the ungranted window of a first migration (TestVerifyOnlyWaitsThroughAFirstMigration).
func TestVerifyOnlyFindsSchemaItDoesNotOwn(t *testing.T) {
	f := newGrantFixture(t)
	require.NoError(t, f.migrate(1, fxManifest()))
	fxExec(t, f.asInstance(), fmt.Sprintf(`REVOKE USAGE ON SCHEMA "fx-area" FROM %s`, rdb.QuoteIdentifier(f.role)))
	var seen int64
	require.NoError(t, f.asRole().Raw(`SELECT count(*) FROM information_schema.schemata WHERE schema_name = ?`, fxArea).
		Scan(&seen).Error)
	require.Zero(t, seen, "premise: information_schema hides the schema from the role")

	_, err := f.serve(1, fxManifest())
	require.Error(t, err)
	assert.NotErrorIs(t, err, rdb.ErrChainNotApplied, "the schema exists; it must be found: %v", err)
	assert.Equal(t, []int{8}, refusedChecks(t, err), "a role without USAGE is a refusal that says so")
	assert.Contains(t, err.Error(), "no USAGE on its own schema")
}

// pausedJob starts a migration job whose second migration blocks until release is called, and
// returns once that migration has begun: the schema, the core tables, the first migration and
// the migration table all exist, and the runtime role has been granted nothing — the window
// every first install and first enable-area passes through. done receives the job's result.
func (f *grantFixture) pausedJob() (release func(), done <-chan error) {
	f.t.Helper()
	started, gate := make(chan struct{}), make(chan struct{})
	var once sync.Once
	release = func() { once.Do(func() { close(gate) }) }
	f.t.Cleanup(release)
	chain := fxChain(2)
	second := chain[1].Migrate
	chain[1] = &gormigrate.Migration{ID: fxMigration2, Migrate: func(tx *gorm.DB) error {
		close(started)
		<-gate
		return second(tx)
	}}
	m := f.manager(f.instance, fxInstancePw, rdb.ModeOwner, 2, fxManifest())
	m.Migrations = chain
	result := make(chan error, 1)
	go func() { result <- m.RunMigrate(context.Background()) }()
	select {
	case <-started:
	case err := <-result:
		f.t.Fatalf("the job finished before its paused migration began: %v", err)
	case <-time.After(30 * time.Second):
		f.t.Fatal("the job never reached its paused migration")
	}
	return release, result
}

// startServing starts a verify-only pod in the background with the given wait.
func (f *grantFixture) startServing(wait time.Duration) <-chan error {
	m := f.manager(f.role, fxRuntimePw, rdb.ModeVerifyOnly, 2, fxManifest())
	m.ChainWait = wait
	result := make(chan error, 1)
	go func() {
		err := m.ExecuteInitialize(context.Background())
		if err == nil {
			if sqldb, e := m.Database.DB(); e == nil {
				_ = sqldb.Close()
			}
		}
		result <- err
	}()
	return result
}

// TestVerifyOnlyWaitsThroughAFirstMigration: a pod that overlaps an area's FIRST migration job
// sees a schema it has no grants on yet. It must wait for the job, not refuse on privileges
// and not exit on a raw permission error — whether it starts inside the window (the structural
// pass sees no USAGE) or before the schema exists (the chain poll lands in the window).
func TestVerifyOnlyWaitsThroughAFirstMigration(t *testing.T) {
	// Longer than one poll interval, so the pod polls inside the window at least once.
	const hold = 7 * time.Second

	t.Run("pod starts inside the window", func(t *testing.T) {
		f := newGrantFixture(t)
		release, job := f.pausedJob()
		var usage bool
		require.NoError(t, f.super.Raw(`SELECT has_schema_privilege(?, ?, 'USAGE')`, f.role, fxArea).Scan(&usage).Error)
		require.False(t, usage, "premise: mid-chain, the runtime role has no USAGE yet")

		pod := f.startServing(2 * time.Minute)
		select {
		case err := <-pod:
			t.Fatalf("the pod must wait for the job, not return mid-chain: %v", err)
		case <-time.After(hold):
		}
		release()
		require.NoError(t, <-job)
		select {
		case err := <-pod:
			require.NoError(t, err, "once the job has granted, the pod serves")
		case <-time.After(time.Minute):
			t.Fatal("the pod never noticed the finished job")
		}
	})

	t.Run("pod starts before the schema exists", func(t *testing.T) {
		f := newGrantFixture(t)
		pod := f.startServing(2 * time.Minute)
		release, job := f.pausedJob()
		select {
		case err := <-pod:
			t.Fatalf("the pod must keep waiting through the ungranted window: %v", err)
		case <-time.After(hold):
		}
		release()
		require.NoError(t, <-job)
		select {
		case err := <-pod:
			require.NoError(t, err)
		case <-time.After(time.Minute):
			t.Fatal("the pod never noticed the finished job")
		}
	})

	t.Run("the wait runs out naming the grants", func(t *testing.T) {
		f := newGrantFixture(t)
		release, job := f.pausedJob()
		err := <-f.startServing(time.Second)
		require.Error(t, err)
		assert.ErrorIs(t, err, rdb.ErrChainNotApplied, "%v", err)
		assert.Contains(t, err.Error(), "the runtime grants on schema")
		release()
		require.NoError(t, <-job)
	})
}

// TestAuxiliaryPrivilegesPostgres checks effective rights on a second login
// while the ordinary runtime manifest owns the schema comment.
func TestAuxiliaryPrivilegesPostgres(t *testing.T) {
	f, install := fenceFixture(t)
	fxExec(t, f.super, "DROP EXTENSION IF EXISTS timescaledb CASCADE")
	install()
	ctx := context.Background()
	role := f.role + "_reader"
	q := rdb.QuoteIdentifier(role)
	owner := f.asInstance()
	fxExec(t, f.super,
		fmt.Sprintf("CREATE ROLE %s LOGIN PASSWORD '%s'", q, fxRuntimePw),
		"GRANT CONNECT ON DATABASE "+rdb.QuoteIdentifier(f.instance)+" TO "+q)
	t.Cleanup(func() {
		fxExec(t, f.super, "DROP OWNED BY "+q, "DROP ROLE "+q)
	})
	grants := []rdb.Grant{
		{Table: rdb.MigrationTableName(fxArea), Privs: []rdb.Priv{rdb.PrivSelect}},
		{Table: "fx_widgets", Columns: map[rdb.Priv][]string{
			rdb.PrivSelect: {"id", "name"}, rdb.PrivInsert: {"id", "name", "tenant_id"}, rdb.PrivUpdate: {"name"},
		}},
	}
	apply := func() error { return rdb.ApplyAuxiliaryGrants(ctx, owner, fxArea, role, grants) }
	require.Error(t, rdb.ApplyAuxiliaryGrants(ctx, owner, fxArea, f.role, grants))
	require.NoError(t, apply())
	open := func() *gorm.DB { return fxOpen(t, f.host, f.port, role, fxRuntimePw, f.instance) }
	verify := func(db *gorm.DB) error {
		return rdb.VerifyAuxiliaryPrivileges(ctx, db, fxArea, role, grants)
	}
	require.Error(t, verify(open()), "wrong search path")
	fxExec(t, f.super, "ALTER ROLE "+q+" SET search_path = "+rdb.QuoteIdentifier(fxArea))
	reader := open()
	require.NoError(t, verify(reader))
	require.Error(t, rdb.VerifyAuxiliaryPrivileges(ctx, reader, fxArea, f.role, grants))
	require.Error(t, rdb.VerifyAuxiliaryPrivileges(ctx, reader, "other", role, grants))
	require.NoError(t, rdb.VerifyMigrationChain(ctx, reader, fxArea, fxChain(1), false))
	report, err := rdb.VerifyRuntimePrivileges(ctx, f.asRole(), fxArea, fxManifest())
	require.NoError(t, err)
	require.True(t, report.ExactStamp)
	fxExec(t, f.super, "GRANT EXECUTE ON FUNCTION dc_rollout_fence.read_floors(text) TO "+q)
	require.Equal(t, []int{8}, refusedChecks(t, verify(reader)))
	fxExec(t, f.super, "REVOKE EXECUTE ON FUNCTION dc_rollout_fence.read_floors(text) FROM "+q)

	for _, scope := range []string{"IN SCHEMA public ", ""} {
		prefix := "ALTER DEFAULT PRIVILEGES " + scope
		fxExec(t, f.super, prefix+"GRANT SELECT ON TABLES TO PUBLIC")
		require.NoError(t, verify(reader))
		fxExec(t, f.super, prefix+"GRANT SELECT ON TABLES TO "+q)
		require.Equal(t, []int{12}, refusedChecks(t, verify(reader)))
		fxExec(t, f.super, prefix+"REVOKE SELECT ON TABLES FROM PUBLIC, "+q)
	}

	var oid uint32
	require.NoError(t, owner.Raw("SELECT lo_from_bytea(0, 'sentinel')").Scan(&oid).Error)
	for _, grantee := range []string{q, "PUBLIC"} {
		fxExec(t, owner, fmt.Sprintf("GRANT SELECT ON LARGE OBJECT %d TO %s", oid, grantee))
		require.Equal(t, []int{13}, refusedChecks(t, verify(reader)))
		_, err := rdb.VerifyRuntimePrivileges(ctx, f.asRole(), fxArea, fxManifest())
		require.NoError(t, err)
		fxExec(t, owner, fmt.Sprintf("REVOKE SELECT ON LARGE OBJECT %d FROM %s", oid, grantee))
	}
	require.NoError(t, verify(reader))
	fxExec(t, reader, "INSERT INTO fx_widgets (id, name, tenant_id) VALUES (101, 'a', 'one')",
		"UPDATE fx_widgets SET name = 'b' WHERE id = 101")
	require.Equal(t, "42501", sqlState(reader.Exec("UPDATE fx_widgets SET secret = 'b'").Error))

	fxExec(t, owner, `GRANT UPDATE (secret) ON "fx-area".fx_widgets TO `+q)
	require.Contains(t, refusedChecks(t, verify(reader)), 8)
	require.NoError(t, apply())
	require.NoError(t, verify(reader))
	fxExec(t, owner, `REVOKE INSERT (name) ON "fx-area".fx_widgets FROM `+q)
	require.Contains(t, refusedChecks(t, verify(reader)), 8)
	require.NoError(t, apply())

	fxExec(t, f.super, "CREATE TABLE public.spare_data (id int)", "GRANT SELECT (id) ON public.spare_data TO "+q)
	require.Contains(t, refusedChecks(t, verify(reader)), 7)
	fxExec(t, f.super, "DROP TABLE public.spare_data", "GRANT "+rdb.QuoteIdentifier(f.role)+" TO "+q)
	checks := refusedChecks(t, verify(reader))
	require.Contains(t, checks, 2)
	require.Contains(t, checks, 8, "inherited table rights must also reach the effective comparison")
	fxExec(t, f.super, "REVOKE "+rdb.QuoteIdentifier(f.role)+" FROM "+q, "ALTER ROLE "+q+" CREATEDB")
	require.Contains(t, refusedChecks(t, verify(reader)), 1)
	fxExec(t, f.super, "ALTER ROLE "+q+" NOCREATEDB", "CREATE SCHEMA spare AUTHORIZATION "+q)
	require.Contains(t, refusedChecks(t, verify(reader)), 4)
}
