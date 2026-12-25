// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
)

// The terminal stamp names the revision it read, exactly: a patch carrying any other revision is
// refused by the API server, and the stamp is then lost with only a warning. Negative control:
// a patch that sends a different revision leaves the phase Upgrading.
func TestTerminalStampCarriesTheRevisionItRead(t *testing.T) {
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
		if patch.GetResourceVersion() != "12" {
			return true, nil, apierrors.NewConflict(instanceGVR.GroupResource(), "prod", errors.New("stale declaration"))
		}
		return false, nil, nil
	})
	if err := finishUpgradePhase(t.Context(), dyn, "prod", &State{}, nil, nil); err != nil {
		t.Fatalf("finalizing a successful upgrade returned %v", err)
	}
	if len(sent) != 1 || sent[0] != "12" {
		t.Fatalf("terminal stamp sent revisions %q, want exactly [12]", sent)
	}
	if got := phaseOf(t, dyn); got != dcv1beta1.PhaseReady {
		t.Fatalf("terminal stamp left phase %q, want %q", got, dcv1beta1.PhaseReady)
	}
}

// 🔴 THE STAMP'S OWN LEASE READ FAILS CLOSED. finishUpgradePhase confirms the lock, then
// recordRunEnded confirms it again right before the patch; when that second read does not
// answer, the stamp is not written and the error is the command's, alongside a rollout error
// it must not swallow. Negative controls: the fallback read (CheckHeld) writes the stamp, and
// dropping either the guard or the join loses an error.
func TestAnUnansweredSecondLeaseReadStopsTheStamp(t *testing.T) {
	for _, tc := range []struct {
		name   string
		runErr error
	}{{"successful upgrade", nil}, {"failed rollout", errors.New("rollout failed")}} {
		t.Run(tc.name, func(t *testing.T) {
			cs := fake.NewClientset()
			claim, err := AcquireClaim(context.Background(), cs, testClaimNS, "prod", testKubeContext)
			if err != nil {
				t.Fatal(err)
			}
			unavailable := errors.New("Lease read unavailable")
			var gets atomic.Int32
			prependFakeReactor(&cs.Fake, "get", "leases", func(clienttesting.Action) (bool, runtime.Object, error) {
				if gets.Add(1) >= 2 {
					return true, nil, unavailable
				}
				return false, nil, nil
			})
			dyn := declarationClient(declaredInstance(t, "prod", func(inst *dcv1beta1.Instance) {
				setPhase(inst, dcv1beta1.PhaseUpgrading)
			}))
			err = finishUpgradePhase(t.Context(), dyn, "prod", &State{}, claim, tc.runErr)
			if reads := gets.Load(); reads < 2 {
				t.Fatalf("the stamp's own Lease read never happened (%d reads)", reads)
			}
			if !errors.Is(err, unavailable) {
				t.Errorf("finalization returned %v, want the unanswered Lease read", err)
			}
			if tc.runErr != nil && !errors.Is(err, tc.runErr) {
				t.Errorf("finalization returned %v, want the rollout error kept", err)
			}
			if n := countVerb(dyn, "patch"); n != 0 {
				t.Errorf("the declaration was patched %d times under an unconfirmed lock", n)
			}
			if got := phaseOf(t, dyn); got != dcv1beta1.PhaseUpgrading {
				t.Errorf("phase is %q, want it left Upgrading", got)
			}
		})
	}
}

func countVerb(dyn *dynamicfake.FakeDynamicClient, verb string) int {
	n := 0
	for _, a := range dyn.Actions() {
		if a.GetVerb() == verb {
			n++
		}
	}
	return n
}

func countTypedDeletes(c *fake.Clientset, resource string) int {
	n := 0
	for _, a := range c.Actions() {
		if a.GetVerb() == "delete" && a.GetResource().Resource == resource {
			n++
		}
	}
	return n
}

// 🔴 EVERY CLEANUP DELETE ASKS THE LOCK. A run whose lock is taken over while it deletes the first
// of two objects deletes nothing more of that kind. Negative control: without the per-object fence
// the second object of the kind is deleted before the next kind's fence notices.
func TestALockLostOnTheFirstCleanupDeleteStopsTheSecond(t *testing.T) {
	for _, tc := range []struct {
		resource string
		seed     func(t *testing.T, c *fake.Clientset)
		run      func(ctx context.Context, c *fake.Clientset, st *State) error
	}{
		{"jobs", func(t *testing.T, c *fake.Clientset) {
			for _, n := range []string{"failed-a", "failed-b"} {
				if err := c.Tracker().Add(areaHookJobFixture(n, "automation", true)); err != nil {
					t.Fatal(err)
				}
			}
		}, func(ctx context.Context, c *fake.Clientset, st *State) error {
			_, err := removeFailedAreaHooks(ctx, c, st, "automation")
			return err
		}},
		{"pods", func(t *testing.T, c *fake.Clientset) {
			for _, n := range []string{"pod-a", "pod-b"} {
				if err := c.Tracker().Add(areaHookPodFixture(n, "automation", corev1.PodFailed)); err != nil {
					t.Fatal(err)
				}
			}
		}, func(ctx context.Context, c *fake.Clientset, st *State) error {
			_, err := removeFailedAreaHooks(ctx, c, st, "automation")
			return err
		}},
		{"secrets", seedAreaSecrets, func(ctx context.Context, c *fake.Clientset, st *State) error {
			_, err := removeAreaSecrets(ctx, c, st, "automation")
			return err
		}},
	} {
		t.Run(tc.resource, func(t *testing.T) {
			c := fake.NewSimpleClientset()
			tc.seed(t, c)
			st, steal := heldState(t, cleanupState())
			stolen := false
			c.PrependReactor("delete", tc.resource, func(clienttesting.Action) (bool, runtime.Object, error) {
				if !stolen {
					stolen = true
					steal()
				}
				return false, nil, nil
			})
			err := tc.run(t.Context(), c, st)
			if !errors.Is(err, ErrClaimLost) {
				t.Errorf("cleanup returned %v, want the Lease loss", err)
			}
			if n := countTypedDeletes(c, tc.resource); n != 1 {
				t.Errorf("%d %s deleted, want exactly the one in flight when the lock was taken", n, tc.resource)
			}
		})
	}
}

// 🔴 AN AREA SECRET IS DELETED ONLY AS THE OBJECT WHOSE OWNERSHIP WAS CHECKED. A successor written
// between the check and the delete (same name, a new revision) survives, and the run says the
// Secret changed. This fake stands in for the API server's precondition check. Negative control:
// a delete with no preconditions removes the successor.
func TestAnAreaSecretReplacedBeforeItsDeleteSurvives(t *testing.T) {
	c := fake.NewSimpleClientset()
	seedAreaSecrets(t, c)
	secrets := corev1.SchemeGroupVersion.WithResource("secrets")
	ns := InstanceNamespace(cleanupInstance)
	checked := map[string]*corev1.Secret{}
	for _, name := range disabledAreaSecretNames(cleanupInstance, "automation") {
		cur, err := c.Tracker().Get(secrets, ns, name)
		if err != nil {
			t.Fatal(err)
		}
		s := cur.(*corev1.Secret).DeepCopy()
		s.UID, s.ResourceVersion = types.UID("uid-"+name), "5"
		if err := c.Tracker().Update(secrets, s, ns); err != nil {
			t.Fatal(err)
		}
		checked[name] = s
	}
	var replaced string
	c.PrependReactor("delete", "secrets", func(a clienttesting.Action) (bool, runtime.Object, error) {
		d := a.(clienttesting.DeleteAction)
		name := d.GetName()
		p := d.GetDeleteOptions().Preconditions
		if p == nil || p.UID == nil || *p.UID != checked[name].UID ||
			p.ResourceVersion == nil || *p.ResourceVersion != checked[name].ResourceVersion {
			t.Errorf("delete of Secret %s did not carry the checked Secret's UID and resourceVersion: %+v", name, p)
		}
		if replaced == "" {
			// The successor: the same object rewritten under the name, so a delete naming the
			// checked revision no longer matches it.
			replaced = name
			s := checked[name].DeepCopy()
			s.ResourceVersion = "6"
			s.Data = map[string][]byte{"successor": []byte("keep")}
			if err := c.Tracker().Update(secrets, s, ns); err != nil {
				t.Fatal(err)
			}
		}
		cur, err := c.Tracker().Get(secrets, ns, name)
		if err != nil {
			return false, nil, nil
		}
		live := cur.(*corev1.Secret)
		if p != nil && ((p.UID != nil && *p.UID != live.UID) ||
			(p.ResourceVersion != nil && *p.ResourceVersion != live.ResourceVersion)) {
			return true, nil, apierrors.NewConflict(corev1.Resource("secrets"), name, errors.New("precondition failed"))
		}
		return false, nil, nil
	})
	_, err := removeAreaSecrets(t.Context(), c, cleanupState(), "automation")
	if !isConflictChain(err) {
		t.Errorf("cleanup returned %v, want the Secret's change reported", err)
	}
	cur, getErr := c.Tracker().Get(secrets, ns, replaced)
	if getErr != nil || string(cur.(*corev1.Secret).Data["successor"]) != "keep" {
		t.Fatalf("the successor Secret %s did not survive (read error %v)", replaced, getErr)
	}
}

func isConflictChain(err error) bool {
	for e := err; e != nil; e = errors.Unwrap(e) {
		if apierrors.IsConflict(e) {
			return true
		}
	}
	return false
}

// The single-Instance publication asks the lock after reading the routing, before the patch.
// Negative control: without that fence the Instance is patched by a run that lost the lock.
func TestAlertPublicationOnTheInstanceStopsOnLeaseTakeover(t *testing.T) {
	c := fake.NewSimpleClientset()
	dyn := stackClient("-", declaredInstance(t, "prod", nil))
	st, steal := heldState(t, &State{Instance: "prod"})
	c.PrependReactor("get", "secrets", func(clienttesting.Action) (bool, runtime.Object, error) {
		steal()
		return false, nil, nil
	})
	if err := publishAlertRouting(t.Context(), c, dyn, st); !errors.Is(err, ErrClaimLost) {
		t.Fatalf("publication returned %v, want the Lease loss", err)
	}
	if n := countVerb(dyn, "patch"); n != 0 {
		t.Fatalf("the Instance was patched %d times after the lock was taken over", n)
	}
}
