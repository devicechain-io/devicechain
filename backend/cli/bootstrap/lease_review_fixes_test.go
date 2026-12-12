// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"slices"
	"strings"
	"testing"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
)

// callArgs returns the arguments of every call to name inside the function fn of file.
func callArgs(t *testing.T, file, fn, name string) [][]ast.Expr {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, file, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var calls [][]ast.Expr
	for _, decl := range f.Decls {
		d, ok := decl.(*ast.FuncDecl)
		if !ok || d.Name.Name != fn {
			continue
		}
		ast.Inspect(d, func(n ast.Node) bool {
			if call, ok := n.(*ast.CallExpr); ok {
				if id, ok := call.Fun.(*ast.Ident); ok && id.Name == name {
					calls = append(calls, call.Args)
				}
			}
			return true
		})
	}
	if len(calls) == 0 {
		t.Fatalf("%s no longer calls %s", fn, name)
	}
	return calls
}

// compositeHasKey reports whether e is &T{...} or T{...} naming key.
func compositeHasKey(e ast.Expr, key string) bool {
	if u, ok := e.(*ast.UnaryExpr); ok {
		e = u.X
	}
	lit, ok := e.(*ast.CompositeLit)
	if !ok {
		return false
	}
	for _, el := range lit.Elts {
		if kv, ok := el.(*ast.KeyValueExpr); ok {
			if id, ok := kv.Key.(*ast.Ident); ok && id.Name == key {
				return true
			}
		}
	}
	return false
}

// 🔴 THE DESTROY'S DATABASE DROP ASKS THE DESTROY'S LOCK. The drop is retried while a session
// holds the database, and each attempt asks the lock through the State it is given: the State the
// drop receives is the one the destroy built, and the destroy builds it with its claim.
// Negative controls: a drop that builds its own State, or a destroy that leaves the claim out.
func TestTheDestroyDropCarriesTheDestroysClaim(t *testing.T) {
	c := fake.NewSimpleClientset(kubeSystem(testClusterUID), anInstanceLoginSecret())
	if err := writeInstalled(context.Background(), c, aCompleteInstall(), installClock); err != nil {
		t.Fatal(err)
	}
	st, _ := heldState(t, &State{KubeContext: "kind-x"})
	var got *State
	stubRemoveInstanceDatabase(t, func(_ context.Context, s *State, _ string, _ ClusterRdb) error {
		got = s
		return nil
	})
	if _, err := removeInstanceRelationalLogin(t.Context(), c, st, "acme"); err != nil {
		t.Fatal(err)
	}
	if got == nil || got.Claim != st.Claim || got.KubeContext != "kind-x" {
		t.Fatalf("the drop was given %+v, want the destroy's own State and claim", got)
	}
	for _, args := range callArgs(t, "destroy.go", "uninstallInstance", "removeInstanceRelationalLogin") {
		if len(args) < 3 || !compositeHasKey(args[2], "Claim") {
			t.Fatal("uninstallInstance drops the database without handing it the destroy's claim")
		}
	}
}

// 🔴 A BOOTSTRAP ASKS THE LOCK ONCE THE ADMISSION LOCK IS HELD. That lock can block for as long as
// another admission holds it; a run whose cluster lock was reclaimed meanwhile writes no login and
// still gives the advisory lock back. Negative control: without the confirmation the fake store
// sees the admission read and the login writes.
func TestTheBootstrapLoginWriteAsksTheClusterLockOnceTheAdvisoryLockIsHeld(t *testing.T) {
	store := &fakeLoginStore{limit: 20}
	lost := errors.New("cluster lock lost")
	err := ensureInstanceDatabaseAndAreaLoginsFenced(t.Context(), store, "prod", "pw",
		connectionAdmission{Limit: 40, Budget: 150}, []areaLogin{{Area: "x", Password: "pw-x", Limit: 5}},
		func(context.Context) error { return lost })
	if !errors.Is(err, lost) {
		t.Fatalf("bootstrap login write after losing the cluster lock = %v", err)
	}
	if !slices.Equal(store.log, []string{"lock", "unlock"}) {
		t.Fatalf("statements after losing the cluster lock: %v, want only the advisory lock and its release", store.log)
	}
	// And the bootstrap's own session hands it the run's lock.
	raw, err := os.ReadFile("instancedb_cluster.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.ReplaceAll(string(raw), "\r\n", "\n"), "ensureInstanceDatabaseAndAreaLoginsFenced(ctx, q, st.Instance, st.Credentials.RDBInstancePassword, admit, areas,\n\t\t\tlockFence(st, ") {
		t.Fatal("provisionInstanceDatabase writes the logins without asking the run's lock under the admission lock")
	}
}

// 🔴 A FENCE RAISE'S DATABASE WORK ASKS THE RAISE'S LEASE. The session hands the lease it took to
// the ledger opener, and activation builds the provisioner State with it. Negative controls: a
// session that passes nil, an activation that leaves the claim out.
func TestTheFenceRaiseHandsItsLeaseToTheDatabaseWork(t *testing.T) {
	c := &fenceSessionCase{typed: fake.NewClientset()}
	if err := c.run(t, true, "lab"); err != nil {
		t.Fatal(err)
	}
	if len(c.claims) != 1 || c.claims[0] == nil {
		t.Fatalf("a writing session opened the ledger with claims %v, want the lease it took", c.claims)
	}
	read := &fenceSessionCase{typed: fake.NewClientset()}
	if err := read.run(t, false, "lab"); err != nil {
		t.Fatal(err)
	}
	if len(read.claims) != 1 || read.claims[0] != nil {
		t.Fatalf("a read-only session opened the ledger with claims %v, want none", read.claims)
	}

	const instance = "fenceact"
	st, _ := heldState(t, &State{})
	var got []*Claim
	prev := fenceProvisionerSession
	t.Cleanup(func() { fenceProvisionerSession = prev })
	fenceProvisionerSession = func(_ context.Context, s *State, _ ClusterRdb, _ string, _ func(instanceDBQuerier) error) error {
		got = append(got, s.Claim)
		return errors.New("stop after the first session")
	}
	_ = activateRolloutFence(t.Context(), fenceActivationCluster(instance, "Failed"), instance, "kind-"+instance, ClusterRdb{}, st.Claim)
	if len(got) == 0 {
		t.Fatal("activation opened no provisioner session")
	}
	for _, claim := range got {
		if claim != st.Claim {
			t.Fatal("activation opened a provisioner session without the raise's lease")
		}
	}
}

// A takeover the renewal loop records while a FAILED upgrade's outcome is stamped is reported with
// the rollout's error, not dropped by it. Negative control: the check limited to a successful
// rollout returns the rollout error alone.
func TestALockLostDuringAFailedUpgradesStampIsReported(t *testing.T) {
	cs := fake.NewClientset()
	claim, err := AcquireClaim(context.Background(), cs, testClaimNS, "prod", testKubeContext)
	if err != nil {
		t.Fatal(err)
	}
	dyn := declarationClient(declaredInstance(t, "prod", func(inst *dcv1beta1.Instance) {
		setPhase(inst, dcv1beta1.PhaseUpgrading)
	}))
	dyn.PrependReactor("patch", "instances", func(clienttesting.Action) (bool, runtime.Object, error) {
		claim.setLost(fmt.Errorf("%w: it is now held by another-operator", ErrClaimLost))
		return false, nil, nil
	})
	rolloutErr := errors.New("rollout failed")
	err = finishUpgradePhase(t.Context(), dyn, "prod", &State{}, claim, rolloutErr)
	if !errors.Is(err, rolloutErr) || !errors.Is(err, ErrClaimLost) {
		t.Fatalf("finalization returned %v, want the rollout error and the lock loss", err)
	}
}

// 🔴 THE REMEDY PRINTED FOR A REFUSED WITHDRAWAL IS THE RE-RUN, NEVER A DELETE BY NAME. The delete
// was refused because the Secret is no longer the one this run read; a name-only kubectl delete
// would remove the successor's credentials.
func TestARefusedWithdrawalDoesNotRecommendADeleteByName(t *testing.T) {
	for _, a := range phasedAreas() {
		t.Run(a.name, func(t *testing.T) {
			typed := versionedCluster()
			if _, err, _ := a.run(t, typed, a.state(2, "old"), nil); err != nil {
				t.Fatal(err)
			}
			_, post, err := a.sync(typed, a.state(0, ""))
			if err != nil {
				t.Fatal(err)
			}
			if post.run == nil {
				t.Fatal("a withdrawal planned no cleanup")
			}
			if strings.Contains(post.Cleanup, "kubectl") || strings.Contains(post.Cleanup, "delete secret") {
				t.Fatalf("the withdrawal's remedy is %q, a delete by name", post.Cleanup)
			}
		})
	}
}

// 🔴 AN OPERATOR STATUS WRITE BETWEEN THE READ AND THE STAMP IS NOT A FAILED STAMP. The conditional
// patch conflicts on the moved revision; the stamp reads the declaration again and lands, with the
// revision it read the second time. Negative control: without the re-read the upgrade that
// succeeded is left saying Upgrading.
func TestTerminalStampRetriesAfterAnUnrelatedWrite(t *testing.T) {
	obj := declaredInstance(t, "prod", func(inst *dcv1beta1.Instance) {
		setPhase(inst, dcv1beta1.PhaseUpgrading)
		inst.ResourceVersion = "12"
	})
	dyn := declarationClient(obj)
	var sent []string
	dyn.PrependReactor("patch", "instances", func(a clienttesting.Action) (bool, runtime.Object, error) {
		var patch unstructured.Unstructured
		if err := json.Unmarshal(a.(clienttesting.PatchAction).GetPatch(), &patch.Object); err != nil {
			t.Fatal(err)
		}
		sent = append(sent, patch.GetResourceVersion())
		if len(sent) == 1 {
			// The operator's status write: same phase, a new revision.
			moved := obj.DeepCopy()
			moved.SetResourceVersion("13")
			if err := dyn.Tracker().Update(instanceGVR, moved, ""); err != nil {
				t.Fatal(err)
			}
		}
		cur, err := dyn.Tracker().Get(instanceGVR, "", "prod")
		if err != nil {
			t.Fatal(err)
		}
		if patch.GetResourceVersion() != cur.(*unstructured.Unstructured).GetResourceVersion() {
			return true, nil, apierrors.NewConflict(instanceGVR.GroupResource(), "prod", errors.New("the object has been modified"))
		}
		return false, nil, nil
	})
	if err := finishUpgradePhase(t.Context(), dyn, "prod", &State{}, nil, nil); err != nil {
		t.Fatalf("finalizing a successful upgrade returned %v", err)
	}
	if !slices.Equal(sent, []string{"12", "13"}) {
		t.Fatalf("stamp sent revisions %q, want 12 then the re-read 13", sent)
	}
	if got := phaseOf(t, dyn); got != dcv1beta1.PhaseReady {
		t.Fatalf("an unrelated write left the phase %q, want %q", got, dcv1beta1.PhaseReady)
	}
}
