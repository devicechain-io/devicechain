// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package operator

import (
	"context"
	"errors"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	discoveryfake "k8s.io/client-go/discovery/fake"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	k8stesting "k8s.io/client-go/testing"
)

const fencedStream = `apiVersion: v1
kind: ConfigMap
metadata:
  name: first
  namespace: dc-k8s-system
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: second
  namespace: dc-k8s-system
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: third
  namespace: dc-k8s-system
`

func fencedClients() (*dynamicfake.FakeDynamicClient, *discoveryfake.FakeDiscovery, *[]string) {
	dyn := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme())
	var applied []string
	dyn.PrependReactor("patch", "configmaps", func(a k8stesting.Action) (bool, runtime.Object, error) {
		applied = append(applied, a.(k8stesting.PatchAction).GetName())
		return true, nil, nil
	})
	disco := &discoveryfake.FakeDiscovery{Fake: &k8stesting.Fake{Resources: []*metav1.APIResourceList{{
		GroupVersion: "v1",
		APIResources: []metav1.APIResource{{Name: "configmaps", Kind: "ConfigMap", Namespaced: true, Verbs: []string{"get", "patch"}}},
	}}}}
	return dyn, disco, &applied
}

// The hook is asked before every object, and a refusal stops the objects after it.
func TestApplyFencedAsksBeforeEveryObject(t *testing.T) {
	dyn, disco, applied := fencedClients()
	var asked []string
	refused := errors.New("lock lost")
	err := ApplyFenced(t.Context(), dyn, disco, []byte(fencedStream), func(_ context.Context, obj *unstructured.Unstructured) error {
		asked = append(asked, obj.GetName())
		if obj.GetName() == "second" {
			return refused
		}
		return nil
	})
	if !errors.Is(err, refused) {
		t.Fatalf("ApplyFenced = %v, want the hook's refusal", err)
	}
	if len(asked) != 2 || len(*applied) != 1 || (*applied)[0] != "first" {
		t.Fatalf("asked %v, applied %v; want the hook asked before each object and nothing after the refusal", asked, *applied)
	}
}
