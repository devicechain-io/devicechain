// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
	pgx "github.com/jackc/pgx/v5"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
)

// disableAreaState is the State `dcctl disable-area local guide <area>` builds before the
// cluster reads, over a declaration the test supplies.
func disableAreaState(t *testing.T, inst *dcv1beta1.Instance, area string) (*State, error) {
	t.Helper()
	st := &State{Instance: "guide", Provider: "local", Values: map[string]string{}}
	return st, applyUpgradeDeclaration(st, inst, UpgradeOptions{
		Options:     Options{Instance: "guide"},
		DisableArea: area,
	})
}

// automationEnabledGuide is a default-profile declaration, last run Ready, that enable-area
// added automation to.
func automationEnabledGuide(phase string) *dcv1beta1.Instance {
	inst := guideDeclaration()
	inst.Spec.ExtraFunctionalAreas = []string{"automation"}
	setPhase(inst, phase)
	return inst
}

// 🔴 THE REFUSAL IS THE COMMAND'S FIRST RULE. Only an area-bound area keeps its data in a schema
// of its own that nothing else serves; every other area keeps today's refusal, with today's
// reason, and the answer names what CAN be disabled.
func TestOnlyAnAreaBoundAreaCanBeDisabled(t *testing.T) {
	if _, err := CheckDisableAreaRequest("automation"); err != nil {
		t.Fatalf("automation, the area-bound area, was refused: %v", err)
	}
	refused := 0
	for _, a := range knownAreaNames() {
		if auth.IsAreaBoundCaller(a) {
			continue
		}
		refused++
		_, err := CheckDisableAreaRequest(a)
		if err == nil {
			t.Errorf("%s is not area-bound and was let through to be disabled", a)
			continue
		}
		for _, want := range []string{"cannot be disabled", "leave that data with nothing serving it", "automation"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("the refusal of %s does not say %q: %v", a, want, err)
			}
		}
	}
	if refused == 0 {
		t.Fatal("the catalog has no area that is not area-bound, so nothing was judged")
	}

	// Typos and blanks are answered with what would have been accepted, before any cluster.
	if _, err := CheckDisableAreaRequest("automatoin"); err == nil || !strings.Contains(err.Error(), `unknown functional area "automatoin"`) ||
		!strings.Contains(err.Error(), "automation") {
		t.Errorf("a misspelled area returned %v, want the catalog refusal naming the known areas", err)
	}
	if _, err := CheckDisableAreaRequest("  "); err == nil {
		t.Error("a blank area name was accepted")
	}
}

// The refusal is also made where the State is built, not only on the command line, so a caller
// that skips the command layer cannot disable what the command would refuse.
func TestDisableAreaStateRefusesAnAreaThatIsNotAreaBound(t *testing.T) {
	inst := readyGuide()
	inst.Spec.ExtraFunctionalAreas = []string{"mcp"}
	_, err := disableAreaState(t, inst, "mcp")
	if err == nil || !strings.Contains(err.Error(), "cannot be disabled") {
		t.Fatalf("disabling mcp over the State returned %v, want the refusal", err)
	}
	// The refusal names what was asked for: the checked name is empty when the check refuses.
	if !strings.Contains(err.Error(), `disabling "mcp" on instance "guide"`) {
		t.Errorf("the refusal does not name the area that was asked for: %v", err)
	}
}

func TestPlanAreaRemoval(t *testing.T) {
	// Added on top of the profile: it leaves the delta, and only it.
	delta, declared, err := planAreaRemoval("default", []string{"mcp", "automation"}, "automation")
	if err != nil || !declared || !slices.Equal(delta, []string{"mcp"}) {
		t.Errorf("removing a declared area gave delta %v declared=%v err=%v, want [mcp] true", delta, declared, err)
	}
	// Never declared on a profile that does not run it: nothing to take out.
	delta, declared, err = planAreaRemoval("default", nil, "automation")
	if err != nil || declared || len(delta) != 0 {
		t.Errorf("removing an area that was never added gave delta %v declared=%v err=%v", delta, declared, err)
	}
	// An area the profile deploys cannot leave through the delta.
	if _, _, err := planAreaRemoval("full", nil, "automation"); err == nil ||
		!strings.Contains(err.Error(), `part of the "full" profile`) {
		t.Errorf("an area of the profile was let through: %v", err)
	}
	// An area another enabled area needs is refused, naming both.
	_, _, err = planAreaRemoval("telemetry", []string{"event-processing", "outbound-connectors"}, "event-processing")
	if err == nil || !strings.Contains(err.Error(), "without event-processing cannot be deployed") ||
		!strings.Contains(err.Error(), "outbound-connectors") {
		t.Errorf("removing an area another area needs returned %v, want the validation's own reason, naming both", err)
	}
	// The validation's reason is carried, not replaced with a guess at it.
	if strings.Contains(err.Error(), "disable it first") {
		t.Errorf("the refusal still claims to know why the set is invalid: %v", err)
	}
}

// 🔴 THE DECLARATION LOSES THE AREA, and what that means for "nothing to do" is the mirror of
// enable-area's: undeclared AND the last run ended Ready, never undeclared alone.
func TestDisableAreaSettlesAgainstTheDeclaration(t *testing.T) {
	for _, c := range []struct {
		name         string
		inst         *dcv1beta1.Instance
		wantSettled  bool
		wantDelta    []string
		wantRenders  bool
		wantDeclared bool
	}{
		{"declared, Ready: the release must drop it", automationEnabledGuide(dcv1beta1.PhaseReady), false, nil, false, true},
		{"declared, Failed", automationEnabledGuide(dcv1beta1.PhaseFailed), false, nil, false, true},
		{"already undeclared, Ready", readyGuide(), true, nil, false, false},
		{"already undeclared, the last run Failed (a disable that stopped half-way)", func() *dcv1beta1.Instance {
			i := guideDeclaration()
			setPhase(i, dcv1beta1.PhaseFailed)
			return i
		}(), false, nil, false, false},
		{"already undeclared, an upgrade that never ended", func() *dcv1beta1.Instance {
			i := guideDeclaration()
			setPhase(i, dcv1beta1.PhaseUpgrading)
			return i
		}(), false, nil, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			st, err := disableAreaState(t, c.inst, "automation")
			if err != nil {
				t.Fatal(err)
			}
			ch := st.AreaChange
			if !ch.Disabling() || ch.Removed != "automation" || len(ch.Added) != 0 {
				t.Fatalf("AreaChange = %+v, want a disable of automation that adds nothing", ch)
			}
			if ch.Settled != c.wantSettled {
				t.Errorf("settled = %v, want %v", ch.Settled, c.wantSettled)
			}
			if len(st.EnableAreas) != len(c.wantDelta) {
				t.Errorf("the declaration's delta is %v, want %v: the area was not taken out", st.EnableAreas, c.wantDelta)
			}
			if slices.Contains(st.EnabledAreas, "automation") {
				t.Errorf("the area set the run renders still holds automation: %v", st.EnabledAreas)
			}
		})
	}
}

// 🔴 A DISABLE MUST NOT MOVE THE VERSION, as an enable must not: over another release the
// run would apply this dcctl's chart under the old images.
func TestDisableAreaRefusesAnInstanceOnAnotherRelease(t *testing.T) {
	saved := DefaultImageVersion
	t.Cleanup(func() { DefaultImageVersion = saved })

	DefaultImageVersion = "v0.22.0" // guideDeclaration runs v0.21.1
	_, err := disableAreaState(t, automationEnabledGuide(dcv1beta1.PhaseReady), "automation")
	if err == nil {
		t.Fatal("disable-area from a v0.22.0 dcctl over a v0.21.1 instance was let through")
	}
	for _, want := range []string{"v0.21.1", "v0.22.0", "Disabling an area applies", "dcctl upgrade local guide --version v0.22.0", "disable the area with"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	stampRelease(t, testReleaseManifest("v0.21.1", 'a'))
	if _, err := disableAreaState(t, automationEnabledGuide(dcv1beta1.PhaseReady), "automation"); err != nil {
		t.Errorf("the matching release was refused: %v", err)
	}
}

// An image source beside the area is refused, as enable-area refuses one: the verb keeps the
// images the instance runs.
func TestDisableAreaRefusesAnImageSourceBesideTheArea(t *testing.T) {
	st := &State{Instance: "guide", Provider: "local", Values: map[string]string{}}
	err := applyUpgradeDeclaration(st, automationEnabledGuide(dcv1beta1.PhaseReady), UpgradeOptions{
		Options:     Options{Instance: "guide", ImageVersion: "v9.9.9"},
		DisableArea: "automation",
	})
	if err == nil || !strings.Contains(err.Error(), "disabling an area on instance") {
		t.Fatalf("an image version beside disable-area returned %v, want the refusal", err)
	}
}

// One area change per run: a request to enable and to disable at once is refused before either
// is settled against the declaration.
func TestAnEnableBesideADisableIsRefused(t *testing.T) {
	st := &State{Instance: "guide", Provider: "local", Values: map[string]string{}}
	err := applyUpgradeDeclaration(st, automationEnabledGuide(dcv1beta1.PhaseReady), UpgradeOptions{
		Options:     Options{Instance: "guide"},
		EnableAreas: []string{"mcp"},
		DisableArea: "automation",
	})
	if err == nil || !strings.Contains(err.Error(), "one or the other") {
		t.Fatalf("enabling mcp and disabling automation in one run returned %v, want the refusal", err)
	}
	if st.AreaChange != nil {
		t.Errorf("a refused request still settled an area change: %+v", st.AreaChange)
	}
}

// 🔴 RECORDED, OR THE NEXT UPGRADE PUTS THE AREA BACK. The delta the declaration holds is what
// every later run renders from, so a disable that took the area out of the release and left it
// in the declaration would be undone by the next plain `dcctl upgrade`.
func TestADisabledAreaStaysDisabledThroughTheNextUpgrade(t *testing.T) {
	before := atVersion(t, "ghcr.io/devicechain-io", "v1.2.0")
	before.Spec.ExtraFunctionalAreas = []string{"mcp", "automation"}
	dyn := declaring(t, before)

	st := upgradingFrom(before, "ghcr.io/devicechain-io", "v1.2.0")
	st.EnableAreas = []string{"mcp"}
	st.AreaChange = &AreaChange{Requested: []string{"automation"}, Removed: "automation"}
	if err := recordUpgradedVersion(t.Context(), dyn, "prod", st); err != nil {
		t.Fatalf("recording the disable: %v", err)
	}
	inst := readBack(t, dyn, "prod")
	if got := inst.Spec.ExtraFunctionalAreas; !slices.Equal(got, []string{"mcp"}) {
		t.Fatalf("the declaration records extra areas %v, want [mcp]", got)
	}

	next := &State{Instance: "prod", Values: map[string]string{}}
	if err := applyUpgradeDeclaration(next, inst, UpgradeOptions{}); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(next.EnabledAreas, "automation") || !slices.Contains(next.EnabledAreas, "mcp") {
		t.Errorf("the next upgrade deploys %v: automation came back or mcp was lost", next.EnabledAreas)
	}
}

// The rehearsal says what it would take away and writes nothing.
func TestADisableDryRunSaysWhatItWouldRemove(t *testing.T) {
	st := &State{Instance: "guide", Provider: "local",
		AreaChange: &AreaChange{Requested: []string{"automation"}, Removed: "automation"}}
	got := captureStdout(t, func() { sayUpgradeDryRun(st) })
	for _, want := range []string{
		"undeploy automation", "keeping its schema and rows", "guide_automation",
		"dci-guide-mint-automation", "dci-guide-rdb-automation", "dci-guide-config-automation-migrate",
		"refused, with nothing dropped, if it owns anything",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the dry run does not say %q:\n%s", want, got)
		}
	}
}

// ---- what a disabled area leaves behind, against a fake cluster -------------------------------

const cleanupInstance = "guide"

func cleanupState() *State {
	return &State{Instance: cleanupInstance, InstanceUID: testUID, Provider: "local",
		AreaChange: &AreaChange{Requested: []string{"automation"}, Removed: "automation"}}
}

func seedOwnedSecret(t *testing.T, c *fake.Clientset, name string, owner secretOwner) {
	t.Helper()
	if err := writeOwnedSecret(context.Background(), c, owner, ownedSecret{
		Name: name, Namespace: InstanceNamespace(cleanupInstance), Type: corev1.SecretTypeOpaque,
		Data: map[string]string{"k": "v"},
	}, time.Now); err != nil {
		t.Fatal(err)
	}
}

func areaSecretNames(t *testing.T, c *fake.Clientset) []string {
	t.Helper()
	l, err := c.CoreV1().Secrets(InstanceNamespace(cleanupInstance)).List(context.Background(), metav1.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, s := range l.Items {
		out = append(out, s.Name)
	}
	slices.Sort(out)
	return out
}

// seedAreaSecrets writes the Secrets dcctl writes for the area, plus two it must not touch.
func seedAreaSecrets(t *testing.T, c *fake.Clientset) {
	t.Helper()
	own := instanceOwner(cleanupInstance, testUID)
	for _, n := range disabledAreaSecretNames(cleanupInstance, "automation") {
		seedOwnedSecret(t, c, n, own)
	}
	// Another area's, and the instance's own document: neighbours that share the prefix.
	seedOwnedSecret(t, c, areaMintSecretName(cleanupInstance, "mcp"), own)
	seedOwnedSecret(t, c, "dci-"+cleanupInstance+"-config", own)
}

func TestTheAreaSecretsAreTheSecretsDcctlWrites(t *testing.T) {
	want := []string{
		"dci-guide-automation-intent-events",
		"dci-guide-config-automation",
		"dci-guide-config-automation-migrate",
		"dci-guide-mint-automation",
		"dci-guide-rdb-automation",
	}
	got := slices.Clone(disabledAreaSecretNames("guide", "automation"))
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("the area's Secrets are %v, want %v", got, want)
	}
	// And they are what the writers name, not a second spelling of the names.
	if areaConfigSecretName("guide", "automation", config.PurposeMigrate) != "dci-guide-config-automation-migrate" {
		t.Error("the migrate document's name moved")
	}
}

// The migrate document carries the instance owner's database credential, so
// leaving it behind is a credential with no consumer.
func TestRemovingAreaSecretsDeletesOnlyTheAreasSecrets(t *testing.T) {
	c := fake.NewSimpleClientset()
	seedAreaSecrets(t, c)
	st := cleanupState()
	actions, err := removeAreaSecrets(t.Context(), c, st, "automation")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := areaSecretNames(t, c), []string{"dci-guide-config", "dci-guide-mint-mcp"}; !slices.Equal(got, want) {
		t.Errorf("left %v, want %v", got, want)
	}
	if len(actions) != 1 || !strings.Contains(actions[0], "dci-guide-config-automation-migrate") {
		t.Errorf("actions = %v, want one line naming the migrate document", actions)
	}
	// Again: nothing present, nothing done, and no action to report.
	actions, err = removeAreaSecrets(t.Context(), c, st, "automation")
	if err != nil || len(actions) != 0 {
		t.Errorf("a second removal did %v (err %v), want nothing", actions, err)
	}
}

// 🔴 A SECRET THIS GENERATION DID NOT WRITE IS REFUSED, WITH NOTHING DELETED. The mint Secret may
// be the operator's own credential; a Secret from a destroyed instance of the same name is not
// this one's to remove either.
func TestAForeignAreaSecretIsRefusedAndNothingIsDeleted(t *testing.T) {
	for _, c := range []struct {
		name string
		seed func(t *testing.T, c *fake.Clientset)
		want string
	}{
		{"not written by dcctl", func(t *testing.T, c *fake.Clientset) {
			if _, err := c.CoreV1().Secrets(InstanceNamespace(cleanupInstance)).Create(t.Context(), &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: areaMintSecretName(cleanupInstance, "automation"), Namespace: InstanceNamespace(cleanupInstance)},
				Data:       map[string][]byte{"credential": []byte("operator-owned")},
			}, metav1.CreateOptions{}); err != nil {
				t.Fatal(err)
			}
		}, "did not write"},
		{"a previous generation's", func(t *testing.T, c *fake.Clientset) {
			seedOwnedSecret(t, c, areaMintSecretName(cleanupInstance, "automation"), instanceOwner(cleanupInstance, "another-uid"))
		}, "dcctl"},
	} {
		t.Run(c.name, func(t *testing.T) {
			cs := fake.NewSimpleClientset()
			seedOwnedSecret(t, cs, areaDatabaseSecretName(cleanupInstance, "automation"), instanceOwner(cleanupInstance, testUID))
			c.seed(t, cs)
			before := areaSecretNames(t, cs)

			_, err := removeAreaSecrets(t.Context(), cs, cleanupState(), "automation")
			if err == nil || !strings.Contains(err.Error(), "dci-guide-mint-automation") || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("a foreign Secret returned %v, want a refusal naming it", err)
			}
			if after := areaSecretNames(t, cs); !slices.Equal(before, after) {
				t.Errorf("a refused removal still deleted: before %v, after %v", before, after)
			}
		})
	}
}

func areaHookJobFixture(name, area string, failed bool) *batchv1.Job {
	j := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{
		Name: name, Namespace: InstanceNamespace(cleanupInstance),
		Labels: map[string]string{"devicechain.io/instance": cleanupInstance, "devicechain.io/component": "area-migrate", "devicechain.io/area": area},
	}}
	if failed {
		j.Status.Conditions = []batchv1.JobCondition{{Type: batchv1.JobFailed, Status: corev1.ConditionTrue}}
	}
	return j
}

func areaHookPodFixture(name, area string, phase corev1.PodPhase) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: InstanceNamespace(cleanupInstance),
			Labels: map[string]string{"devicechain.io/instance": cleanupInstance, "devicechain.io/component": "area-migrate", "devicechain.io/area": area}},
		Status: corev1.PodStatus{Phase: phase},
	}
}

// 🔴 A RETAINED FAILED HOOK KEEPS A CREDENTIAL-BEARING POD SPEC FOR AN AREA THAT IS OFF. Removing
// the area from the rendering does not clean it, so disable does — this area's only, and only a
// failed Job and a finished pod: a Job still running is somebody's live work.
func TestDisableRemovesTheAreasRetainedFailedHooks(t *testing.T) {
	c := fake.NewSimpleClientset(
		areaHookJobFixture("guide-automation-migrate", "automation", true),
		areaHookJobFixture("guide-other-migrate", "other", true),
		areaHookJobFixture("guide-running-migrate", "automation", false),
		areaHookPodFixture("guide-automation-migrate-x", "automation", corev1.PodFailed),
		areaHookPodFixture("guide-other-migrate-y", "other", corev1.PodFailed),
		areaHookPodFixture("guide-automation-migrate-live", "automation", corev1.PodRunning),
	)
	actions, err := removeFailedAreaHooks(t.Context(), c, cleanupState(), "automation")
	if err != nil {
		t.Fatal(err)
	}
	ns := InstanceNamespace(cleanupInstance)
	jobs, _ := c.BatchV1().Jobs(ns).List(t.Context(), metav1.ListOptions{})
	var gotJobs []string
	for _, j := range jobs.Items {
		gotJobs = append(gotJobs, j.Name)
	}
	slices.Sort(gotJobs)
	if want := []string{"guide-other-migrate", "guide-running-migrate"}; !slices.Equal(gotJobs, want) {
		t.Errorf("Jobs left %v, want %v: only this area's FAILED Job goes", gotJobs, want)
	}
	pods, _ := c.CoreV1().Pods(ns).List(t.Context(), metav1.ListOptions{})
	var gotPods []string
	for _, p := range pods.Items {
		gotPods = append(gotPods, p.Name)
	}
	slices.Sort(gotPods)
	if want := []string{"guide-automation-migrate-live", "guide-other-migrate-y"}; !slices.Equal(gotPods, want) {
		t.Errorf("pods left %v, want %v: only this area's finished pod goes", gotPods, want)
	}
	if len(actions) != 2 {
		t.Errorf("actions = %v, want one for the Job and one for the pod", actions)
	}
	// A second pass finds nothing.
	if actions, err := removeFailedAreaHooks(t.Context(), c, cleanupState(), "automation"); err != nil || len(actions) != 0 {
		t.Errorf("a second pass did %v (err %v)", actions, err)
	}
}

// ---- the order, and what a refusal keeps -------------------------------------------------------

// scriptedRow answers one QueryRow from values; Scan copies them into the destinations by type.
type scriptedRow struct {
	vals []any
	err  error
}

func (r scriptedRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	if len(dest) != len(r.vals) {
		return fmt.Errorf("scriptedRow: %d destinations for %d values", len(dest), len(r.vals))
	}
	for i, d := range dest {
		reflect.ValueOf(d).Elem().Set(reflect.ValueOf(r.vals[i]))
	}
	return nil
}

type scriptedTag struct{}

func (scriptedTag) String() string { return "OK" }

// scriptedDB is an instanceDBQuerier that records every statement and answers reads from a script.
// execErr, when set, fails the writes it answers an error for (they are still recorded). name
// and log, when set, also record every write as "name: statement" in a log several sessions
// share, which is what gives their statements one order. overCtx collects the writes that were
// run on a context that was already over.
type scriptedDB struct {
	stmts   []string
	reads   func(sql string) (scriptedRow, bool)
	execErr func(sql string) error
	name    string
	log     *[]string
	overCtx []string
}

func (s *scriptedDB) Exec(ctx context.Context, sql string, _ ...any) (pgconnCommandTag, error) {
	stmt := strings.Join(strings.Fields(sql), " ")
	s.stmts = append(s.stmts, stmt)
	if s.log != nil {
		*s.log = append(*s.log, s.name+": "+stmt)
	}
	if ctx.Err() != nil {
		s.overCtx = append(s.overCtx, stmt)
	}
	if s.execErr != nil {
		if err := s.execErr(stmt); err != nil {
			return nil, err
		}
	}
	return scriptedTag{}, nil
}

func (s *scriptedDB) QueryRow(_ context.Context, sql string, _ ...any) pgx.Row {
	s.stmts = append(s.stmts, "READ")
	if r, ok := s.reads(sql); ok {
		return r
	}
	return scriptedRow{err: pgx.ErrNoRows}
}

func (s *scriptedDB) writes() []string {
	var out []string
	for _, st := range s.stmts {
		if st != "READ" {
			out = append(out, st)
		}
	}
	return out
}

// loginRow is what instanceLoginSQL answers for a role: super, createdb, createrole, replication,
// bypassrls, limit, canLogin, admin.
func loginRow(admin bool) scriptedRow {
	return scriptedRow{vals: []any{false, false, false, false, false, int32(5), true, admin}}
}

func neverOpened(context.Context, string, func(instanceDBQuerier) error) error {
	return errors.New("the instance database must not be opened")
}

// 🔴 NOTHING IS TOUCHED WHEN THERE IS NOTHING TO DROP, and nothing when the role is not the one
// dcctl made: not an ALTER, not a session ended, not a DROP.
func TestTheGuardedDropWritesNothingForAnAbsentOrForeignLogin(t *testing.T) {
	t.Run("no such login", func(t *testing.T) {
		db := &scriptedDB{reads: func(sql string) (scriptedRow, bool) { return scriptedRow{}, false }}
		actions, err := dropAreaLoginGuarded(t.Context(), db, neverOpened, "guide", "automation")
		if err != nil || len(actions) != 0 || len(db.writes()) != 0 {
			t.Errorf("an absent login: actions %v err %v writes %v, want none", actions, err, db.writes())
		}
	})
	t.Run("a role dcctl's provisioner did not create", func(t *testing.T) {
		db := &scriptedDB{reads: func(sql string) (scriptedRow, bool) {
			if sql == instanceLoginSQL {
				return loginRow(false), true
			}
			return scriptedRow{}, false
		}}
		_, err := dropAreaLoginGuarded(t.Context(), db, neverOpened, "guide", "automation")
		if !errors.Is(err, errInstanceDatabaseNotOurs) {
			t.Fatalf("a login the provisioner did not make returned %v, want the not-ours refusal", err)
		}
		if w := db.writes(); len(w) != 0 {
			t.Errorf("a refused login was still written to: %v", w)
		}
	})
}

// 🔴 THE EXACT NAME, BUILT AND NEVER TAKEN. The role dropped is <instance>_<area> of an
// area-bound area and nothing else: not the instance's login, not the store's own roles, not a
// name the server reserves, not an area that is not area-bound.
func TestTheGuardedDropRefusesEveryRoleThatIsNotTheAreasLogin(t *testing.T) {
	// 63 bytes is the longest name the server keeps whole: "<instance>_automation".
	longest := strings.Repeat("a", maxRoleNameLen-len("_automation"))
	for _, c := range []struct{ instance, area, why, says string }{
		{"guide", "mcp", "an area that is not area-bound", "not an area-bound area"},
		{"guide", "", "no area", "not an area a database login can be named after"},
		{"guide", "auto_mation", "an underscore in the area", "not an area a database login can be named after"},
		{"pg", "automation", "a name PostgreSQL reserves", `reserves every role name beginning "pg_"`},
		{longest + "a", "automation", "a name PostgreSQL would shorten", "PostgreSQL keeps only the first 63"},
	} {
		t.Run(c.why, func(t *testing.T) {
			// 🔴 THE NAME ITSELF IS JUDGED, AND BY ITS OWN REASON. Asked through the drop alone, a
			// name that slipped past its guard would still end in SOME error (a read the script
			// answers in the wrong shape), and "any error" cannot tell the guard from the accident.
			role, err := guardedAreaRole(c.instance, c.area)
			if err == nil || !strings.Contains(err.Error(), c.says) {
				t.Fatalf("guardedAreaRole(%q, %q) = %q, %v; want a refusal saying %q", c.instance, c.area, role, err, c.says)
			}
			db := &scriptedDB{reads: func(sql string) (scriptedRow, bool) {
				t.Errorf("a refused name still read the store: %s", strings.Join(strings.Fields(sql), " "))
				return scriptedRow{}, false
			}}
			_, err = dropAreaLoginGuarded(t.Context(), db, neverOpened, c.instance, c.area)
			if err == nil || !strings.Contains(err.Error(), c.says) {
				t.Fatalf("the drop of %s/%s returned %v, want the refusal saying %q", c.instance, c.area, err, c.says)
			}
			if len(db.stmts) != 0 {
				t.Errorf("a refused role was read or written to: %v", db.stmts)
			}
		})
	}
	// The control: one byte shorter is the area's login, and exactly the name that was built.
	role, err := guardedAreaRole(longest, "automation")
	if err != nil || len(role) != maxRoleNameLen || role != longest+"_automation" {
		t.Fatalf("a %d-byte login name gave %q (err %v), want it accepted whole", maxRoleNameLen, role, err)
	}
	role, err = guardedAreaRole("guide", "automation")
	if err != nil || role != "guide_automation" {
		t.Fatalf("the area's login is %q (err %v), want guide_automation", role, err)
	}
}

// 🔴 A REFUSAL FOUND BEFORE ANYTHING IS DELETED DELETES NOTHING, AND THE LOGIN COMES BEFORE THE
// SECRETS. The cleanup is judged on a foreign Secret before the database is opened; and when the
// login's removal fails, the Secrets are still there to re-run from.
func TestCleanupOrderAndWhatARefusalKeeps(t *testing.T) {
	st := cleanupState()
	st.KubeContext = "ctx"
	st.Install = &InstallRecord{}

	opened := 0
	savedLogin, savedDB := upgradeLoginSession, upgradeDatabaseSession
	t.Cleanup(func() { upgradeLoginSession, upgradeDatabaseSession = savedLogin, savedDB })
	upgradeDatabaseSession = func(context.Context, *State, string, func(instanceDBQuerier) error) error {
		return errors.New("the instance database must not be opened")
	}

	t.Run("a foreign Secret is refused before the database is opened", func(t *testing.T) {
		opened = 0
		upgradeLoginSession = func(context.Context, *State, func(instanceDBQuerier) error) error {
			opened++
			return nil
		}
		c := fake.NewSimpleClientset()
		seedAreaSecrets(t, c)
		if err := c.CoreV1().Secrets(InstanceNamespace(cleanupInstance)).Delete(t.Context(), areaMintSecretName(cleanupInstance, "automation"), metav1.DeleteOptions{}); err != nil {
			t.Fatal(err)
		}
		seedOwnedSecret(t, c, areaMintSecretName(cleanupInstance, "automation"), instanceOwner(cleanupInstance, "another-uid"))
		before := areaSecretNames(t, c)
		if _, err := cleanupDisabledArea(t.Context(), c, st); err == nil {
			t.Fatal("a foreign Secret did not refuse the cleanup")
		}
		if opened != 0 {
			t.Errorf("the database was opened %d time(s) before the foreign Secret was refused", opened)
		}
		if after := areaSecretNames(t, c); !slices.Equal(before, after) {
			t.Errorf("a refused cleanup deleted Secrets: %v -> %v", before, after)
		}
	})

	t.Run("the login goes first, and a login that cannot be dropped keeps every Secret", func(t *testing.T) {
		c := fake.NewSimpleClientset()
		seedAreaSecrets(t, c)
		before := areaSecretNames(t, c)
		upgradeLoginSession = func(_ context.Context, _ *State, fn func(instanceDBQuerier) error) error {
			// The Secrets are all still there while the login is being removed.
			if got := areaSecretNames(t, c); !slices.Equal(got, before) {
				t.Errorf("Secrets were deleted before the login: %v", got)
			}
			return errors.New("the login owns something")
		}
		if _, err := cleanupDisabledArea(t.Context(), c, st); err == nil || !strings.Contains(err.Error(), "owns something") {
			t.Fatalf("a failed login drop returned %v", err)
		}
		if after := areaSecretNames(t, c); !slices.Equal(before, after) {
			t.Errorf("a login that was not dropped still lost Secrets: %v -> %v", before, after)
		}
	})

	t.Run("then the Secrets", func(t *testing.T) {
		c := fake.NewSimpleClientset()
		seedAreaSecrets(t, c)
		called := false
		upgradeLoginSession = func(_ context.Context, _ *State, fn func(instanceDBQuerier) error) error {
			called = true
			return nil
		}
		actions, err := cleanupDisabledArea(t.Context(), c, st)
		if err != nil || !called {
			t.Fatalf("cleanup: called=%v err=%v", called, err)
		}
		if got, want := areaSecretNames(t, c), []string{"dci-guide-config", "dci-guide-mint-mcp"}; !slices.Equal(got, want) {
			t.Errorf("Secrets left %v, want %v", got, want)
		}
		if len(actions) == 0 {
			t.Error("cleanup that deleted the area's Secrets reported no action")
		}
	})
}

// ---- a second disable is a no-op ---------------------------------------------------------------

// atRest is a cluster whose release no longer has the area: user-management is there and mounts
// only another area's mint credential.
func atRest(t *testing.T) *fake.Clientset {
	t.Helper()
	return fake.NewSimpleClientset(userManagementMounting("mint-mcp"))
}

func userManagementMounting(volumes ...string) *appsv1.Deployment {
	d := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "user-management", Namespace: InstanceNamespace(cleanupInstance)}}
	for _, v := range volumes {
		d.Spec.Template.Spec.Volumes = append(d.Spec.Template.Spec.Volumes, corev1.Volume{Name: v})
	}
	return d
}

// settledDeclaration answers the re-read under the lock with a declaration that still says the
// area is off and the last run ended Ready.
func settledDeclaration(context.Context) (*dcv1beta1.Instance, error) { return readyGuide(), nil }

// 🔴 SECOND DISABLE = "NOTHING TO DO", AND IT DOES NOTHING: zero cleanup actions, and no claim
// is held beyond the cleanup it ran. A run that finds leftovers (a disable killed after the
// release dropped the area) removes them and says so instead.
func TestASettledDisableIsANoOpOrFinishesTheCleanup(t *testing.T) {
	st := cleanupState()
	st.KubeContext = "ctx"
	st.Install = &InstallRecord{}
	st.AreaChange.Settled = true

	savedLogin := upgradeLoginSession
	t.Cleanup(func() { upgradeLoginSession = savedLogin })
	upgradeLoginSession = func(context.Context, *State, func(instanceDBQuerier) error) error { return nil }
	take := func(context.Context) (*Claim, error) { return nil, nil }

	t.Run("nothing left", func(t *testing.T) {
		c := atRest(t)
		out := captureStdout(t, func() {
			if finished, err := runSettledAreaRemoval(t.Context(), st, c, take, settledDeclaration); err != nil || !finished {
				t.Fatalf("finished=%v err=%v, want a finished run", finished, err)
			}
		})
		if !strings.Contains(out, "Nothing to do") || strings.Contains(out, "Area disabled") {
			t.Errorf("a no-op disable said:\n%s", out)
		}
	})

	t.Run("a Secret left behind is removed, not skipped", func(t *testing.T) {
		c := atRest(t)
		seedOwnedSecret(t, c, areaMintSecretName(cleanupInstance, "automation"), instanceOwner(cleanupInstance, testUID))
		out := captureStdout(t, func() {
			if finished, err := runSettledAreaRemoval(t.Context(), st, c, take, settledDeclaration); err != nil || !finished {
				t.Fatalf("finished=%v err=%v, want a finished run", finished, err)
			}
		})
		if len(areaSecretNames(t, c)) != 0 {
			t.Errorf("the leftover Secret is still there: %v", areaSecretNames(t, c))
		}
		if strings.Contains(out, "Nothing to do") || !strings.Contains(out, "dci-guide-mint-automation") {
			t.Errorf("a cleanup that deleted a Secret said:\n%s", out)
		}
	})

	t.Run("a dry run opens no session and deletes nothing", func(t *testing.T) {
		dry := cleanupState()
		dry.AreaChange.Settled = true
		dry.DryRun = true
		upgradeLoginSession = func(context.Context, *State, func(instanceDBQuerier) error) error {
			t.Error("a dry run opened a database session")
			return nil
		}
		c := atRest(t)
		seedAreaSecrets(t, c)
		before := areaSecretNames(t, c)
		takes := 0
		out := captureStdout(t, func() {
			finished, err := runSettledAreaRemoval(t.Context(), dry, c, func(context.Context) (*Claim, error) { takes++; return nil, nil },
				func(context.Context) (*dcv1beta1.Instance, error) {
					t.Error("a dry run re-read the declaration under a lock it does not take")
					return nil, nil
				})
			if err != nil || !finished {
				t.Fatalf("finished=%v err=%v, want a finished rehearsal", finished, err)
			}
		})
		if takes != 0 {
			t.Error("a dry run took the cluster lock")
		}
		if !strings.Contains(out, "would") || !strings.Contains(out, "guide_automation") {
			t.Errorf("a rehearsal does not say what it would remove: %s", out)
		}
		if !slices.Equal(before, areaSecretNames(t, c)) {
			t.Error("a dry run deleted Secrets")
		}
	})
}

// 🔴🔴 THE DECLARATION IS NOT THE RELEASE. "Not declared, last run Ready" is also what a hand-edited
// or restored declaration says over a release that still RUNS the area, and the settled path
// drops the area's login and deletes its Secrets. So it asks the cluster first, under the
// lock: while anything of the area is still deployed it removes NOTHING and hands the run to
// the whole disable, which takes the area out of the release before it removes anything.
func TestASettledDisableAsksTheClusterBeforeItRemovesAnything(t *testing.T) {
	ns := InstanceNamespace(cleanupInstance)
	areaDeployment := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "automation", Namespace: ns}}
	areaPod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "automation-7d9-x", Namespace: ns, Labels: map[string]string{
		"devicechain.io/instance": cleanupInstance, "devicechain.io/functional-area": "automation"}}}
	otherAreasPod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "mcp-5c4-y", Namespace: ns, Labels: map[string]string{
		"devicechain.io/instance": cleanupInstance, "devicechain.io/functional-area": "mcp"}}}

	savedLogin := upgradeLoginSession
	t.Cleanup(func() { upgradeLoginSession = savedLogin })

	for _, c := range []struct {
		name string
		objs []runtime.Object
		says string
	}{
		{"its Deployment is still there", []runtime.Object{userManagementMounting(), areaDeployment}, "the Deployment dci-guide/automation"},
		{"a pod of it is still there", []runtime.Object{userManagementMounting(), areaPod, otherAreasPod}, "1 pod(s) of the area"},
		{"user-management still mounts its mint credential", []runtime.Object{userManagementMounting("mint-mcp", "mint-automation")},
			"user-management's mount of the area's mint credential"},
		{"there is no user-management to read", nil, "no Deployment dci-guide/user-management"},
	} {
		for _, dry := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s (dry run %v)", c.name, dry), func(t *testing.T) {
				st := cleanupState()
				st.KubeContext, st.Install, st.DryRun = "ctx", &InstallRecord{}, dry
				st.AreaChange.Settled = true
				upgradeLoginSession = func(context.Context, *State, func(instanceDBQuerier) error) error {
					t.Error("the login was reached for an area the cluster still runs")
					return nil
				}
				cs := fake.NewSimpleClientset(c.objs...)
				seedAreaSecrets(t, cs)
				before := areaSecretNames(t, cs)
				var finished bool
				var err error
				out := captureStdout(t, func() {
					finished, err = runSettledAreaRemoval(t.Context(), st, cs,
						func(context.Context) (*Claim, error) { return nil, nil }, settledDeclaration)
				})
				if err != nil || finished {
					t.Fatalf("finished=%v err=%v, want the run handed on to the whole disable", finished, err)
				}
				if after := areaSecretNames(t, cs); !slices.Equal(before, after) {
					t.Errorf("Secrets of an area the cluster still runs were deleted: %v -> %v", before, after)
				}
				if !strings.Contains(out, c.says) || !strings.Contains(out, "Running the whole disable") {
					t.Errorf("the run does not say what the cluster still has (%q):\n%s", c.says, out)
				}
			})
		}
	}

	// The control: the same Secrets over a cluster at rest ARE removed.
	t.Run("and at rest it removes them", func(t *testing.T) {
		st := cleanupState()
		st.KubeContext, st.Install = "ctx", &InstallRecord{}
		st.AreaChange.Settled = true
		upgradeLoginSession = func(context.Context, *State, func(instanceDBQuerier) error) error { return nil }
		cs := fake.NewSimpleClientset(userManagementMounting("mint-mcp"), otherAreasPod)
		seedAreaSecrets(t, cs)
		captureStdout(t, func() {
			finished, err := runSettledAreaRemoval(t.Context(), st, cs,
				func(context.Context) (*Claim, error) { return nil, nil }, settledDeclaration)
			if err != nil || !finished {
				t.Fatalf("finished=%v err=%v, want a finished run", finished, err)
			}
		})
		if got, want := areaSecretNames(t, cs), []string{"dci-guide-config", "dci-guide-mint-mcp"}; !slices.Equal(got, want) {
			t.Errorf("Secrets left %v, want %v", got, want)
		}
	})
}

// 🔴 THE DECLARATION IS READ AGAIN UNDER THE LOCK, and a run that started from one that has since
// changed (the area enabled again by another operator, a run in flight) removes nothing.
func TestASettledDisableRefusesADeclarationThatChangedUnderIt(t *testing.T) {
	savedLogin := upgradeLoginSession
	t.Cleanup(func() { upgradeLoginSession = savedLogin })
	upgradeLoginSession = func(context.Context, *State, func(instanceDBQuerier) error) error {
		t.Error("the login was reached over a declaration that changed")
		return nil
	}
	for _, c := range []struct {
		name string
		decl func(context.Context) (*dcv1beta1.Instance, error)
	}{
		{"the area is declared again", func(context.Context) (*dcv1beta1.Instance, error) {
			return automationEnabledGuide(dcv1beta1.PhaseReady), nil
		}},
		{"a run is in flight", func(context.Context) (*dcv1beta1.Instance, error) {
			i := guideDeclaration()
			setPhase(i, dcv1beta1.PhaseUpgrading)
			return i, nil
		}},
		{"the declaration is gone", func(context.Context) (*dcv1beta1.Instance, error) { return nil, nil }},
		{"the declaration cannot be read", func(context.Context) (*dcv1beta1.Instance, error) {
			return nil, errors.New("the API server is away")
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			st := cleanupState()
			st.KubeContext, st.Install = "ctx", &InstallRecord{}
			st.AreaChange.Settled = true
			cs := atRest(t)
			seedAreaSecrets(t, cs)
			before := areaSecretNames(t, cs)
			takes := 0
			finished, err := runSettledAreaRemoval(t.Context(), st, cs,
				func(context.Context) (*Claim, error) { takes++; return nil, nil }, c.decl)
			if err == nil || !finished {
				t.Fatalf("finished=%v err=%v, want the run refused and over", finished, err)
			}
			if takes != 1 {
				t.Errorf("the declaration was re-read under %d lock(s), want 1", takes)
			}
			if after := areaSecretNames(t, cs); !slices.Equal(before, after) {
				t.Errorf("a refused run deleted Secrets: %v -> %v", before, after)
			}
		})
	}
}

// The precheck refuses a foreign Secret while the area is still deployed, and a dry run opens no
// database session for the login check.
func TestThePrecheckRefusesBeforeAnythingMovesAndAReadOnlyRunOpensNoSession(t *testing.T) {
	savedLogin := upgradeLoginSession
	t.Cleanup(func() { upgradeLoginSession = savedLogin })
	upgradeLoginSession = func(context.Context, *State, func(instanceDBQuerier) error) error {
		t.Error("the precheck opened a session it should not have")
		return nil
	}

	c := fake.NewSimpleClientset()
	seedOwnedSecret(t, c, areaMintSecretName(cleanupInstance, "automation"), instanceOwner(cleanupInstance, "another-uid"))
	st := cleanupState()
	st.DryRun = true
	if err := precheckAreaRemoval(t.Context(), c, st); err == nil {
		t.Fatal("a foreign Secret passed the precheck")
	}

	clean := fake.NewSimpleClientset()
	out := captureStdout(t, func() {
		if err := precheckAreaRemoval(t.Context(), clean, st); err != nil {
			t.Fatal(err)
		}
	})
	if !strings.Contains(out, "owns nothing") {
		t.Errorf("a rehearsal does not say what the real run checks:\n%s", out)
	}
}

// 🔴 NO SESSION BEFORE THE LOCK. A session on the shared store converges the provisioner role first
// (a CREATE or ALTER ROLE as the database superuser), so the disable's login check is asked only
// once the lock is held: the precheck that runs before it opens none, whether or not it is a
// rehearsal, and Upgrade asks the login half after taking the lock.
func TestTheDisablePrecheckBeforeTheLockOpensNoSessionAndTheLoginHalfFollowsTheLock(t *testing.T) {
	savedLogin := upgradeLoginSession
	t.Cleanup(func() { upgradeLoginSession = savedLogin })
	upgradeLoginSession = func(context.Context, *State, func(instanceDBQuerier) error) error {
		t.Error("a session was opened before the cluster lock was held")
		return nil
	}
	st := cleanupState()
	st.DryRun = false
	captureStdout(t, func() {
		if err := precheckAreaRemoval(t.Context(), fake.NewSimpleClientset(), st); err != nil {
			t.Fatal(err)
		}
	})

	upgrade, _ := upgradeFuncDecl(t)
	pos := disableCallPositions(t, upgrade)
	if len(pos["takeUpgradeClaim"]) != 1 || len(pos["precheckAreaRemovalLogin"]) != 1 ||
		pos["takeUpgradeClaim"][0] > pos["precheckAreaRemovalLogin"][0] {
		t.Errorf("Upgrade does not ask the disable's login check after taking the lock: %v", pos)
	}
}
