// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build fleetpg

package provider

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-fleet/internal/pgtest"
	"github.com/devicechain-io/dc-fleet/schema"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/go-gormigrate/gormigrate/v2"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// CI supplies plaintext PostgreSQL on loopback. Terminate PostgreSQL's
// SSLRequest here so the production client verifies a real certificate.
// Authentication and every subsequent message go to the actual server.
func installTLS(t *testing.T, dsn string) (uint16, []byte) {
	u, err := url.Parse(dsn)
	require.NoError(t, err)
	server := httptest.NewTLSServer(nil)
	defer server.Close()
	cert := server.Certificate()
	roots := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw})
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			client, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer client.Close()
				var req [8]byte
				if _, err := io.ReadFull(client, req[:]); err != nil || req != [8]byte{0, 0, 0, 8, 4, 210, 22, 47} {
					return
				}
				if _, err := client.Write([]byte("S")); err != nil {
					return
				}
				secure := tls.Server(client, server.TLS)
				if secure.Handshake() != nil {
					return
				}
				db, err := net.Dial("tcp", u.Host)
				if err != nil {
					return
				}
				defer db.Close()
				go func() { io.Copy(db, secure); db.Close() }()
				io.Copy(secure, db)
			}()
		}
	}()
	return uint16(l.Addr().(*net.TCPAddr).Port), roots
}

type installFixture struct {
	InstallDatabases
	um, fleet *pgtest.Env
}

func newInstallFixture(t *testing.T) installFixture {
	um, f := pgtest.Open(t), pgtest.Open(t)
	port, ca := installTLS(t, f.DSN)
	target := func(env *pgtest.Env, area string) InstallDatabase {
		owner := env.Name
		runtime := rdb.QuoteIdentifier(rdb.AreaRoleName(owner, area))
		d := InstallDatabase{Host: "127.0.0.1", Port: port, Database: owner, Marker: "realm-" + area, OwnerPassword: owner + "-owner-secret", RuntimePassword: owner + "-runtime-secret"}
		db := env.Gorm
		for _, q := range []string{
			// CI's image puts this extension in template1, so a new database there
			// is not empty. The check has to refuse one like that.
			"DROP EXTENSION IF EXISTS timescaledb CASCADE",
			"CREATE ROLE " + owner + " LOGIN PASSWORD '" + d.OwnerPassword + "'",
			"CREATE ROLE " + runtime + " LOGIN PASSWORD '" + d.RuntimePassword + "'",
			"ALTER ROLE " + owner + " SET log_parameter_max_length = 0",
			"ALTER ROLE " + owner + " SET log_parameter_max_length_on_error = 0",
			"ALTER ROLE " + runtime + " SET log_parameter_max_length = 0",
			"ALTER ROLE " + runtime + " SET log_parameter_max_length_on_error = 0",
			"ALTER DATABASE " + owner + " OWNER TO " + owner,
			"REVOKE ALL ON DATABASE " + owner + " FROM PUBLIC",
			"GRANT CONNECT ON DATABASE " + owner + " TO " + runtime,
			"COMMENT ON DATABASE " + owner + " IS 'pending:" + d.Marker + "'",
		} {
			require.NoError(t, db.Exec(q).Error)
		}
		t.Cleanup(func() {
			for _, role := range []string{runtime, owner} {
				require.NoError(t, db.Exec("REASSIGN OWNED BY "+role+" TO CURRENT_USER").Error)
				require.NoError(t, db.Exec("DROP OWNED BY "+role).Error)
				require.NoError(t, db.Exec("DROP ROLE "+role).Error)
			}
		})
		return d
	}
	fixture := installFixture{InstallDatabases{target(um, "user-management"), target(f, "fleet"), ca}, um, f}
	fixture.requirePasswords(t)
	return fixture
}

// CI's PostgreSQL 17 operand server trusts every host connection, and the check
// refuses a server that does not ask for a password. Ask for one on these two
// databases only. The rest of the suite depends on the trust.
//
// pg_hba.conf is one file for the whole server, and fixtures in parallel
// subtests overlap. Each one registers its own line, and the file is always
// rewritten as every registered line over the original. A fixture that ends
// removes only its own line: restoring the file it read would drop the line
// of a fixture that started after it and is still running.
var hba struct {
	sync.Mutex
	original string
	saved    bool
	lines    map[string]string
}

func (f installFixture) requirePasswords(t *testing.T) {
	t.Helper()
	trusts := func() bool {
		u, err := url.Parse(f.fleet.DSN)
		require.NoError(t, err)
		u.User = url.UserPassword(f.Fleet.Database, "not-the-password")
		c, err := pgx.Connect(t.Context(), u.String())
		if err == nil {
			c.Close(context.Background())
		}
		return err == nil
	}
	if !trusts() {
		return
	}
	db := f.fleet.Gorm
	write := func(content string) error {
		return db.Transaction(func(tx *gorm.DB) error {
			var id uint32
			if err := tx.Raw("SELECT lo_from_bytea(0, convert_to(?, 'UTF8'))", content).Row().Scan(&id); err != nil {
				return err
			}
			if err := tx.Exec("SELECT lo_export(?::oid, current_setting('hba_file'))", id).Error; err != nil {
				return err
			}
			if err := tx.Exec("SELECT lo_unlink(?::oid)", id).Error; err != nil {
				return err
			}
			return tx.Exec("SELECT pg_reload_conf()").Error
		})
	}
	// Called with hba held.
	rewrite := func() error {
		keys := make([]string, 0, len(hba.lines))
		for k := range hba.lines {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var b strings.Builder
		for _, k := range keys {
			b.WriteString(hba.lines[k])
		}
		b.WriteString(hba.original)
		return write(b.String())
	}
	key := f.Fleet.Database
	hba.Lock()
	if !hba.saved {
		require.NoError(t, db.Raw("SELECT pg_read_file(current_setting('hba_file'))").Row().Scan(&hba.original))
		hba.saved, hba.lines = true, map[string]string{}
	}
	hba.lines[key] = "host " + f.Identity.Database + "," + f.Fleet.Database + " " + f.Identity.Database + "," + f.Identity.Database + "_user-management," +
		f.Fleet.Database + "," + f.Fleet.Database + "_fleet all scram-sha-256\n"
	err := rewrite()
	hba.Unlock()
	require.NoError(t, err)
	t.Cleanup(func() {
		hba.Lock()
		defer hba.Unlock()
		delete(hba.lines, key)
		require.NoError(t, rewrite())
		if len(hba.lines) == 0 {
			hba.saved = false
		}
	})
	require.Eventually(t, func() bool { return !trusts() }, 10*time.Second, 50*time.Millisecond)
}

func TestFleetPGInstallTargets(t *testing.T) {
	f := newInstallFixture(t)
	ctx := t.Context()
	check := func(d InstallDatabases, stage MarkerStage, want ...string) {
		t.Helper()
		r := d.VerifyDatabases(ctx, stage)
		if len(want) == 0 {
			require.Empty(t, r.Problems)
		}
		for _, p := range want {
			require.Contains(t, r.Problems, p)
		}
		for _, secret := range []string{"postgres://", d.Identity.OwnerPassword, d.Identity.RuntimePassword, d.Fleet.OwnerPassword, d.Fleet.RuntimePassword} {
			require.NotContains(t, fmt.Sprintf("%+v %#v", r, d), secret)
		}
	}
	check(f.InstallDatabases, Pending)
	for _, v := range []int{15, 16, 17, 18} {
		require.Equal(t, v == 16 || v == 17, supportedProviderPostgres(v))
	}
	d := f.InstallDatabases
	d.Fleet.Database = d.Identity.Database
	check(d, Pending, "identity and fleet require different databases")
	d = f.InstallDatabases
	d.Identity.OwnerPassword = "tiny-test-token"
	check(d, Pending, "user-management owner password missing or short")
	d = f.InstallDatabases
	d.Fleet.Port = 0
	check(d, Pending, "fleet invalid database target")
	check(f.InstallDatabases, Prepared, "user-management owner wrong database marker", "fleet runtime wrong database marker")
	d = f.InstallDatabases
	d.CA = nil
	check(d, Pending, "invalid database CA")
	d = f.InstallDatabases
	d.CA = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte("bad")})
	check(d, Pending, "invalid database CA")
	d = f.InstallDatabases
	d.Identity.Host = "localhost"
	check(d, Pending, "user-management runtime verified TLS connection or authentication failed")
	// An empty, non-system root pool must not accept even the correct SAN.
	_, err := f.Fleet.connect(ctx, x509.NewCertPool(), f.Fleet.Database, f.Fleet.OwnerPassword)
	require.Error(t, err)
	busy := f.login(t, true)
	check(f.InstallDatabases, Pending, "fleet competing runtime session")
	require.NoError(t, busy.Close(ctx))
	conn := f.login(t, false)
	var mismatch DatabaseReport
	mismatch.inspect(ctx, conn, f.Identity, "wrong", "owner ", true, Pending)
	require.Contains(t, mismatch.Problems, "owner wrong database")
	require.Contains(t, mismatch.Problems, "owner wrong login")
	d = f.InstallDatabases
	d.Fleet.RuntimePassword = d.Fleet.OwnerPassword
	d.Identity.OwnerPassword = d.Fleet.OwnerPassword
	d.Identity.Marker = "wrong"
	check(d, Pending, "fleet owner password reused", "fleet runtime password reused", "user-management runtime wrong database marker",
		"fleet runtime verified TLS connection or authentication failed")
	db := f.fleet.Gorm
	role := f.Fleet.Database + "_fleet"
	require.NoError(t, db.Exec("CREATE TABLE public.unexpected(id int)").Error)
	require.NoError(t, db.Exec("ALTER TABLE public.unexpected OWNER TO "+role).Error)
	check(f.InstallDatabases, Pending, "fleet runtime owns objects", "fleet owner pending database not empty")
	require.NoError(t, db.Exec("DROP TABLE public.unexpected").Error)
	for _, attr := range []string{"SUPERUSER", "BYPASSRLS", "CREATEROLE", "CREATEDB", "REPLICATION"} {
		require.NoError(t, db.Exec("ALTER ROLE "+role+" "+attr).Error)
		check(f.InstallDatabases, Pending, "fleet runtime "+attr)
		require.NoError(t, db.Exec("ALTER ROLE "+role+" NO"+attr).Error)
	}
	require.NoError(t, db.Exec("GRANT "+f.Fleet.Database+" TO "+role).Error)
	check(f.InstallDatabases, Pending, "fleet runtime unexpected role membership")
	require.NoError(t, db.Exec("REVOKE "+f.Fleet.Database+" FROM "+role).Error)
	require.NoError(t, db.Exec("GRANT TEMP ON DATABASE "+f.Fleet.Database+" TO "+role).Error)
	check(f.InstallDatabases, Pending, "fleet runtime CREATE or TEMP privilege")
	require.NoError(t, db.Exec("REVOKE TEMP ON DATABASE "+f.Fleet.Database+" FROM "+role).Error)
	require.NoError(t, db.Exec("ALTER DATABASE "+f.Fleet.Database+" OWNER TO "+role).Error)
	require.NoError(t, db.Exec("GRANT CONNECT ON DATABASE "+f.Fleet.Database+" TO "+f.Fleet.Database).Error)
	check(f.InstallDatabases, Pending, "fleet owner wrong database ownership", "fleet runtime wrong database ownership")
	require.NoError(t, db.Exec("ALTER DATABASE "+f.Fleet.Database+" OWNER TO "+f.Fleet.Database).Error)
	require.NoError(t, db.Exec("GRANT CONNECT ON DATABASE "+f.Fleet.Database+" TO "+role).Error)
	require.NoError(t, db.Exec("COMMENT ON DATABASE "+f.Fleet.Database+" IS '"+f.Fleet.Marker+"'").Error)
	check(f.InstallDatabases, Pending, "fleet owner wrong database marker")
	check(f.InstallDatabases, Resuming)
	check(f.InstallDatabases, Prepared, "user-management runtime wrong database marker")
}

// A runtime session that closes while the pending check is running is one
// the check waits out, the way an activation does: a previous check's own
// session can outlive its client briefly. One that stays open is refused,
// as the held-open case in TestFleetPGInstallTargets shows.
func TestFleetPGPendingWaitsForAClosingRuntimeSession(t *testing.T) {
	f := newInstallFixture(t)
	ctx := t.Context()
	busy := f.login(t, true)
	runtimeSessions := func() int {
		var n int
		require.NoError(t, f.fleet.Gorm.Raw("SELECT count(*) FROM pg_stat_activity WHERE datname=current_database() AND usename=?", f.Fleet.Database+"_fleet").Row().Scan(&n))
		return n
	}
	require.Equal(t, 1, runtimeSessions())
	done := make(chan DatabaseReport, 1)
	go func() { done <- f.VerifyDatabases(ctx, Pending) }()
	// Close the busy session once the check's own runtime session has
	// counted the other sessions. A check that waits is then polling; one
	// that does not has already counted the busy session.
	counted := func() bool {
		var n int
		require.NoError(t, f.fleet.Gorm.Raw(`SELECT count(*) FROM pg_stat_activity WHERE datname=current_database() AND usename=? AND pid<>? AND query LIKE '%pg_stat_activity%'`,
			f.Fleet.Database+"_fleet", busy.PgConn().PID()).Row().Scan(&n))
		return n == 1
	}
	var report DatabaseReport
	finished := false
	require.Eventually(t, func() bool {
		select {
		case report = <-done:
			finished = true
			return true
		default:
			return counted()
		}
	}, 10*time.Second, 10*time.Millisecond)
	require.NoError(t, busy.Close(ctx))
	if !finished {
		report = <-done
	}
	require.Empty(t, report.Problems)
	require.Equal(t, "databases verified", report.State)
}

// Console trust is replaced only while this check passes, so one object in either
// database, or one consumed marker, has to refuse it.
func TestFleetPGPendingRefusesAnyContent(t *testing.T) {
	f := newInstallFixture(t)
	for _, target := range []struct {
		area string
		env  *pgtest.Env
		db   InstallDatabase
	}{{"user-management", f.um, f.Identity}, {"fleet", f.fleet, f.Fleet}} {
		marker := func(text string) string { return "COMMENT ON DATABASE " + target.db.Database + " IS '" + text + "'" }
		const empty = " owner pending database not empty"
		for _, tc := range []struct{ name, apply, undo, problem string }{
			{"consumed marker", marker(target.db.Marker), marker("pending:" + target.db.Marker), " owner wrong database marker"},
			{"cleared marker", marker(""), marker("pending:" + target.db.Marker), " owner wrong database marker"},
			{"area schema", `CREATE SCHEMA "` + target.area + `"`, `DROP SCHEMA "` + target.area + `"`, empty},
			{"foreign schema", "CREATE SCHEMA another", "DROP SCHEMA another", empty},
			{"table", "CREATE TABLE public.t(id int)", "DROP TABLE public.t", empty},
			{"view", "CREATE VIEW public.v AS SELECT 1", "DROP VIEW public.v", empty},
			{"sequence", "CREATE SEQUENCE public.s", "DROP SEQUENCE public.s", empty},
			{"function", "CREATE FUNCTION public.f() RETURNS int LANGUAGE sql AS 'SELECT 1'", "DROP FUNCTION public.f()", empty},
			{"type", "CREATE TYPE public.e AS ENUM ('a')", "DROP TYPE public.e", empty},
			{"domain", "CREATE DOMAIN public.d AS int", "DROP DOMAIN public.d", empty},
			{"large object", "SELECT lo_create(4242)", "SELECT lo_unlink(4242)", empty},
		} {
			t.Run(target.area+" "+tc.name, func(t *testing.T) {
				require.Empty(t, f.VerifyDatabases(t.Context(), Pending).Problems)
				require.NoError(t, target.env.Gorm.Exec(tc.apply).Error)
				report := f.VerifyDatabases(t.Context(), Pending)
				require.Contains(t, report.Problems, target.area+tc.problem)
				require.NotEqual(t, "databases verified", report.State)
				require.NoError(t, target.env.Gorm.Exec(tc.undo).Error)
			})
		}
	}
}

func TestFleetPGPlacementPolicies(t *testing.T) {
	for _, ddl := range []string{
		"ALTER POLICY retire_once ON fleet.provider_placements WITH CHECK (true)",
		"DROP POLICY retire_once ON fleet.provider_placements",
		"DROP POLICY adoption_project ON fleet.provider_placements",
	} {
		t.Run(ddl, func(t *testing.T) {
			f := newInstallFixture(t)
			f.prepare(t)
			ctx := t.Context()
			require.Empty(t, f.ActivateAdoption(ctx, "a", installKey, alwaysOffline).Problems)
			require.NoError(t, f.fleet.Gorm.Exec(ddl).Error)
			for _, r := range []DatabaseReport{
				f.VerifyAdoption(ctx, "a", installKey),
				f.VerifyUpgradeAdoption(ctx, "a", installKey, RuntimeGrants()),
			} {
				require.True(t, r.IsolationBroken)
				require.Contains(t, r.Problems, "provider_placements missing or unexpected policy")
			}
		})
	}
}

// A query that could not run says nothing about the content, so it must not be reported as content.
func TestFleetPGPendingEmptinessNotDetermined(t *testing.T) {
	f := newInstallFixture(t)
	for area, env := range map[string]*pgtest.Env{"user-management": f.um, "fleet": f.fleet} {
		require.NoError(t, env.Gorm.Exec("REVOKE SELECT ON pg_catalog.pg_largeobject_metadata FROM PUBLIC").Error)
		report := f.VerifyDatabases(t.Context(), Pending)
		require.NotEqual(t, "databases verified", report.State)
		require.ElementsMatch(t, []string{
			area + " owner pending database emptiness not determined",
			area + " runtime pending database emptiness not determined",
		}, report.Problems)
		require.NoError(t, env.Gorm.Exec("GRANT SELECT ON pg_catalog.pg_largeobject_metadata TO PUBLIC").Error)
		require.Empty(t, f.VerifyDatabases(t.Context(), Pending).Problems)
	}
}

func (f installFixture) login(t *testing.T, runtime bool) *pgx.Conn {
	t.Helper()
	roots := x509.NewCertPool()
	require.True(t, roots.AppendCertsFromPEM(f.CA))
	name, pass := f.Fleet.Database, f.Fleet.OwnerPassword
	if runtime {
		name, pass = name+"_fleet", f.Fleet.RuntimePassword
	}
	c, err := f.Fleet.connect(t.Context(), roots, name, pass)
	require.NoError(t, err)
	t.Cleanup(func() { c.Close(context.Background()) })
	return c
}

const installKey = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func (f installFixture) prepare(t *testing.T) {
	t.Helper()
	require.NoError(t, f.migrate(t, func(context.Context) error { return nil }))
	f.addProject(t, "a", installKey)
}

func TestFleetPGMigrationFence(t *testing.T) {
	f := newInstallFixture(t)
	calls := 0
	err := f.migrate(t, func(context.Context) error {
		calls++
		if calls == 2 {
			return context.Canceled
		}
		return nil
	})
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, 2, calls)
	var absent bool
	require.NoError(t, f.fleet.Gorm.Raw("SELECT to_regnamespace('fleet') IS NULL").Row().Scan(&absent))
	require.True(t, absent, "schema and grants survived the failed commit fence")
	f.prepare(t)
}

func (f installFixture) migrate(t *testing.T, check func(context.Context) error) error {
	t.Helper()
	return f.migrateTo(t, schema.Migrations, RuntimeGrants(), check)
}

func (f installFixture) migrateTo(t *testing.T, chain []*gormigrate.Migration, grants []rdb.Grant, check func(context.Context) error) error {
	t.Helper()
	owner := f.Fleet.Database
	require.NoError(t, f.um.Gorm.Exec("COMMENT ON DATABASE "+f.Identity.Database+" IS '"+f.Identity.Marker+"'").Error)
	require.NoError(t, f.fleet.Gorm.Exec("COMMENT ON DATABASE "+owner+" IS '"+f.Fleet.Marker+"'").Error)
	// Migrate as the bootstrap does: the owner login builds the schema, owns it, and
	// grants the runtime login exactly this release's manifest.
	u, err := url.Parse(f.fleet.DSN)
	require.NoError(t, err)
	port, err := strconv.Atoi(u.Port())
	require.NoError(t, err)
	ms := &core.Microservice{InstanceId: owner, FunctionalArea: "fleet"}
	cfg := config.DatastoreConfiguration{Type: "postgres", Configuration: map[string]any{
		"hostname": u.Hostname(), "port": port, "username": owner, "password": f.Fleet.OwnerPassword, "sslMode": "disable"}}
	ms.InstanceConfiguration.Persistence.Rdb = cfg
	ms.InstanceConfiguration.ApplyDefaults()
	manager := rdb.NewRdbManager(ms, core.NewNoOpLifecycleCallbacks(), chain, cfg, config.MicroserviceDatastoreConfiguration{})
	manager.RuntimeGrants = grants
	manager.BeforeMigrationCommit = check
	return manager.RunMigrate(t.Context())
}

func (f installFixture) addProject(t *testing.T, project, key string) {
	t.Helper()
	hash := sha256.Sum256([]byte(key))
	require.NoError(t, f.fleet.Gorm.Exec("INSERT INTO fleet.provider_projects(id) VALUES (?)", project).Error)
	require.NoError(t, f.fleet.Gorm.Exec("INSERT INTO fleet.provider_adoption_keys (project_id,key_hash) VALUES (?, ?)", project, hash[:]).Error)
}

func TestFleetPGInstallActivation(t *testing.T) {
	ctx := t.Context()
	f := newInstallFixture(t)
	f.prepare(t)
	db := f.fleet.Gorm
	// Contend from a separate session at both writer checks. A scheduler
	// may serialize even the concurrent goroutines below by chance.
	offline := func(context.Context) bool {
		var acquired bool
		err := db.Raw("SELECT pg_try_advisory_xact_lock(?)", rdb.AdvisoryLockKey("fleet.provider.adoption.activation")).Row().Scan(&acquired)
		return err == nil && !acquired
	}
	activate := func() DatabaseReport { return f.ActivateAdoption(ctx, "a", installKey, offline) }
	verify := func() DatabaseReport { return f.VerifyAdoption(ctx, "a", installKey) }
	require.Contains(t, verify().Problems, "adoption RLS inactive")
	require.Contains(t, f.ActivateAdoption(ctx, "a", installKey, nil).Problems, "provider writers not confirmed offline")
	require.Contains(t, f.ActivateAdoption(ctx, "a", installKey, func(context.Context) bool { return false }).Problems, "provider writers not confirmed offline")
	other := f.login(t, true)
	require.Contains(t, activate().Problems, "another fleet runtime session exists")
	require.NoError(t, other.Close(ctx))
	require.Contains(t, f.ActivateAdoption(ctx, "a", strings.Repeat("0", 64), offline).Problems, "project adoption key mismatch")
	require.Equal(t, "disabled", verify().State)
	const plans = "fleet.provider_adoption_plans"
	require.NoError(t, db.Exec("ALTER TABLE "+plans+" ENABLE ROW LEVEL SECURITY").Error)
	require.Equal(t, "partially enabled", verify().State)
	checks := 0
	overlap := f.ActivateAdoption(ctx, "a", installKey, func(context.Context) bool {
		checks++
		return checks <= 4 // initial, one ALTER, probe replacement, commit
	})
	// Both activations committed and the probes survived.
	require.Equal(t, "enabled, proof pending", overlap.State)
	require.Contains(t, overlap.Problems, "provider writers returned during adoption proof")
	require.Contains(t, verify().Problems, "adoption probe pair incomplete or cleanup pending")
	for range 2 {
		r := activate()
		require.Empty(t, r.Problems)
		require.Equal(t, "adoption verified", r.State)
		require.Empty(t, verify().Problems)
	}
	// The owner binds the stored verifier before the runtime binds the key.
	owner := rdb.QuoteIdentifier(f.Fleet.Database)
	for _, setting := range []string{"log_parameter_max_length", "log_parameter_max_length_on_error"} {
		require.NoError(t, db.Exec("ALTER ROLE "+owner+" SET "+setting+" = 64").Error)
		for _, report := range []DatabaseReport{verify(), activate()} {
			require.Contains(t, report.Problems, ProblemParameterLogging)
			require.Equal(t, setting, report.UnsafeLoggingSetting)
		}
		require.NoError(t, db.Exec("ALTER ROLE "+owner+" SET "+setting+" = 0").Error)
		require.Empty(t, verify().Problems)
	}
	// The runtime transaction must independently protect the raw key.
	role := rdb.QuoteIdentifier(rdb.AreaRoleName(f.Fleet.Database, "fleet"))
	for _, setting := range []string{"log_parameter_max_length", "log_parameter_max_length_on_error"} {
		require.NoError(t, db.Exec("ALTER ROLE "+role+" SET "+setting+" = 64").Error)
		report := verify()
		require.Contains(t, report.Problems, ProblemParameterLogging)
		require.Equal(t, setting, report.UnsafeLoggingSetting)
		_, err := f.Fleet.RotateRuntimePassword(ctx, f.CA, "fleet", "unused-candidate-password", nil, nil)
		require.ErrorIs(t, err, ErrAdoptionKeyLogging)
		require.NoError(t, db.Exec("ALTER ROLE "+role+" SET "+setting+" = 0").Error)
		require.Empty(t, verify().Problems)
	}
	// Role defaults protect new logins only. A session opened before the
	// change still has plan logging enabled until it is recycled.
	require.NoError(t, db.Exec("ALTER ROLE "+role+" SET session_preload_libraries = 'auto_explain'").Error)
	require.NoError(t, db.Exec("ALTER ROLE "+role+" SET auto_explain.log_min_duration = 0").Error)
	report := verify()
	require.Contains(t, report.Problems, ProblemParameterLogging)
	require.Equal(t, "auto_explain.log_min_duration", report.UnsafeLoggingSetting)
	pooled := f.login(t, true)
	require.NoError(t, db.Exec("ALTER ROLE "+role+" SET auto_explain.log_min_duration = -1").Error)
	var safe bool
	require.NoError(t, pooled.QueryRow(ctx, "SELECT "+parametersPrivate).Scan(&safe))
	require.False(t, safe)
	require.NoError(t, pooled.Close(ctx))
	require.Empty(t, verify().Problems)
	require.NoError(t, db.Exec("ALTER ROLE "+role+" RESET session_preload_libraries").Error)
	require.NoError(t, db.Exec("ALTER ROLE "+role+" RESET auto_explain.log_min_duration").Error)
	late := f.login(t, true)
	require.Contains(t, f.VerifyAdoptionOffline(ctx, "a", installKey, alwaysOffline).Problems, "another fleet runtime session exists")
	require.NoError(t, late.Close(ctx))
	require.Empty(t, f.VerifyAdoptionOffline(ctx, "a", installKey, alwaysOffline).Problems)
	var n int
	require.NoError(t, db.Raw("SELECT count(*) FROM "+plans).Row().Scan(&n))
	require.Zero(t, n)
	var wg sync.WaitGroup
	runs := make(chan DatabaseReport, 3)
	for range 3 {
		wg.Go(func() { runs <- activate() })
	}
	wg.Wait()
	for range 3 {
		require.Empty(t, (<-runs).Problems)
	}
	require.NoError(t, db.Exec("ALTER POLICY adoption_project ON fleet.provider_adoptions WITH CHECK (true)").Error)
	require.Contains(t, verify().Problems, "provider_adoptions missing or unexpected policy")
	require.NoError(t, db.Exec("ALTER POLICY adoption_project ON "+plans+" USING (true)").Error)
	require.Contains(t, activate().Problems, "provider_adoption_plans missing or unexpected policy")
	require.NoError(t, db.Exec("DROP POLICY adoption_project ON "+plans).Error)
	require.Contains(t, verify().Problems, "provider_adoption_plans missing or unexpected policy")
}

// Exercise the behavioral proof even when policy inspection would already
// have refused the installation. Neither half may mask a broken other half.
func TestFleetPGInstallProof(t *testing.T) {
	ctx := t.Context()
	f := newInstallFixture(t)
	f.prepare(t)
	require.Empty(t, f.ActivateAdoption(ctx, "a", installKey, func(context.Context) bool { return true }).Problems)
	owner, runtime := f.login(t, false), f.login(t, true)
	db := f.fleet.Gorm
	require.NoError(t, db.Exec(`INSERT INTO fleet.provider_adoption_plans
	(digest,project_id,cluster_id,instance_id,actor_incarnation,expires_at)
	VALUES ('first','a','c','i','actor',now()),('second','b','c','j','actor',now())`).Error)
	var broken bool
	proof := func() []string {
		var r DatabaseReport
		defer func() { broken = r.IsolationBroken }()
		adoptionCheck{project: "a", key: installKey}.prove(ctx, owner, runtime, &r)
		return r.Problems
	}
	require.Empty(t, proof())
	require.False(t, broken)
	require.Empty(t, f.VerifyAdoption(ctx, "a", installKey).Problems)
	// A check that could not read, or used the wrong key, shows nothing.
	stopped, stop := context.WithCancel(ctx)
	stop()
	silent := f.VerifyAdoption(stopped, "a", installKey)
	require.NotEmpty(t, silent.Problems)
	require.False(t, silent.IsolationBroken)
	wrong := f.VerifyAdoption(ctx, "a", strings.Repeat("0", 64))
	require.NotEmpty(t, wrong.Problems)
	require.False(t, wrong.IsolationBroken)
	require.NoError(t, db.Exec("ALTER POLICY adoption_project ON fleet.provider_adoptions WITH CHECK (true)").Error)
	require.Contains(t, proof(), "provider_adoptions missing or unexpected policy")
	require.NoError(t, db.Exec("DROP POLICY adoption_project ON fleet.provider_adoptions").Error)
	require.NoError(t, db.Exec("CREATE POLICY adoption_project ON fleet.provider_adoptions USING "+adoptionPredicate).Error)
	require.Empty(t, proof())
	require.NoError(t, db.Exec("CREATE POLICY extra ON fleet.provider_adoption_plans USING (true)").Error)
	extra := f.VerifyAdoption(ctx, "a", installKey)
	require.Contains(t, extra.Problems, "provider_adoption_plans missing or unexpected policy")
	require.True(t, extra.IsolationBroken)
	wide := proof()
	require.True(t, broken)
	require.Contains(t, wide, "foreign adoption plans visible")
	require.Contains(t, wide, "unscoped adoption read failed")
	require.NoError(t, db.Exec("DROP POLICY extra ON fleet.provider_adoption_plans").Error)
	require.NoError(t, db.Exec("ALTER POLICY adoption_project ON fleet.provider_adoption_plans USING (false)").Error)
	require.Contains(t, proof(), "own adoption plans not visible")
	require.NoError(t, db.Exec("ALTER TABLE fleet.provider_adoptions DISABLE ROW LEVEL SECURITY").Error)
	require.Contains(t, proof(), "runtime row security inactive")
	require.True(t, broken)
}

const otherInstallKey = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"

func alwaysOffline(context.Context) bool { return true }

// The probes an interrupted activation leaves behind name its project. The next
// activation may be for another one, and must replace them without touching a row
// that only shares their names.
func TestFleetPGInstallInterruptedByOtherProject(t *testing.T) {
	ctx := t.Context()
	f := newInstallFixture(t)
	f.prepare(t)
	f.addProject(t, "b", otherInstallKey)
	checks := 0
	interrupted := f.ActivateAdoption(ctx, "a", installKey, func(context.Context) bool { checks++; return checks <= 5 })
	require.Equal(t, "enabled, proof pending", interrupted.State)
	require.Empty(t, f.ActivateAdoption(ctx, "b", otherInstallKey, alwaysOffline).Problems)
	require.Empty(t, f.VerifyAdoption(ctx, "a", installKey).Problems)
	db := f.fleet.Gorm
	require.NoError(t, db.Exec(`INSERT INTO fleet.provider_adoption_plans
	(digest,project_id,cluster_id,instance_id,actor_incarnation,expires_at) VALUES ('dcctl:probe:a','a','c','i','actor','-infinity')`).Error)
	require.Contains(t, f.ActivateAdoption(ctx, "b", otherInstallKey, alwaysOffline).Problems, "adoption probe pair incomplete or cleanup pending")
	var kept int
	require.NoError(t, db.Raw("SELECT count(*) FROM fleet.provider_adoption_plans WHERE cluster_id='c'").Row().Scan(&kept))
	require.Equal(t, 1, kept)
}

type beginTracer func()

func (f beginTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	if strings.HasPrefix(q.SQL, "begin") {
		f()
	}
	return ctx
}
func (beginTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// A serving provider issues plans while a verification runs.
func TestFleetPGInstallVerifyDuringIssue(t *testing.T) {
	ctx := t.Context()
	f := newInstallFixture(t)
	f.prepare(t)
	require.Empty(t, f.ActivateAdoption(ctx, "a", installKey, alwaysOffline).Problems)
	owner := f.login(t, false)
	cfg := f.login(t, true).Config()
	issued := 0
	cfg.Tracer = beginTracer(func() {
		issued++
		require.NoError(t, f.fleet.Gorm.Exec(`INSERT INTO fleet.provider_adoption_plans
	(digest,project_id,cluster_id,instance_id,actor_incarnation,expires_at) VALUES ('raced','a','c','i','actor',now())`).Error)
	})
	runtime, err := pgx.ConnectConfig(ctx, cfg)
	require.NoError(t, err)
	defer runtime.Close(ctx)
	var r DatabaseReport
	adoptionCheck{project: "a", key: installKey}.prove(ctx, owner, runtime, &r)
	require.Equal(t, 1, issued)
	require.Empty(t, r.Problems)
}

// An activation refuses any other runtime session, and a verification reports its
// probes. Each waits for the other. Verifications do not wait for each other.
func TestFleetPGInstallVerifyExcludesActivation(t *testing.T) {
	ctx := t.Context()
	f := newInstallFixture(t)
	f.prepare(t)
	require.Empty(t, f.ActivateAdoption(ctx, "a", installKey, alwaysOffline).Problems)
	key := rdb.AdvisoryLockKey("fleet.provider.adoption.activation")
	activate := func() DatabaseReport { return f.ActivateAdoption(ctx, "a", installKey, alwaysOffline) }
	verify := func() DatabaseReport { return f.VerifyAdoption(ctx, "a", installKey) }
	databases := func() DatabaseReport { return f.VerifyDatabases(ctx, Prepared) }
	for _, tc := range []struct {
		name, held string
		run        func() DatabaseReport
		waits      bool
	}{
		{"verify behind an activation", "pg_advisory_lock", verify, true},
		{"database check behind an activation", "pg_advisory_lock", databases, true},
		{"activation behind a verification", "pg_advisory_lock_shared", activate, true},
		{"verify beside a verification", "pg_advisory_lock_shared", verify, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			holder := f.login(t, false)
			_, err := holder.Exec(ctx, "SELECT "+tc.held+"($1)", key)
			require.NoError(t, err)
			done := make(chan DatabaseReport, 1)
			go func() { done <- tc.run() }()
			waiting := func() bool {
				var n int
				return f.fleet.Gorm.Raw("SELECT count(*) FROM pg_locks WHERE locktype='advisory' AND NOT granted AND database=(SELECT oid FROM pg_database WHERE datname=current_database())").Row().Scan(&n) == nil && n == 1
			}
			if tc.waits {
				require.Eventually(t, waiting, 10*time.Second, 20*time.Millisecond)
				require.Empty(t, done)
			} else {
				require.Eventually(t, func() bool { return len(done) == 1 }, 10*time.Second, 20*time.Millisecond)
			}
			require.NoError(t, holder.Close(ctx))
			require.Empty(t, (<-done).Problems)
		})
	}
}

// A closed client does not wait for its server process. One that is already going
// away is not an old provider.
func TestFleetPGInstallWaitsForClosedSessions(t *testing.T) {
	ctx := t.Context()
	f := newInstallFixture(t)
	f.prepare(t)
	leaving := f.login(t, true)
	timer := time.AfterFunc(time.Second, func() { leaving.Close(context.Background()) })
	defer timer.Stop()
	require.Empty(t, f.ActivateAdoption(ctx, "a", installKey, alwaysOffline).Problems)
}

// Each case gives the runtime login a way round the policies that the policies and
// the read proof cannot see.
func TestFleetPGInstallRefusesPolicyBypass(t *testing.T) {
	ctx := t.Context()
	f := newInstallFixture(t)
	f.prepare(t)
	require.Empty(t, f.ActivateAdoption(ctx, "a", installKey, alwaysOffline).Problems)
	role := rdb.QuoteIdentifier(rdb.AreaRoleName(f.Fleet.Database, "fleet"))
	const grants, outside = "fleet runtime privileges differ from this release", "fleet runtime can read relations outside its schema"
	const view = "VIEW public.every_plan AS SELECT * FROM fleet.provider_adoption_plans"
	for _, tc := range []struct{ name, apply, undo, problem string }{
		{"write keys", "GRANT INSERT ON fleet.provider_adoption_keys TO " + role, "REVOKE INSERT ON fleet.provider_adoption_keys FROM " + role, grants},
		{"truncate", "GRANT TRUNCATE ON fleet.provider_adoption_plans TO " + role, "REVOKE TRUNCATE ON fleet.provider_adoption_plans FROM " + role, grants},
		{"edit adoptions", "GRANT UPDATE ON fleet.provider_adoptions TO PUBLIC", "REVOKE UPDATE ON fleet.provider_adoptions FROM PUBLIC", grants},
		{"view in the area", "CREATE VIEW fleet.every_plan AS SELECT * FROM fleet.provider_adoption_plans; GRANT SELECT ON fleet.every_plan TO " + role, "DROP VIEW fleet.every_plan", grants},
		{"owner-run function", "CREATE FUNCTION public.every_plan() RETURNS bigint LANGUAGE sql SECURITY DEFINER AS 'SELECT count(*) FROM fleet.provider_adoption_plans'", "DROP FUNCTION public.every_plan()", grants},
		{"missing grant", "REVOKE DELETE ON fleet.provider_adoption_plans FROM " + role, "GRANT DELETE ON fleet.provider_adoption_plans TO " + role, grants},
		{"another release's grants", "COMMENT ON SCHEMA fleet IS 'devicechain runtime grants digest=" + strings.Repeat("0", 64) + "'", "", grants},
		{"view outside", "CREATE " + view + "; GRANT SELECT ON public.every_plan TO PUBLIC", "DROP VIEW public.every_plan", outside},
		{"materialized view column", "CREATE MATERIALIZED " + view + "; GRANT SELECT (digest) ON public.every_plan TO " + role, "DROP MATERIALIZED VIEW public.every_plan", outside},
		{"table owner", "ALTER TABLE fleet.provider_adoptions OWNER TO CURRENT_USER", "ALTER TABLE fleet.provider_adoptions OWNER TO " + f.Fleet.Database, "provider_adoptions wrong owner"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := f.fleet.Gorm
			var stamp string
			require.NoError(t, db.Raw("SELECT obj_description('fleet'::regnamespace,'pg_namespace')").Row().Scan(&stamp))
			require.NoError(t, db.Exec(tc.apply).Error)
			require.Contains(t, f.VerifyAdoption(ctx, "a", installKey).Problems, tc.problem)
			// Another owner's table refuses the activation's lock before any check.
			require.NotEmpty(t, f.ActivateAdoption(ctx, "a", installKey, alwaysOffline).Problems)
			if tc.undo != "" {
				require.NoError(t, db.Exec(tc.undo).Error)
			}
			require.NoError(t, db.Exec("COMMENT ON SCHEMA fleet IS '"+stamp+"'").Error)
			require.Empty(t, f.VerifyAdoption(ctx, "a", installKey).Problems)
		})
	}
}
