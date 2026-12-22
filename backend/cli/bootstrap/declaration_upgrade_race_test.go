// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"errors"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
)

func TestUpgradeDeclarationRefusesLeaseLostDuringRead(t *testing.T) {
	const holder = "upgrade"
	base := atVersion(t, "localhost:5000", "v1.18.0")
	base.ResourceVersion = "10"
	before, err := instanceToUnstructured(base)
	if err != nil {
		t.Fatal(err)
	}
	dyn := declarationClient(before)
	kube := fake.NewClientset(heldLease(testClaimNS, holder, base.Name, time.Now(), "1"))
	st := upgradingFrom(base, base.Spec.ImageRegistry, "v1.19.0")
	st.Claim = testClaim(kube, testClaimNS, holder)

	// The lease changes hands during the declaration GET, while resourceVersion stays put.
	dyn.PrependReactor("get", "instances", func(clienttesting.Action) (bool, runtime.Object, error) {
		stealLease(t, kube, testClaimNS, "successor")
		return false, nil, nil
	})
	err = recordUpgradedVersion(t.Context(), dyn, base.Name, st)
	var verbs []string
	for _, a := range dyn.Actions() {
		verbs = append(verbs, a.GetVerb())
	}
	if !slices.Equal(verbs, []string{"get"}) || !errors.Is(err, ErrClaimLost) {
		t.Fatalf("upgrade actions = %v, error = %v; want only a GET and a lost-lease error", verbs, err)
	}
}

func TestUpgradeDeclarationRacesWithConcurrentWrites(t *testing.T) {
	const instance, oldImage, newImage = "prod", "v1.15.0", "v1.16.0"
	const editorNote = "editor.example.com/note"
	const editorLabel = "editor.example.com/owner"
	statusWrite := func(t *testing.T, obj *unstructured.Unstructured, rv string) {
		withField(t, obj, "v1.15."+rv, "status", "version", "running")
	}
	for _, tc := range []struct {
		name             string
		concurrentWrites int
		wantVersions     []string
		edit             func(*testing.T, *unstructured.Unstructured, string)
	}{
		{"operator status", 1, []string{"10", "11"}, statusWrite},
		{"editor spec and metadata", 1, []string{"10", "11"}, func(t *testing.T, obj *unstructured.Unstructured, _ string) {
			withField(t, obj, map[string]interface{}{"name": "nightly", "version": "v1"}, "spec", "recovery", "backupPolicyRef")
			withField(t, obj, "keep me", "metadata", "annotations", editorNote)
			withField(t, obj, "operations", "metadata", "labels", editorLabel)
		}},
		{"persistent operator status", 4, []string{"10", "11", "12", "13"}, statusWrite},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := atVersion(t, "localhost:5000", oldImage)
			base.ResourceVersion = "10"
			base.Labels = map[string]string{"environment": "production"}
			base.Status.Version = &dcv1beta1.ObservedVersion{Running: oldImage}
			before, err := instanceToUnstructured(base)
			if err != nil {
				t.Fatal(err)
			}
			dyn := declarationClient(before)
			var versions []string
			var lastConflict error
			var lastConcurrent *unstructured.Unstructured
			dyn.PrependReactor("update", "instances", func(a clienttesting.Action) (bool, runtime.Object, error) {
				if a.GetSubresource() != "" {
					t.Fatalf("dcctl tried to update subresource %q", a.GetSubresource())
				}
				obj := a.(clienttesting.UpdateAction).GetObject().(*unstructured.Unstructured)
				rv := obj.GetResourceVersion()
				versions = append(versions, rv)
				attempt := len(versions)
				if attempt > len(tc.wantVersions) {
					t.Fatalf("exceeded the write budget of %d attempts: %v", len(tc.wantVersions), versions)
				}
				if rv == "" {
					t.Fatal("dcctl sent an update without a resourceVersion precondition")
				}

				// Commit the concurrent write after dcctl's GET, just before its Update
				// reaches storage. The dynamic fake's tracker does not enforce versions.
				raw, err := dyn.Tracker().Get(instanceGVR, "", instance)
				if err != nil {
					t.Fatal(err)
				}
				current := raw.(*unstructured.Unstructured)
				nextRV := strconv.Itoa(10 + attempt)
				if attempt <= tc.concurrentWrites {
					tc.edit(t, current, nextRV)
					current.SetResourceVersion(nextRV)
					if err := dyn.Tracker().Update(instanceGVR, current, ""); err != nil {
						t.Fatal(err)
					}
					lastConcurrent = current.DeepCopy()
				}
				if rv != current.GetResourceVersion() {
					lastConflict = apierrors.NewConflict(instanceGVR.GroupResource(), instance,
						errors.New("current resourceVersion is "+current.GetResourceVersion()))
					return true, nil, lastConflict
				}
				// An Instance Update carries forward the stored status, as the API server does.
				withField(t, obj, current.Object["status"], "status")
				obj.SetResourceVersion(nextRV)
				return false, nil, nil
			})

			st := upgradingFrom(base, base.Spec.ImageRegistry, newImage)
			st.InstanceUID = string(base.UID)
			err = recordUpgradedVersion(t.Context(), dyn, instance, st)
			if !slices.Equal(versions, tc.wantVersions) || lastConflict == nil {
				t.Fatalf("update versions = %v, want %v with a conflict, upgrade error = %v", versions, tc.wantVersions, err)
			}
			var verbs, wantVerbs []string
			for _, a := range dyn.Actions() {
				verbs = append(verbs, a.GetVerb())
			}
			for range tc.wantVersions {
				wantVerbs = append(wantVerbs, "get", "update")
			}
			if !slices.Equal(verbs, wantVerbs) {
				t.Fatalf("actions = %v, want one fresh get per update: %v", verbs, wantVerbs)
			}

			if tc.concurrentWrites == len(tc.wantVersions) {
				if !apierrors.IsConflict(err) || !errors.Is(err, lastConflict) ||
					!strings.Contains(err.Error(), `declaration for instance "prod" changed`) {
					t.Fatalf("want an error naming the instance and wrapping the last conflict (%v), got %v", lastConflict, err)
				}
			} else {
				if err != nil {
					t.Fatalf("upgrade did not recover from the conflict: %v", err)
				}
				withField(t, lastConcurrent, newImage, "spec", "imageVersion")
			}
			raw, err := dyn.Tracker().Get(instanceGVR, "", instance)
			if err != nil {
				t.Fatal(err)
			}
			after := raw.(*unstructured.Unstructured)
			for _, field := range []string{"spec", "status"} {
				if !reflect.DeepEqual(after.Object[field], lastConcurrent.Object[field]) {
					t.Errorf("stored %s = %v, want %v", field, after.Object[field], lastConcurrent.Object[field])
				}
			}
			if got, want := after.GetAnnotations()[editorNote], lastConcurrent.GetAnnotations()[editorNote]; got != want {
				t.Errorf("editor annotation = %q, want %q", got, want)
			}
			if got, want := after.GetLabels(), lastConcurrent.GetLabels(); !reflect.DeepEqual(got, want) {
				t.Errorf("stored labels = %v, want %v", got, want)
			}
		})
	}
}
