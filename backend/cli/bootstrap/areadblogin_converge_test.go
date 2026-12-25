// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"

	pgx "github.com/jackc/pgx/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

// Against a REAL PostgreSQL (DCCTL_TEST_POSTGRES_URL; see instancedb_test.go), named
// TestInstanceDatabase* so hack/migration-diff.sh's -run filter selects them: what the area
// logins' convergence repairs, what the rollout peak refuses, and the bootstrap and upgrade
// steps that hand the Secrets' passwords to the SQL.

// mustConnect connects as role with password, or fails the test with why.
func mustConnect(t *testing.T, base *url.URL, role, password, database, why string) {
	t.Helper()
	c, err := connectAs(t, base, role, password, database)
	if err != nil {
		t.Fatalf("%s: %s cannot connect: %v", why, role, err)
	}
	c.Close(context.Background())
}

// mustNotConnect fails the test if role connects with password.
func mustNotConnect(t *testing.T, base *url.URL, role, password, database, why string) {
	t.Helper()
	if c, err := connectAs(t, base, role, password, database); err == nil {
		c.Close(context.Background())
		t.Fatalf("%s: %s connected", why, role)
	}
}

// passwordIs reports whether the SCRAM verifier the store holds for role is one of password,
// read as the superuser from pg_authid. It is what lets a password test see a repair on a server
// that trusts every TCP connection (the operand image migration-diff also runs against), where
// a connection succeeds with any password and so proves nothing about which one is set.
func passwordIs(t *testing.T, su *pgx.Conn, role, password string) bool {
	t.Helper()
	var v string
	if err := su.QueryRow(context.Background(), `select coalesce(rolpassword, '') from pg_authid where rolname = $1`, role).Scan(&v); err != nil {
		t.Fatalf("reading the verifier of %s: %v", role, err)
	}
	// SCRAM-SHA-256$<iterations>:<salt>$<StoredKey>:<ServerKey>
	var iterations int
	var salt64, keys string
	head, rest, ok := strings.Cut(strings.TrimPrefix(v, "SCRAM-SHA-256$"), "$")
	if !ok || !strings.HasPrefix(v, "SCRAM-SHA-256$") {
		t.Fatalf("%s holds no SCRAM verifier: %q", role, v)
	}
	if n, err := fmt.Sscanf(strings.Replace(head, ":", " ", 1), "%d %s", &iterations, &salt64); n != 2 || err != nil {
		t.Fatalf("%s's verifier head %q does not parse: %v", role, head, err)
	}
	keys = rest
	stored64, _, _ := strings.Cut(keys, ":")
	salt, err := base64.StdEncoding.DecodeString(salt64)
	if err != nil {
		t.Fatal(err)
	}
	salted, err := pbkdf2.Key(sha256.New, password, salt, iterations, sha256.Size)
	if err != nil {
		t.Fatal(err)
	}
	h := hmac.New(sha256.New, salted)
	h.Write([]byte("Client Key"))
	want := sha256.Sum256(h.Sum(nil))
	return base64.StdEncoding.EncodeToString(want[:]) == stored64
}

// 🔴 A LOGIN SWITCHED TO NOLOGIN OUTSIDE dcctl IS RESTORED, NOT RE-PASSWORDED AND REPORTED USABLE.
// The role keeps the provisioner's ADMIN membership and every attribute the refusals look at, so
// before LOGIN was said on the ALTER the convergence succeeded and handed services a login nobody
// can sign in as. Both convergences are run: the bootstrap's (which also restores the instance's
// own login) and the upgrade's no-growth path. The control is the connection that fails while
// the plant stands, so the plant is seen to take.
func TestInstanceDatabaseAreaLoginSwitchedToNologinIsRestored(t *testing.T) {
	ctx := context.Background()
	p, base := withProvisionerAndAreaLogins(t, map[string][]string{"nl-a": {"x"}})
	q := pgxSession{p}
	su, _ := superuserConn(t)
	areas := []areaLogin{{Area: "x", Password: "pw-x", Limit: 10}}
	if err := ensureInstanceDatabaseAndAreaLogins(ctx, q, "nl-a", "inst-pw", testAdmission, areas); err != nil {
		t.Fatal(err)
	}
	role := areaRoleName("nl-a", "x")
	mustConnect(t, base, role, "pw-x", "nl-a", "freshly provisioned")

	plant := func(roles ...string) {
		t.Helper()
		for _, r := range roles {
			if _, err := su.Exec(ctx, "ALTER ROLE "+pgx.Identifier{r}.Sanitize()+" NOLOGIN"); err != nil {
				t.Fatal(err)
			}
			mustNotConnect(t, base, r, map[string]string{role: "pw-x", "nl-a": "inst-pw"}[r], "nl-a", "NOLOGIN planted")
		}
	}

	plant(role, "nl-a")
	if err := ensureInstanceDatabaseAndAreaLogins(ctx, q, "nl-a", "inst-pw", testAdmission, areas); err != nil {
		t.Fatalf("the bootstrap's convergence over a NOLOGIN area login: %v", err)
	}
	mustConnect(t, base, role, "pw-x", "nl-a", "after the bootstrap's convergence")
	mustConnect(t, base, "nl-a", "inst-pw", "nl-a", "after the bootstrap's convergence")

	plant(role)
	if _, err := growInstanceAndAreaLogins(ctx, q, "nl-a", testAdmission, areas, noFence); err != nil {
		t.Fatalf("the upgrade's convergence over a NOLOGIN area login: %v", err)
	}
	mustConnect(t, base, role, "pw-x", "nl-a", "after the upgrade's convergence")
}

// 🔴 A RELEASE THAT SHRINKS THE INSTANCE'S LOGIN WHILE ADDING AN AREA LOGIN IS ADMITTED AT THE
// ROLLOUT'S PEAK, NOT AT ITS STEADY STATE. The instance's login goes 100 -> 40 and an area login of
// 60 appears, on a store with 120 usable: 100 steady fits, but the instance's login is shrunk only
// after the rollout, so for the rollout it holds 100 beside the new 60, and 160 must be refused —
// by the precheck and by the grow — leaving every role and limit as it was. Admitting the
// requested limits instead of the peak (peakAdmission) passes every test that keeps the instance's
// limit fixed; this one fails. The control is the steady state, admitted by the same store.
func TestInstanceDatabaseRolloutPeakRefusesAShrinkingInstanceThatAddsAnAreaLogin(t *testing.T) {
	ctx := context.Background()
	p, _ := withProvisionerAndAreaLogins(t, map[string][]string{"pk-a": {"x"}})
	q := pgxSession{p}
	const budget = 120 + rdbReservedConnections
	if err := ensureInstanceDatabase(ctx, q, "pk-a", "pw", connectionAdmission{Limit: 100, Budget: budget}); err != nil {
		t.Fatal(err)
	}
	admit := connectionAdmission{Limit: 40, Budget: budget}
	areas := []areaLogin{{Area: "x", Password: "pw-x", Limit: 60}}
	role := areaRoleName("pk-a", "x")
	unchanged := func(step string) {
		t.Helper()
		if roleExists(t, q, role) {
			t.Fatalf("the refused %s created the area login", step)
		}
		if got := loginLimit(t, q, "pk-a"); got != 100 {
			t.Fatalf("the refused %s moved the instance's login to %d", step, got)
		}
	}

	// The control: the release's steady state fits.
	if err := admitInstance(ctx, q, "pk-a", admitted(admit, limitsOf(areas))); err != nil {
		t.Fatalf("the steady state (40 + 60 of 120) was refused, so the refusals below say nothing about the peak: %v", err)
	}

	if _, err := checkInstanceAndAreaLoginsResize(ctx, q, "pk-a", admit, limitsOf(areas)); !errors.Is(err, errNoConnectionBudget) {
		t.Fatalf("the precheck admitted a rollout peak of 160 on 120 usable: %v", err)
	}
	unchanged("precheck")
	if _, err := growInstanceAndAreaLogins(ctx, q, "pk-a", admit, areas, noFence); !errors.Is(err, errNoConnectionBudget) {
		t.Fatalf("the grow admitted a rollout peak of 160 on 120 usable: %v", err)
	}
	unchanged("grow")
}

// 🔴 AN UPGRADE THAT CHANGES NO LIMIT STILL PUTS BACK THE SECRET'S PASSWORD. A login re-passworded
// outside dcctl leaves the area's pods unable to sign in, and the ordinary upgrade (nothing grows)
// is the run that repairs it. The planted password works before the upgrade, which is the control
// that the plant took; after it the Secret's works and the planted one does not.
func TestInstanceDatabaseUnchangedUpgradeRepairsAReplacedAreaPassword(t *testing.T) {
	ctx := context.Background()
	p, base := withProvisionerAndAreaLogins(t, map[string][]string{"rp-a": {"x"}})
	q := pgxSession{p}
	checked := serverChecksPasswords(t, base)
	su, _ := superuserConn(t)
	areas := []areaLogin{{Area: "x", Password: "pw-x", Limit: 30}}
	if err := ensureInstanceDatabaseAndAreaLogins(ctx, q, "rp-a", "pw", testAdmission, areas); err != nil {
		t.Fatal(err)
	}
	role := areaRoleName("rp-a", "x")
	if _, err := su.Exec(ctx, "ALTER ROLE "+pgx.Identifier{role}.Sanitize()+" PASSWORD 'planted-pw'"); err != nil {
		t.Fatal(err)
	}
	if !passwordIs(t, su, role, "planted-pw") || passwordIs(t, su, role, "pw-x") {
		t.Fatal("the planted password did not take")
	}
	if checked {
		mustConnect(t, base, role, "planted-pw", "rp-a", "the planted password, before the upgrade")
		mustNotConnect(t, base, role, "pw-x", "rp-a", "the Secret's password, before the upgrade")
	}

	have, err := growInstanceAndAreaLogins(ctx, q, "rp-a", testAdmission, areas, noFence)
	if err != nil || have != testAdmission.Limit {
		t.Fatalf("an upgrade asking for nothing new: have %d, err %v", have, err)
	}
	if loginLimit(t, q, role) != 30 || loginLimit(t, q, "rp-a") != testAdmission.Limit {
		t.Fatal("an upgrade asking for nothing new moved a limit")
	}
	if !passwordIs(t, su, role, "pw-x") || passwordIs(t, su, role, "planted-pw") {
		t.Fatal("an upgrade asking for nothing new left the planted password in place of the Secret's")
	}
	mustConnect(t, base, role, "pw-x", "rp-a", "the Secret's password, after the upgrade")
	if checked {
		mustNotConnect(t, base, role, "planted-pw", "rp-a", "the planted password, after the upgrade")
	}
}

// orchestrationState is an instance running user-management and the stand-in area-bound
// dashboard-management, its area logins' Secrets in c.
func orchestrationState(t *testing.T, instance string, c *fake.Clientset, provisioner *pgx.Conn) *State {
	t.Helper()
	standInAreaBound(t, standInArea)
	prev := areaDatabaseLogins
	t.Cleanup(func() { areaDatabaseLogins = prev })
	areaDatabaseLogins = func(ctx context.Context, st *State, want []areaLimit) ([]areaLogin, error) {
		return ensureAreaDatabaseSecrets(ctx, c, st, want)
	}
	useTestFenceProvisioner(t, provisioner)
	st := mintState(t)
	st.Instance = instance
	st.Profile = ""
	st.EnabledAreas = []string{"user-management", standInArea}
	st.Install = &InstallRecord{Outputs: InstallOutputs{Rdb: ClusterRdb{MaxConnections: 600}}}
	return st
}

func useTestFenceProvisioner(t *testing.T, provisioner *pgx.Conn) {
	t.Helper()
	openFence := fenceProvisionerSession
	t.Cleanup(func() { fenceProvisionerSession = openFence })
	fenceProvisionerSession = func(ctx context.Context, _ *State, _ ClusterRdb, database string, fn func(instanceDBQuerier) error) error {
		cfg := provisioner.Config()
		cfg.Database = database
		conn, err := pgx.ConnectConfig(ctx, cfg)
		if err != nil {
			return err
		}
		defer conn.Close(context.Background())
		return fn(pgxSession{conn})
	}
}

// secretPassword is the password the area's database Secret holds, as the area's pods read it.
func secretPassword(t *testing.T, c *fake.Clientset, st *State, area string) string {
	t.Helper()
	settleStringDataLikeAnAPIServer(t, c)
	s, err := c.CoreV1().Secrets(InstanceNamespace(st.Instance)).Get(context.Background(),
		areaDatabaseSecretName(st.Instance, area), metav1.GetOptions{})
	if err != nil {
		t.Fatalf("reading the database Secret of area %s: %v", area, err)
	}
	pw := string(s.Data[secretKeyPassword])
	if pw == "" {
		t.Fatalf("the database Secret of area %s holds no password", area)
	}
	return pw
}

// 🔴 THE BOOTSTRAP STEP GIVES THE AREA LOGIN ITS SECRET'S PASSWORD. provisionInstanceDatabase, not
// its SQL helper, driven with an area-bound relational area: the need is sized, the area's Secret
// minted, and the login it names made with the Secret's password and the need's limit. Reverting
// the step to the instance-only helper leaves every helper test green; this one finds no login.
func TestInstanceDatabaseBootstrapStepGivesAreaLoginsTheirSecretsPasswords(t *testing.T) {
	ctx := context.Background()
	const inst = "ob-a"
	p, base := withProvisionerAndAreaLogins(t, map[string][]string{inst: append([]string{standInArea, "fence-own", "fence-ops", "fence-reg"}, stagedWriterKeys...)})
	q := pgxSession{p}
	su, _ := superuserConn(t)
	c := fake.NewClientset()
	st := orchestrationState(t, inst, c, p)
	prev := provisionLoginSession
	t.Cleanup(func() { provisionLoginSession = prev })
	provisionLoginSession = func(_ context.Context, _ *State, _ ClusterRdb, fn func(instanceDBQuerier) error) error { return fn(q) }

	need, err := instanceConnectionNeed(st)
	if err != nil || len(need.Areas) != 1 {
		t.Fatalf("the stand-in did not make an area login: need %+v, err %v", need, err)
	}
	if err := provisionInstanceDatabase(ctx, st, st.Install.Outputs.Rdb); err != nil {
		t.Fatal(err)
	}
	requireNoRolloutFenceInTheDatabase(t, su, inst)
	// The first raise creates the fence, under its NOLOGIN owner.
	if err := installRolloutFence(ctx, st, st.Install.Outputs.Rdb); err != nil {
		t.Fatal(err)
	}
	var canLogin, passwordless bool
	var limit int
	if err := su.QueryRow(ctx, `SELECT rolcanlogin, rolpassword IS NULL, rolconnlimit
		FROM pg_authid WHERE rolname = $1`, areaRoleName(inst, "fence-own")).Scan(&canLogin, &passwordless, &limit); err != nil {
		t.Fatal(err)
	}
	if canLogin || !passwordless || limit != -1 {
		t.Fatalf("fence owner has LOGIN=%t, passwordless=%t, connection limit=%d", canLogin, passwordless, limit)
	}
	for key, want := range map[string]int{"fence-ops": 2, "fence-reg": 1} {
		role := areaRoleName(inst, key)
		if got := loginLimit(t, q, role); got != want {
			t.Errorf("%s has connection limit %d, want %d", key, got, want)
		}
		password := secretPassword(t, c, st, key)
		if !passwordIs(t, su, role, password) {
			t.Errorf("%s does not hold its Secret's password", key)
		}
	}
	role := areaRoleName(inst, standInArea)
	if !roleExists(t, q, role) {
		t.Fatalf("the bootstrap step made no login for area %s", standInArea)
	}
	if got := loginLimit(t, q, role); got != need.Areas[0].Limit {
		t.Errorf("the area login's limit is %d, want the need's %d", got, need.Areas[0].Limit)
	}
	if got := loginLimit(t, q, inst); got != need.Instance {
		t.Errorf("the instance's login's limit is %d, want the need's %d", got, need.Instance)
	}
	// Each login holds its own Secret's password and not the other's, read from the verifiers: on
	// a trust-auth server (the operand image) any password connects, so a connection alone would
	// pass with the wrong one.
	areaPw, instPw := secretPassword(t, c, st, standInArea), st.Credentials.RDBInstancePassword
	if !passwordIs(t, su, role, areaPw) || passwordIs(t, su, role, instPw) {
		t.Fatal("the area login does not hold its own Secret's password")
	}
	if !passwordIs(t, su, inst, instPw) || passwordIs(t, su, inst, areaPw) {
		t.Fatal("the instance's login does not hold its own Secret's password")
	}
	mustConnect(t, base, role, areaPw, inst, "with its Secret's password")
	mustConnect(t, base, inst, instPw, inst, "the instance's login")
	if serverChecksPasswords(t, base) {
		mustNotConnect(t, base, role, "certainly-not-its-password", inst, "the area login, with a wrong password")
		mustNotConnect(t, base, inst, "certainly-not-its-password", inst, "the instance's login, with a wrong password")
	}
}

// 🔴 THE UPGRADE'S BRACKET GIVES THE AREA LOGIN ITS SECRET'S PASSWORD BEFORE THE ROLLOUT, AND
// LOWERS ITS LIMIT AFTER IT. resizeUpgradeLogin, through rolloutWithLoginResize, over an area login
// left by an earlier release at 60 with a password that is not the Secret's: inside the rollout
// the login takes the Secret's password (and not the old one) and still holds 60; after it, the
// need's limit. Reverting the grow to the instance-only helper fails the first; dropping the area
// shrink fails the second.
func TestInstanceDatabaseUpgradeBracketGivesAreaLoginsTheirSecretsPasswordsAndShrinksAfter(t *testing.T) {
	ctx := context.Background()
	const inst = "ou-a"
	p, base := withProvisionerAndAreaLogins(t, map[string][]string{inst: append([]string{standInArea, "fence-own", "fence-ops", "fence-reg"}, stagedWriterKeys...)})
	q := pgxSession{p}
	checked := serverChecksPasswords(t, base)
	su, _ := superuserConn(t)
	c := fake.NewClientset()
	st := orchestrationState(t, inst, c, p)
	restore := upgradeLoginSession
	t.Cleanup(func() { upgradeLoginSession = restore })
	upgradeLoginSession = func(_ context.Context, _ *State, fn func(instanceDBQuerier) error) error { return fn(q) }

	need, err := instanceConnectionNeed(st)
	if err != nil || len(need.Areas) != 1 || need.Areas[0].Limit >= 60 {
		t.Fatalf("the stand-in's area login needs %+v (err %v); this test needs it under 60", need, err)
	}
	admit := connectionAdmission{Limit: need.Instance, Budget: 600}
	if err := ensureInstanceDatabaseAndAreaLogins(ctx, q, inst, "pw", admit,
		[]areaLogin{{Area: standInArea, Password: "old-pw", Limit: 60}}); err != nil {
		t.Fatal(err)
	}
	role := areaRoleName(inst, standInArea)

	captureStdout(t, func() { err = precheckUpgradeLogin(ctx, st) })
	if err != nil {
		t.Fatalf("the precheck refused an upgrade the store has room for: %v", err)
	}
	// The rollout's checks report through its error, not through t, while stdout is captured.
	rolled := false
	captureStdout(t, func() {
		err = rolloutWithLoginResize(ctx, st, func() error {
			rolled = true
			pw := secretPassword(t, c, st, standInArea)
			if c, err := connectAs(t, base, role, pw, inst); err != nil {
				return fmt.Errorf("inside the rollout the area login does not take its Secret's password: %w", err)
			} else {
				c.Close(ctx)
			}
			if !passwordIs(t, su, role, pw) || passwordIs(t, su, role, "old-pw") {
				return errors.New("inside the rollout the area login holds the earlier release's password, not its Secret's")
			}
			if c, err := connectAs(t, base, role, "old-pw", inst); checked && err == nil {
				c.Close(ctx)
				return errors.New("inside the rollout the area login still takes the earlier release's password")
			} else if err == nil {
				c.Close(ctx)
			}
			if got := loginLimit(t, q, role); got != 60 {
				return fmt.Errorf("inside the rollout the area login holds %d; it keeps 60 until the rollout is over", got)
			}
			return nil
		})
	})
	if err != nil || !rolled {
		t.Fatalf("the bracket: rolled %t, err %v", rolled, err)
	}
	requireNoRolloutFenceInTheDatabase(t, su, inst)
	if got := loginLimit(t, q, role); got != need.Areas[0].Limit {
		t.Fatalf("after the rollout the area login holds %d, want the need's %d", got, need.Areas[0].Limit)
	}
	mustConnect(t, base, role, secretPassword(t, c, st, standInArea), inst, "after the rollout")
}

// requireNoRolloutFenceInTheDatabase: install and upgrade create nothing of the rollout fence in
// the instance's database. A Pod of an earlier release may still be running then: a verify-only
// one refuses to start beside a definer routine it has not approved, and the tenant purge refuses
// a table it cannot classify. The first raise creates the fence, once no such Pod remains
// (activateRolloutFence).
func requireNoRolloutFenceInTheDatabase(t *testing.T, su *pgx.Conn, instance string) {
	t.Helper()
	ctx := context.Background()
	cfg := su.Config().Copy()
	cfg.Database = instance
	c, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(ctx)
	var schemas, definers int
	if err := c.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM pg_namespace WHERE nspname = 'dc_rollout_fence'),
		(SELECT count(*) FROM pg_proc WHERE prosecdef)`).Scan(&schemas, &definers); err != nil {
		t.Fatal(err)
	}
	if schemas != 0 || definers != 0 {
		t.Fatalf("install or upgrade created the rollout fence (%d schema, %d SECURITY DEFINER routines); "+
			"only the first raise creates it", schemas, definers)
	}
}
