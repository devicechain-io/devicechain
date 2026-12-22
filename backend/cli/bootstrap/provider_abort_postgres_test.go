// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/devicechain-io/dc-user-management/providerdb"
	pgx "github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
)

// The abort's production proof, nothingSwitched, against a REAL PostgreSQL:
// both provider databases behind verified TLS, migrated by dcctl's own
// migration path, the provider realm seeded, the adoption verifier prepared
// and activated, and the bootstrap receipt final. The proof logs in with the
// current passwords, verifies the runtime grants, the bootstrap receipt, the
// adoption key and the signer, and runs the decision under the credential's
// hold. Each case then changes one thing the way a switch would and checks
// that the same proof, as the abort runs it after its aborting CAS, refuses.
//
// Scope: the receipt stays at draining, so this test calls the proof the
// way abort does, before its CAS (with a decision) and after it (without),
// but never runs the CAS or abort itself. That abort calls the proof again
// after the CAS, before anything it cannot take back, is shown against the
// fake database by TestProviderRotateAbortRecheck and the interruption
// tests.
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
	store, err := secrets.NewFromConfig(ctx, config.SecretsConfiguration{RootKey: testRootKey}, um.db)
	require.NoError(t, err)
	accounts, grants := run.operators(store, "fingerprint")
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
		key: testRootKey, fp: "fingerprint",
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
// it commits. Signing has none: its read waits on the realm lock instead.
func (a *abortPostgres) switchLock() string {
	switch a.credential {
	case "identity-db":
		return fmt.Sprintf("SELECT pg_advisory_xact_lock(%d)", rdb.AdvisoryLockKey("fleet.provider.password.user-management"))
	case "fleet-db":
		return fmt.Sprintf("SELECT pg_advisory_xact_lock(%d)", rdb.AdvisoryLockKey("fleet.provider.password.fleet"))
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
	if a.credential == "adoption" {
		lock += " NOWAIT"
	}
	tx := a.superuserTx(t, a.credential)
	defer tx.Rollback(context.Background())
	if a.credential == "adoption" {
		// Only lock_not_available proves the row was locked: any other
		// error (or none) is not evidence of the hold.
		_, err := tx.Exec(t.Context(), lock)
		require.True(t, rdb.IsLockNotAvailable(err), "the project row was not locked while the decision ran: %v", err)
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
		accounts.BeforeCommit = func(context.Context) error { return nil }
		old := a.x.r.fence.lifecycle.state.Rotation.OldSigner
		kid, done, err := accounts.ProviderSigner(ctx, "rotate-abort", old, false, true)
		require.NoError(t, err)
		require.True(t, done)
		require.NotEqual(t, old, kid)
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
