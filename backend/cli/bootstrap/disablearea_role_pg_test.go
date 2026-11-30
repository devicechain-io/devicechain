// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	pgx "github.com/jackc/pgx/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

// The guarded drop of one area's login, against a real PostgreSQL (DCCTL_TEST_POSTGRES_URL; see
// instancedb_test.go). Nothing here can be faked usefully: that DROP ROLE refuses a role that
// still holds a grant in another database, that DROP OWNED BY takes the objects a role owns with
// it, and that a provisioner may act as a role it was granted SET on, are PostgreSQL's.

const disInstance = "dis-a"

// disArea is the area's name; automation is the one area-bound area in the catalog.
const disArea = "automation"

// disFixture provisions an instance database with an area login, then does what the area's
// migration Job does: as the instance's login, creates the area's schema, a table with rows, and
// grants the login its privileges on them.
type disFixture struct {
	t        *testing.T
	su       *pgx.Conn
	prov     *pgx.Conn
	base     *url.URL
	role     string
	rolePass string
}

func newDisFixture(t *testing.T) *disFixture {
	t.Helper()
	ctx := context.Background()
	p, base := withProvisionerAndAreaLogins(t, map[string][]string{disInstance: {disArea}})
	su, _ := superuserConn(t)
	f := &disFixture{t: t, su: su, prov: p, base: base, role: areaRoleName(disInstance, disArea), rolePass: "area-pw"}

	areas := []areaLogin{{Area: disArea, Password: f.rolePass, Limit: 10}}
	if err := ensureInstanceDatabaseAndAreaLogins(ctx, pgxSession{p}, disInstance, "inst-pw", testAdmission, areas); err != nil {
		t.Fatalf("provisioning the instance and the area's login: %v", err)
	}
	f.grantAsMigrationJob()
	return f
}

// owner opens a session on the instance's database as its own login, the way the migration Job does.
func (f *disFixture) owner() *pgx.Conn {
	f.t.Helper()
	c, err := connectAs(f.t, f.base, disInstance, "inst-pw", disInstance)
	if err != nil {
		f.t.Fatalf("signing in to the instance's database as its login: %v", err)
	}
	f.t.Cleanup(func() { c.Close(context.Background()) })
	return c
}

// grantAsMigrationJob creates the area's schema, table and rows and grants the login on them. It
// is run again by a "re-enable", and is idempotent.
func (f *disFixture) grantAsMigrationJob() {
	f.t.Helper()
	ctx := context.Background()
	c := f.owner()
	for _, stmt := range []string{
		`CREATE SCHEMA IF NOT EXISTS "automation"`,
		`CREATE TABLE IF NOT EXISTS "automation".intents (id int primary key, name text)`,
		`INSERT INTO "automation".intents VALUES (1, 'keep-me') ON CONFLICT DO NOTHING`,
		fmt.Sprintf(`GRANT USAGE ON SCHEMA "automation" TO %s`, f.ident()),
		fmt.Sprintf(`GRANT SELECT, INSERT, UPDATE ON "automation".intents TO %s`, f.ident()),
	} {
		if _, err := c.Exec(ctx, stmt); err != nil {
			f.t.Fatalf("%s: %v", stmt, err)
		}
	}
}

// superuserOnInstanceDB is a superuser session on the instance's database, to plant what a person
// with a psql session could.
func (f *disFixture) superuserOnInstanceDB() (*pgx.Conn, error) {
	u := *f.base
	u.Path = "/" + disInstance
	return pgx.Connect(context.Background(), u.String())
}

// open is the production seam's shape: a session as the provisioner on the named database.
func (f *disFixture) open(ctx context.Context, database string, fn func(instanceDBQuerier) error) error {
	c, err := connectAs(f.t, f.base, testProvisioner, "provisioner-pw", database)
	if err != nil {
		return fmt.Errorf("connecting as the provisioner to %s: %w", database, err)
	}
	defer c.Close(context.Background())
	return fn(pgxSession{c})
}

// membersOfTheAreaLogin counts the memberships of the instance's login in the area's login: it is
// made a member for the length of the drop and must not stay one. (The provisioner's own, which
// ending the sessions needs, is not counted: the destroy leaves it too, and DROP ROLE removes it.)
func (f *disFixture) membersOfTheAreaLogin() int {
	f.t.Helper()
	var n int
	if err := f.su.QueryRow(context.Background(), `select count(*) from pg_auth_members where roleid = (select oid from pg_roles where rolname = $1) and member = (select oid from pg_roles where rolname = $2)`, f.role, disInstance).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

func (f *disFixture) ident() string { return pgx.Identifier{f.role}.Sanitize() }

func (f *disFixture) drop() ([]string, error) {
	return dropAreaLoginGuarded(context.Background(), pgxSession{f.prov}, f.open, disInstance, disArea)
}

func (f *disFixture) roleExists() bool {
	f.t.Helper()
	var ok bool
	if err := f.su.QueryRow(context.Background(), `select exists(select 1 from pg_roles where rolname = $1)`, f.role).Scan(&ok); err != nil {
		f.t.Fatal(err)
	}
	return ok
}

func (f *disFixture) canLogin() bool {
	f.t.Helper()
	var ok bool
	if err := f.su.QueryRow(context.Background(), `select rolcanlogin from pg_roles where rolname = $1`, f.role).Scan(&ok); err != nil {
		f.t.Fatal(err)
	}
	return ok
}

// provisionerCanConnect is whether the provisioner holds CONNECT on the instance's database.
func (f *disFixture) provisionerCanConnect() bool {
	f.t.Helper()
	var ok bool
	if err := f.su.QueryRow(context.Background(), `select has_database_privilege($1, $2, 'CONNECT')`, testProvisioner, disInstance).Scan(&ok); err != nil {
		f.t.Fatal(err)
	}
	return ok
}

// rows reads the area's rows as the superuser, so a table whose owner changed still reads.
func (f *disFixture) rows() []string {
	f.t.Helper()
	ctx := context.Background()
	c, err := f.superuserOnInstanceDB()
	if err != nil {
		f.t.Fatal(err)
	}
	defer c.Close(ctx)
	r, err := c.Query(ctx, `select name from "automation".intents order by id`)
	if err != nil {
		f.t.Fatalf("reading the area's rows: %v", err)
	}
	defer r.Close()
	var out []string
	for r.Next() {
		var n string
		if err := r.Scan(&n); err != nil {
			f.t.Fatal(err)
		}
		out = append(out, n)
	}
	if err := r.Err(); err != nil {
		f.t.Fatalf("reading the area's rows: %v", err)
	}
	return out
}

// 🔴 THE HAPPY PATH, AND WHAT SURVIVES IT: the login is gone though it held grants in a database
// dcctl has no session in, the area's schema and rows are exactly as they were, a pooled session
// the pods left open is ended, the provisioner's CONNECT is taken back, and a second drop does
// nothing at all.
func TestTheGuardedDropRemovesTheLoginAndKeepsTheData(t *testing.T) {
	ctx := context.Background()
	f := newDisFixture(t)

	// A pooled session the area's pods opened and a Helm rollout has not yet closed.
	pooled, err := connectAs(t, f.base, f.role, f.rolePass, disInstance)
	if err != nil {
		t.Fatalf("the area's login cannot sign in before the drop: %v", err)
	}
	defer pooled.Close(ctx)

	actions, err := f.drop()
	if err != nil {
		t.Fatalf("dropping the area's login: %v", err)
	}
	if f.roleExists() {
		t.Fatal("the login is still on the store")
	}
	if got := f.rows(); !slices.Equal(got, []string{"keep-me"}) {
		t.Errorf("the area's rows are %v after the drop, want [keep-me]", got)
	}
	if f.provisionerCanConnect() {
		t.Error("the provisioner kept CONNECT on the instance's database after the drop")
	}
	if _, err := pooled.Exec(ctx, "select 1"); err == nil {
		t.Error("a pooled session of the dropped login is still alive")
	}
	for _, want := range []string{"NOLOGIN", "ended 1 session", "removed the privileges", "dropped the database login " + f.role} {
		if !slices.ContainsFunc(actions, func(a string) bool { return strings.Contains(a, want) }) {
			t.Errorf("the actions do not say %q: %v", want, actions)
		}
	}

	// Again: nothing is there, nothing is done.
	if actions, err := f.drop(); err != nil || len(actions) != 0 {
		t.Errorf("a second drop did %v (err %v), want nothing", actions, err)
	}
	if f.provisionerCanConnect() {
		t.Error("a no-op drop gave the provisioner CONNECT")
	}
}

// 🔴🔴 A TABLE OWNED BY THE LOGIN SURVIVES A REFUSED DISABLE. DROP OWNED BY would take the table and
// its rows with the role; the guard refuses first, naming it, and removes nothing. The control is
// the same fixture without the owned table, which the test above drops cleanly.
func TestAnAreaLoginThatOwnsATableIsRefusedAndTheTableSurvives(t *testing.T) {
	ctx := context.Background()
	f := newDisFixture(t)
	suOnDB, err := f.superuserOnInstanceDB()
	if err != nil {
		t.Fatalf("connecting to the instance's database as the superuser: %v", err)
	}
	defer suOnDB.Close(ctx)
	if _, err := suOnDB.Exec(ctx, fmt.Sprintf(`ALTER TABLE "automation".intents OWNER TO %s`, f.ident())); err != nil {
		t.Fatalf("planting an owned table: %v", err)
	}

	// The cheap check the run makes before it takes the area out of the release.
	var own *errAreaLoginOwns
	if err := refuseIfAreaLoginOwns(ctx, pgxSession{f.prov}, f.role); !errors.As(err, &own) || !strings.Contains(err.Error(), disInstance+" (1)") {
		t.Errorf("the precheck returned %v, want a refusal counting one object in %s", err, disInstance)
	}

	actions, err := f.drop()
	if !errors.As(err, &own) {
		t.Fatalf("a login that owns a table returned %v (actions %v), want the ownership refusal", err, actions)
	}
	if !strings.Contains(err.Error(), "automation.intents") || !strings.Contains(err.Error(), "Nothing has been dropped or deleted") {
		t.Errorf("the refusal does not name the table or say nothing was removed: %v", err)
	}
	if !f.roleExists() {
		t.Fatal("a refused drop removed the login")
	}
	if n := f.membersOfTheAreaLogin(); n != 0 {
		t.Errorf("a refused drop left %d role(s) members of the area's login", n)
	}
	if got := f.rows(); !slices.Equal(got, []string{"keep-me"}) {
		t.Fatalf("a refused drop took the table's rows: %v", got)
	}
	if f.provisionerCanConnect() {
		t.Error("a refused drop left the provisioner with CONNECT on the instance's database")
	}
	// Disabled, not deleted: it has been taken out of service and re-enabling restores LOGIN.
	if f.canLogin() {
		t.Error("the login still signs in after a refused disable")
	}
	areas := []areaLogin{{Area: disArea, Password: f.rolePass, Limit: 10}}
	if err := ensureAreaLogins(ctx, pgxSession{f.prov}, disInstance, areas, limitsFor(areas)); err != nil {
		t.Fatalf("re-enabling after a refusal: %v", err)
	}
	if !f.canLogin() {
		t.Error("enabling the area again did not restore LOGIN")
	}
}

func limitsFor(logins []areaLogin) []areaLimit { return limitsOf(logins) }

// A role by the area's name that dcctl's provisioner did not create, or that has more than an
// area's login has, is refused untouched.
func TestTheGuardedDropRefusesALoginThatIsNotDcctlsAreaLogin(t *testing.T) {
	ctx := context.Background()
	t.Run("not created by the provisioner", func(t *testing.T) {
		p, _ := withProvisionerAndAreaLogins(t, map[string][]string{disInstance: {disArea}})
		su, _ := superuserConn(t)
		role := areaRoleName(disInstance, disArea)
		if _, err := su.Exec(ctx, fmt.Sprintf(`CREATE ROLE %s LOGIN PASSWORD 'x'`, pgx.Identifier{role}.Sanitize())); err != nil {
			t.Fatal(err)
		}
		_, err := dropAreaLoginGuarded(ctx, pgxSession{p}, neverOpened, disInstance, disArea)
		if !errors.Is(err, errInstanceDatabaseNotOurs) {
			t.Fatalf("a stranger's role returned %v, want the not-ours refusal", err)
		}
		var login bool
		if err := su.QueryRow(ctx, `select rolcanlogin from pg_roles where rolname = $1`, role).Scan(&login); err != nil || !login {
			t.Errorf("a refused stranger's role was altered: canLogin=%v err=%v", login, err)
		}
	})

	t.Run("a member of another role", func(t *testing.T) {
		f := newDisFixture(t)
		if _, err := f.su.Exec(ctx, fmt.Sprintf(`GRANT %s TO %s`, pgx.Identifier{disInstance}.Sanitize(), f.ident())); err != nil {
			t.Fatal(err)
		}
		_, err := f.drop()
		if !errors.Is(err, errInstanceDatabaseNotOurs) || !f.roleExists() || !f.canLogin() {
			t.Fatalf("a login that is a member of the instance's login: err=%v exists=%v canLogin=%v, want a refusal that touched nothing",
				err, f.roleExists(), f.canLogin())
		}
	})
}

// 🔴 RE-ENABLE COMES BACK WITH THE DATA. After a disable the area is enabled again through the
// ordinary path: the login is created anew, the migration Job's grants are made again, and the
// rows written before the disable are read through the new login.
func TestReEnablingAfterTheDropBringsTheSameRowsBack(t *testing.T) {
	ctx := context.Background()
	f := newDisFixture(t)
	if _, err := f.drop(); err != nil {
		t.Fatal(err)
	}

	areas := []areaLogin{{Area: disArea, Password: "second-pw", Limit: 10}}
	if err := ensureAreaLogins(ctx, pgxSession{f.prov}, disInstance, areas, limitsFor(areas)); err != nil {
		t.Fatalf("creating the login again: %v", err)
	}
	f.grantAsMigrationJob()
	c, err := connectAs(t, f.base, f.role, "second-pw", disInstance)
	if err != nil {
		t.Fatalf("the re-created login cannot sign in: %v", err)
	}
	defer c.Close(ctx)
	var name string
	if err := c.QueryRow(ctx, `select name from "automation".intents where id = 1`).Scan(&name); err != nil || name != "keep-me" {
		t.Errorf("the row written before the disable reads %q (err %v) through the new login", name, err)
	}
}

// 🔴 THE WHOLE CLEANUP, over a real store and a fake cluster: the login is dropped and then the
// four Secrets go, rows kept; and a login that owns a table keeps all four Secrets, with the
// table, so the run can be repeated once the table is dealt with.
func TestCleanupDropsTheLoginThenTheSecretsAndAnOwnedTableKeepsBoth(t *testing.T) {
	ctx := context.Background()
	f := newDisFixture(t)

	st := cleanupState()
	st.Instance = cleanupInstance
	st.KubeContext = "ctx"
	st.Install = &InstallRecord{}
	savedLogin, savedDB := upgradeLoginSession, upgradeDatabaseSession
	t.Cleanup(func() { upgradeLoginSession, upgradeDatabaseSession = savedLogin, savedDB })
	upgradeLoginSession = func(_ context.Context, _ *State, fn func(instanceDBQuerier) error) error {
		return fn(pgxSession{f.prov})
	}
	upgradeDatabaseSession = func(ctx context.Context, _ *State, database string, fn func(instanceDBQuerier) error) error {
		return f.open(ctx, database, fn)
	}
	// The fixture's store knows the instance as dis-a; the cluster side is named for the State's.
	st.Instance = disInstance

	own := instanceOwner(disInstance, testUID)
	st.InstanceUID = testUID
	seed := func(c *fake.Clientset) {
		for _, n := range disabledAreaSecretNames(disInstance, disArea) {
			if err := writeOwnedSecret(ctx, c, own, ownedSecret{Name: n, Namespace: InstanceNamespace(disInstance), Data: map[string]string{"k": "v"}}, time.Now); err != nil {
				t.Fatal(err)
			}
		}
	}
	left := func(c *fake.Clientset) int {
		l, err := c.CoreV1().Secrets(InstanceNamespace(disInstance)).List(ctx, metav1.ListOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return len(l.Items)
	}

	// A login that owns a table: refused, and every Secret is still there.
	suOnDB, err := f.superuserOnInstanceDB()
	if err != nil {
		t.Fatal(err)
	}
	defer suOnDB.Close(ctx)
	if _, err := suOnDB.Exec(ctx, fmt.Sprintf(`ALTER TABLE "automation".intents OWNER TO %s`, f.ident())); err != nil {
		t.Fatal(err)
	}
	c := fake.NewSimpleClientset()
	seed(c)
	if _, err := cleanupDisabledArea(ctx, c, st); err == nil || !strings.Contains(err.Error(), "owns") {
		t.Fatalf("the cleanup over an owned table returned %v, want the ownership refusal", err)
	}
	if n := left(c); n != 4 {
		t.Errorf("a refused cleanup left %d Secrets, want all 4", n)
	}
	if !f.roleExists() {
		t.Error("a refused cleanup dropped the login")
	}

	// The table is moved back to the instance's login; the same run now finishes.
	if _, err := suOnDB.Exec(ctx, fmt.Sprintf(`ALTER TABLE "automation".intents OWNER TO %s`, pgx.Identifier{disInstance}.Sanitize())); err != nil {
		t.Fatal(err)
	}
	actions, err := cleanupDisabledArea(ctx, c, st)
	if err != nil {
		t.Fatalf("the cleanup after the table was moved: %v", err)
	}
	if f.roleExists() || left(c) != 0 {
		t.Errorf("after the cleanup: login exists=%v, Secrets left=%d, want neither", f.roleExists(), left(c))
	}
	if got := f.rows(); !slices.Equal(got, []string{"keep-me"}) {
		t.Errorf("the rows are %v after the cleanup, want [keep-me]", got)
	}
	if len(actions) == 0 {
		t.Error("a cleanup that dropped a login and four Secrets reported no actions")
	}
	// And now there is nothing left: a no-op.
	if actions, err := cleanupDisabledArea(ctx, c, st); err != nil || len(actions) != 0 {
		t.Errorf("a second cleanup did %v (err %v)", actions, err)
	}
}

// 🔴 A GRANT DCCTL CANNOT REVOKE IS SAID, NOT HIDDEN. DROP OWNED only warns when a privilege was made
// by somebody other than the instance's login, and the DROP ROLE after it would then fail with a
// sentence that names nothing. The login is left in place, the membership is taken back, and the
// error says how many grants are in the way.
func TestAGrantMadeByAnotherRoleIsReportedAndTheLoginKept(t *testing.T) {
	ctx := context.Background()
	su, _ := superuserConn(t)
	t.Cleanup(func() { _, _ = su.Exec(ctx, "DROP ROLE IF EXISTS dis_other") }) // after the database is gone
	if _, err := su.Exec(ctx, "DROP ROLE IF EXISTS dis_other"); err != nil {
		t.Fatal(err)
	}
	if _, err := su.Exec(ctx, "CREATE ROLE dis_other"); err != nil {
		t.Fatal(err)
	}
	f := newDisFixture(t)
	sdb, err := f.superuserOnInstanceDB()
	if err != nil {
		t.Fatal(err)
	}
	defer sdb.Close(ctx)
	for _, stmt := range []string{
		`GRANT USAGE ON SCHEMA "automation" TO dis_other WITH GRANT OPTION`,
		`GRANT SELECT ON "automation".intents TO dis_other WITH GRANT OPTION`,
		`SET ROLE dis_other`,
		fmt.Sprintf(`GRANT SELECT ON "automation".intents TO %s`, f.ident()),
		`RESET ROLE`,
	} {
		if _, err := sdb.Exec(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	_, err = f.drop()
	if err == nil || !strings.Contains(err.Error(), "made by a role other than the instance's own login") {
		t.Fatalf("a grant by another role returned %v, want the report", err)
	}
	if !f.roleExists() || f.membersOfTheAreaLogin() != 0 || f.provisionerCanConnect() {
		t.Errorf("after the refusal: login exists=%v members=%d provisioner CONNECT=%v, want true 0 false",
			f.roleExists(), f.membersOfTheAreaLogin(), f.provisionerCanConnect())
	}
}
