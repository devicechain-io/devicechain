// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/devicechain-io/dc-microservice/rolloutfence"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

// failLeaseGets makes every Lease GET on cs fail with a server timeout while on is set.
func failLeaseGets(cs *fake.Clientset, on *atomic.Bool) {
	cs.PrependReactor("get", "leases", func(k8stesting.Action) (bool, runtime.Object, error) {
		if on.Load() {
			return true, nil, apierrors.NewServerTimeout(schema.GroupResource{Group: "coordination.k8s.io", Resource: "leases"}, "get", 1)
		}
		return false, nil, nil
	})
}

// A fence session's lease checks guard ledger WRITES (a raise's prepare and commit, an abort),
// so they may not fall back to "carry on" when the Lease GET fails: a reclaimed run would
// commit or abort an epoch its successor owns. Negative control: wired to Claim.CheckHeld, as
// it was, the same failed GET is accepted.
func TestFenceSessionLeaseChecksRequireAnAnswer(t *testing.T) {
	typed := fake.NewClientset()
	var failing atomic.Bool
	failLeaseGets(typed, &failing)
	inst, err := instanceToUnstructured(&dcv1beta1.Instance{ObjectMeta: metav1.ObjectMeta{Name: "lab", UID: "uid-lab"}})
	if err != nil {
		t.Fatal(err)
	}
	s := fenceSession{
		dyn: declarationClient(inst), typed: typed, kubeContext: testKubeContext,
		namespace: func() (string, error) { return testClaimNS, nil },
		openLedger: func(_ context.Context, _ *dcv1beta1.Instance, _ *Claim, fn func(*rolloutfence.Ledger) error) error {
			return fn(nil)
		},
	}
	var checked, answered error
	err = runFenceSession(t.Context(), s, "lab", true, func(_ *dcv1beta1.Instance, _ *rolloutfence.Ledger, inventory *fenceInventory) error {
		answered = inventory.checkHeld(t.Context())
		failing.Store(true)
		defer failing.Store(false)
		checked = inventory.checkHeld(t.Context())
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if answered != nil {
		t.Fatalf("control: an answered GET for a held lease was refused: %v", answered)
	}
	if checked == nil {
		t.Fatal("a fence session's lease check accepted a Lease GET that failed")
	}
}

// Confirmed is not enough when the last renewal is old: the lease must outlast the write.
// A run that cannot renew refuses; one that can renews and goes on.
func TestConfirmHeldForNeedsTheLeaseToOutlastTheWrite(t *testing.T) {
	for _, renews := range []bool{false, true} {
		cs := fake.NewClientset()
		claim, err := AcquireClaim(t.Context(), cs, testClaimNS, "prod", testKubeContext)
		if err != nil {
			t.Fatal(err)
		}
		claim.mu.Lock()
		claim.lastHeld = time.Now().Add(-(claimLeaseDuration - 5*time.Second))
		claim.mu.Unlock()
		if !renews {
			cs.PrependReactor("update", "leases", func(k8stesting.Action) (bool, runtime.Object, error) {
				return true, nil, errors.New("update refused")
			})
		}
		err = claim.ConfirmHeldFor(t.Context(), fenceWriteWindow)
		switch {
		case renews && err != nil:
			t.Errorf("a run that renewed was refused: %v", err)
		case !renews && err == nil:
			t.Error("a write was allowed on a lease that may expire inside it")
		}
		if fresh := claim.ConfirmHeldFor(t.Context(), 0); fresh != nil && renews {
			t.Errorf("zero window: %v", fresh)
		}
		claim.Release(context.Background())
	}
}
