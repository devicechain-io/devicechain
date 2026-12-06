// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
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
// still holds a grant in another database, that a REVOKE by the grantor takes a column's
// privilege with its table's, how the server spells an object's kind and identity, and that a
// provisioner may act as a role it was granted SET on, are PostgreSQL's.
//
// 🔴 EVERY TEST HERE IS NAMED TestInstanceDatabase*, AND THAT IS HOW IT RUNS AT ALL. The one CI
// step with a PostgreSQL for these (hack/migration-diff.sh) selects by that name, and lists each
// of them as a test that must have passed; under another name they skip in every job.

const disInstance = "dis-a"

// disArea is the area's name; automation is the one area-bound area in the catalog.
const disArea = "automation"

// requirePostgres skips a test whose subtests each build their own fixture, so the skip is the
// parent's and not one per subtest.
func requirePostgres(t *testing.T) {
	t.Helper()
	if os.Getenv(testPostgresURLEnv) == "" {
		t.Skipf("%s is not set; the per-instance database checks need a real PostgreSQL", testPostgresURLEnv)
	}
}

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

// grantAsMigrationJob creates the area's schema, table, sequence and rows and grants the login on
// them, the kinds of grant the real Job makes (core/rdb grants.go): USAGE on the schema, a
// table's privileges, a COLUMN's, and USAGE on a sequence. It is run again by a "re-enable", and
// is idempotent.
func (f *disFixture) grantAsMigrationJob() {
	f.t.Helper()
	ctx := context.Background()
	c := f.owner()
	for _, stmt := range []string{
		`CREATE SCHEMA IF NOT EXISTS "automation"`,
		`CREATE TABLE IF NOT EXISTS "automation".intents (id int primary key, name text, note text)`,
		`CREATE SEQUENCE IF NOT EXISTS "automation".intents_seq`,
		`INSERT INTO "automation".intents VALUES (1, 'keep-me') ON CONFLICT DO NOTHING`,
		fmt.Sprintf(`GRANT USAGE ON SCHEMA "automation" TO %s`, f.ident()),
		fmt.Sprintf(`GRANT SELECT, INSERT ON "automation".intents TO %s`, f.ident()),
		fmt.Sprintf(`GRANT UPDATE (name) ON "automation".intents TO %s`, f.ident()),
		fmt.Sprintf(`GRANT USAGE ON SEQUENCE "automation".intents_seq TO %s`, f.ident()),
	} {
		if _, err := c.Exec(ctx, stmt); err != nil {
			f.t.Fatalf("%s: %v", stmt, err)
		}
	}
}

// superuserOnInstanceDB is a superuser session on the instance's database, to plant what a person
// with a psql session could.
func (f *disFixture) superuserOnInstanceDB() *pgx.Conn {
	f.t.Helper()
	u := *f.base
	u.Path = "/" + disInstance
	c, err := pgx.Connect(context.Background(), u.String())
	if err != nil {
		f.t.Fatalf("connecting to the instance's database as the superuser: %v", err)
	}
	f.t.Cleanup(func() { c.Close(context.Background()) })
	return c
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

// membersOfTheAreaLogin counts the memberships of the instance's login in the area's login. This
// build never makes it one, and a membership something else left must not survive a drop, a
// refusal or an enable. (The provisioner's own, which ending the sessions needs, is not counted:
// the destroy leaves it too, and DROP ROLE removes it.)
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

// holdsItsGrants is whether the area's login still holds what the migration Job granted it: the
// table's SELECT, the column's UPDATE and the sequence's USAGE.
func (f *disFixture) holdsItsGrants() bool {
	f.t.Helper()
	var sel, col, seq bool
	if err := f.superuserOnInstanceDB().QueryRow(context.Background(), `select
		has_table_privilege($1, '"automation".intents', 'SELECT'),
		has_column_privilege($1, '"automation".intents', 'name', 'UPDATE'),
		has_sequence_privilege($1, '"automation".intents_seq', 'USAGE')`, f.role).Scan(&sel, &col, &seq); err != nil {
		f.t.Fatal(err)
	}
	return sel && col && seq
}

// plantWhatAKilledDisableLeaves puts the store where a disable-area killed in the middle of its
// drop leaves it: the login NOLOGIN, dcctl's provisioner holding CONNECT on the instance's
// database, and the instance's login a member of the area's (which an earlier build of the
// command granted for the length of the drop).
func (f *disFixture) plantWhatAKilledDisableLeaves() {
	f.t.Helper()
	ctx := context.Background()
	db := pgx.Identifier{disInstance}.Sanitize()
	q := pgxSession{f.prov}
	if _, err := q.Exec(ctx, "ALTER ROLE "+f.ident()+" NOLOGIN"); err != nil {
		f.t.Fatal(err)
	}
	if err := asInstanceLogin(ctx, q, db, disInstance, "GRANT CONNECT ON DATABASE "+db+" TO "+pgx.Identifier{testProvisioner}.Sanitize()); err != nil {
		f.t.Fatal(err)
	}
	if _, err := q.Exec(ctx, fmt.Sprintf("GRANT %s TO %s WITH INHERIT TRUE", f.ident(), db)); err != nil {
		f.t.Fatal(err)
	}
	if !f.provisionerCanConnect() || f.membersOfTheAreaLogin() != 1 || f.canLogin() {
		f.t.Fatalf("the leftover state was not planted: provisioner CONNECT=%v members=%d canLogin=%v",
			f.provisionerCanConnect(), f.membersOfTheAreaLogin(), f.canLogin())
	}
}

// rows reads the area's rows as the superuser, so a table whose owner changed still reads.
func (f *disFixture) rows() []string {
	f.t.Helper()
	ctx := context.Background()
	r, err := f.superuserOnInstanceDB().Query(ctx, `select name from "automation".intents order by id`)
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
func TestInstanceDatabaseDisableDropsTheAreaLoginAndKeepsTheData(t *testing.T) {
	ctx := context.Background()
	f := newDisFixture(t)

	// A pooled session the area's pods opened and a Helm rollout has not yet closed.
	pooled, err := connectAs(t, f.base, f.role, f.rolePass, disInstance)
	if err != nil {
		t.Fatalf("the area's login cannot sign in before the drop: %v", err)
	}
	defer pooled.Close(ctx)
	if !f.holdsItsGrants() {
		t.Fatal("the fixture's login does not hold the grants the drop is meant to revoke")
	}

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
	// The database, the schema, the table (its column grant with it) and the sequence.
	for _, want := range []string{"NOLOGIN", "ended 1 session", "held on 4 object(s)", "dropped the database login " + f.role} {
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

// 🔴🔴 A TABLE OWNED BY THE LOGIN SURVIVES A REFUSED DISABLE, and so does every privilege: the
// refusal rolls its transaction back. Nothing in the path could drop the table (no statement in
// it drops an object), and the guard refuses first, naming it. The control is the same fixture
// without the owned table, which the test above drops cleanly.
func TestInstanceDatabaseDisableRefusesAnAreaLoginThatOwnsATable(t *testing.T) {
	ctx := context.Background()
	f := newDisFixture(t)
	if _, err := f.superuserOnInstanceDB().Exec(ctx, fmt.Sprintf(`ALTER TABLE "automation".intents OWNER TO %s`, f.ident())); err != nil {
		t.Fatalf("planting an owned table: %v", err)
	}

	// The cheap check the run makes before it takes the area out of the release: nothing has moved.
	var own *errAreaLoginOwns
	err := refuseIfAreaLoginOwns(ctx, pgxSession{f.prov}, f.role)
	if !errors.As(err, &own) || !strings.Contains(err.Error(), disInstance+" (1)") {
		t.Errorf("the precheck returned %v, want a refusal counting one object in %s", err, disInstance)
	} else if !strings.Contains(err.Error(), "Nothing has been changed") || strings.Contains(err.Error(), "NOLOGIN") {
		t.Errorf("the precheck's refusal, made before anything moved, says: %v", err)
	}

	// A membership something else left: a refusal takes it back too.
	if _, err := f.prov.Exec(ctx, fmt.Sprintf("GRANT %s TO %s WITH INHERIT TRUE", f.ident(), pgx.Identifier{disInstance}.Sanitize())); err != nil {
		t.Fatal(err)
	}

	actions, err := f.drop()
	if !errors.As(err, &own) {
		t.Fatalf("a login that owns a table returned %v (actions %v), want the ownership refusal", err, actions)
	}
	// 🔴 IT SAYS WHAT CHANGED. By now the login is NOLOGIN, so "nothing has been changed" would be false.
	for _, want := range []string{"automation.intents", "switched to NOLOGIN", "no object, row, login or Secret has been dropped or deleted"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), "Nothing has been") {
		t.Errorf("the refusal of a drop that switched the login to NOLOGIN claims nothing happened: %v", err)
	}
	if !slices.ContainsFunc(actions, func(a string) bool { return strings.Contains(a, "NOLOGIN") }) {
		t.Errorf("the actions of a refused drop do not carry the NOLOGIN it made: %v", actions)
	}
	if !f.roleExists() {
		t.Fatal("a refused drop removed the login")
	}
	if !f.holdsItsGrants() {
		t.Error("a refused drop took privileges from the login: its transaction was not rolled back")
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
func TestInstanceDatabaseDisableRefusesALoginThatIsNotDcctlsAreaLogin(t *testing.T) {
	requirePostgres(t)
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
func TestInstanceDatabaseReEnablingAfterADisableBringsTheSameRowsBack(t *testing.T) {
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
// area's Secrets go, rows kept; and a login that owns a table keeps all the Secrets, with the
// table, so the run can be repeated once the table is dealt with.
func TestInstanceDatabaseDisableCleanupDropsTheLoginThenTheSecrets(t *testing.T) {
	ctx := context.Background()
	f := newDisFixture(t)

	st := cleanupState()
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
	names := disabledAreaSecretNames(disInstance, disArea)
	seed := func(c *fake.Clientset) {
		for _, n := range names {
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
	suOnDB := f.superuserOnInstanceDB()
	if _, err := suOnDB.Exec(ctx, fmt.Sprintf(`ALTER TABLE "automation".intents OWNER TO %s`, f.ident())); err != nil {
		t.Fatal(err)
	}
	c := fake.NewSimpleClientset()
	seed(c)
	if _, err := cleanupDisabledArea(ctx, c, st); err == nil || !strings.Contains(err.Error(), "owns") {
		t.Fatalf("the cleanup over an owned table returned %v, want the ownership refusal", err)
	}
	if n := left(c); n != len(names) {
		t.Errorf("a refused cleanup left %d Secrets, want all %d", n, len(names))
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
		t.Error("a cleanup that dropped a login and the area's Secrets reported no actions")
	}
	// And now there is nothing left: a no-op.
	if actions, err := cleanupDisabledArea(ctx, c, st); err != nil || len(actions) != 0 {
		t.Errorf("a second cleanup did %v (err %v)", actions, err)
	}
}

// 🔴 A GRANT DCCTL CANNOT REVOKE IS SAID, NOT HIDDEN. A REVOKE only warns when a privilege was made
// by somebody other than the instance's login, and the DROP ROLE after it would then fail with a
// sentence that names nothing. The login is left in place with every privilege it had (the
// transaction is rolled back), the CONNECT is taken back, and the error says how many grants
// are in the way.
func TestInstanceDatabaseDisableReportsAGrantMadeByAnotherRole(t *testing.T) {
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
	sdb := f.superuserOnInstanceDB()
	for _, stmt := range []string{
		`GRANT USAGE ON SCHEMA "automation" TO dis_other WITH GRANT OPTION`,
		`GRANT DELETE ON "automation".intents TO dis_other WITH GRANT OPTION`,
		`SET ROLE dis_other`,
		fmt.Sprintf(`GRANT DELETE ON "automation".intents TO %s`, f.ident()),
		`RESET ROLE`,
	} {
		if _, err := sdb.Exec(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	_, err := f.drop()
	if err == nil || !strings.Contains(err.Error(), "made by a role other than the instance's own login") {
		t.Fatalf("a grant by another role returned %v, want the report", err)
	}
	if !f.roleExists() || f.membersOfTheAreaLogin() != 0 || f.provisionerCanConnect() || !f.holdsItsGrants() {
		t.Errorf("after the refusal: login exists=%v members=%d provisioner CONNECT=%v holds its grants=%v, want true 0 false true",
			f.roleExists(), f.membersOfTheAreaLogin(), f.provisionerCanConnect(), f.holdsItsGrants())
	}
}

// 🔴 EVERY KIND OF OBJECT THE REVOKE IS BUILT FOR, AS THIS SERVER SPELLS IT. The statements are
// built from the kind and identity pg_identify_object answers, so whether "ROUTINE s.f(integer)"
// or "TYPE s.d" is a statement the server accepts is the server's to say. A view, a
// materialized view, a function, a procedure and a domain are granted to the login beside the
// fixture's schema, table and sequence, and the drop still ends with the login gone.
func TestInstanceDatabaseDisableRevokesEveryKindOfGrantItKnows(t *testing.T) {
	ctx := context.Background()
	f := newDisFixture(t)
	c := f.owner()
	for _, stmt := range []string{
		`CREATE VIEW "automation".intent_names AS SELECT name FROM "automation".intents`,
		`CREATE MATERIALIZED VIEW "automation".intent_count AS SELECT count(*) AS n FROM "automation".intents`,
		`CREATE FUNCTION "automation".one(a integer, b text) RETURNS integer LANGUAGE sql AS 'select 1'`,
		`CREATE PROCEDURE "automation".noop() LANGUAGE sql AS 'select 1'`,
		`CREATE DOMAIN "automation".short AS text`,
		`CREATE TABLE "automation"."Odd ""Name" (id int)`,
		fmt.Sprintf(`GRANT SELECT ON "automation".intent_names, "automation".intent_count, "automation"."Odd ""Name" TO %s`, f.ident()),
		fmt.Sprintf(`GRANT EXECUTE ON FUNCTION "automation".one(integer, text) TO %s`, f.ident()),
		fmt.Sprintf(`GRANT EXECUTE ON PROCEDURE "automation".noop() TO %s`, f.ident()),
		fmt.Sprintf(`GRANT USAGE ON DOMAIN "automation".short TO %s`, f.ident()),
	} {
		if _, err := c.Exec(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	actions, err := f.drop()
	if err != nil {
		t.Fatalf("dropping a login granted on every kind of object: %v", err)
	}
	if f.roleExists() {
		t.Fatal("the login is still on the store")
	}
	// The fixture's four, and the six made here.
	if !slices.ContainsFunc(actions, func(a string) bool { return strings.Contains(a, "held on 10 object(s)") }) {
		t.Errorf("the actions do not count ten objects: %v", actions)
	}
	if got := f.rows(); !slices.Equal(got, []string{"keep-me"}) {
		t.Errorf("the area's rows are %v after the drop, want [keep-me]", got)
	}
}

// 🔴 A KIND WITH NO REVOKE IS REFUSED BY NAME, WITH NOTHING REVOKED. A privilege on a language is
// not one dcctl or the migration Job grants, and this build has no statement for it; guessing
// one, or skipping it, would end in a DROP ROLE that fails without saying why.
func TestInstanceDatabaseDisableRefusesAPrivilegeItHasNoRevokeFor(t *testing.T) {
	ctx := context.Background()
	f := newDisFixture(t)
	if _, err := f.superuserOnInstanceDB().Exec(ctx, fmt.Sprintf(`GRANT USAGE ON LANGUAGE plpgsql TO %s`, f.ident())); err != nil {
		t.Fatal(err)
	}
	_, err := f.drop()
	if err == nil || !strings.Contains(err.Error(), "language plpgsql") || !strings.Contains(err.Error(), "does not revoke") {
		t.Fatalf("a privilege on a language returned %v, want the refusal naming it", err)
	}
	if !f.roleExists() || !f.holdsItsGrants() || f.provisionerCanConnect() {
		t.Errorf("after the refusal: login exists=%v holds its grants=%v provisioner CONNECT=%v, want true true false",
			f.roleExists(), f.holdsItsGrants(), f.provisionerCanConnect())
	}
}

// 🔴 A DISABLE THAT WAS KILLED IS FINISHED BY RUNNING IT AGAIN. Killed inside the drop, it leaves
// the login NOLOGIN, the provisioner holding CONNECT on the instance's database, and (from an
// earlier build) the instance's login a member of the area's; killed a statement later, the
// login's privileges are already gone as well. From either, the same command ends with the
// login gone, nothing a member of anything, no CONNECT, and the rows where they were.
func TestInstanceDatabaseDisableResumesAfterAKilledRun(t *testing.T) {
	requirePostgres(t)
	for _, c := range []struct {
		name            string
		privilegesGone  bool
		wantRevokedLine bool
	}{
		{"killed before the privileges were removed", false, true},
		{"killed after the privileges were removed", true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newDisFixture(t)
			f.plantWhatAKilledDisableLeaves()
			if c.privilegesGone {
				// What the killed run had already committed in the instance's database.
				if _, err := f.superuserOnInstanceDB().Exec(context.Background(), "DROP OWNED BY "+f.ident()); err != nil {
					t.Fatal(err)
				}
				if f.holdsItsGrants() {
					t.Fatal("the leftover state was not planted: the login still holds its grants")
				}
			}

			actions, err := f.drop()
			if err != nil {
				t.Fatalf("running the drop again over what a killed run left: %v", err)
			}
			if f.roleExists() {
				t.Error("the login is still on the store")
			}
			if f.provisionerCanConnect() {
				t.Error("the provisioner still holds CONNECT on the instance's database")
			}
			var members int
			if err := f.su.QueryRow(context.Background(), `select count(*) from pg_auth_members m
				where m.member = (select oid from pg_roles where rolname = $1)`, disInstance).Scan(&members); err != nil {
				t.Fatal(err)
			}
			if members != 0 {
				t.Errorf("the instance's login is still a member of %d role(s)", members)
			}
			if got := f.rows(); !slices.Equal(got, []string{"keep-me"}) {
				t.Errorf("the area's rows are %v, want [keep-me]", got)
			}
			revokedLine := slices.ContainsFunc(actions, func(a string) bool { return strings.Contains(a, "revoked the privileges") })
			if revokedLine != c.wantRevokedLine {
				t.Errorf("the actions say privileges were revoked: %v, want %v: %v", revokedLine, c.wantRevokedLine, actions)
			}
		})
	}
}

// 🔴 ENABLING THE AREA AGAIN AFTER A KILLED DISABLE LEAVES NOTHING OF IT. The other way out of
// that state is `dcctl enable-area`, and it must not hand the area's pods a login the
// instance's login inherits, nor leave dcctl's provisioner able to sign in to the instance's
// database.
func TestInstanceDatabaseEnableAfterAKilledDisableTakesBackWhatItLeft(t *testing.T) {
	ctx := context.Background()
	f := newDisFixture(t)
	f.plantWhatAKilledDisableLeaves()

	areas := []areaLogin{{Area: disArea, Password: f.rolePass, Limit: 10}}
	if err := ensureAreaLogins(ctx, pgxSession{f.prov}, disInstance, areas, limitsFor(areas)); err != nil {
		t.Fatalf("enabling the area again: %v", err)
	}
	if !f.canLogin() {
		t.Error("the login was not restored")
	}
	if n := f.membersOfTheAreaLogin(); n != 0 {
		t.Errorf("the instance's login is still a member of the area's login (%d)", n)
	}
	if f.provisionerCanConnect() {
		t.Error("the provisioner still holds CONNECT on the instance's database")
	}
	c, err := connectAs(t, f.base, f.role, f.rolePass, disInstance)
	if err != nil {
		t.Fatalf("the area's login cannot sign in to its database after being enabled again: %v", err)
	}
	c.Close(ctx)
	if !f.holdsItsGrants() {
		t.Error("enabling the area again took the login's own grants")
	}
}

// 🔴 THE PROVISIONER'S CONNECT IS TAKEN BACK WHEN THE RUN IS CANCELLED, AND WHEN ITS OWN SESSION IS
// GONE. A cancellation in the middle of a statement makes pgx close the connection, so the
// session the drop was given cannot be the only place the take-back is tried, and the caller's
// context cannot be the one it is tried on.
func TestInstanceDatabaseDisableTakesBackConnectWhenTheRunIsCut(t *testing.T) {
	requirePostgres(t)
	t.Run("the run is cancelled inside the drop", func(t *testing.T) {
		f := newDisFixture(t)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		open := func(octx context.Context, database string, fn func(instanceDBQuerier) error) error {
			if database == disInstance {
				if !f.provisionerCanConnect() {
					t.Error("the provisioner had no CONNECT while the drop was inside the instance's database")
				}
				cancel()
				return octx.Err()
			}
			return f.open(octx, database, fn)
		}
		_, err := dropAreaLoginGuarded(ctx, pgxSession{f.prov}, open, disInstance, disArea)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("a cancelled drop returned %v, want the cancellation", err)
		}
		if f.provisionerCanConnect() {
			t.Error("a cancelled drop left the provisioner with CONNECT on the instance's database")
		}
		if !f.roleExists() || !f.holdsItsGrants() {
			t.Errorf("a cancelled drop: login exists=%v holds its grants=%v, want both", f.roleExists(), f.holdsItsGrants())
		}
	})

	t.Run("the session it was given is gone", func(t *testing.T) {
		f := newDisFixture(t)
		broke := errors.New("the connection was lost")
		var reopened []string
		open := func(octx context.Context, database string, fn func(instanceDBQuerier) error) error {
			if database == disInstance {
				f.prov.Close(context.Background())
				return broke
			}
			reopened = append(reopened, database)
			if octx.Err() != nil {
				t.Errorf("the take-back's new session was opened on a context that is already over: %v", octx.Err())
			}
			return f.open(octx, database, fn)
		}
		_, err := dropAreaLoginGuarded(context.Background(), pgxSession{f.prov}, open, disInstance, disArea)
		if !errors.Is(err, broke) {
			t.Fatalf("a drop whose session was lost returned %v, want the loss", err)
		}
		if !slices.Equal(reopened, []string{"postgres"}) {
			t.Errorf("the take-back opened %v, want one new session on postgres", reopened)
		}
		if f.provisionerCanConnect() {
			t.Error("a drop whose session was lost left the provisioner with CONNECT on the instance's database")
		}
	})
}
