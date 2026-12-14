// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"testing"

	pgx "github.com/jackc/pgx/v5"
)

// Against a REAL PostgreSQL (DCCTL_TEST_POSTGRES_URL; see instancedb_test.go), named
// TestInstanceDatabase* so hack/migration-diff.sh's -run filter selects them: a disabled area
// login is admitted again before it is enabled, and a refused one is not touched first.

// canLogin is the role's rolcanlogin.
func canLogin(t *testing.T, q instanceDBQuerier, role string) bool {
	t.Helper()
	var ok bool
	if err := q.QueryRow(context.Background(), `select rolcanlogin from pg_roles where rolname = $1`, role).Scan(&ok); err != nil {
		t.Fatal(err)
	}
	return ok
}

// storedVerifier is the role's password verifier, as the superuser reads it.
func storedVerifier(t *testing.T, su *pgx.Conn, role string) string {
	t.Helper()
	var v string
	if err := su.QueryRow(context.Background(), `select coalesce(rolpassword, '') from pg_authid where rolname = $1`, role).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

// 🔴 A DISABLED LOGIN IS COUNTED BY NOBODY, SO ENABLING IT AGAIN IS A NEW ADMISSION. Admission
// counts only the logins that can log in, so instance A's area login switched to NOLOGIN frees its
// 30 connections, and instance B is admitted into them. An upgrade of A that changes no limit must
// not then give the login back its LOGIN past the budget: the precheck and the grow refuse, and
// the login stays disabled with its verifier unchanged. The control: with B gone, the same grow is
// admitted and the login can log in again.
func TestInstanceDatabaseReEnablingADisabledAreaLoginIsAdmittedAsNew(t *testing.T) {
	ctx := context.Background()
	p, _ := withProvisionerAndAreaLogins(t, map[string][]string{"re-a": {"x"}, "re-b": nil})
	q := pgxSession{p}
	su, _ := superuserConn(t)
	// usable = 100: A holds 40 + 30, and B's 60 fits only while A's area login is not counted.
	const budget = 100 + rdbReservedConnections
	admitA := connectionAdmission{Limit: 40, Budget: budget}
	areas := []areaLogin{{Area: "x", Password: "pw-x", Limit: 30}}
	if err := ensureInstanceDatabaseAndAreaLogins(ctx, q, "re-a", "pw-a", admitA, areas); err != nil {
		t.Fatal(err)
	}
	role := areaRoleName("re-a", "x")
	if _, err := su.Exec(ctx, "ALTER ROLE "+pgx.Identifier{role}.Sanitize()+" NOLOGIN"); err != nil {
		t.Fatal(err)
	}
	if err := ensureInstanceDatabase(ctx, q, "re-b", "pw-b", connectionAdmission{Limit: 60, Budget: budget}); err != nil {
		t.Fatalf("B was not admitted into the room the disabled login freed, so this test shows nothing: %v", err)
	}
	before := storedVerifier(t, su, role)
	unchanged := func(step string) {
		t.Helper()
		if canLogin(t, q, role) {
			t.Fatalf("the refused %s enabled the disabled area login past the budget", step)
		}
		if storedVerifier(t, su, role) != before {
			t.Fatalf("the refused %s re-passworded the disabled area login", step)
		}
	}
	if _, err := checkInstanceAndAreaLoginsResize(ctx, q, "re-a", admitA, limitsOf(areas)); !errors.Is(err, errNoConnectionBudget) {
		t.Fatalf("the precheck admitted re-enabling a login whose room another instance now holds: %v", err)
	}
	unchanged("precheck")
	if _, err := growInstanceAndAreaLogins(ctx, q, "re-a", admitA, areas, noFence); !errors.Is(err, errNoConnectionBudget) {
		t.Fatalf("the grow re-enabled a login whose room another instance now holds: %v", err)
	}
	unchanged("grow")

	// The control: room again, and the same grow enables it.
	if err := dropInstanceDatabase(ctx, q, "re-b"); err != nil {
		t.Fatal(err)
	}
	if _, err := growInstanceAndAreaLogins(ctx, q, "re-a", admitA, areas, noFence); err != nil {
		t.Fatalf("with room again the grow refused: %v", err)
	}
	if !canLogin(t, q, role) {
		t.Fatal("with room again the grow did not enable the login")
	}
}

// 🔴 A ROLE THAT IS REFUSED IS NOT TOUCHED FIRST. An area login switched to NOLOGIN and given a
// privilege an area's login never holds is refused, and the refusal must come before the ALTER:
// otherwise the run that refuses it has already enabled it with the Secret's password, leaving a
// login that can SET ROLE to the schema's owner. Both convergences, each over both plants; after
// each the login is still disabled and its verifier unchanged.
func TestInstanceDatabaseARefusedAreaLoginIsNotEnabledOrRePassworded(t *testing.T) {
	ctx := context.Background()
	p, _ := withProvisionerAndAreaLogins(t, map[string][]string{"rf-a": {"x"}})
	q := pgxSession{p}
	su, _ := superuserConn(t)
	if err := ensureInstanceDatabaseAndAreaLogins(ctx, q, "rf-a", "pw", testAdmission,
		[]areaLogin{{Area: "x", Password: "pw-x", Limit: 10}}); err != nil {
		t.Fatal(err)
	}
	name := areaRoleName("rf-a", "x")
	role := pgx.Identifier{name}.Sanitize()
	again := []areaLogin{{Area: "x", Password: "new-pw", Limit: 10}}
	for _, plant := range []struct{ name, grant, revoke string }{
		{"membership in the owner", `GRANT "rf-a" TO ` + role, `REVOKE "rf-a" FROM ` + role},
		{"TEMPORARY", `GRANT TEMPORARY ON DATABASE "rf-a" TO ` + role, `REVOKE TEMPORARY ON DATABASE "rf-a" FROM ` + role},
		{"CREATE", `GRANT CREATE ON DATABASE "rf-a" TO ` + role, `REVOKE CREATE ON DATABASE "rf-a" FROM ` + role},
	} {
		for _, run := range []struct {
			name string
			fn   func() error
		}{
			{"bootstrap", func() error {
				return ensureInstanceDatabaseAndAreaLogins(ctx, q, "rf-a", "pw", testAdmission, again)
			}},
			{"upgrade", func() error {
				_, err := growInstanceAndAreaLogins(ctx, q, "rf-a", testAdmission, again, noFence)
				return err
			}},
		} {
			for _, stmt := range []string{plant.grant, "ALTER ROLE " + role + " NOLOGIN"} {
				if _, err := su.Exec(ctx, stmt); err != nil {
					t.Fatalf("planting %s: %v", plant.name, err)
				}
			}
			before := storedVerifier(t, su, name)
			if err := run.fn(); !errors.Is(err, errInstanceDatabaseNotOurs) {
				t.Fatalf("%s: an area login holding %s was not refused: %v", run.name, plant.name, err)
			}
			if canLogin(t, q, name) {
				t.Errorf("%s: refusing a login holding %s enabled it first", run.name, plant.name)
			}
			if storedVerifier(t, su, name) != before {
				t.Errorf("%s: refusing a login holding %s re-passworded it first", run.name, plant.name)
			}
			if _, err := su.Exec(ctx, plant.revoke); err != nil {
				t.Fatalf("removing %s: %v", plant.name, err)
			}
		}
	}
}

// 🔴 NOLOGIN ENDS NO SESSION, SO A DISABLED LOGIN STILL HOLDS THE CONNECTIONS IT HAD. Instance
// A's area login opens three sessions, is switched to NOLOGIN, and the sessions go on working.
// Admission must count those three, not nothing and not the login's limit of 30: with A's own
// login holding 40 of a usable 100, B needs 58 is refused (40 + 3 + 58) and B needs 57 fits
// exactly. Counting nothing admits 58 onto connections still in use; counting the limit refuses 57.
func TestInstanceDatabaseADisabledLoginIsCountedForTheSessionsItStillHolds(t *testing.T) {
	ctx := context.Background()
	p, base := withProvisionerAndAreaLogins(t, map[string][]string{"dr-a": {"x"}, "dr-b": nil})
	q := pgxSession{p}
	su, _ := superuserConn(t)
	const budget = 100 + rdbReservedConnections
	areas := []areaLogin{{Area: "x", Password: "pw-x", Limit: 30}}
	if err := ensureInstanceDatabaseAndAreaLogins(ctx, q, "dr-a", "pw-a", connectionAdmission{Limit: 40, Budget: budget}, areas); err != nil {
		t.Fatal(err)
	}
	role := areaRoleName("dr-a", "x")
	var sessions []*pgx.Conn
	for i := 0; i < 3; i++ {
		c, err := connectAs(t, base, role, "pw-x", "dr-a")
		if err != nil {
			t.Fatalf("the area login could not open session %d: %v", i, err)
		}
		t.Cleanup(func() { c.Close(context.Background()) })
		sessions = append(sessions, c)
	}
	if _, err := su.Exec(ctx, "ALTER ROLE "+pgx.Identifier{role}.Sanitize()+" NOLOGIN"); err != nil {
		t.Fatal(err)
	}
	if c, err := connectAs(t, base, role, "pw-x", "dr-a"); err == nil {
		c.Close(ctx)
		t.Fatal("the area login still opens new sessions after NOLOGIN, so this test shows nothing")
	}
	stillWork := func(step string) {
		t.Helper()
		for i, c := range sessions {
			var one int
			if err := c.QueryRow(ctx, "select 1").Scan(&one); err != nil || one != 1 {
				t.Fatalf("%s: session %d opened before NOLOGIN stopped working (%v), so this test shows nothing", step, i, err)
			}
		}
	}
	stillWork("after NOLOGIN")

	if err := ensureInstanceDatabase(ctx, q, "dr-b", "pw-b", connectionAdmission{Limit: 58, Budget: budget}); !errors.Is(err, errNoConnectionBudget) {
		t.Fatalf("B was admitted onto connections a disabled login's open sessions still hold: %v", err)
	}
	stillWork("after B's refused admission")
	if err := ensureInstanceDatabase(ctx, q, "dr-b", "pw-b", connectionAdmission{Limit: 57, Budget: budget}); err != nil {
		t.Fatalf("B was refused room the disabled login does not hold — counted for its limit, not its sessions: %v", err)
	}
	stillWork("after B's admission")
}
