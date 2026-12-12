// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"errors"
	"strings"
	"testing"

	"github.com/devicechain-io/dcctl/operator"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	k8stesting "k8s.io/client-go/testing"
)

func fenceTestObject(kind, name string) *unstructured.Unstructured {
	obj := &unstructured.Unstructured{}
	obj.SetAPIVersion("v1")
	if kind == "CustomResourceDefinition" {
		obj.SetAPIVersion(apiextensionsv1.SchemeGroupVersion.String())
	}
	obj.SetKind(kind)
	obj.SetName(name)
	return obj
}

// A run that lost the cluster lock part-way through the operator apply writes nothing more:
// the fence asks before every object, not once before the loop.
func TestOperatorApplyFenceAsksTheLockBeforeEveryObject(t *testing.T) {
	dyn := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme())
	st := &State{Claim: lostClaim(t), instanceStorageCRDPin: &instanceCRDPin{uid: "live-crd", resourceVersion: "5"}}
	fence := operatorApplyFence(st, dyn)
	for _, obj := range []*unstructured.Unstructured{
		fenceTestObject("ClusterRole", "dc-k8s-manager"),
		fenceTestObject("CustomResourceDefinition", instanceCRDName),
	} {
		if err := fence(t.Context(), obj); err == nil || !strings.Contains(err.Error(), "stopping before applying "+obj.GetKind()) {
			t.Fatalf("fence for %s %s after the lock was lost = %v", obj.GetKind(), obj.GetName(), err)
		}
	}
	if len(dyn.Actions()) != 0 {
		t.Fatalf("a run without the lock wrote: %v", dyn.Actions())
	}
}

// The Instance CRD is written only as the storage recheck judged it: conditional on that
// UID and resourceVersion, or create-only when there was none.
func TestOperatorApplyPinsTheInstanceCRDToTheRecheck(t *testing.T) {
	t.Run("judged CRD", func(t *testing.T) {
		dyn := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme())
		fence := operatorApplyFence(&State{instanceStorageCRDPin: &instanceCRDPin{uid: "live-crd", resourceVersion: "5"}}, dyn)
		crd := fenceTestObject("CustomResourceDefinition", instanceCRDName)
		if err := fence(t.Context(), crd); err != nil {
			t.Fatal(err)
		}
		if crd.GetUID() != "live-crd" || crd.GetResourceVersion() != "5" {
			t.Fatalf("Instance CRD applied with uid %q resourceVersion %q, want the judged live-crd at 5", crd.GetUID(), crd.GetResourceVersion())
		}
		other := fenceTestObject("CustomResourceDefinition", "connectors.core.devicechain.io")
		if err := fence(t.Context(), other); err != nil || other.GetUID() != "" || other.GetResourceVersion() != "" {
			t.Fatalf("another CRD was pinned: %v, %q, %q", err, other.GetUID(), other.GetResourceVersion())
		}
	})
	t.Run("no CRD judged", func(t *testing.T) {
		dyn := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme())
		// As the API server does: a create records its fields under an Update entry.
		dyn.PrependReactor("create", "customresourcedefinitions", func(a k8stesting.Action) (bool, runtime.Object, error) {
			obj := a.(k8stesting.CreateAction).GetObject().(*unstructured.Unstructured)
			obj.SetUID("created-crd")
			obj.SetResourceVersion("1")
			obj.SetManagedFields([]metav1.ManagedFieldsEntry{{
				Manager: operator.ApplyFieldManager, Operation: metav1.ManagedFieldsOperationUpdate,
				APIVersion: "apiextensions.k8s.io/v1", FieldsType: "FieldsV1",
				FieldsV1: &metav1.FieldsV1{Raw: []byte(`{"f:spec":{}}`)},
			}})
			return false, nil, nil
		})
		fence := operatorApplyFence(&State{instanceStorageCRDPin: &instanceCRDPin{}}, dyn)
		crd := fenceTestObject("CustomResourceDefinition", instanceCRDName)
		if err := fence(t.Context(), crd); err != nil || crd.GetUID() != "created-crd" || crd.GetResourceVersion() != "" {
			t.Fatalf("first apply of the Instance CRD = %v (uid %q, resourceVersion %q), want it created and pinned", err, crd.GetUID(), crd.GetResourceVersion())
		}
		crds := dyn.Resource(apiextensionsv1.SchemeGroupVersion.WithResource("customresourcedefinitions"))
		stored, err := crds.Get(t.Context(), instanceCRDName, metav1.GetOptions{})
		if err != nil {
			t.Fatalf("the Instance CRD was not created: %v", err)
		}
		// The created fields belong to the apply's own manager, so a later apply can drop them.
		mf := stored.GetManagedFields()
		if len(mf) != 1 || mf[0].Manager != operator.ApplyFieldManager || mf[0].Operation != metav1.ManagedFieldsOperationApply {
			t.Fatalf("created CRD's managed fields %+v, want one Apply entry for %s", mf, operator.ApplyFieldManager)
		}
	})
	t.Run("created by another writer at the same moment", func(t *testing.T) {
		dyn := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme())
		// The race the create closes: another writer's CRD lands after the recheck read none.
		dyn.PrependReactor("create", "customresourcedefinitions", func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, nil, apierrors.NewAlreadyExists(apiextensionsv1.Resource("customresourcedefinitions"), instanceCRDName)
		})
		err := operatorApplyFence(&State{instanceStorageCRDPin: &instanceCRDPin{}}, dyn)(t.Context(), fenceTestObject("CustomResourceDefinition", instanceCRDName))
		if err == nil || !strings.Contains(err.Error(), "created by something else") {
			t.Fatalf("apply over a CRD created after the recheck = %v", err)
		}
	})
	t.Run("no recheck", func(t *testing.T) {
		dyn := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme())
		err := operatorApplyFence(&State{}, dyn)(t.Context(), fenceTestObject("CustomResourceDefinition", instanceCRDName))
		if err == nil || !strings.Contains(err.Error(), "no storage recheck") {
			t.Fatalf("Instance CRD apply without a recheck = %v", err)
		}
		if len(dyn.Actions()) != 0 {
			t.Fatalf("wrote without a recheck: %v", dyn.Actions())
		}
	})
}

// The storage recheck's remedy is added to a conflict on the Instance CRD, and to nothing else.
func TestOnlyAnInstanceCRDConflictIsBlamedOnTheStorageRecheck(t *testing.T) {
	conflict := apierrors.NewConflict(apiextensionsv1.Resource("customresourcedefinitions"), "x", errors.New("stale"))
	for _, tc := range []struct {
		kind, name string
		blamed     bool
	}{
		{"CustomResourceDefinition", instanceCRDName, true},
		{"CustomResourceDefinition", "connectors.core.devicechain.io", false},
		{"Deployment", "dc-k8s-controller-manager", false},
	} {
		err := instanceCRDConflictRemedy(&operator.ObjectError{Kind: tc.kind, Name: tc.name, Err: conflict})
		if got := strings.Contains(err.Error(), "checked its storage"); got != tc.blamed {
			t.Errorf("%s %s conflict blamed on the storage recheck = %v, want %v", tc.kind, tc.name, got, tc.blamed)
		}
	}
}
