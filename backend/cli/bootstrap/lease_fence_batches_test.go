// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hashicorp/terraform-exec/tfexec"
	tfjson "github.com/hashicorp/terraform-json"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
)

// heldState is a State holding a real claim over a fake lease store, and the store, so a test
// can take the lock away at a chosen moment.
func heldState(t *testing.T, st *State) (*State, func()) {
	t.Helper()
	cs := fake.NewClientset()
	claim, err := AcquireClaim(context.Background(), cs, testClaimNS, "prod", testKubeContext)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { claim.Release(context.Background()) })
	st.Claim = claim
	return st, func() { stealLease(t, cs, testClaimNS, "another-operator") }
}

// 🔴 THE LOGIN GROW, THE HELM ROLLOUT AND THE LOGIN SHRINK ARE THREE WRITE BATCHES AROUND A WAIT OF
// MINUTES: a lock lost during the grow must not reach Helm, and one lost during the rollout must
// not reach the shrink. Negative control: without the two fences the recorder reads grow,rollout,shrink.
func TestALockLostInsideTheRolloutBracketStopsTheNextBatch(t *testing.T) {
	for _, tc := range []struct {
		name string
		at   string
		want string
	}{{"during the grow", "grow", "grow"}, {"during the rollout", "rollout", "grow,rollout"}} {
		t.Run(tc.name, func(t *testing.T) {
			st, steal := heldState(t, &State{})
			var calls []string
			restore := resizeUpgradeLogin
			t.Cleanup(func() { resizeUpgradeLogin = restore })
			resizeUpgradeLogin = func(_ context.Context, _ *State, dir loginResize) error {
				name := map[loginResize]string{loginResizeGrow: "grow", loginResizeShrink: "shrink"}[dir]
				calls = append(calls, name)
				if tc.at == name {
					steal()
				}
				return nil
			}
			err := rolloutWithLoginResize(context.Background(), st, func() error {
				calls = append(calls, "rollout")
				if tc.at == "rollout" {
					steal()
				}
				return nil
			})
			got := ""
			for i, c := range calls {
				if i > 0 {
					got += ","
				}
				got += c
			}
			if !errors.Is(err, ErrClaimLost) || got != tc.want {
				t.Fatalf("lost %s: err %v, ran %s; want ErrClaimLost after %s", tc.name, err, got, tc.want)
			}
		})
	}
}

// A lock lost while the CNPG admission wait runs stops the re-plan and the second apply.
func TestALockLostDuringTheAdmissionWaitStopsTheInfraRetry(t *testing.T) {
	root := t.TempDir()
	tofu := &fakeUpgradeTofu{plans: []*tfjson.Plan{{}}, applyErrs: []error{errors.New(webhookDown)}}
	p, err := planGated(context.Background(), tofu, root, nil, "prod")
	if err != nil {
		t.Fatal(err)
	}
	st, steal := heldState(t, &State{Values: map[string]string{}})
	var b, s int
	waits := noopWaits(&b, &s)
	waits.admission = func(context.Context) error { steal(); return nil }
	err = applyUpgradeInfra(context.Background(), st, p, waits)
	if !errors.Is(err, ErrClaimLost) || tofu.applyCalls != 1 || tofu.planCalls != 1 {
		t.Fatalf("err %v, applies %d, plans %d; want ErrClaimLost with no re-plan and no second apply",
			err, tofu.applyCalls, tofu.planCalls)
	}
}

type takeoverOnReplanTofu struct {
	*fakeUpgradeTofu
	takeover func()
}

func (f *takeoverOnReplanTofu) Plan(ctx context.Context, opts ...tfexec.PlanOption) (bool, error) {
	if f.planCalls == 1 {
		f.takeover()
	}
	return f.fakeUpgradeTofu.Plan(ctx, opts...)
}

func TestALockLostDuringTheInfraReplanStopsTheSecondApply(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		st, steal := heldState(t, &State{Instance: "prod", Values: map[string]string{}})
		tofu := &takeoverOnReplanTofu{
			fakeUpgradeTofu: &fakeUpgradeTofu{plans: []*tfjson.Plan{{}}, applyErrs: []error{errors.New(webhookDown)}},
			takeover:        steal,
		}
		p, err := planGated(t.Context(), tofu, dir, nil, st.Instance)
		if err != nil {
			t.Fatal(err)
		}
		var broker, store int
		err = applyUpgradeInfra(t.Context(), st, p, noopWaits(&broker, &store))
		if !errors.Is(err, ErrClaimLost) || tofu.planCalls != 2 || tofu.applyCalls != 1 {
			t.Fatalf("error %v, plans %d, applies %d; want ErrClaimLost after two plans and one apply",
				err, tofu.planCalls, tofu.applyCalls)
		}
	})
}

func TestALockLostBeforeInfraApplyPreservesEventStoreTuning(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, eventStoreVarFile)
	const before = "{\n  \"timescale_max_wal_size_mib\": 1024\n}\n"
	if err := os.WriteFile(path, []byte(before), 0o600); err != nil {
		t.Fatal(err)
	}

	synctest.Test(t, func(t *testing.T) {
		st, steal := heldState(t, &State{Instance: "prod", Values: map[string]string{}, EventStoreMaxWALMiB: intp(2048)})
		tofu := &fakeUpgradeTofu{plans: []*tfjson.Plan{{}}}
		p, err := planGated(t.Context(), tofu, dir, nil, st.Instance)
		if err != nil {
			t.Fatal(err)
		}
		steal()
		var broker, store int
		err = applyUpgradeInfra(t.Context(), st, p, noopWaits(&broker, &store))
		if !errors.Is(err, ErrClaimLost) || tofu.applyCalls != 0 {
			t.Errorf("error %v, applies %d; want ErrClaimLost with zero applies", err, tofu.applyCalls)
		}
	})

	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != before {
		t.Fatalf("the fenced run changed the tuning file from %q to %q", before, after)
	}
}

// A lock lost while the broker's certificate waits for a hot swap stops the fallback restart.
func TestALockLostDuringTheHotRenewWaitStopsTheBrokerRestart(t *testing.T) {
	c, st := anInstanceWithBrokerMaterialMintedAt(t, time.Now().UTC().Add(-335*24*time.Hour), 1)
	podsServeTheSecret(t, c)
	old := brokerLeaf(t, c).NotAfter
	st, steal := heldState(t, st)
	brokerServedNotAfter = func(context.Context, kubernetes.Interface, string, string) (time.Time, error) {
		steal()
		return old, nil
	}
	brokerHotRenewTimeout = 100 * time.Millisecond
	restarted, err := renewBrokerCertificate(context.Background(), c, st)
	if !errors.Is(err, ErrClaimLost) || restarted || statefulSetPatched(c) {
		t.Fatalf("err %v, restarted %t, patched %t; want ErrClaimLost and no restart", err, restarted, statefulSetPatched(c))
	}
}

// Every conflict-retry of the declaration write asks the lock again: a lock lost during the
// back-off makes exactly one update attempt, not a second.
func TestALockLostBetweenDeclarationConflictRetriesWritesOnce(t *testing.T) {
	inst := atVersion(t, "localhost:5000", "v1.15.0")
	inst.SetResourceVersion("10")
	opts := UpgradeOptions{Options: Options{Instance: "prod"}}
	opts.BrokerMaxConnections = BrokerMaxConnectionsFromFlag(true, 500)
	st := upgradingTo("", "")
	if err := applyUpgradeDeclaration(st, inst, opts); err != nil {
		t.Fatal(err)
	}
	st, steal := heldState(t, st)
	dyn := declaring(t, inst)
	attempts := 0
	dyn.PrependReactor("update", "instances", func(clienttesting.Action) (bool, runtime.Object, error) {
		attempts++
		steal()
		return true, nil, apierrors.NewConflict(instanceGVR.GroupResource(), "prod", errors.New("stale resourceVersion"))
	})
	err := recordUpgradedVersion(context.Background(), dyn, "prod", st)
	after := readBack(t, dyn, "prod")
	if !errors.Is(err, ErrClaimLost) || attempts != 1 || after.Annotations[dcv1beta1.AnnotationPhase] == dcv1beta1.PhaseUpgrading {
		t.Fatalf("err %v after %d update attempts; want ErrClaimLost after exactly 1", err, attempts)
	}
}

// The settled cleanup is three batches; a lock lost after the hooks stops the login drop and the
// Secrets removal.
func TestALockLostBetweenTheCleanupBatchesStopsTheRest(t *testing.T) {
	st := aWritableState()
	st.AreaChange = &AreaChange{Removed: "automation"}
	st, steal := heldState(t, st)
	typed := fake.NewClientset()
	typed.PrependReactor("list", "jobs", func(clienttesting.Action) (bool, runtime.Object, error) {
		steal()
		return false, nil, nil
	})
	actions, err := cleanupDisabledArea(context.Background(), typed, st)
	if !errors.Is(err, ErrClaimLost) {
		t.Fatalf("err %v, actions %v; want ErrClaimLost before the login drop", err, actions)
	}
}

// 🔴 THE INSTALL RECORD'S applying STAMP IS A WRITE THE LOCK MUST COVER: a fence immediately
// precedes it in the install, after the alert-routing write that follows the credentials fence.
func TestAFenceImmediatelyPrecedesTheInstallApplyingRecord(t *testing.T) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "install.go", nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	var last token.Pos
	var fenceBefore, mark token.Pos
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if id, ok := call.Fun.(*ast.Ident); ok {
			switch id.Name {
			case "stillHoldsTheCluster":
				last = call.Pos()
			case "markInstallApplying":
				mark, fenceBefore = call.Pos(), last
			}
		}
		return true
	})
	if mark == 0 || fenceBefore == 0 {
		t.Fatal("install.go must call markInstallApplying, and a fence must come before it")
	}
	// The nearest fence before the mark must be after the alert-routing settle.
	var settle token.Pos
	ast.Inspect(file, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok {
			if id, ok := call.Fun.(*ast.Ident); ok && id.Name == "settleAlertRouting" && call.Pos() < mark {
				settle = call.Pos()
			}
		}
		return true
	})
	if settle == 0 || fenceBefore < settle {
		t.Errorf("the nearest fence before markInstallApplying is at %s, before the alert-routing write at %s",
			fset.Position(fenceBefore), fset.Position(settle))
	}
}

// The prune after a release is a write with a keep-set computed before the release ran: a lock lost
// during the release stops it, and a failed release is passed through unchanged.
func TestALockLostDuringTheReleaseStopsThePostReleasePrune(t *testing.T) {
	st, steal := heldState(t, &State{})
	boom := errors.New("release failed")
	if got := fenceBeforePrune(context.Background(), st, boom); got != boom {
		t.Fatalf("a failed release was rewritten: %v", got)
	}
	if err := fenceBeforePrune(context.Background(), st, nil); err != nil {
		t.Fatalf("a held lock was refused: %v", err)
	}
	steal()
	if err := fenceBeforePrune(context.Background(), st, nil); !errors.Is(err, ErrClaimLost) {
		t.Fatalf("err %v; want ErrClaimLost before the prune", err)
	}
}

// The fence sits directly before the first apply, after any planning: a lock lost before it stops
// the run with no apply made (this is also what covers the callout-encryption pass).
func TestALockLostBeforeTheFirstInfraApplyStopsIt(t *testing.T) {
	root := t.TempDir()
	tofu := &fakeUpgradeTofu{plans: []*tfjson.Plan{{}}}
	p, err := planGated(context.Background(), tofu, root, nil, "prod")
	if err != nil {
		t.Fatal(err)
	}
	st, steal := heldState(t, &State{Values: map[string]string{}})
	steal()
	var b, s int
	err = applyUpgradeInfra(context.Background(), st, p, noopWaits(&b, &s))
	if !errors.Is(err, ErrClaimLost) || tofu.applyCalls != 0 {
		t.Fatalf("err %v, applies %d; want ErrClaimLost and no apply", err, tofu.applyCalls)
	}
}

// A lock taken over between the finalization's confirmation and the phase stamp is an error, not a
// success the command prints.
func TestALockTakenOverBeforeTheStampIsNotASuccess(t *testing.T) {
	cs := fake.NewClientset()
	claim, err := AcquireClaim(context.Background(), cs, testClaimNS, "prod", testKubeContext)
	if err != nil {
		t.Fatal(err)
	}
	gets := 0
	prependFakeReactor(&cs.Fake, "get", "leases", func(clienttesting.Action) (bool, runtime.Object, error) {
		gets++
		if gets == 2 { // the second read is recordRunEnded's own check, after finishUpgradePhase's confirmation
			// Through the tracker: the clientset's own verbs would take the lock this reactor runs under.
			cur, err := cs.Tracker().Get(coordinationv1.SchemeGroupVersion.WithResource("leases"), testClaimNS, claimLeaseName)
			if err != nil {
				t.Error(err)
				return false, nil, nil
			}
			lease := cur.(*coordinationv1.Lease).DeepCopy()
			other := "another-operator"
			lease.Spec.HolderIdentity = &other
			if err := cs.Tracker().Update(coordinationv1.SchemeGroupVersion.WithResource("leases"), lease, testClaimNS); err != nil {
				t.Error(err)
			}
		}
		return false, nil, nil
	})
	dyn := storagePreflightDynamic(t, betaStorageCRD())
	st := &State{}
	err = finishUpgradePhase(context.Background(), dyn, "prod", st, claim, nil)
	if !errors.Is(err, ErrClaimLost) {
		t.Fatalf("err %v; want the lost lock reported", err)
	}
}

// A failure after the declaration was written (it already says Upgrading) is marked, so Upgrade
// closes the phase out instead of giving the lock back over a stranded Upgrading.
func TestAFailureAfterTheDeclarationWriteIsMarked(t *testing.T) {
	inst := atVersion(t, "localhost:5000", "v1.15.0")
	inst.SetResourceVersion("10")
	opts := UpgradeOptions{Options: Options{Instance: "prod"}}
	opts.BrokerMaxConnections = BrokerMaxConnectionsFromFlag(true, 500)
	st := upgradingTo("", "")
	if err := applyUpgradeDeclaration(st, inst, opts); err != nil {
		t.Fatal(err)
	}
	yes := true
	st.MqttFailClosedChange, st.MqttFailClosed = true, &yes
	dyn := declaring(t, inst)
	updated := false
	dyn.PrependReactor("update", "instances", func(clienttesting.Action) (bool, runtime.Object, error) {
		updated = true
		return false, nil, nil
	})
	dyn.PrependReactor("get", "instances", func(clienttesting.Action) (bool, runtime.Object, error) {
		if updated {
			return true, nil, apierrors.NewNotFound(instanceGVR.GroupResource(), "prod")
		}
		return false, nil, nil
	})
	err := recordUpgradedVersion(context.Background(), dyn, "prod", st)
	var written *afterDeclarationWrite
	if !errors.As(err, &written) {
		t.Fatalf("err %v; want a failure marked as after the declaration write", err)
	}
}

// The Alertmanager routing Secret is a write of its own: a fence comes directly before it.
func TestAFencePrecedesTheAlertRoutingWrite(t *testing.T) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "install.go", nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	var lastFence, settle, fenceAtSettle token.Pos
	ast.Inspect(file, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok {
			if id, ok := call.Fun.(*ast.Ident); ok {
				switch id.Name {
				case "stillHoldsTheCluster":
					lastFence = call.Pos()
				case "settleAlertRouting":
					settle, fenceAtSettle = call.Pos(), lastFence
				}
			}
		}
		return true
	})
	if settle == 0 || fenceAtSettle == 0 {
		t.Fatal("install.go must call settleAlertRouting after a fence")
	}
	// The nearest fence must be the one just above it, not the credentials fence before the Secrets write.
	if fset.Position(settle).Line-fset.Position(fenceAtSettle).Line > 4 {
		t.Errorf("the nearest fence (line %d) is not directly before settleAlertRouting (line %d)",
			fset.Position(fenceAtSettle).Line, fset.Position(settle).Line)
	}
}

// leaseStore takes a claim over a fresh fake lease store and returns it with a way to take it away.
func leaseStore(t *testing.T) (*Claim, func()) {
	t.Helper()
	cs := fake.NewClientset()
	claim, err := AcquireClaim(context.Background(), cs, testClaimNS, "prod", testKubeContext)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { claim.Release(context.Background()) })
	return claim, func() { stealLease(t, cs, testClaimNS, "another-operator") }
}

// A settled disable carries its claim into the cleanup: the lock lost during the declaration
// reread stops the cleanup before any session opens. Mutant: removing `st.Claim = claim`
// from runSettledAreaRemoval (the fences then see a nil claim and pass).
func TestASettledDisableCarriesItsClaimIntoTheCleanup(t *testing.T) {
	saved := upgradeLoginSession
	t.Cleanup(func() { upgradeLoginSession = saved })
	sessions := 0
	upgradeLoginSession = func(context.Context, *State, func(instanceDBQuerier) error) error {
		sessions++
		return nil
	}
	claim, steal := leaseStore(t)
	st := cleanupState()
	st.KubeContext, st.Install = "ctx", &InstallRecord{}
	st.AreaChange.Settled = true
	cs := fake.NewSimpleClientset(userManagementMounting())
	seedAreaSecrets(t, cs)
	before := areaSecretNames(t, cs)
	var err error
	captureStdout(t, func() {
		_, err = runSettledAreaRemoval(t.Context(), st, cs,
			func(context.Context) (*Claim, error) { return claim, nil },
			func(ctx context.Context) (*dcv1beta1.Instance, error) { steal(); return settledDeclaration(ctx) })
	})
	if !errors.Is(err, ErrClaimLost) || sessions != 0 {
		t.Fatalf("err %v with %d sessions; want ErrClaimLost before a database session opens", err, sessions)
	}
	if after := areaSecretNames(t, cs); !slices.Equal(before, after) {
		t.Errorf("Secrets changed after the lock was lost: %v -> %v", before, after)
	}
}

// A lock lost while the login session runs stops the Secrets removal that follows it, which the
// Job-list test cannot reach (its login fence returns first). Mutant: deleting the Secrets fence.
func TestALockLostInsideTheLoginSessionKeepsTheSecrets(t *testing.T) {
	claim, steal := leaseStore(t)
	saved := upgradeLoginSession
	t.Cleanup(func() { upgradeLoginSession = saved })
	upgradeLoginSession = func(context.Context, *State, func(instanceDBQuerier) error) error { steal(); return nil }
	st := cleanupState()
	st.KubeContext, st.Install, st.Claim = "ctx", &InstallRecord{}, claim
	cs := fake.NewSimpleClientset()
	seedAreaSecrets(t, cs)
	before := areaSecretNames(t, cs)
	_, err := cleanupDisabledArea(context.Background(), cs, st)
	if !errors.Is(err, ErrClaimLost) {
		t.Fatalf("err %v; want ErrClaimLost before the Secrets are removed", err)
	}
	if after := areaSecretNames(t, cs); !slices.Equal(before, after) {
		t.Errorf("Secrets were removed after the lock was lost: %v -> %v", before, after)
	}
}

// Entering the cleanup with the lock already lost deletes no Job and no pod. Mutant: deleting the
// first (hooks) fence.
func TestACleanupEnteredWithALostLockDeletesNoHook(t *testing.T) {
	claim, steal := leaseStore(t)
	steal()
	st := cleanupState()
	st.Claim = claim
	cs := fake.NewSimpleClientset(areaHookJobFixture("automation-migrate", "automation", true),
		areaHookPodFixture("automation-migrate-x", "automation", corev1.PodFailed))
	seedAreaSecrets(t, cs)
	cs.PrependReactor("delete", "*", func(a clienttesting.Action) (bool, runtime.Object, error) {
		t.Errorf("a delete reached the cluster after the lock was lost: %v", a)
		return false, nil, nil
	})
	if _, err := cleanupDisabledArea(context.Background(), cs, st); !errors.Is(err, ErrClaimLost) {
		t.Fatalf("err %v; want ErrClaimLost", err)
	}
}

// A concurrent edit of only the broker connection ceiling is refused, like an MQTT choice.
// Mutant: dropping BrokerMaxConnections from planSettingsOf.
func TestABrokerCeilingEditedAfterThePlanRefusesTheWrite(t *testing.T) {
	inst := atVersion(t, "localhost:5000", "v1.15.0")
	inst.SetResourceVersion("10")
	st := upgradingTo("", "")
	if err := applyUpgradeDeclaration(st, inst, UpgradeOptions{Options: Options{Instance: "prod"}}); err != nil {
		t.Fatal(err)
	}
	edited := inst.DeepCopy()
	edited.SetResourceVersion("11")
	edited.Spec.BrokerMaxConnections = 777
	dyn := declaring(t, edited)
	updates := 0
	dyn.PrependReactor("update", "instances", func(clienttesting.Action) (bool, runtime.Object, error) {
		updates++
		return false, nil, nil
	})
	err := recordUpgradedVersion(context.Background(), dyn, "prod", st)
	if err == nil || updates != 0 {
		t.Fatalf("err %v after %d updates; want a refusal to re-plan with no write", err, updates)
	}
}

// The saved plan is read back from the very path it was written to: the fake records what each call
// was given. Mutant: reading a fixed file name.
func TestThePlanIsReadFromThePathItWasSavedTo(t *testing.T) {
	root := t.TempDir()
	tofu := &fakeUpgradeTofu{plans: []*tfjson.Plan{{}}}
	p, err := planGated(context.Background(), tofu, root, nil, "prod")
	if err != nil {
		t.Fatal(err)
	}
	if len(tofu.shown) != 1 || tofu.shown[0] != p.planPath {
		t.Fatalf("the plan was shown from %v but saved to %q", tofu.shown, p.planPath)
	}
}
