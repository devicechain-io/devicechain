// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"strings"
	"testing"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/devicechain-io/dc-microservice/rolloutfence"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

// fenceSessionCase is a fence command's session over fake clients. The ledger is never opened for
// real: openLedger records that it was reached, and with what.
type fenceSessionCase struct {
	typed  *fake.Clientset
	opened []*dcv1beta1.Instance
	claims []*Claim
	ran    bool
}

// run runs a session for instance "lab" on a cluster declaring the instances named in declared.
func (c *fenceSessionCase) run(t *testing.T, write bool, declared ...string) error {
	t.Helper()
	var objs []runtime.Object
	for _, name := range declared {
		u, err := instanceToUnstructured(&dcv1beta1.Instance{ObjectMeta: metav1.ObjectMeta{Name: name, UID: "uid-" + types.UID(name)}})
		if err != nil {
			t.Fatal(err)
		}
		objs = append(objs, u)
	}
	s := fenceSession{
		dyn: declarationClient(objs...), typed: c.typed, kubeContext: testKubeContext,
		namespace: func() (string, error) { return testClaimNS, nil },
		openLedger: func(_ context.Context, inst *dcv1beta1.Instance, claim *Claim, fn func(*rolloutfence.Ledger) error) error {
			c.claims = append(c.claims, claim)
			if inst == nil {
				t.Fatal("the fence ledger was opened for an instance that is not declared")
			}
			c.opened = append(c.opened, inst)
			return fn(nil)
		},
	}
	return runFenceSession(t.Context(), s, "lab", write, func(*dcv1beta1.Instance, *rolloutfence.Ledger, *fenceInventory) error {
		c.ran = true
		return nil
	})
}

// An instance that is not declared on the cluster is an error before anything reads it, under
// the lease or not, and the lease taken for it is given back.
func TestFenceSessionRefusesAnUndeclaredInstance(t *testing.T) {
	for _, write := range []bool{true, false} {
		c := &fenceSessionCase{typed: fake.NewClientset()}
		err := c.run(t, write)
		if err == nil || !strings.Contains(err.Error(), "no declaration") {
			t.Fatalf("write=%v: err = %v, want the undeclared instance refused", write, err)
		}
		if c.ran || len(c.opened) != 0 {
			t.Fatalf("write=%v: the command ran against an undeclared instance", write)
		}
		if _, err := getLease(t, c.typed, testClaimNS); !apierrors.IsNotFound(err) {
			t.Fatalf("write=%v: the instance operation lease outlived the refusal (err=%v)", write, err)
		}
	}

	// Control: the same session against a declared instance runs.
	c := &fenceSessionCase{typed: fake.NewClientset()}
	if err := c.run(t, true, "lab"); err != nil || !c.ran {
		t.Fatalf("control: err = %v ran = %v, want the declared instance's command to run", err, c.ran)
	}
	if _, err := getLease(t, c.typed, testClaimNS); !apierrors.IsNotFound(err) {
		t.Fatalf("control: the lease was not given back (err=%v)", err)
	}
}

// A lease the API server refuses to give back fails the command, even one whose own work
// succeeded: its verdict must not be printed over a lease still standing in its name.
func TestFenceSessionReportsALeaseItCouldNotGiveBack(t *testing.T) {
	c := &fenceSessionCase{typed: fake.NewClientset()}
	c.typed.PrependReactor("delete", "leases", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Group: "coordination.k8s.io", Resource: "leases"}, claimLeaseName, errors.New("delete denied"))
	})
	err := c.run(t, true, "lab")
	if !c.ran {
		t.Fatal("the command did not run")
	}
	if err == nil || !strings.Contains(err.Error(), "giving back the instance operation lease") {
		t.Fatalf("err = %v, want the refused release reported", err)
	}
	if _, err := getLease(t, c.typed, testClaimNS); err != nil {
		t.Fatalf("the fixture did not keep the lease: %v", err)
	}
}
