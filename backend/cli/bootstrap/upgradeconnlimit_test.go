// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"slices"
	"strings"
	"testing"

	pgx "github.com/jackc/pgx/v5"
)

// The upgrade's re-size of the instance's database login, without a store. What only
// PostgreSQL can answer is in instancedb_resize_test.go; what is here is the DECISION and
// the WIRING, which a real-store suite that runs only under hack/migration-diff.sh would
// leave unguarded in every ordinary `go test`.

func TestTheLoginMovesOnlyTowardsWhatTheReleaseNeeds(t *testing.T) {
	for _, c := range []struct {
		have, want int
		dir        loginResize
	}{
		{have: 280, want: 280, dir: loginResizeNone},
		{have: 280, want: 320, dir: loginResizeGrow},
		{have: 320, want: 280, dir: loginResizeShrink},
		// A login with no limit is counted in no budget, so limiting it is an admission.
		{have: -1, want: 280, dir: loginResizeGrow},
	} {
		if got := loginResizeFor(c.have, c.want); got != c.dir {
			t.Errorf("loginResizeFor(%d, %d) = %d, want %d", c.have, c.want, got, c.dir)
		}
	}
}

// fakeLoginStore answers the two reads the re-size makes — the login's own row and the
// admission count — and records, in order, every statement run. Only what these tests
// need: the SQL itself is PostgreSQL's to judge, against a real server.
//
// It routes on the exact statements the code sends, never on a fragment of one, so a
// query it does not know is an error rather than a guess.
type fakeLoginStore struct {
	limit    int32
	others   int32 // the limits already granted to other logins, as one
	admitted int   // how many times admission was asked
	alterErr error // what an ALTER ROLE answers, when set
	noLogin  bool  // the login was switched to NOLOGIN; an ALTER ROLE … LOGIN clears it
	// log is every call, in order: "lock", "unlock", "login", "admission", "alter", "enable",
	// or the statement itself for anything else.
	log []string
}

type fakeRow func(dest ...any) error

func (r fakeRow) Scan(dest ...any) error { return r(dest...) }

func (f *fakeLoginStore) QueryRow(_ context.Context, sql string, _ ...any) pgx.Row {
	switch sql {
	case grantedLimitsSQL:
		f.log = append(f.log, "admission")
		f.admitted++
		return fakeRow(func(dest ...any) error {
			*dest[0].(*[]string) = []string{"other"}
			*dest[1].(*[]int32) = []int32{f.others}
			return nil
		})
	case instanceLoginSQL:
		f.log = append(f.log, "login")
		return fakeRow(func(dest ...any) error {
			// super, createdb, createrole, replication, bypassrls; limit; canLogin, admin.
			for i := 0; i < 5; i++ {
				*dest[i].(*bool) = false
			}
			*dest[5].(*int32) = f.limit
			*dest[6].(*bool) = !f.noLogin
			*dest[7].(*bool) = true
			return nil
		})
	}
	f.log = append(f.log, sql)
	return fakeRow(func(...any) error { return fmt.Errorf("unexpected query: %s", sql) })
}

func (f *fakeLoginStore) Exec(_ context.Context, sql string, args ...any) (pgconnCommandTag, error) {
	switch sql {
	case "select pg_advisory_lock($1)":
		f.log = append(f.log, "lock")
		return nil, nil
	case "select pg_advisory_unlock($1)":
		f.log = append(f.log, "unlock")
		return nil, nil
	}
	var name string
	var limit int32
	if n, _ := fmt.Sscanf(sql, "ALTER ROLE %s LOGIN CONNECTION LIMIT %d", &name, &limit); n == 2 {
		f.log = append(f.log, "enable")
		f.limit, f.noLogin = limit, false
		return nil, nil
	}
	if n, _ := fmt.Sscanf(sql, "ALTER ROLE %s CONNECTION LIMIT %d", &name, &limit); n == 2 {
		f.log = append(f.log, "alter")
		if f.alterErr != nil {
			return nil, f.alterErr
		}
		f.limit = limit
		return nil, nil
	}
	f.log = append(f.log, sql)
	return nil, fmt.Errorf("unexpected statement: %s", sql)
}

func (f *fakeLoginStore) altered() bool {
	return slices.Contains(f.log, "alter")
}

func TestReceiptPoolsAreAdmittedOnTheServingLoginBeforeRollout(t *testing.T) {
	for _, area := range []string{"ai-inference", "outbound-connectors"} {
		t.Run(area, func(t *testing.T) {
			const replicas, livePool = 3, 7
			st := &State{EnabledAreas: []string{area}, ValuesOverlay: map[string]interface{}{
				"functionalAreas": map[string]interface{}{
					area: map[string]interface{}{
						"replicas": replicas,
						"config": map[string]interface{}{
							"rdbConfiguration": map[string]interface{}{"maxOpenConnections": livePool},
						},
					},
				},
			}}
			need, err := instanceConnectionNeed(st)
			if err != nil {
				t.Fatal(err)
			}
			old := replicas * livePool * rolloutSurge
			want := replicas * (livePool + receiptPoolSize) * rolloutSurge
			if need.Instance != want || len(need.Areas) != 0 {
				t.Fatalf("got %+v, want %d on the instance login", need, want)
			}

			store := &fakeLoginStore{limit: int32(old)}
			admit := connectionAdmission{Limit: need.Instance, Budget: rdbReservedConnections + old}
			if _, err := checkInstanceLoginResize(t.Context(), store, "prod", admit); !errors.Is(err, errNoConnectionBudget) {
				t.Fatalf("a store with room for only the old live pools should refuse the rollout, got %v", err)
			}
			if store.altered() {
				t.Fatal("the precheck changed the login limit")
			}
			admit.Budget = rdbReservedConnections + want
			if _, err := growInstanceLogin(t.Context(), store, "prod", admit, noFence); err != nil {
				t.Fatal(err)
			}
			if int(store.limit) != want {
				t.Fatalf("login limit after growing = %d, want %d", store.limit, want)
			}
		})
	}
}

// 🔴 AN UNCHANGED NEED ASKS THE BUDGET NOTHING. The budget here is already over-granted —
// an operator lowered --max-connections after the instances were admitted — and admission
// would refuse. An upgrade asking for the limit the login already holds must not be
// refused for it, so admission must not be ASKED; that it would refuse is the negative
// control that makes "not asked" mean something.
func TestAnUnchangedNeedIsNotAdmittedAgain(t *testing.T) {
	ctx := context.Background()
	overGranted := connectionAdmission{Limit: 40, Budget: 60} // 40 usable, 40 held elsewhere

	store := &fakeLoginStore{limit: 40, others: 40}
	if _, err := checkInstanceLoginResize(ctx, store, "prod", overGranted); err != nil {
		t.Fatalf("the check refused an upgrade that asks for nothing new: %v", err)
	}
	if _, err := growInstanceLogin(ctx, store, "prod", overGranted, noFence); err != nil {
		t.Fatalf("the grow refused an upgrade that asks for nothing new: %v", err)
	}
	if store.admitted != 0 || store.altered() {
		t.Fatalf("an unchanged limit was admitted %d time(s) (altered: %t); want neither", store.admitted, store.altered())
	}

	// The control: one more connection on the same store is refused.
	store = &fakeLoginStore{limit: 40, others: 40}
	more := overGranted
	more.Limit = 41
	if _, err := checkInstanceLoginResize(ctx, store, "prod", more); !errors.Is(err, errNoConnectionBudget) {
		t.Fatalf("a grow on an over-granted store was not refused, so the test above proves nothing: %v", err)
	}
}

// 🔴 A LOGIN SWITCHED TO NOLOGIN IS A GROW AT AN UNCHANGED LIMIT. Its pooled sessions keep
// working, but the rollout's new pods cannot connect, so an upgrade that asks for the limit the
// login already holds must still admit it — on a store whose room is gone, both the check and the
// grow refuse and nothing is enabled — and, admitted, give it LOGIN back at that limit. The
// control for "refused" is the same login able to log in, which the over-granted store does not
// refuse (TestAnUnchangedNeedIsNotAdmittedAgain).
func TestADisabledLoginAtAnUnchangedLimitIsAdmittedAndEnabled(t *testing.T) {
	ctx := context.Background()
	overGranted := connectionAdmission{Limit: 40, Budget: 60} // 40 usable, 40 held elsewhere

	store := &fakeLoginStore{limit: 40, others: 40, noLogin: true}
	if _, err := checkInstanceLoginResize(ctx, store, "prod", overGranted); !errors.Is(err, errNoConnectionBudget) {
		t.Fatalf("the check let a disabled login be enabled with no room for it: %v", err)
	}
	if _, err := growInstanceLogin(ctx, store, "prod", overGranted, noFence); !errors.Is(err, errNoConnectionBudget) {
		t.Fatalf("the grow let a disabled login be enabled with no room for it: %v", err)
	}
	if !store.noLogin || slices.Contains(store.log, "enable") || store.altered() {
		t.Fatalf("a refused grow changed the disabled login: %s", strings.Join(store.log, ","))
	}

	store = &fakeLoginStore{limit: 40, others: 0, noLogin: true}
	if _, err := checkInstanceLoginResize(ctx, store, "prod", overGranted); err != nil || store.admitted != 1 {
		t.Fatalf("the check over a disabled login with room returned %v after %d admission(s); want nil after 1", err, store.admitted)
	}
	store.log = nil
	if have, err := growInstanceLogin(ctx, store, "prod", overGranted, noFence); err != nil || have != 40 {
		t.Fatalf("an admitted enable returned (%d, %v), want (40, nil)", have, err)
	}
	if store.noLogin || store.limit != 40 {
		t.Fatalf("the admitted grow left the login disabled=%t at %d, want enabled at 40", store.noLogin, store.limit)
	}
	if got := strings.Join(store.log, ","); got != "lock,login,admission,enable,unlock" {
		t.Fatalf("an admitted enable ran %s; want the login read, admission and the LOGIN under the lock", got)
	}

	// A release that needs less: the login is enabled at what it holds, and only the shrink after
	// the rollout lowers it — the old release's pods are still running when it is enabled.
	store = &fakeLoginStore{limit: 60, noLogin: true}
	if _, err := growInstanceLogin(ctx, store, "prod", connectionAdmission{Limit: 40, Budget: 150}, noFence); err != nil {
		t.Fatal(err)
	}
	if store.noLogin || store.limit != 60 {
		t.Fatalf("enabling a login before a shrinking rollout left it disabled=%t at %d, want enabled at 60", store.noLogin, store.limit)
	}
}

// 🔴 THE GROW ADMITS AGAIN, UNDER THE LOCK. The check at the start of the upgrade is the
// early answer; room can be taken between it and the grow, and a grow that trusted the
// check would write a limit the store no longer has.
func TestTheGrowIsAdmittedUnderTheLock(t *testing.T) {
	ctx := context.Background()
	store := &fakeLoginStore{limit: 40, others: 60}
	_, err := growInstanceLogin(ctx, store, "prod", connectionAdmission{Limit: 80, Budget: 150}, noFence)
	if !errors.Is(err, errNoConnectionBudget) {
		t.Fatalf("a grow the store has no room for was not refused: %v", err)
	}
	if store.altered() {
		t.Fatal("a refused grow altered the login anyway")
	}
	if got := strings.Join(store.log, ","); got != "lock,login,admission,unlock" {
		t.Fatalf("a refused grow ran %s; want the login read and admission under the lock, and no ALTER", got)
	}

	store = &fakeLoginStore{limit: 40, others: 20}
	if have, err := growInstanceLogin(ctx, store, "prod", connectionAdmission{Limit: 80, Budget: 150}, noFence); err != nil || have != 40 {
		t.Fatalf("an admitted grow returned (%d, %v), want (40, nil)", have, err)
	}
	if store.limit != 80 {
		t.Fatalf("an admitted grow left the login at %d, want 80", store.limit)
	}
	if got := strings.Join(store.log, ","); got != "lock,login,admission,alter,unlock" {
		t.Fatalf("an admitted grow ran %s; want the lock taken before the login read, the admission and the ALTER", got)
	}
}

// 🔴 THE SHRINK READS WHAT THE LOGIN HOLDS. A re-run after a failed rollout grew nothing,
// and still has to bring a login left at the larger limit down.
func TestTheShrinkComparesAgainstWhatTheLoginHolds(t *testing.T) {
	ctx := context.Background()
	store := &fakeLoginStore{limit: 320}
	if have, err := shrinkInstanceLogin(ctx, store, "prod", connectionAdmission{Limit: 280, Budget: 600}); err != nil || have != 320 {
		t.Fatalf("shrink returned (%d, %v), want (320, nil)", have, err)
	}
	if store.limit != 280 {
		t.Fatalf("the login was left at %d, want 280", store.limit)
	}

	// Never upwards: raising is the grow's, and only with admission.
	store = &fakeLoginStore{limit: 200}
	if _, err := shrinkInstanceLogin(ctx, store, "prod", connectionAdmission{Limit: 280, Budget: 600}); err != nil || store.altered() {
		t.Fatalf("a shrink below the need raised the login (err %v, calls %v)", err, store.log)
	}
}

// 🔴 A REHEARSAL OPENS NO SESSION. The only session dcctl opens converges the provisioner
// role as the superuser first, which is a write.
func TestARehearsedUpgradeOpensNoSessionOnTheStore(t *testing.T) {
	restore := upgradeLoginSession
	t.Cleanup(func() { upgradeLoginSession = restore })
	upgradeLoginSession = func(context.Context, *State, func(instanceDBQuerier) error) error {
		t.Error("a dry run opened a session on the relational store")
		return nil
	}
	st := &State{Instance: "prod", DryRun: true, EnabledAreas: []string{"user-management", "dashboard-management"}}
	out := captureStdout(t, func() {
		if err := precheckUpgradeLogin(context.Background(), st); err != nil {
			t.Errorf("the rehearsed check failed: %v", err)
		}
	})
	if !strings.Contains(out, "[dry-run]") || !strings.Contains(out, "80 connections") {
		t.Fatalf("the rehearsal did not say what the real run checks:\n%s", out)
	}
}

// 🔴 A REFUSAL IS THE TYPED BUDGET REFUSAL, NAMING THE REMEDY. Driven through the session
// seam, so the wrapping the step adds is what is checked.
func TestAnUpgradeOverBudgetIsRefusedNamingTheRemedy(t *testing.T) {
	restore := upgradeLoginSession
	t.Cleanup(func() { upgradeLoginSession = restore })
	store := &fakeLoginStore{limit: 40, others: 60}
	upgradeLoginSession = func(_ context.Context, _ *State, fn func(instanceDBQuerier) error) error {
		return fn(store)
	}
	st := &State{
		Instance:     "prod",
		EnabledAreas: []string{"user-management", "dashboard-management"},
		Install:      &InstallRecord{Outputs: InstallOutputs{Rdb: ClusterRdb{MaxConnections: 150}}},
	}
	var err error
	captureStdout(t, func() { err = precheckUpgradeLogin(context.Background(), st) })
	var typed *ErrConnectionBudget
	if !errors.As(err, &typed) {
		t.Fatalf("an upgrade over budget was not refused as a budget refusal: %v", err)
	}
	for _, want := range []string{"--max-connections", "80 connections, up from 40", "nothing has been changed"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if store.altered() {
		t.Fatal("the check altered the login")
	}
}

// 🔴 A FULL INSTANCE GAINS THE AUTOMATION AREA ON UPGRADE, AND ITS POOL WITH IT. An instance that
// fitted its store before can be refused for that alone, and the refusal must say which area the
// need comes from, or the operator sees a number grow with no cause. The control is the same
// refusal for an instance that does not run the area: it is refused (the budget is smaller still)
// and names no automation.
func TestAnUpgradeRefusedForANewAreasPoolNamesTheArea(t *testing.T) {
	restore := upgradeLoginSession
	t.Cleanup(func() { upgradeLoginSession = restore })

	full := &State{Instance: "prod", Profile: "full",
		Install: &InstallRecord{Outputs: InstallOutputs{Rdb: ClusterRdb{MaxConnections: 1000}}}}
	need, err := instanceConnectionLimit(full)
	if err != nil {
		t.Fatal(err)
	}
	// automation's pool is on its own login (areaLoginWired); the instance's login gains its
	// migration Job's connections over what the release before needed.
	withoutAutomation := need - migrateJobConnections
	// The login holds exactly what the release before needed, and the store has no room for more.
	store := &fakeLoginStore{limit: int32(withoutAutomation), others: int32(1000 - withoutAutomation)}
	upgradeLoginSession = func(_ context.Context, _ *State, fn func(instanceDBQuerier) error) error { return fn(store) }

	captureStdout(t, func() { err = precheckUpgradeLogin(context.Background(), full) })
	var typed *ErrConnectionBudget
	if !errors.As(err, &typed) {
		t.Fatalf("a full instance gaining a pool over budget was not refused: %v", err)
	}
	for _, want := range []string{fmt.Sprintf("%d connections, up from %d", need, withoutAutomation), "automation 40", "nothing has been changed"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if store.altered() {
		t.Fatal("the check altered the login")
	}

	core := &State{Instance: "prod", EnabledAreas: []string{"user-management", "dashboard-management"},
		Install: &InstallRecord{Outputs: InstallOutputs{Rdb: ClusterRdb{MaxConnections: 150}}}}
	store = &fakeLoginStore{limit: 40, others: 60}
	captureStdout(t, func() { err = precheckUpgradeLogin(context.Background(), core) })
	if !errors.As(err, &typed) {
		t.Fatalf("control: the smaller refusal was not refused: %v", err)
	}
	if strings.Contains(err.Error(), "automation") {
		t.Fatalf("control: an instance without the area names it: %v", err)
	}
	if !strings.Contains(err.Error(), "dashboard-management 40") {
		t.Fatalf("control: the refusal does not name its own areas: %v", err)
	}
}

// resizeCalls swaps resizeUpgradeLogin for a recorder.
func resizeCalls(t *testing.T, fail map[loginResize]error) *[]string {
	t.Helper()
	restore := resizeUpgradeLogin
	t.Cleanup(func() { resizeUpgradeLogin = restore })
	var calls []string
	resizeUpgradeLogin = func(_ context.Context, _ *State, dir loginResize) error {
		calls = append(calls, map[loginResize]string{loginResizeGrow: "grow", loginResizeShrink: "shrink"}[dir])
		return fail[dir]
	}
	return &calls
}

// 🔴 GROW, ROLL, SHRINK — AND A FAILED ROLLOUT SHRINKS NOTHING. The old release's pods
// may still be running after a failed rollout, holding the connections the shrink would
// take away; and a refused grow must not reach the rollout it was sizing for.
func TestTheRolloutIsBracketedByAGrowAndAShrink(t *testing.T) {
	ctx := context.Background()

	calls := resizeCalls(t, nil)
	if err := rolloutWithLoginResize(ctx, &State{}, func() error {
		*calls = append(*calls, "rollout")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(*calls, ","); got != "grow,rollout,shrink" {
		t.Fatalf("the rollout ran as %s; want grow,rollout,shrink", got)
	}

	calls = resizeCalls(t, nil)
	rolloutErr := errors.New("services did not roll over")
	if err := rolloutWithLoginResize(ctx, &State{}, func() error {
		*calls = append(*calls, "rollout")
		return rolloutErr
	}); !errors.Is(err, rolloutErr) {
		t.Fatalf("a failed rollout returned %v", err)
	}
	if got := strings.Join(*calls, ","); got != "grow,rollout" {
		t.Fatalf("a failed rollout ran as %s; want grow,rollout and no shrink", got)
	}

	growErr := errors.New("no room")
	calls = resizeCalls(t, map[loginResize]error{loginResizeGrow: growErr})
	if err := rolloutWithLoginResize(ctx, &State{}, func() error {
		*calls = append(*calls, "rollout")
		return nil
	}); !errors.Is(err, growErr) {
		t.Fatalf("a refused grow returned %v", err)
	}
	if got := strings.Join(*calls, ","); got != "grow" {
		t.Fatalf("a refused grow ran as %s; want the grow alone", got)
	}
}

// 🔴 AND UPGRADE HAS TO CALL THEM, IN THIS ORDER. Upgrade reaches a cluster from its first
// line, so no unit test drives it: a check moved after recordUpgradedVersion — a refusal
// that then leaves the instance declared on a release it cannot run — or a helm upgrade
// moved out of the bracket would break nothing above.
func TestUpgradeChecksTheBudgetFirstAndRollsOutInsideTheBracket(t *testing.T) {
	// The lock first: the session the check opens converges the provisioner role, a write to the
	// shared store that a run which does not hold the lock must not make.
	want := []string{"takeUpgradeClaim", "precheckUpgradeLogin", "recordUpgradedVersion", "upgradeRollout"}
	if got := callsWithin(t, "Upgrade", want...); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("Upgrade calls %v; want %v, in that order", got, want)
	}

	var bracket *ast.CallExpr
	everywhere := map[string]int{}
	_, files := packageFiles(t)
	for _, f := range files {
		for _, decl := range f.Decls {
			fd, ok := decl.(*ast.FuncDecl)
			if !ok || fd.Name.Name != "Upgrade" || fd.Body == nil {
				continue
			}
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				if call, ok := n.(*ast.CallExpr); ok {
					if id, ok := call.Fun.(*ast.Ident); ok {
						everywhere[id.Name]++
						if id.Name == "upgradeRollout" {
							bracket = call
						}
					}
				}
				return true
			})
		}
	}
	if bracket == nil || len(bracket.Args) < 3 {
		t.Fatal("Upgrade does not call upgradeRollout")
	}
	inside := map[string]int{}
	ast.Inspect(bracket.Args[2], func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok {
			if id, ok := call.Fun.(*ast.Ident); ok {
				inside[id.Name]++
			}
		}
		return true
	})
	for _, fn := range []string{"helmInstall", "waitForAreasStep"} {
		if inside[fn] == 0 {
			t.Errorf("Upgrade does not call %s inside the rollout the login is sized around", fn)
		}
		if everywhere[fn] != inside[fn] {
			t.Errorf("Upgrade calls %s %d time(s), %d of them outside the rollout the login is sized "+
				"around", fn, everywhere[fn], everywhere[fn]-inside[fn])
		}
	}
}

// 🔴 A FAILED SHRINK WARNS AND LETS THE UPGRADE FINISH. The services are already on the new
// release; failing here would skip the report and the escrow check, and call a working
// upgrade a failed one. A failed GROW still fails: the rollout has not started.
func TestAFailedShrinkWarnsAndDoesNotFailTheUpgrade(t *testing.T) {
	restore := upgradeLoginSession
	t.Cleanup(func() { upgradeLoginSession = restore })
	st := &State{
		Instance:     "prod",
		EnabledAreas: []string{"user-management", "dashboard-management"}, // 80
		Install:      &InstallRecord{Outputs: InstallOutputs{Rdb: ClusterRdb{MaxConnections: 600}}},
	}
	alterErr := errors.New("connection reset")

	store := &fakeLoginStore{limit: 120, alterErr: alterErr}
	upgradeLoginSession = func(_ context.Context, _ *State, fn func(instanceDBQuerier) error) error { return fn(store) }
	var err error
	out := captureStdout(t, func() { err = resizeUpgradeLogin(context.Background(), st, loginResizeShrink) })
	if err != nil {
		t.Fatalf("a failed shrink failed the upgrade: %v", err)
	}
	for _, want := range []string{"warning", "from 120 to 80 failed", "connection reset", "re-run `dcctl upgrade`"} {
		if !strings.Contains(out, want) {
			t.Errorf("the warning does not say %q:\n%s", want, out)
		}
	}

	// The control: the same failure on the grow is an error.
	store = &fakeLoginStore{limit: 40, alterErr: alterErr}
	readLogins := areaDatabaseLogins
	t.Cleanup(func() { areaDatabaseLogins = readLogins })
	areaDatabaseLogins = func(context.Context, *State, []areaLimit) ([]areaLogin, error) {
		return nil, nil
	}
	captureStdout(t, func() { err = resizeUpgradeLogin(context.Background(), st, loginResizeGrow) })
	if !errors.Is(err, alterErr) {
		t.Fatalf("a failed grow did not fail the upgrade: %v", err)
	}
}

// 🔴 A GATE THAT FAILS LEAVES NOTHING UNDONE. The Gateway's certificate gate used to run inside
// the login bracket, so its failure skipped the shrink and the callout encryption on an upgrade
// whose services were already on the new release.
func TestAFailedGateLeavesTheLoginShrunkAndTheCalloutEncrypted(t *testing.T) {
	ctx := context.Background()
	gateErr := errors.New("the Gateway has no certificate")

	calls := resizeCalls(t, nil)
	step := func(name string, err error) func() error {
		return func() error { *calls = append(*calls, name); return err }
	}
	if err := upgradeRollout(ctx, &State{}, step("rollout", nil), step("callout", nil), step("gate", gateErr)); !errors.Is(err, gateErr) {
		t.Fatalf("a failed gate returned %v, want its own error", err)
	}
	if got := strings.Join(*calls, ","); got != "grow,rollout,shrink,callout,gate" {
		t.Fatalf("the upgrade ran as %s; want grow,rollout,shrink,callout,gate", got)
	}

	// Negative controls: the gate does not run when the work before it did not finish.
	calls = resizeCalls(t, nil)
	rolloutErr := errors.New("services did not roll over")
	if err := upgradeRollout(ctx, &State{}, step("rollout", rolloutErr), step("callout", nil), step("gate", gateErr)); !errors.Is(err, rolloutErr) {
		t.Fatalf("a failed rollout returned %v", err)
	}
	if got := strings.Join(*calls, ","); got != "grow,rollout" {
		t.Fatalf("a failed rollout ran as %s; want grow,rollout", got)
	}
	calls = resizeCalls(t, nil)
	calloutErr := errors.New("broker apply failed")
	if err := upgradeRollout(ctx, &State{}, step("rollout", nil), step("callout", calloutErr), step("gate", gateErr)); !errors.Is(err, calloutErr) {
		t.Fatalf("a failed callout apply returned %v", err)
	}
	if got := strings.Join(*calls, ","); got != "grow,rollout,shrink,callout" {
		t.Fatalf("a failed callout apply ran as %s; want grow,rollout,shrink,callout", got)
	}
}

// And Upgrade hands each piece to the slot that gives it that order: the callout encryption as
// the work after the rollout, the certificate gate as the gate, and the gate NOT inside the
// rollout the login is sized around.
func TestUpgradeHandsTheGateToTheGateSlot(t *testing.T) {
	upgrade, _ := upgradeFuncDecl(t)
	var call *ast.CallExpr
	ast.Inspect(upgrade.Body, func(n ast.Node) bool {
		if c, ok := n.(*ast.CallExpr); ok {
			if id, ok := c.Fun.(*ast.Ident); ok && id.Name == "upgradeRollout" {
				call = c
			}
		}
		return true
	})
	if call == nil || len(call.Args) != 5 {
		t.Fatal("Upgrade does not call upgradeRollout(ctx, st, rollout, afterRollout, gate)")
	}
	callsIn := func(arg ast.Expr, name string) bool {
		found := false
		ast.Inspect(arg, func(n ast.Node) bool {
			if c, ok := n.(*ast.CallExpr); ok {
				if id, ok := c.Fun.(*ast.Ident); ok && id.Name == name {
					found = true
				}
			}
			return true
		})
		return found
	}
	for slot, want := range map[int]map[string]bool{
		2: {"helmInstall": true, "waitForAreasStep": true, "enableCalloutEncryption": false, "waitForGatewayCertificate": false},
		3: {"enableCalloutEncryption": true, "waitForGatewayCertificate": false},
		4: {"waitForGatewayCertificate": true, "enableCalloutEncryption": false, "helmInstall": false},
	} {
		for fn, in := range want {
			if callsIn(call.Args[slot], fn) != in {
				t.Errorf("upgradeRollout argument %d: calls %s = %v, want %v", slot, fn, !in, in)
			}
		}
	}
}

// 🔴 THE ADVISORY LOCK CAN BLOCK FOR AS LONG AS ANOTHER ADMISSION HOLDS IT. A run whose cluster
// lock was reclaimed while it waited changes no login once it gets the advisory lock, and
// still gives that lock back.
func TestTheLoginGrowAsksTheClusterLockOnceTheAdvisoryLockIsHeld(t *testing.T) {
	store := &fakeLoginStore{limit: 20}
	lost := errors.New("cluster lock lost")
	_, err := growInstanceAndAreaLogins(t.Context(), store, "prod", connectionAdmission{Limit: 40, Budget: 150},
		[]areaLogin{{Area: "x", Password: "pw-x", Limit: 5}}, func(context.Context) error { return lost })
	if !errors.Is(err, lost) {
		t.Fatalf("grow after losing the cluster lock = %v", err)
	}
	if !slices.Equal(store.log, []string{"lock", "unlock"}) {
		t.Fatalf("statements after losing the cluster lock: %v, want only the advisory lock and its release", store.log)
	}
	// The control: the same grow with the lock held reads, admits and alters.
	store = &fakeLoginStore{limit: 20}
	if _, err := growInstanceLogin(t.Context(), store, "prod", connectionAdmission{Limit: 40, Budget: 150}, noFence); err != nil || !store.altered() {
		t.Fatalf("grow with the lock held: %v, statements %v", err, store.log)
	}
}
