// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-fleet/provider"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/providerdb"
	pgx "github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/release"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
)

// databaseHarness is an install harness whose plan and operator Secret name real databases.
func databaseHarness(t *testing.T, target providerPlan, inputs map[string][]byte) *installHarness {
	t.Helper()
	h := newInstallHarness(t)
	if ca := inputs["db-ca.crt"]; len(ca) > 0 {
		file := filepath.Join(t.TempDir(), "upgrade-ca.crt")
		require.NoError(t, os.WriteFile(file, ca, 0600))
		t.Setenv("PGSSLROOTCERT", file)
	}
	h.p = target
	h.p.Managed = []managedTrust{}
	h.o.ExternalPins, h.o.ExternalCA = "", ""
	plan, err := json.Marshal(h.p)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(h.o.Plan, plan, 0600))
	operator := h.secret(t, "fleet-provider-operator")
	maps.Copy(operator.Data, inputs)
	operator.Data["plan"] = []byte(h.p.digest())
	require.NoError(t, h.k.Tracker().Update(v1.SchemeGroupVersion.WithResource("secrets"), operator, h.p.Namespace))
	require.NoError(t, h.run(t))
	return h
}

func upgradeWithDatabases(t *testing.T, target providerPlan, inputs map[string][]byte) (*rolloutFixture, *providerUpgrade) {
	t.Helper()
	f := installedUpgrade(t, databaseHarness(t, target, inputs))
	f.r.o.Operation, f.r.o.TemporaryFile = "upgrade", ""
	upgrade, err := f.prepare("check-logging", f.r.img, nil, f.upgradeDB)
	require.NoError(t, err)
	f.r.verify = f.r.prepared
	f.r.adoption = func(context.Context, map[string][]byte, string) provider.DatabaseReport {
		t.Fatal("upgrade used install adoption")
		return provider.DatabaseReport{}
	}
	return f, upgrade
}

// Even without a PostgreSQL server, prove that preflight reaches the
// owner connection and cannot pass via the install adoption hook.
func TestProviderUpgradeOwnerPreflight(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	defer listener.Close()
	var dialed atomic.Bool
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			dialed.Store(true)
			conn.Close()
		}
	}()
	p := validProviderPlan()
	p.Identity.Host, p.Identity.Port = "127.0.0.1", uint16(listener.Addr().(*net.TCPAddr).Port)
	p.Fleet.Host, p.Fleet.Port = p.Identity.Host, p.Identity.Port
	f, upgrade := upgradeWithDatabases(t, p, providerTestInputs())
	require.ErrorIs(t, upgrade.inspect(t.Context()), errProviderDB)
	require.True(t, dialed.Load())
	require.Empty(t, f.writes)
}

// Publish through the production database verification: custody, adoption,
// finalization and the enrolled first operator, all on the real server. Then
// repeat install on the live console, with a healthy realm and a failing one.
func TestProviderPublicationPostgres(t *testing.T) {
	ctx := t.Context()
	var h *installHarness
	a := newAbortPostgresUnder(t, "signing", func(a *abortPostgres) (string, string) {
		// The realm is sealed under the root key of the harness's own escrow.
		h = databaseHarness(t, a.plan, a.inputs)
		key, fp, err := providerEscrow(h.o.Escrow, h.o.PassphraseFile, a.plan.binding(), false)
		require.NoError(t, err)
		return key, fp
	})
	f := newRolloutFixture(t, h)
	f.checks = func(ctx context.Context, final bool) error {
		if f.r.phase == providerObserverPhase {
			// The fixture's pods exist from the start, so the offline proof
			// cannot hold. TestFleetPGInstallActivation covers it.
			return nil
		}
		return f.r.prepared(ctx, final)
	}

	db, err := connectAs(t, a.base, a.base.User.Username(), passwordOf(a.base), a.um)
	require.NoError(t, err)
	defer db.Close(context.Background())
	exec := func(sql string, args ...any) {
		t.Helper()
		tag, err := db.Exec(ctx, sql, args...)
		require.NoError(t, err)
		require.EqualValues(t, 1, tag.RowsAffected(), sql)
	}
	schema := rdb.QuoteIdentifier(providerdb.Area)

	require.ErrorContains(t, f.runFor(3*time.Second), "first provider enrollment not verified")
	require.NoError(t, f.r.exposure(ctx, 0))

	exec("UPDATE "+schema+".iam_identities SET enabled = true WHERE email = $1", a.plan.First)
	exec("DELETE FROM " + schema + ".provider_enrollments")
	exec("INSERT INTO "+schema+".iam_mfa_factors (identity_id, kind, state, secret_name, last_step, failed_count, created_at, confirmed_at) SELECT id, $1, $2, 'seed', 0, 0, now(), now() FROM "+schema+".iam_identities WHERE email = $3",
		iam.MfaKindTotp, iam.MfaStateActive, a.plan.First)
	um, fleet, err := a.plan.connections(a.inputs)
	require.NoError(t, err)
	require.NoError(t, um.connect(ctx))
	run := &providerRun{p: a.plan, um: um, fleet: fleet, operator: "operator"}
	accounts, _ := run.operators(nil, a.x.fp)
	require.NoError(t, accounts.VerifyAccount(ctx, true), "enrolled operator")
	run.close()

	require.NoError(t, f.runFor(3*time.Second), "publication")
	require.NoError(t, f.r.exposure(ctx, 2))
	require.Equal(t, completedPhase, f.r.fence.lifecycle.state.Operation.Phase)

	writes := len(f.writes)
	require.NoError(t, f.runFor(3*time.Second), "recheck")
	require.Len(t, f.writes, writes)
	require.NoError(t, f.r.exposure(ctx, 2))

	// The first operator's present account is not part of the publication.
	exec("UPDATE "+schema+".iam_mfa_factors SET state = $1", iam.MfaStatePending)
	require.ErrorContains(t, f.runFor(3*time.Second), "first provider enrollment not verified")
	require.Len(t, f.writes, writes)
	require.NoError(t, f.r.exposure(ctx, 2))
	exec("UPDATE "+schema+".iam_mfa_factors SET state = $1", iam.MfaStateActive)

	// A database that does not answer proves nothing.
	_, err = a.super.Exec(ctx, "ALTER DATABASE "+rdb.QuoteIdentifier(a.fleet)+" ALLOW_CONNECTIONS false")
	require.NoError(t, err)
	require.ErrorContains(t, f.runFor(3*time.Second), "left both routes in place")
	require.Len(t, f.writes, writes)
	require.NoError(t, f.r.exposure(ctx, 2))
	_, err = a.super.Exec(ctx, "ALTER DATABASE "+rdb.QuoteIdentifier(a.fleet)+" ALLOW_CONNECTIONS true")
	require.NoError(t, err)

	// Row security read as off does. Install would already have stopped
	// before the lease. This is the recheck behind it.
	owner, err := connectAs(t, a.base, a.base.User.Username(), passwordOf(a.base), a.fleet)
	require.NoError(t, err)
	_, err = owner.Exec(ctx, "ALTER TABLE fleet.provider_adoptions DISABLE ROW LEVEL SECURITY")
	require.NoError(t, err)
	require.NoError(t, owner.Close(ctx))
	require.ErrorContains(t, f.runFor(3*time.Second), "row security is partially enabled")
	require.NoError(t, f.r.exposure(ctx, 0))
}

// Exercise the handoff's actual target-only check with the same migrated
// databases and finalized realm as the abort proof. Neither a later ID
// nor a hole may be accepted or repaired, on either connection.
func TestProviderHandoffPostgres(t *testing.T) {
	a := newAbortPostgres(t, "signing")
	ctx := t.Context()
	r := &providerRollout{p: a.plan, last: &release.Release{Version: 8}, fence: &providerInstallFence{lifecycle: &providerLifecycle{}}}
	verify := func() error {
		run := *a.x.run
		run.o.Request = r.o.Request
		var err error
		run.um, run.fleet, err = a.plan.connections(a.inputs)
		require.NoError(t, err)
		return r.verifyUpgradedDatabases(ctx, &run, a.x.key, a.x.fp)
	}
	// Exercise the upgrade branch with the actual owner connections,
	// release contracts and VerifyUpgradeAdoption, never the install hook.
	f, upgrade := upgradeWithDatabases(t, a.plan, a.inputs)
	role := rdb.QuoteIdentifier(rdb.AreaRoleName(a.fleet, "fleet"))
	_, err := a.super.Exec(ctx, "ALTER ROLE "+role+" SET log_parameter_max_length = 64")
	require.NoError(t, err)
	require.ErrorContains(t, upgrade.inspect(ctx), "unsafe PostgreSQL setting log_parameter_max_length.")
	require.Empty(t, f.writes)
	_, err = a.super.Exec(ctx, "ALTER ROLE "+role+" SET log_parameter_max_length = 0")
	require.NoError(t, err)

	// ROW EXCLUSIVE is compatible with a read snapshot, but not the
	// rotation writer's EXCLUSIVE lock.
	tx := a.superuserTx(t, "signing")
	_, err = tx.Exec(ctx, "LOCK TABLE "+rdb.QuoteIdentifier(providerdb.Area)+".provider_realms IN ROW EXCLUSIVE MODE")
	require.NoError(t, err)
	before, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	ctx = before
	for _, kind := range []string{"uninstall", "install"} {
		r.o.Operation, r.o.Request = kind, kind+"-after-upgrade"
		require.NoError(t, verify())
		require.Equal(t, a.x.r.fence.lifecycle.state.Rotation.OldSigner, r.signer)
	}
	// The ordinary uninstall also only reads. Neither the realm nor
	// the account may be locked for update.
	um, fleet, err := a.plan.connections(a.inputs)
	require.NoError(t, err)
	run := &providerRun{p: a.plan, um: um, fleet: fleet, operator: "operator"}
	require.NoError(t, um.connect(ctx))
	accounts, _ := run.operators(nil, a.x.fp)
	require.NoError(t, accounts.VerifyAccount(ctx, false))
	run.close()
	require.NoError(t, tx.Rollback(ctx))
	ctx = t.Context()
	for _, d := range []struct{ name, area string }{{a.um, providerdb.Area}, {a.fleet, "fleet"}} {
		t.Run(d.area, func(t *testing.T) {
			db, err := connectAs(t, a.base, a.base.User.Username(), passwordOf(a.base), d.name)
			require.NoError(t, err)
			defer db.Close(context.Background())
			schema := rdb.QuoteIdentifier(d.area)
			table := schema + "." + rdb.QuoteIdentifier(rdb.MigrationTableName(d.area))
			var id, stamp string
			require.NoError(t, db.QueryRow(ctx, "SELECT id FROM "+table+" ORDER BY id DESC LIMIT 1").Scan(&id))
			require.NoError(t, db.QueryRow(ctx, "SELECT obj_description(oid, 'pg_namespace') FROM pg_namespace WHERE nspname=$1", d.area).Scan(&stamp))
			exec := func(sql string, args ...any) {
				t.Helper()
				_, err := db.Exec(ctx, sql, args...)
				require.NoError(t, err)
			}
			exec("DELETE FROM "+table+" WHERE id=$1", id)
			require.ErrorIs(t, verify(), errProviderDB, "missing ID")
			exec("INSERT INTO "+table+" (id) VALUES ($1)", id) // would conflict after a migration
			require.NoError(t, verify())
			exec("INSERT INTO " + table + " (id) VALUES ('zz-unknown')")
			require.ErrorIs(t, verify(), errProviderDB, "unknown ID")
			exec("DELETE FROM " + table + " WHERE id='zz-unknown'")
			require.NoError(t, verify())
			pair := "dcctl-backup-v1:" + a.plan.binding() + ":" + strings.Repeat("a", 32)
			for _, value := range []string{"NULL", "'wrong grant stamp'", "'" + stamp + "x'", "'" + pair + "'"} {
				exec("COMMENT ON SCHEMA " + schema + " IS " + value)
				err := verify()
				require.ErrorIs(t, err, errProviderDB, "grant stamp %s", value)
				require.ErrorContains(t, err, "quarantine external grants")
			}
			if d.area == "fleet" {
				// The relevant part of an older, finalized backup is its
				// external grant and pair marker. Revoke on the live database,
				// then replay those saved rows and comment at the same endpoint.
				const grants = "fleet.provider_project_grants"
				const columns = " (project_id,issuer,subject,incarnation,permission)"
				exec("INSERT INTO "+grants+columns+" VALUES ($1,$2,$3,$4,$5)", a.plan.Project,
					"https://external.example.org", "former-user", provider.ExternalIdentityIncarnationPrefix+"external", provider.PermissionRead)
				exec("CREATE TEMP TABLE saved_grants AS SELECT project_id,issuer,subject,incarnation,permission FROM " + grants + " WHERE subject='former-user'")
				exec("COMMENT ON SCHEMA " + schema + " IS '" + stamp + "'")
				tag, err := db.Exec(ctx, "DELETE FROM "+grants+" WHERE subject='former-user'")
				require.NoError(t, err)
				require.EqualValues(t, 1, tag.RowsAffected())
				require.NoError(t, verify())
				exec("INSERT INTO " + grants + columns + " SELECT * FROM saved_grants")
				exec("COMMENT ON SCHEMA " + schema + " IS '" + pair + "'")
				require.ErrorContains(t, verify(), "quarantine external grants")
				exec("DELETE FROM " + grants + " WHERE subject='former-user'")
			}
			exec("COMMENT ON SCHEMA " + schema + " IS '" + strings.ReplaceAll(stamp, "'", "''") + "'")
			require.NoError(t, verify())
		})
	}
	r.signer = "different"
	require.ErrorIs(t, verify(), errCustody)
}

// The abort's production proof, nothingSwitched, against a REAL PostgreSQL:
// both provider databases behind verified TLS, migrated by dcctl's own
// migration path, the provider realm seeded, the adoption verifier prepared
// and activated, and the bootstrap receipt final. The proof logs in with the
// current passwords, verifies the runtime grants, the bootstrap receipt, the
// adoption key and the signer, and runs the decision under the credential's
// hold. Each case then changes one thing the way a switch would and checks
// that the same proof, as the abort runs it after its aborting CAS, refuses.
//
// Most cases call the proof directly. Signing also runs a successor abort
// during the writer's final pre-commit callback, after releasing its lease.
//
// Runs with DCCTL_TEST_POSTGRES_URL (a superuser URL), in the migration
// matrix's dcctl stage, which fails a skip.
func TestProviderAbortProofPostgres(t *testing.T) {
	for _, credential := range []string{"identity-db", "fleet-db", "adoption", "signing"} {
		t.Run(credential, func(t *testing.T) {
			a := newAbortPostgres(t, credential)
			ctx := t.Context()

			if credential == "fleet-db" {
				// Rotation checks the password before the adoption proof.
				// Both paths must still name the unsafe logging setting.
				role := rdb.QuoteIdentifier(rdb.AreaRoleName(a.fleet, "fleet"))
				_, err := a.super.Exec(ctx, "ALTER ROLE "+role+" SET log_parameter_max_length = 64")
				require.NoError(t, err)
				a.x.next = map[string][]byte{"fleet-runtime": []byte("unused-candidate-password")}
				require.ErrorContains(t, a.x.database(ctx, false), "log_parameter_max_length_on_error")
				require.ErrorIs(t, a.x.nothingSwitched(ctx, nil), errParameterLogging)
				a.x.next = nil
				_, err = a.super.Exec(ctx, "ALTER ROLE "+role+" SET log_parameter_max_length = 0")
				require.NoError(t, err)
			}

			// Nothing switched: the decision runs, inside the hold.
			decided := false
			require.NoError(t, a.x.nothingSwitched(ctx, func(context.Context) error {
				decided = true
				a.requireHeld(t)
				return nil
			}))
			require.True(t, decided)
			// The recheck after the CAS (no decision) passes too.
			require.NoError(t, a.x.nothingSwitched(ctx, nil))

			// A switch still open holds its lock: the abort reports contention.
			if lock := a.switchLock(); lock != "" {
				tx := a.superuserTx(t, credential)
				_, err := tx.Exec(ctx, lock)
				require.NoError(t, err)
				require.ErrorIs(t, a.x.nothingSwitched(ctx, func(context.Context) error { t.Fatal("decided while a switch was open"); return nil }), errAbortLocked)
				require.NoError(t, tx.Rollback(ctx))
				require.NoError(t, a.x.nothingSwitched(ctx, nil))
			}

			// The switch lands: the same proof refuses, before and after a CAS.
			a.switchCredential(t)
			if credential == "signing" {
				a.checkSigningPublication(t)
			}
			require.ErrorIs(t, a.x.nothingSwitched(ctx, func(context.Context) error { t.Fatal("decided over a switched credential"); return nil }), errAbortRefused)
			require.ErrorIs(t, a.x.nothingSwitched(ctx, nil), errAbortRefused)
		})
	}
}

type abortPostgres struct {
	x          *rotationRun
	credential string
	super      *pgx.Conn
	base       *url.URL
	um, fleet  string // database names
	inputs     map[string][]byte
	plan       providerPlan
	adoption   string
}

func newAbortPostgres(t *testing.T, credential string) *abortPostgres {
	return newAbortPostgresUnder(t, credential, func(*abortPostgres) (string, string) { return testRootKey, "fingerprint" })
}

// custody names the root key that seals the realm and its escrow fingerprint,
// once the plan and the database passwords are known.
func newAbortPostgresUnder(t *testing.T, credential string, custody func(*abortPostgres) (key, fingerprint string)) *abortPostgres {
	super, base := superuserConn(t)
	ctx := t.Context()
	suffix := strings.ToLower(rand.Text()[:10])
	a := &abortPostgres{credential: credential, super: super, base: base, um: "pabortum" + suffix, fleet: "pabortfl" + suffix}
	port, ca := abortTLS(t, base)
	dir := t.TempDir()
	caFile := filepath.Join(dir, "db-ca.crt")
	require.NoError(t, os.WriteFile(caFile, ca, 0600))
	t.Setenv("PGSSLROOTCERT", caFile)

	a.plan = validProviderPlan()
	a.plan.Identity = providerDatabase{"127.0.0.1", a.um, port}
	a.plan.Fleet = providerDatabase{"127.0.0.1", a.fleet, port}
	key := make([]byte, 32)
	_, err := rand.Read(key)
	require.NoError(t, err)
	a.adoption = hex.EncodeToString(key)
	a.inputs = providerTestInputs()
	a.inputs["db-ca.crt"] = ca
	a.inputs["adoption-keys.json"] = []byte(fmt.Sprintf("{%q:%q}", a.plan.Project, a.adoption))
	for _, d := range []struct{ name, area, prefix string }{{a.um, providerdb.Area, "identity"}, {a.fleet, "fleet", "fleet"}} {
		owner, runtime := d.name, rdb.QuoteIdentifier(rdb.AreaRoleName(d.name, d.area))
		for i, q := range []string{
			"CREATE ROLE " + owner + " LOGIN PASSWORD '" + string(a.inputs[d.prefix+"-owner"]) + "'",
			"CREATE ROLE " + runtime + " LOGIN PASSWORD '" + string(a.inputs[d.prefix+"-runtime"]) + "'",
			"ALTER ROLE " + owner + " SET log_parameter_max_length = 0",
			"ALTER ROLE " + owner + " SET log_parameter_max_length_on_error = 0",
			"ALTER ROLE " + runtime + " SET log_parameter_max_length = 0",
			"ALTER ROLE " + runtime + " SET log_parameter_max_length_on_error = 0",
			"CREATE DATABASE " + owner + " OWNER " + owner,
			"REVOKE ALL ON DATABASE " + owner + " FROM PUBLIC",
			"GRANT CONNECT ON DATABASE " + owner + " TO " + runtime,
		} {
			_, err := super.Exec(ctx, q)
			require.NoError(t, abortSetupError(owner, i, err))
		}
		t.Cleanup(func() {
			ctx := context.Background()
			_, _ = super.Exec(ctx, "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1", d.name)
			_, _ = super.Exec(ctx, "DROP DATABASE IF EXISTS "+owner)
			for _, role := range []string{runtime, owner} {
				_, _ = super.Exec(ctx, "DROP ROLE IF EXISTS "+role)
			}
		})
		// Some server images put an extension in template1. The provider
		// databases must be empty.
		c, err := connectAs(t, base, base.User.Username(), passwordOf(base), d.name)
		require.NoError(t, err)
		_, err = c.Exec(ctx, "DROP EXTENSION IF EXISTS timescaledb CASCADE")
		require.NoError(t, err)
		require.NoError(t, c.Close(ctx))
	}
	requireProviderPasswords(t, super, a.um, a.fleet)
	root, fingerprint := custody(a)

	// Install as dcctl does: migrate both databases through their owners,
	// seed the realm, prepare and activate the adoption verifier, finalize.
	um, fleet, err := a.plan.connections(a.inputs)
	require.NoError(t, err)
	run := &providerRun{o: ProviderOptions{Operation: "bootstrap", Request: "install"}, p: a.plan, um: um, fleet: fleet, operator: "operator", inputs: a.inputs}
	for _, d := range []*providerConnection{um, fleet} {
		require.NoError(t, d.connect(ctx))
		require.NoError(t, d.migrate(ctx, a.plan.Issuer, providerSecrets{}), d.area)
		require.NoError(t, d.verify(ctx), d.area)
	}
	store, err := secrets.NewFromConfig(ctx, config.SecretsConfiguration{RootKey: root}, um.db)
	require.NoError(t, err)
	accounts, grants := run.operators(store, fingerprint)
	require.NoError(t, accounts.Seed(ctx, "install", "temporary-password-0123456789", false))
	hash, err := providerAdoption(a.inputs["adoption-keys.json"], a.plan.Project)
	require.NoError(t, err)
	require.NoError(t, grants.Prepare(ctx, hash, false))
	require.NoError(t, grants.Finalize(ctx, a.plan.First, "incarnation"))
	kid, done, err := accounts.ProviderSigner(ctx, "rotate-abort", "", false, false)
	require.NoError(t, err)
	require.False(t, done)
	run.close()
	// Activation refuses any other runtime session, so it runs last, alone.
	report := a.plan.installDatabases(a.inputs).ActivateAdoption(ctx, a.plan.Project, a.adoption, func(context.Context) bool { return true })
	require.Empty(t, report.Problems, report.State)

	o := ProviderRotateOptions{Credential: credential}
	o.Request = "rotate-abort"
	state := providerReceipt{Rotation: &providerRotation{Credential: credential, OldSigner: kid, Step: "draining"}}
	a.x = &rotationRun{
		r:   &providerRollout{p: a.plan, fence: &providerInstallFence{lifecycle: &providerLifecycle{state: state}}},
		o:   o,
		run: &providerRun{o: ProviderOptions{Request: "rotate-abort"}, p: a.plan, operator: "operator", inputs: a.inputs},
		key: root, fp: fingerprint,
	}
	return a
}

// Neither the statement nor the server diagnostic is safe to print.
func abortSetupError(database string, step int, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("provider database %s setup step %d failed", database, step+1)
}

func TestProviderAbortSetupRedaction(t *testing.T) {
	err := abortSetupError("fixture", 1, fmt.Errorf("CREATE ROLE test PASSWORD '%s'", providerDryRunCanary))
	require.ErrorContains(t, err, "fixture")
	require.NotContains(t, err.Error(), providerDryRunCanary)
}

func (a *abortPostgres) checkSigningPublication(t *testing.T) {
	ctx := t.Context()
	s := &a.x.r.fence.lifecycle.state
	s.Rotation.Step = "retiring"
	require.NoError(t, a.x.database(ctx, false))
	c, err := connectAs(t, a.base, a.base.User.Username(), passwordOf(a.base), a.fleet)
	require.NoError(t, err)
	defer c.Close(context.Background())
	_, err = c.Exec(ctx, `INSERT INTO fleet.provider_browser_states
		(flow_id,issuer_kind,subject,expires_at,retain_till)
		VALUES ('new-login','builtin','operator',now()+interval '1 hour',now()+interval '1 hour')`)
	require.NoError(t, err)
	require.ErrorIs(t, a.x.database(ctx, false), errRotateDB, "before publication the drain is mandatory")
	s.Rotation.Step = "retired"
	for _, phase := range []string{"publishing", "withdrawing", "private"} {
		s.Operation.Phase = phase
		require.NoError(t, a.x.database(ctx, false), phase)
	}
	var live bool
	require.NoError(t, c.QueryRow(ctx, "SELECT ended_at IS NULL FROM fleet.provider_browser_states WHERE flow_id='new-login'").Scan(&live))
	require.True(t, live)
}

func passwordOf(u *url.URL) string {
	p, _ := u.User.Password()
	return p
}

// switchLock is the statement an open switch of this credential holds until
// it commits. The signer writer takes EXCLUSIVE on the realm table.
func (a *abortPostgres) switchLock() string {
	switch a.credential {
	case "identity-db":
		return fmt.Sprintf("SELECT pg_advisory_xact_lock(%d)", rdb.AdvisoryLockKey("fleet.provider.password.user-management"))
	case "fleet-db":
		return fmt.Sprintf("SELECT pg_advisory_xact_lock(%d)", rdb.AdvisoryLockKey("fleet.provider.password.fleet"))
	case "signing":
		return "LOCK TABLE " + rdb.QuoteIdentifier(providerdb.Area) + ".provider_realms IN EXCLUSIVE MODE"
	case "adoption":
		return fmt.Sprintf("SELECT 1 FROM fleet.provider_projects WHERE id = '%s' FOR UPDATE", a.plan.Project)
	}
	return ""
}

func (a *abortPostgres) database(credential string) string {
	if credential == "identity-db" || credential == "signing" {
		return a.um
	}
	return a.fleet
}

// superuserTx opens a transaction in the database a switch of this
// credential writes, as a session other than the abort's.
func (a *abortPostgres) superuserTx(t *testing.T, credential string) pgx.Tx {
	c, err := connectAs(t, a.base, a.base.User.Username(), passwordOf(a.base), a.database(credential))
	require.NoError(t, err)
	t.Cleanup(func() { c.Close(context.Background()) })
	tx, err := c.Begin(t.Context())
	require.NoError(t, err)
	return tx
}

// requireHeld checks, from another session, that the credential's switch
// lock is held while the decision runs.
func (a *abortPostgres) requireHeld(t *testing.T) {
	lock := a.switchLock()
	if lock == "" {
		return
	}
	lock = strings.Replace(lock, "pg_advisory_xact_lock", "pg_try_advisory_xact_lock", 1)
	if a.credential == "adoption" || a.credential == "signing" {
		lock += " NOWAIT"
	}
	tx := a.superuserTx(t, a.credential)
	defer tx.Rollback(context.Background())
	if a.credential == "adoption" || a.credential == "signing" {
		// Only lock_not_available proves contention: any other
		// error (or none) is not evidence of the hold.
		_, err := tx.Exec(t.Context(), lock)
		require.True(t, rdb.IsLockNotAvailable(err), "the switch was not excluded while the decision ran: %v", err)
		return
	}
	var free bool
	require.NoError(t, tx.QueryRow(t.Context(), lock).Scan(&free))
	require.False(t, free, "the advisory lock was free while the decision ran")
}

// switchCredential changes the credential as its switch would, committed.
func (a *abortPostgres) switchCredential(t *testing.T) {
	ctx := t.Context()
	switch a.credential {
	case "identity-db", "fleet-db":
		area := providerdb.Area
		if a.credential == "fleet-db" {
			area = "fleet"
		}
		_, err := a.super.Exec(ctx, "ALTER ROLE "+rdb.QuoteIdentifier(rdb.AreaRoleName(a.database(a.credential), area))+" PASSWORD 'switched-password-0123456789'")
		require.NoError(t, err)
	case "adoption":
		next := sha256.Sum256([]byte(strings.Repeat("b", 64)))
		c, err := connectAs(t, a.base, a.base.User.Username(), passwordOf(a.base), a.fleet)
		require.NoError(t, err)
		defer c.Close(context.Background())
		old := sha256.Sum256([]byte(a.adoption))
		tag, err := c.Exec(ctx, "UPDATE fleet.provider_adoption_keys SET key_hash = $1 WHERE project_id = $2 AND key_hash = $3", next[:], a.plan.Project, old[:])
		require.NoError(t, err)
		require.EqualValues(t, 1, tag.RowsAffected())
	case "signing":
		um, fleet, err := a.plan.connections(a.inputs)
		require.NoError(t, err)
		run := &providerRun{p: a.plan, um: um, fleet: fleet, operator: "operator", inputs: a.inputs}
		defer run.close()
		require.NoError(t, um.connect(ctx))
		store, err := secrets.NewFromConfig(ctx, config.SecretsConfiguration{RootKey: testRootKey}, um.db)
		require.NoError(t, err)
		accounts, _ := run.operators(store, "fingerprint")
		// The last lease check succeeded, then the lease ended with the
		// writer still in flight. Run a successor abort synchronously in
		// this gap so COMMIT can only land after both proofs have returned.
		ca := os.Getenv("PGSSLROOTCERT")
		g := newAbortRig(t, "signing")
		g.drive("before-commit")
		t.Setenv("PGSSLROOTCERT", ca)
		var abortErr error
		accounts.BeforeCommit = func(ctx context.Context) error {
			fence := g.f.r.fence
			require.NoError(t, fence.claim.ConfirmHeldFor(ctx, fenceWriteWindow))
			require.NoError(t, fence.claim.ReleaseChecked(ctx))
			require.NoError(t, fence.acquire(ctx, g.o.Context))
			x := g.aborter()
			x.unswitched = a.x.nothingSwitched
			deadline, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			abortErr = x.inspect(deadline)
			if abortErr == nil {
				abortErr = x.held(deadline)
			}
			return nil
		}
		old := a.x.r.fence.lifecycle.state.Rotation.OldSigner
		kid, done, err := accounts.ProviderSigner(ctx, "rotate-abort", old, false, true)
		require.NoError(t, err)
		require.True(t, done)
		require.NotEqual(t, old, kid)
		require.ErrorIs(t, abortErr, errAbortLocked)
		require.Equal(t, "draining", g.state().Rotation.Step)
		require.NotContains(t, g.events, "receipt restoring")
		for _, name := range g.staged() {
			g.requireSecret(name, types.UID(name))
		}
	}
}

// abortTLS terminates PostgreSQL's SSLRequest with a certificate for
// 127.0.0.1 and forwards everything after the handshake to the server, so
// the production client verifies a real certificate against a plaintext
// test server. It returns the port and the CA in PEM.
func abortTLS(t *testing.T, base *url.URL) (uint16, []byte) {
	server := httptest.NewTLSServer(nil)
	server.Close()
	conf := server.TLS.Clone()
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	var wg sync.WaitGroup
	t.Cleanup(func() { l.Close(); wg.Wait() })
	wg.Add(1)
	go func() {
		defer wg.Done()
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
				secure := tls.Server(client, conf)
				if secure.Handshake() != nil {
					return
				}
				db, err := net.Dial("tcp", base.Host)
				if err != nil {
					return
				}
				defer db.Close()
				go func() { io.Copy(db, secure); db.Close() }()
				io.Copy(secure, db)
			}()
		}
	}()
	return uint16(l.Addr().(*net.TCPAddr).Port), ca
}

// requireProviderPasswords makes the server ask for a password on the two
// provider databases when it trusts host connections, as one CI image does.
// The provider refuses a server that does not ask.
func requireProviderPasswords(t *testing.T, super *pgx.Conn, um, fleet string) {
	ctx := context.Background() // the cleanup writes too
	var hba string
	require.NoError(t, super.QueryRow(ctx, "SELECT pg_read_file(current_setting('hba_file'))").Scan(&hba))
	line := fmt.Sprintf("host %s,%s %s,\"%s\",%s,%s all scram-sha-256\n", um, fleet, um, rdb.AreaRoleName(um, providerdb.Area), fleet, rdb.AreaRoleName(fleet, "fleet"))
	write := func(content string) {
		tx, err := super.Begin(ctx)
		require.NoError(t, err)
		defer tx.Rollback(context.Background())
		var id uint32
		require.NoError(t, tx.QueryRow(ctx, "SELECT lo_from_bytea(0, convert_to($1, 'UTF8'))", content).Scan(&id))
		_, err = tx.Exec(ctx, "SELECT lo_export($1::oid, current_setting('hba_file'))", id)
		require.NoError(t, err)
		_, err = tx.Exec(ctx, "SELECT lo_unlink($1::oid)", id)
		require.NoError(t, err)
		require.NoError(t, tx.Commit(ctx))
		// A line the server cannot parse is ignored on reload, leaving trust.
		var bad int
		require.NoError(t, super.QueryRow(ctx, "SELECT count(*) FROM pg_hba_file_rules WHERE error IS NOT NULL").Scan(&bad))
		require.Zero(t, bad, "pg_hba.conf does not parse")
		_, err = super.Exec(ctx, "SELECT pg_reload_conf()")
		require.NoError(t, err)
	}
	// Registered before the write, which can fail the test part way: the
	// line comes out again either way, and the lock is never left held.
	t.Cleanup(func() {
		hbaMu.Lock()
		defer hbaMu.Unlock()
		var now string
		if super.QueryRow(context.Background(), "SELECT pg_read_file(current_setting('hba_file'))").Scan(&now) == nil && strings.Contains(now, line) {
			write(strings.Replace(now, line, "", 1))
		}
	})
	hbaMu.Lock()
	defer hbaMu.Unlock()
	write(line + hba)
}

var hbaMu sync.Mutex
