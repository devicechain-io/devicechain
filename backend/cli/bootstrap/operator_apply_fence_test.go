// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"strings"
	"testing"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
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
		fence := operatorApplyFence(&State{instanceStorageCRDPin: &instanceCRDPin{}}, dyn)
		crd := fenceTestObject("CustomResourceDefinition", instanceCRDName)
		if err := fence(t.Context(), crd); err != nil || crd.GetUID() != "" || crd.GetResourceVersion() != "" {
			t.Fatalf("first apply of the Instance CRD = %v (uid %q, resourceVersion %q)", err, crd.GetUID(), crd.GetResourceVersion())
		}
		// One that appeared after the recheck found none is refused, not applied over.
		crds := dyn.Resource(apiextensionsv1.SchemeGroupVersion.WithResource("customresourcedefinitions"))
		if _, err := crds.Create(t.Context(), fenceTestObject("CustomResourceDefinition", instanceCRDName), metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
		err := fence(t.Context(), fenceTestObject("CustomResourceDefinition", instanceCRDName))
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
