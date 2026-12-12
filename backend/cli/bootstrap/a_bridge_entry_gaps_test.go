// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	k8stesting "k8s.io/client-go/testing"
)

// storageRewriteFixture is a CRD that stores v1 with v1beta1 still in its history, and one
// v1 Instance per name, created an hour ago.
func storageRewriteFixture(t *testing.T, names ...string) *dynamicfake.FakeDynamicClient {
	t.Helper()
	crd := v1StorageCRD("v1beta1", "v1")
	crd.ResourceVersion = "14"
	crd.Generation = 2
	var objects []runtime.Object
	for _, name := range names {
		inst := bridgeTestInstance(t, "v1.18.1")
		inst.SetAPIVersion(instanceV1Resource.GroupVersion().String())
		inst.SetName(name)
		inst.SetUID(types.UID("instance-" + name))
		inst.SetCreationTimestamp(metav1.NewTime(time.Now().Add(-time.Hour)))
		objects = append(objects, inst)
	}
	return bridgeTestDynamic(t, crd, objects...)
}

// editTrackedCRD changes the stored CRD behind the client's back, as another writer would.
// It goes to the tracker, so it is safe inside a reactor of the same fake.
func editTrackedCRD(t *testing.T, dyn *dynamicfake.FakeDynamicClient, edit func(*unstructured.Unstructured)) {
	t.Helper()
	obj, err := dyn.Tracker().Get(instanceCRDResource, "", instanceCRDName)
	if err != nil {
		t.Fatal(err)
	}
	crd := obj.(*unstructured.Unstructured).DeepCopy()
	edit(crd)
	if err := dyn.Tracker().Update(instanceCRDResource, crd, ""); err != nil {
		t.Fatal(err)
	}
}

func storedVersionsPatches(dyn *dynamicfake.FakeDynamicClient) int {
	n := 0
	for _, a := range dyn.Actions() {
		if a.GetVerb() == "patch" && a.GetResource() == instanceCRDResource {
			n++
		}
	}
	return n
}

func assertBetaStillStored(t *testing.T, dyn *dynamicfake.FakeDynamicClient) {
	t.Helper()
	live, _, err := readLiveInstanceCRD(t.Context(), dyn, false)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(live.Status.StoredVersions, "v1beta1") {
		t.Fatalf("v1beta1 was retired: storedVersions %v", live.Status.StoredVersions)
	}
}

// The storedVersions patch is conditional on the CRD the rewrite last read: a CRD changed
// after that read gets a conflict, not a retirement, and the checkpoint stays retiring so a
// rerun can tell what happened.
func TestStorageRewriteRetirementIsConditionalOnTheCRDItRead(t *testing.T) {
	settleImmediately(t)
	dyn := storageRewriteFixture(t, "a")
	typed := bridgeTestTyped(testClaimNS)
	// As the API server does: a patch carrying a stale resourceVersion is a conflict, one
	// carrying none is applied unconditionally.
	dyn.PrependReactor("patch", "customresourcedefinitions", func(a k8stesting.Action) (bool, runtime.Object, error) {
		var body struct {
			Metadata struct {
				ResourceVersion string `json:"resourceVersion"`
			} `json:"metadata"`
		}
		if err := json.Unmarshal(a.(k8stesting.PatchAction).GetPatch(), &body); err != nil {
			t.Fatal(err)
		}
		stored, err := dyn.Tracker().Get(instanceCRDResource, "", instanceCRDName)
		if err != nil {
			t.Fatal(err)
		}
		if rv := body.Metadata.ResourceVersion; rv != "" && rv != stored.(*unstructured.Unstructured).GetResourceVersion() {
			return true, nil, apierrors.NewConflict(instanceCRDResource.GroupResource(), instanceCRDName, errors.New("stale resourceVersion"))
		}
		return false, nil, nil
	})
	// Another writer edits the CRD between the rewrite's final read and its status patch.
	typed.PrependReactor("update", "configmaps", func(a k8stesting.Action) (bool, runtime.Object, error) {
		if a.(k8stesting.UpdateAction).GetObject().(*corev1.ConfigMap).Data["state"] == "retiring" {
			editTrackedCRD(t, dyn, func(crd *unstructured.Unstructured) { crd.SetResourceVersion("99") })
		}
		return false, nil, nil
	})
	err := rewriteInstanceStorage(t.Context(), dyn, typed, testClaimNS, func(context.Context) error { return nil })
	if !apierrors.IsConflict(err) {
		t.Fatalf("retirement over a changed CRD = %v, want a conflict", err)
	}
	assertBetaStillStored(t, dyn)
	cp, err := typed.CoreV1().ConfigMaps(testClaimNS).Get(t.Context(), instanceStorageCheckpoint, metav1.GetOptions{})
	if err != nil || cp.Data["state"] != "retiring" {
		t.Fatalf("checkpoint after a refused retirement: %v, %v; want it still retiring", cp, err)
	}
}

// pagingDynamic serves the cluster-wide v1 Instance list one object per page, in name
// order, the way a large cluster's list arrives in chunks. The fake client ignores
// Limit and Continue, so the paging happens here, in front of it.
type pagingDynamic struct{ dynamic.Interface }

func (p pagingDynamic) Resource(gvr schema.GroupVersionResource) dynamic.NamespaceableResourceInterface {
	r := p.Interface.Resource(gvr)
	if gvr == instanceV1Resource {
		return pagingResource{r}
	}
	return r
}

type pagingResource struct {
	dynamic.NamespaceableResourceInterface
}

func (r pagingResource) List(ctx context.Context, opts metav1.ListOptions) (*unstructured.UnstructuredList, error) {
	all, err := r.NamespaceableResourceInterface.List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(all.Items, func(a, b unstructured.Unstructured) int { return strings.Compare(a.GetName(), b.GetName()) })
	page := 0
	if opts.Continue != "" {
		page = slices.IndexFunc(all.Items, func(u unstructured.Unstructured) bool { return u.GetName() == opts.Continue })
		if page < 0 {
			return nil, fmt.Errorf("unknown continue token %q", opts.Continue)
		}
	}
	list := all.DeepCopy()
	list.Items = all.Items[page : page+1]
	list.SetContinue("")
	if page+1 < len(all.Items) {
		list.SetContinue(all.Items[page+1].GetName())
	}
	return list, nil
}

// Both the walk and the fresh inventory follow the list's continue token: an Instance on a
// later page is rewritten, and one whose rewrite was lost still blocks the retirement.
func TestStorageRewriteFollowsEveryListPage(t *testing.T) {
	settleImmediately(t)
	t.Run("walk", func(t *testing.T) {
		dyn := storageRewriteFixture(t, "a", "b")
		typed := bridgeTestTyped(testClaimNS)
		if err := rewriteInstanceStorage(t.Context(), pagingDynamic{dyn}, typed, testClaimNS, func(context.Context) error { return nil }); err != nil {
			t.Fatal(err)
		}
		obj, err := dyn.Resource(instanceV1Resource).Get(t.Context(), "b", metav1.GetOptions{})
		if err != nil || obj.GetAnnotations()[storageRewriteAnnotation] == "" {
			t.Fatalf("the Instance on the second page was not rewritten: %v, %v", obj, err)
		}
	})
	t.Run("inventory", func(t *testing.T) {
		dyn := storageRewriteFixture(t, "a", "b")
		typed := bridgeTestTyped(testClaimNS)
		dyn.PrependReactor("update", "instances", func(a k8stesting.Action) (bool, runtime.Object, error) {
			obj := a.(k8stesting.UpdateAction).GetObject()
			if obj.(*unstructured.Unstructured).GetName() == "b" {
				return true, obj, nil // acknowledged, never stored
			}
			return false, nil, nil
		})
		err := rewriteInstanceStorage(t.Context(), pagingDynamic{dyn}, typed, testClaimNS, func(context.Context) error { return nil })
		if err == nil || !strings.Contains(err.Error(), `"b" was not rewritten`) {
			t.Fatalf("a lost rewrite on the second page passed the inventory: %v", err)
		}
		assertBetaStillStored(t, dyn)
	})
}

// A CRD edit while the walk runs (same UID, storage still v1) invalidates the marks made
// under the old generation: nothing is retired.
func TestStorageRewriteRefusesACRDEditDuringTheWalk(t *testing.T) {
	settleImmediately(t)
	dyn := storageRewriteFixture(t, "a")
	typed := bridgeTestTyped(testClaimNS)
	dyn.PrependReactor("update", "instances", func(k8stesting.Action) (bool, runtime.Object, error) {
		editTrackedCRD(t, dyn, func(crd *unstructured.Unstructured) { crd.SetGeneration(3) })
		return false, nil, nil
	})
	err := rewriteInstanceStorage(t.Context(), dyn, typed, testClaimNS, func(context.Context) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "changed during") {
		t.Fatalf("rewrite over a CRD edited mid-walk = %v", err)
	}
	if n := storedVersionsPatches(dyn); n != 0 {
		t.Fatalf("%d storedVersions patches after a mid-walk CRD edit", n)
	}
	assertBetaStillStored(t, dyn)
}

// Losing the cluster Lease after recording the retirement stops the rewrite before the
// storedVersions patch: the patch itself asks whether the claim is still held.
func TestStorageRewriteDoesNotRetireAfterLosingTheLease(t *testing.T) {
	settleImmediately(t)
	dyn := storageRewriteFixture(t, "a")
	typed := bridgeTestTyped(testClaimNS)
	lost := errors.New("cluster Lease lost")
	revoked := false
	typed.PrependReactor("update", "configmaps", func(a k8stesting.Action) (bool, runtime.Object, error) {
		if a.(k8stesting.UpdateAction).GetObject().(*corev1.ConfigMap).Data["state"] == "retiring" {
			revoked = true
		}
		return false, nil, nil
	})
	confirm := func(context.Context) error {
		if revoked {
			return lost
		}
		return nil
	}
	if err := rewriteInstanceStorage(t.Context(), dyn, typed, testClaimNS, confirm); !errors.Is(err, lost) {
		t.Fatalf("rewrite after losing the Lease = %v", err)
	}
	if n := storedVersionsPatches(dyn); n != 0 {
		t.Fatalf("%d storedVersions patches after the Lease was lost", n)
	}
	assertBetaStillStored(t, dyn)
}

// An Instance created inside the settle window may still have been written as v1beta1 by a
// server that had not seen the flip, so being newer than the flip is not proof: only being
// newer than the whole settle is.
func TestStorageRewriteDoesNotExemptInstancesCreatedDuringTheSettle(t *testing.T) {
	start := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	now := start
	origNow, origSleep := storageRewriteNow, storageRewriteSleep
	t.Cleanup(func() { storageRewriteNow, storageRewriteSleep = origNow, origSleep })
	storageRewriteNow = func() time.Time { return now }
	storageRewriteSleep = func(_ context.Context, d time.Duration) error {
		now = now.Add(d)
		return nil
	}
	dyn := storageRewriteFixture(t)
	inst := bridgeTestInstance(t, "v1.18.1")
	inst.SetAPIVersion(instanceV1Resource.GroupVersion().String())
	inst.SetCreationTimestamp(metav1.NewTime(start.Add(storageRewriteSettle / 2)))
	if err := dyn.Tracker().Add(inst); err != nil {
		t.Fatal(err)
	}
	typed := bridgeTestTyped(testClaimNS)
	dyn.PrependReactor("update", "instances", func(a k8stesting.Action) (bool, runtime.Object, error) {
		return true, a.(k8stesting.UpdateAction).GetObject(), nil // acknowledged, never stored
	})
	err := rewriteInstanceStorage(t.Context(), dyn, typed, testClaimNS, func(context.Context) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "was not rewritten") {
		t.Fatalf("an unmarked Instance created during the settle passed the inventory: %v", err)
	}
	assertBetaStillStored(t, dyn)
}

// A snapshot receipt that changes while the rewrite runs (same CRD, still verified) means the
// rewrite is no longer bound to the snapshot it started under: nothing is retired.
func TestStorageRewriteRefusesASnapshotChangedDuringTheRewrite(t *testing.T) {
	settleImmediately(t)
	dyn := storageRewriteFixture(t, "a")
	typed := bridgeTestTyped(testClaimNS)
	dyn.PrependReactor("update", "instances", func(k8stesting.Action) (bool, runtime.Object, error) {
		receipt, err := typed.CoreV1().ConfigMaps(testClaimNS).Get(t.Context(), instanceSnapshotReceipt, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		receipt.Data["snapshotRef"] = "backup-456"
		if _, err := typed.CoreV1().ConfigMaps(testClaimNS).Update(t.Context(), receipt, metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
		return false, nil, nil
	})
	err := rewriteInstanceStorage(t.Context(), dyn, typed, testClaimNS, func(context.Context) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "snapshot changed") {
		t.Fatalf("rewrite over a snapshot changed mid-rewrite = %v", err)
	}
	if n := storedVersionsPatches(dyn); n != 0 {
		t.Fatalf("%d storedVersions patches after the snapshot changed", n)
	}
	assertBetaStillStored(t, dyn)
}
