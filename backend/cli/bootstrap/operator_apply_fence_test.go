// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/devicechain-io/dcctl/operator"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/discovery"
	discoveryfake "k8s.io/client-go/discovery/fake"
	"k8s.io/client-go/dynamic"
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

func TestInstallCoreStopsApplyingAfterInstanceCRDRevisionChanges(t *testing.T) {
	deadKubeconfig(t)
	crd := v1StorageCRD("v1")
	crd.ResourceVersion = "5"
	dyn := storagePreflightDynamic(t, crd)
	st := &State{
		KubeContext: "dead", ImageRegistry: "example.invalid/dc", ImageVersion: "v1.16.0",
		instanceStorageCRDUID: string(crd.UID),
	}
	if _, err := recheckInstanceStorage(t.Context(), dyn, nil, st); err != nil {
		t.Fatal(err)
	}
	live, err := dyn.Resource(instanceCRDResource).Get(t.Context(), instanceCRDName, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	live.SetResourceVersion("6")
	if err := dyn.Tracker().Update(instanceCRDResource, live, ""); err != nil {
		t.Fatal(err)
	}
	dyn.ClearActions()
	const stream = `apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata:
  name: ` + instanceCRDName + `
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: controller
  namespace: dc-k8s-system
`
	disco := &discoveryfake.FakeDiscovery{Fake: &k8stesting.Fake{Resources: []*metav1.APIResourceList{
		{GroupVersion: "apiextensions.k8s.io/v1", APIResources: []metav1.APIResource{{
			Name: "customresourcedefinitions", Kind: "CustomResourceDefinition",
		}}},
		{GroupVersion: "apps/v1", APIResources: []metav1.APIResource{{
			Name: "deployments", Kind: "Deployment", Namespaced: true,
		}}},
	}}}
	dyn.PrependReactor("patch", "customresourcedefinitions", func(a k8stesting.Action) (bool, runtime.Object, error) {
		var obj unstructured.Unstructured
		if err := json.Unmarshal(a.(k8stesting.PatchAction).GetPatch(), &obj.Object); err != nil {
			return true, nil, err
		}
		// The live CRD advanced after the recheck. The API accepts an unconditional apply.
		if revision := obj.GetResourceVersion(); revision != "" && revision != live.GetResourceVersion() {
			return true, nil, apierrors.NewConflict(apiextensionsv1.Resource("customresourcedefinitions"), instanceCRDName, errors.New("stale revision"))
		}
		return true, live, nil
	})
	dyn.PrependReactor("patch", "deployments", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, fenceTestObject("Deployment", "controller"), nil
	})
	original := applyOperatorManifests
	t.Cleanup(func() { applyOperatorManifests = original })
	applyOperatorManifests = func(ctx context.Context, _ dynamic.Interface, _ discovery.DiscoveryInterface, _ []byte,
		before func(context.Context, *unstructured.Unstructured) error,
	) error {
		return operator.ApplyFenced(ctx, dyn, disco, []byte(stream), before)
	}

	err = stepInstallCore(t.Context(), st)
	if !apierrors.IsConflict(err) || !strings.Contains(err.Error(), "changed after this install checked its storage") {
		t.Errorf("install operator returned %v, want the stale CRD conflict with the recheck remedy", err)
	}
	actions := dyn.Actions()
	if len(actions) != 1 || !actions[0].Matches("patch", "customresourcedefinitions") {
		t.Errorf("operator actions = %v, want only the rejected CRD apply", actions)
	}
}

func TestOperatorApplyRefusesToAdoptAReplacementInstanceCRD(t *testing.T) {
	created := fenceTestObject("CustomResourceDefinition", instanceCRDName)
	created.SetUID("created-crd")
	created.SetResourceVersion("1")
	created.SetManagedFields([]metav1.ManagedFieldsEntry{{
		Manager: operator.ApplyFieldManager, Operation: metav1.ManagedFieldsOperationUpdate,
		APIVersion: created.GetAPIVersion(), FieldsType: "FieldsV1",
		FieldsV1: &metav1.FieldsV1{Raw: []byte(`{"f:spec":{}}`)},
	}})
	replacement := created.DeepCopy()
	replacement.SetUID("replacement-crd")
	replacement.SetResourceVersion("2")
	dyn := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme())
	dyn.PrependReactor("create", "customresourcedefinitions", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, created, nil
	})
	dyn.PrependReactor("get", "customresourcedefinitions", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, replacement, nil
	})
	patches := 0
	dyn.PrependReactor("patch", "customresourcedefinitions", func(a k8stesting.Action) (bool, runtime.Object, error) {
		patches++
		if got := a.(k8stesting.PatchAction).GetPatchType(); got != types.JSONPatchType {
			t.Errorf("adoption patch type = %s, want %s", got, types.JSONPatchType)
		}
		if patches == 1 {
			return true, nil, apierrors.NewConflict(apiextensionsv1.Resource("customresourcedefinitions"), instanceCRDName, errors.New("stale revision"))
		}
		return true, replacement, nil
	})

	fence := operatorApplyFence(&State{instanceStorageCRDPin: &instanceCRDPin{}}, dyn)
	err := fence(t.Context(), fenceTestObject("CustomResourceDefinition", instanceCRDName))
	if err == nil || !strings.Contains(err.Error(), "was replaced right after this install created it") || patches != 1 {
		t.Fatalf("fence returned %v after %d adoption patches, want a replacement refusal after one patch", err, patches)
	}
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
