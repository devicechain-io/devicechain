// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"testing"
	"time"

	tfjson "github.com/hashicorp/terraform-json"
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
