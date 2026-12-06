// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

// The guarded drop's STATEMENTS, in order, on every way out of it, against scripted sessions.
//
// 🔴 WHY THIS EXISTS BESIDE THE REAL-POSTGRES SUITE. Those tests say what the statements DO, and
// they run in one CI step (hack/migration-diff.sh), on a server. These say WHICH statements are
// sent and in what order, and they run wherever `go test` does: a take-back that stopped being
// sent, or was sent on a cancelled context, or a statement that could drop an object appearing in
// the path, is red in the ordinary job too.

// dropScript is the two sessions of one drop (the provisioner's on "postgres", and the one it
// opens on the instance's database), and one log their writes share.
type dropScript struct {
	t      *testing.T
	log    []string
	main   *scriptedDB
	inst   *scriptedDB
	fresh  *scriptedDB // the new "postgres" session a take-back opens when its own cannot do it
	opened []string

	owned         []string                        // what the login owns in the instance's database
	kinds, idents []string                        // what it is granted on
	left          int                             // dependencies left after the revokes
	sessions      [][2]int                        // per round: ended, found
	stillConnect  bool                            // whether the provisioner still reads as holding CONNECT
	inside        func(ctx context.Context) error // run in place of the instance-database session's work, when set
}

func newDropScript(t *testing.T) *dropScript {
	d := &dropScript{t: t,
		kinds:    []string{"database", "schema", "sequence", "table"},
		idents:   []string{"guide", "automation", "automation.intents_seq", "automation.intents"},
		sessions: [][2]int{{1, 1}},
	}
	round := 0
	mainReads := func(sql string) (scriptedRow, bool) {
		switch {
		case sql == instanceLoginSQL:
			return loginRow(true), true
		case strings.Contains(sql, "pg_auth_members m join pg_roles g"):
			return scriptedRow{vals: []any{[]string{}}}, true
		case strings.Contains(sql, "'TEMPORARY'"):
			return scriptedRow{vals: []any{false, false}}, true
		case sql == areaLoginSessionsSQL:
			r := d.sessions[min(round, len(d.sessions)-1)]
			round++
			return scriptedRow{vals: []any{r[0], r[1]}}, true
		case sql == provisionerConnectSQL:
			return scriptedRow{vals: []any{d.stillConnect}}, true
		case strings.Contains(sql, "select exists(select 1 from pg_roles"):
			return scriptedRow{vals: []any{false}}, true
		}
		t.Errorf("an unscripted read on the provisioner's session: %s", strings.Join(strings.Fields(sql), " "))
		return scriptedRow{}, false
	}
	d.main = &scriptedDB{name: "main", log: &d.log, reads: mainReads}
	d.fresh = &scriptedDB{name: "fresh", log: &d.log, reads: mainReads}
	d.inst = &scriptedDB{name: "inst", log: &d.log, reads: func(sql string) (scriptedRow, bool) {
		switch sql {
		case areaLoginOwnedObjectsSQL:
			return scriptedRow{vals: []any{d.owned}}, true
		case areaLoginGrantsSQL:
			return scriptedRow{vals: []any{d.kinds, d.idents}}, true
		case areaLoginDependenciesLeftSQL:
			return scriptedRow{vals: []any{d.left}}, true
		}
		t.Errorf("an unscripted read in the instance's database: %s", strings.Join(strings.Fields(sql), " "))
		return scriptedRow{}, false
	}}
	return d
}

func (d *dropScript) open(ctx context.Context, database string, fn func(instanceDBQuerier) error) error {
	d.opened = append(d.opened, database)
	switch database {
	case "guide":
		if d.inside != nil {
			return d.inside(ctx)
		}
		return fn(d.inst)
	case "postgres":
		if ctx.Err() != nil {
			d.t.Errorf("the take-back's new session was opened on a context that is already over: %v", ctx.Err())
		}
		return fn(d.fresh)
	}
	d.t.Errorf("the drop opened a session on %q", database)
	return errors.New("no such database")
}

func (d *dropScript) drop(ctx context.Context) ([]string, error) {
	return dropAreaLoginGuarded(ctx, d.main, d.open, "guide", "automation")
}

// The statements, as the two sessions are sent them.
var (
	dropOpening = []string{
		`main: ALTER ROLE "guide_automation" NOLOGIN`,
		`main: GRANT "guide_automation" TO CURRENT_USER WITH SET TRUE, INHERIT FALSE`,
		`main: SET ROLE "guide_automation"`,
		`main: RESET ROLE`,
		`main: SET ROLE "guide"`,
		`main: GRANT CONNECT ON DATABASE "guide" TO "dc_provisioner"`,
		`main: RESET ROLE`,
	}
	// BOTH take-backs: the membership, then the provisioner's CONNECT as the database's owner.
	dropTakeBack = []string{
		`main: REVOKE "guide_automation" FROM "guide"`,
		`main: SET ROLE "guide"`,
		`main: REVOKE CONNECT ON DATABASE "guide" FROM "dc_provisioner"`,
		`main: RESET ROLE`,
	}
	dropRevokes = []string{
		`inst: BEGIN`,
		`inst: SET LOCAL ROLE "guide"`,
		`inst: REVOKE ALL PRIVILEGES ON DATABASE guide FROM "guide_automation"`,
		`inst: REVOKE ALL PRIVILEGES ON SCHEMA automation FROM "guide_automation"`,
		`inst: REVOKE ALL PRIVILEGES ON SEQUENCE automation.intents_seq FROM "guide_automation"`,
		`inst: REVOKE ALL PRIVILEGES ON TABLE automation.intents FROM "guide_automation"`,
		`inst: COMMIT`,
	}
)

func wantStatements(t *testing.T, got []string, want ...[]string) {
	t.Helper()
	all := slices.Concat(want...)
	if !slices.Equal(got, all) {
		t.Errorf("the statements were:\n  %s\nwant:\n  %s", strings.Join(got, "\n  "), strings.Join(all, "\n  "))
	}
}

// noStatementDropsAnObject is the property the whole design rests on: of everything the drop
// sends, the only DROP is DROP ROLE, and DROP OWNED is never there.
func noStatementDropsAnObject(t *testing.T, log []string) {
	t.Helper()
	for _, s := range log {
		_, stmt, _ := strings.Cut(s, ": ")
		if strings.Contains(stmt, "DROP OWNED") || strings.Contains(stmt, "REASSIGN") ||
			(strings.HasPrefix(stmt, "DROP ") && stmt != `DROP ROLE "guide_automation"`) {
			t.Errorf("the drop sent a statement that can drop an object: %s", s)
		}
		// The instance's login is never made a member of the area's, with SET or without.
		if strings.HasPrefix(stmt, `GRANT "guide_automation" TO "guide"`) {
			t.Errorf("the drop made the instance's login a member of the area's: %s", s)
		}
	}
}

// 🔴 THE WHOLE DROP, STATEMENT BY STATEMENT: NOLOGIN, the sessions ended, CONNECT given, the
// privileges revoked one object at a time as the instance's login, BOTH take-backs, and only
// then the role.
func TestTheGuardedDropSendsExactlyTheseStatements(t *testing.T) {
	d := newDropScript(t)
	actions, err := d.drop(t.Context())
	if err != nil {
		t.Fatalf("the drop: %v", err)
	}
	wantStatements(t, d.log, dropOpening, dropRevokes, dropTakeBack, []string{`main: DROP ROLE "guide_automation"`})
	noStatementDropsAnObject(t, d.log)
	if !slices.Equal(d.opened, []string{"guide"}) {
		t.Errorf("the drop opened %v, want only the instance's database", d.opened)
	}
	for _, want := range []string{"NOLOGIN", "ended 1 session(s)", "held on 4 object(s)", "dropped the database login guide_automation"} {
		if !slices.ContainsFunc(actions, func(a string) bool { return strings.Contains(a, want) }) {
			t.Errorf("the actions do not say %q: %v", want, actions)
		}
	}
}

// 🔴 A LOGIN THAT OWNS SOMETHING: the transaction is rolled back with no REVOKE sent, BOTH
// take-backs are still made, the role is not dropped, and the refusal says what DID change.
func TestARefusedDropRevokesNothingAndStillTakesBothBack(t *testing.T) {
	d := newDropScript(t)
	d.owned = []string{"table automation.intents"}
	actions, err := d.drop(t.Context())
	var own *errAreaLoginOwns
	if !errors.As(err, &own) {
		t.Fatalf("a login that owns a table returned %v, want the ownership refusal", err)
	}
	wantStatements(t, d.log, dropOpening, []string{`inst: BEGIN`, `inst: ROLLBACK`}, dropTakeBack)
	noStatementDropsAnObject(t, d.log)
	if !strings.Contains(err.Error(), "switched to NOLOGIN") || strings.Contains(err.Error(), "Nothing has been") {
		t.Errorf("the refusal of a drop that had switched the login to NOLOGIN says: %v", err)
	}
	if len(actions) != 2 || !strings.Contains(actions[0], "NOLOGIN") {
		t.Errorf("the actions of a refused drop are %v, want the NOLOGIN and the ended session", actions)
	}
	// And the precheck's, made before anything moved, says nothing did.
	pre := (&errAreaLoginOwns{role: "guide_automation", objects: []string{"x"}}).Error()
	if !strings.Contains(pre, "Nothing has been changed") || strings.Contains(pre, "NOLOGIN") {
		t.Errorf("the precheck's refusal says: %s", pre)
	}
}

// 🔴 EVERY OTHER WAY OUT TAKES BOTH BACK TOO, and never reaches DROP ROLE: a REVOKE that fails, a
// grant somebody else made, a kind with no REVOKE, a session that will not open, and a panic.
func TestEveryFailedDropTakesBothBackAndKeepsTheRole(t *testing.T) {
	boom := errors.New("the server went away")
	for _, c := range []struct {
		name   string
		set    func(d *dropScript)
		inst   []string
		says   string
		panics bool
	}{
		{"a REVOKE fails", func(d *dropScript) {
			d.inst.execErr = func(s string) error {
				if strings.Contains(s, "ON SCHEMA") {
					return boom
				}
				return nil
			}
		}, []string{`inst: BEGIN`, `inst: SET LOCAL ROLE "guide"`,
			`inst: REVOKE ALL PRIVILEGES ON DATABASE guide FROM "guide_automation"`,
			`inst: REVOKE ALL PRIVILEGES ON SCHEMA automation FROM "guide_automation"`, `inst: ROLLBACK`},
			"the server went away", false},
		{"a grant made by another role is left", func(d *dropScript) { d.left = 1 },
			append(slices.Clone(dropRevokes[:len(dropRevokes)-1]), `inst: ROLLBACK`),
			"made by a role other than the instance's own login", false},
		{"a kind with no REVOKE", func(d *dropScript) {
			d.kinds, d.idents = []string{"language", "table"}, []string{"plpgsql", "automation.intents"}
		}, []string{`inst: BEGIN`, `inst: ROLLBACK`}, "language plpgsql", false},
		{"the instance's database cannot be opened", func(d *dropScript) {
			d.inside = func(context.Context) error { return boom }
		}, nil, "the server went away", false},
		{"a panic inside the instance's database", func(d *dropScript) {
			d.inside = func(context.Context) error { panic("a bug") }
		}, nil, "", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := newDropScript(t)
			c.set(d)
			var err error
			panicked := func() (p bool) {
				defer func() { p = recover() != nil }()
				_, err = d.drop(t.Context())
				return false
			}()
			if panicked != c.panics {
				t.Fatalf("panicked=%v, want %v", panicked, c.panics)
			}
			if !c.panics && (err == nil || !strings.Contains(err.Error(), c.says)) {
				t.Fatalf("the drop returned %v, want an error saying %q", err, c.says)
			}
			wantStatements(t, d.log, dropOpening, c.inst, dropTakeBack)
			noStatementDropsAnObject(t, d.log)
		})
	}
}

// 🔴 THE TAKE-BACK IS NOT MADE ON THE CONTEXT THAT WAS CANCELLED. The caller's context ends while
// the drop is inside the instance's database; every statement of the take-back is still sent on
// one that has not.
func TestACancelledDropTakesBackOnAContextOfItsOwn(t *testing.T) {
	d := newDropScript(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	d.inside = func(ictx context.Context) error {
		cancel()
		return ictx.Err()
	}
	_, err := d.drop(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("a cancelled drop returned %v, want the cancellation", err)
	}
	wantStatements(t, d.log, dropOpening, dropTakeBack)
	if len(d.main.overCtx) != 0 {
		t.Errorf("these statements were sent on the cancelled context: %v", d.main.overCtx)
	}
}

// 🔴 A SESSION THAT IS GONE IS NOT THE END OF THE TAKE-BACK, AND A TAKE-BACK THAT FAILS IS NOT
// SWALLOWED. When the session the drop was given cannot revoke, a new one on "postgres" does; when
// that cannot either, the error says so beside the error the drop already had, with the
// statements to run.
func TestATakeBackThatFailsIsRetriedOnANewSessionAndThenReported(t *testing.T) {
	gone := errors.New("conn closed")
	deadAfterOpening := func(d *dropScript) {
		d.main.execErr = func(s string) error {
			if len(d.opened) > 0 { // everything after the instance's database was opened
				return gone
			}
			return nil
		}
	}
	freshTakeBack := []string{
		`fresh: REVOKE "guide_automation" FROM "guide"`,
		`fresh: SET ROLE "guide"`,
		`fresh: REVOKE CONNECT ON DATABASE "guide" FROM "dc_provisioner"`,
		`fresh: RESET ROLE`,
	}

	t.Run("a new session does it", func(t *testing.T) {
		d := newDropScript(t)
		deadAfterOpening(d)
		d.owned = []string{"table automation.intents"}
		_, err := d.drop(t.Context())
		var own *errAreaLoginOwns
		if !errors.As(err, &own) {
			t.Fatalf("the drop returned %v, want the ownership refusal", err)
		}
		if strings.Contains(err.Error(), "COULD NOT BE TAKEN BACK") {
			t.Errorf("a take-back a new session made was reported as failed: %v", err)
		}
		if !slices.Equal(d.opened, []string{"guide", "postgres"}) {
			t.Errorf("the drop opened %v, want the instance's database and then a new session on postgres", d.opened)
		}
		if got := d.fresh.writes(); !slices.Equal(got, []string{`REVOKE "guide_automation" FROM "guide"`, `SET ROLE "guide"`,
			`REVOKE CONNECT ON DATABASE "guide" FROM "dc_provisioner"`, `RESET ROLE`}) {
			t.Errorf("the new session was sent %v, want %v", got, freshTakeBack)
		}
	})

	t.Run("neither can, and the error says so beside the refusal", func(t *testing.T) {
		d := newDropScript(t)
		deadAfterOpening(d)
		d.fresh.execErr = func(string) error { return gone }
		d.owned = []string{"table automation.intents"}
		_, err := d.drop(t.Context())
		var own *errAreaLoginOwns
		if !errors.As(err, &own) {
			t.Fatalf("the refusal was lost behind the take-back's failure: %v", err)
		}
		for _, want := range []string{"COULD NOT BE TAKEN BACK", `REVOKE CONNECT ON DATABASE "guide" FROM "dc_provisioner"`, "conn closed"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("the error does not say %q: %v", want, err)
			}
		}
	})

	t.Run("a REVOKE that did not take is caught by reading the CONNECT back", func(t *testing.T) {
		d := newDropScript(t)
		d.stillConnect = true
		_, err := d.drop(t.Context())
		if err == nil || !strings.Contains(err.Error(), "COULD NOT BE TAKEN BACK") {
			t.Fatalf("a provisioner that still holds CONNECT returned %v, want the failure", err)
		}
		if slices.Contains(d.log, `main: DROP ROLE "guide_automation"`) {
			t.Error("the role was dropped though the CONNECT could not be taken back")
		}
	})
}

// 🔴 A SESSION THAT SURVIVES BEING ENDED STOPS THE DROP. pg_terminate_backend answers false for a
// backend that had not exited within its wait; it is asked again, and after the last round the
// drop fails with the count instead of revoking privileges that are in use. The login is
// NOLOGIN by then, the error says so, and the provisioner was never given CONNECT.
func TestASessionThatWillNotEndStopsTheDrop(t *testing.T) {
	t.Run("it outlives every round", func(t *testing.T) {
		d := newDropScript(t)
		d.sessions = [][2]int{{1, 2}, {0, 1}, {0, 1}}
		actions, err := d.drop(t.Context())
		if err == nil || !strings.Contains(err.Error(), "1 session(s)") || !strings.Contains(err.Error(), "switched to NOLOGIN") {
			t.Fatalf("a session that would not end returned %v, want the drop stopped", err)
		}
		wantStatements(t, d.log, dropOpening[:4])
		if len(d.opened) != 0 {
			t.Errorf("the drop went on to open %v", d.opened)
		}
		if !slices.ContainsFunc(actions, func(a string) bool { return strings.Contains(a, "ended 1 session(s)") }) {
			t.Errorf("the actions do not say the one session that did end: %v", actions)
		}
	})
	t.Run("it ends on a later round", func(t *testing.T) {
		d := newDropScript(t)
		d.sessions = [][2]int{{0, 1}, {1, 1}}
		actions, err := d.drop(t.Context())
		if err != nil {
			t.Fatalf("a session that ended on the second round stopped the drop: %v", err)
		}
		if !slices.ContainsFunc(actions, func(a string) bool { return strings.Contains(a, "ended 1 session(s)") }) {
			t.Errorf("the actions do not count the session: %v", actions)
		}
	})
}

// A kind the migration Job never grants on has no REVOKE, and the kinds it does map to are these.
func TestRevokeTargetFor(t *testing.T) {
	for kind, want := range map[string]string{
		"table": "TABLE x", "view": "TABLE x", "materialized view": "TABLE x", "foreign table": "TABLE x",
		"sequence": "SEQUENCE x", "schema": "SCHEMA x", "database": "DATABASE x",
		"function": "ROUTINE x", "procedure": "ROUTINE x", "aggregate": "ROUTINE x", "type": "TYPE x",
	} {
		if got, ok := revokeTargetFor(kind, "x"); !ok || got != want {
			t.Errorf("revokeTargetFor(%q) = %q, %v; want %q", kind, got, ok, want)
		}
	}
	for _, kind := range []string{"language", "large object", "default acl", "tablespace", "foreign-data wrapper", "server", ""} {
		if got, ok := revokeTargetFor(kind, "x"); ok {
			t.Errorf("revokeTargetFor(%q) = %q; want no REVOKE for it", kind, got)
		}
	}
}

// 🔴 ENABLING AN AREA TAKES BACK WHAT A KILLED DISABLE LEFT: an existing login has the instance
// login's membership of it revoked BEFORE it is given LOGIN again, and the provisioner's CONNECT
// on the instance's database is revoked as the database's owner.
func TestEnsureAreaLoginTakesBackWhatAKilledDisableLeft(t *testing.T) {
	connects := 0
	db := &scriptedDB{reads: func(sql string) (scriptedRow, bool) {
		switch {
		case sql == instanceLoginSQL:
			return loginRow(true), true
		case strings.Contains(sql, "pg_auth_members m join pg_roles g"):
			return scriptedRow{vals: []any{[]string{}}}, true
		case strings.Contains(sql, "'TEMPORARY'"):
			return scriptedRow{vals: []any{false, false}}, true
		case strings.Contains(sql, "'CONNECT'"):
			connects++
			return scriptedRow{vals: []any{true}}, true
		}
		return scriptedRow{}, false
	}}
	if err := ensureAreaLogin(t.Context(), db, "guide", areaLogin{Area: "automation", Password: "pw", Limit: 5}); err != nil {
		t.Fatalf("ensuring an existing login: %v", err)
	}
	w := db.writes()
	at := func(prefix string) int {
		return slices.IndexFunc(w, func(s string) bool { return strings.HasPrefix(s, prefix) })
	}
	member, login := at(`REVOKE "guide_automation" FROM "guide"`), at(`ALTER ROLE "guide_automation" LOGIN`)
	if member < 0 || login < 0 || member > login {
		t.Errorf("the membership is not revoked before the login is enabled (revoke at %d, LOGIN at %d): %v", member, login, w)
	}
	asOwner, revoke, reset := at(`SET ROLE "guide"`), at(`REVOKE CONNECT ON DATABASE "guide" FROM "dc_provisioner"`), at("RESET ROLE")
	if revoke < 0 || asOwner < 0 || asOwner > revoke || revoke > reset {
		t.Errorf("the provisioner's CONNECT is not revoked as the database's owner (SET ROLE %d, REVOKE %d, RESET %d): %v",
			asOwner, revoke, reset, w)
	}
}

// 🔴 EACH SECRET IS DELETED AS THE OBJECT THAT WAS JUDGED. The delete carries the UID and the
// resourceVersion read when the Secret was checked to be this instance's, so a Secret replaced
// in between is refused by the API server and not deleted as if it were the one that was read.
func TestAreaSecretsAreDeletedByTheUIDAndVersionThatWereJudged(t *testing.T) {
	ns := InstanceNamespace(cleanupInstance)
	stamped := func(t *testing.T) *fake.Clientset {
		c := fake.NewSimpleClientset()
		seedAreaSecrets(t, c)
		for i, n := range disabledAreaSecretNames(cleanupInstance, "automation") {
			s, err := c.CoreV1().Secrets(ns).Get(t.Context(), n, metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			s.UID, s.ResourceVersion = types.UID("uid-"+n), string(rune('1'+i))
			if _, err := c.CoreV1().Secrets(ns).Update(t.Context(), s, metav1.UpdateOptions{}); err != nil {
				t.Fatal(err)
			}
		}
		return c
	}

	t.Run("the preconditions are what was read", func(t *testing.T) {
		c := stamped(t)
		got := map[string]*metav1.Preconditions{}
		c.PrependReactor("delete", "secrets", func(a k8stesting.Action) (bool, runtime.Object, error) {
			d := a.(k8stesting.DeleteAction)
			got[d.GetName()] = d.GetDeleteOptions().Preconditions
			return false, nil, nil
		})
		if _, err := removeAreaSecrets(t.Context(), c, cleanupState(), "automation"); err != nil {
			t.Fatal(err)
		}
		names := disabledAreaSecretNames(cleanupInstance, "automation")
		if len(got) != len(names) {
			t.Fatalf("%d Secrets were deleted, want %d", len(got), len(names))
		}
		for i, n := range names {
			p := got[n]
			if p == nil || p.UID == nil || p.ResourceVersion == nil {
				t.Errorf("Secret %s was deleted by name alone: %+v", n, p)
				continue
			}
			if *p.UID != types.UID("uid-"+n) || *p.ResourceVersion != string(rune('1'+i)) {
				t.Errorf("Secret %s was deleted as UID %s version %s, not the one that was read", n, *p.UID, *p.ResourceVersion)
			}
		}
	})

	t.Run("a Secret that changed is refused, and the run says what it had deleted", func(t *testing.T) {
		c := stamped(t)
		names := disabledAreaSecretNames(cleanupInstance, "automation")
		c.PrependReactor("delete", "secrets", func(a k8stesting.Action) (bool, runtime.Object, error) {
			if d := a.(k8stesting.DeleteAction); d.GetName() == names[1] {
				return true, nil, apierrors.NewConflict(corev1.Resource("secrets"), names[1], errors.New("the UID in the precondition does not match"))
			}
			return false, nil, nil
		})
		actions, err := removeAreaSecrets(t.Context(), c, cleanupState(), "automation")
		if err == nil || !strings.Contains(err.Error(), "changed after this run read it") || !strings.Contains(err.Error(), names[1]) {
			t.Fatalf("a Secret that changed returned %v, want the refusal naming it", err)
		}
		if len(actions) != 1 || !strings.Contains(actions[0], names[0]) || strings.Contains(actions[0], names[1]) {
			t.Errorf("the actions are %v, want the one Secret deleted before the refusal", actions)
		}
		left := areaSecretNames(t, c)
		if slices.Contains(left, names[0]) || !slices.Contains(left, names[1]) || !slices.Contains(left, names[2]) {
			t.Errorf("after the refusal the Secrets are %v", left)
		}
	})
}

// A cleanup that stops part-way says what it had already changed, after the reason it stopped.
func TestAStoppedCleanupSaysWhatItHadDone(t *testing.T) {
	cause := errors.New("the login owns something")
	err := removalStopped(cause, []string{"deleted the migration pod p", "switched the database login guide_automation to NOLOGIN"})
	if !errors.Is(err, cause) {
		t.Fatalf("the cause was lost: %v", err)
	}
	for _, want := range []string{"Before it stopped, this run:", "deleted the migration pod p", "to NOLOGIN"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error does not say %q: %v", want, err)
		}
	}
	if got := removalStopped(cause, nil); got != cause {
		t.Errorf("a cleanup that had done nothing said %v", got)
	}
	if removalStopped(nil, []string{"x"}) != nil {
		t.Error("a cleanup that did not stop reported an error")
	}

	// And the cleanup itself hands them on: the failed hook it deleted, beside the login's refusal.
	st := cleanupState()
	st.KubeContext, st.Install = "ctx", &InstallRecord{}
	savedLogin := upgradeLoginSession
	t.Cleanup(func() { upgradeLoginSession = savedLogin })
	upgradeLoginSession = func(context.Context, *State, func(instanceDBQuerier) error) error { return cause }
	c := fake.NewSimpleClientset(&corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "automation-migrate-x", Namespace: InstanceNamespace(cleanupInstance), Labels: map[string]string{
			"devicechain.io/instance": cleanupInstance, "devicechain.io/component": "area-migrate", "devicechain.io/area": "automation"}},
		Status: corev1.PodStatus{Phase: corev1.PodFailed},
	})
	actions, err := cleanupDisabledArea(t.Context(), c, st)
	if !errors.Is(err, cause) || len(actions) != 1 || !strings.Contains(actions[0], "automation-migrate-x") {
		t.Errorf("a cleanup that deleted a pod and then stopped returned actions %v err %v", actions, err)
	}
}
