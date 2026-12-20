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
	"strings"
	"sync"
	"testing"

	"github.com/devicechain-io/dc-fleet/internal/pgtest"
	"github.com/devicechain-io/dc-fleet/schema"
	"github.com/devicechain-io/dc-microservice/rdb"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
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
			"CREATE ROLE " + owner + " LOGIN PASSWORD '" + d.OwnerPassword + "'",
			"CREATE ROLE " + runtime + " LOGIN PASSWORD '" + d.RuntimePassword + "'",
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
	return installFixture{InstallDatabases{target(um, "user-management"), target(f, "fleet"), ca}, um, f}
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
	owner := f.Fleet.Database
	role := owner + "_fleet"
	require.NoError(t, f.um.Gorm.Exec("COMMENT ON DATABASE "+f.Identity.Database+" IS '"+f.Identity.Marker+"'").Error)
	require.NoError(t, f.fleet.Gorm.Exec("COMMENT ON DATABASE "+owner+" IS '"+f.Fleet.Marker+"'").Error)
	require.NoError(t, f.fleet.Gorm.Exec("CREATE SCHEMA fleet").Error)
	db := f.fleet.ConnectArea(t, "fleet")
	require.NoError(t, gormigrate.New(db, gormigrate.DefaultOptions, schema.Migrations).Migrate())
	for _, q := range []string{
		"GRANT USAGE ON SCHEMA fleet TO " + owner + ", " + role,
		"ALTER TABLE provider_adoption_plans OWNER TO " + owner,
		"ALTER TABLE provider_adoptions OWNER TO " + owner,
		"GRANT SELECT ON provider_adoption_keys TO " + owner + ", " + role,
		"GRANT SELECT ON provider_adoption_plans TO " + role,
		"INSERT INTO provider_projects(id) VALUES ('a')",
	} {
		require.NoError(t, db.Exec(q).Error)
	}
	hash := sha256.Sum256([]byte(installKey))
	require.NoError(t, db.Exec("INSERT INTO provider_adoption_keys (project_id,key_hash) VALUES ('a', ?)", hash[:]).Error)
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
	// Interrupt the proof after both activations commit.
	role := f.Fleet.Database + "_fleet"
	require.NoError(t, db.Exec("REVOKE SELECT ON "+plans+" FROM "+role).Error)
	interrupted := activate()
	require.Equal(t, "enabled, proof pending", interrupted.State)
	require.Contains(t, interrupted.Problems, "unscoped adoption read failed")
	require.NoError(t, db.Exec("GRANT SELECT ON "+plans+" TO "+role).Error)
	require.Contains(t, verify().Problems, "adoption probe pair incomplete or cleanup pending")
	checks := 0
	overlap := f.ActivateAdoption(ctx, "a", installKey, func(context.Context) bool {
		checks++
		return checks == 1
	})
	require.Contains(t, overlap.Problems, "provider writers returned during adoption proof")
	for range 2 {
		r := activate()
		require.Empty(t, r.Problems)
		require.Equal(t, "adoption verified", r.State)
		require.Empty(t, verify().Problems)
	}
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
	proof := func() []string {
		var r DatabaseReport
		adoptionCheck{project: "a", key: installKey}.prove(ctx, owner, runtime, &r)
		return r.Problems
	}
	require.Empty(t, proof())
	require.Empty(t, f.VerifyAdoption(ctx, "a", installKey).Problems)
	require.NoError(t, db.Exec("CREATE POLICY extra ON fleet.provider_adoption_plans USING (true)").Error)
	require.Contains(t, f.VerifyAdoption(ctx, "a", installKey).Problems, "provider_adoption_plans missing or unexpected policy")
	wide := proof()
	require.Contains(t, wide, "foreign adoption plans visible")
	require.Contains(t, wide, "unscoped adoption read failed")
	require.NoError(t, db.Exec("DROP POLICY extra ON fleet.provider_adoption_plans").Error)
	require.NoError(t, db.Exec("ALTER POLICY adoption_project ON fleet.provider_adoption_plans USING (false)").Error)
	require.Contains(t, proof(), "own adoption plans not visible")
	require.NoError(t, db.Exec("ALTER TABLE fleet.provider_adoptions DISABLE ROW LEVEL SECURITY").Error)
	require.Contains(t, proof(), "runtime row security inactive")
}
