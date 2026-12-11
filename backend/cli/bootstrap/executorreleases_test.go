// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	dcapi "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/devicechain-io/dcctl/releasemanifest"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes"
	k8stesting "k8s.io/client-go/testing"
)

func testReleaseManifest(release string, digest byte) releasemanifest.Manifest {
	d := "sha256:" + strings.Repeat(string(digest), 64)
	return releasemanifest.Manifest{Schema: releasemanifest.Schema, Release: release, Registry: "ghcr.io/devicechain-io",
		Artifacts: []releasemanifest.Artifact{
			{Name: "chart", Kind: releasemanifest.KindChart, Repository: "charts/devicechain", Digest: d},
			{Name: "device-management", Kind: releasemanifest.KindImage, Repository: "device-management", Digest: d},
			{Name: "operator", Kind: releasemanifest.KindImage, Repository: "operator", Digest: d},
		}}
}

// stampRelease makes this test binary a release build of m.
func stampRelease(t *testing.T, m releasemanifest.Manifest) {
	t.Helper()
	savedM, savedV := DefaultReleaseManifest, DefaultImageVersion
	t.Cleanup(func() { DefaultReleaseManifest, DefaultImageVersion = savedM, savedV })
	stamp, err := releasemanifest.Encode(m)
	if err != nil {
		t.Fatal(err)
	}
	DefaultReleaseManifest, DefaultImageVersion = stamp, m.Release
}

func executorNamespaceObject(owned bool) *unstructured.Unstructured {
	labels := map[string]interface{}{}
	if owned {
		labels[executorManagedByLabel] = executorFieldManager
	}
	return &unstructured.Unstructured{Object: map[string]interface{}{"apiVersion": "v1", "kind": "Namespace",
		"metadata": map[string]interface{}{"name": executorNamespace, "labels": labels}}}
}

func executorEnrollmentObject(approved ...interface{}) *unstructured.Unstructured {
	spec := map[string]interface{}{"owner": "ops", "executorImage": executorTestImage(), "escrowDelivery": "OwnerOffline", "protocolVersion": int64(2)}
	if approved != nil {
		spec["approvedReleases"] = approved
	}
	return &unstructured.Unstructured{Object: map[string]interface{}{"apiVersion": "core.devicechain.io/v1beta1", "kind": "ExecutorEnrollment",
		"metadata": map[string]interface{}{"name": "cluster", "resourceVersion": "7"}, "spec": spec}}
}

func protocolOneEnrollment() *unstructured.Unstructured {
	e := executorEnrollmentObject()
	_ = unstructured.SetNestedField(e.Object, int64(1), "spec", "protocolVersion")
	return e
}

func useExecutorDynamic(t *testing.T, dyn dynamic.Interface) {
	t.Helper()
	saved := executorClients
	t.Cleanup(func() { executorClients = saved })
	executorClients = func(string) (dynamic.Interface, discovery.DiscoveryInterface, kubernetes.Interface, error) {
		return dyn, nil, nil, nil
	}
}

func approvedOn(t *testing.T, dyn dynamic.Interface) []interface{} {
	t.Helper()
	got, err := dyn.Resource(enrollmentGVR).Get(context.Background(), "cluster", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	list, _, _ := unstructured.NestedSlice(got.Object, "spec", "approvedReleases")
	return list
}

func countUpdates(dyn *fake.FakeDynamicClient) int {
	n := 0
	for _, a := range dyn.Actions() {
		if a.GetVerb() == "update" {
			n++
		}
	}
	return n
}

func TestAllowExecutorReleaseApprovesThisRelease(t *testing.T) {
	m := testReleaseManifest("v1.16.0", 'a')
	stampRelease(t, m)
	dyn := executorTestDynamic(executorNamespaceObject(true), executorEnrollmentObject())
	useExecutorDynamic(t, dyn)
	var out bytes.Buffer
	if err := AllowExecutorRelease(context.Background(), "", false, &out); err != nil {
		t.Fatal(err)
	}
	list := approvedOn(t, dyn)
	if len(list) != 1 {
		t.Fatalf("approved = %v", list)
	}
	entry := list[0].(map[string]interface{})
	images := entry["images"].([]interface{})
	if entry["release"] != "v1.16.0" || entry["chartDigest"] != m.Chart().Digest || len(images) != 2 ||
		images[0].(map[string]interface{})["name"] != "device-management" || images[1].(map[string]interface{})["digest"] != m.Images()[1].Digest {
		t.Fatalf("entry = %v", entry)
	}
	// Exactly one write, an Update: the option checks below are not vacuous.
	if n := countUpdates(dyn); n != 1 {
		t.Fatalf("approval made %d updates, want 1", n)
	}
	for _, a := range dyn.Actions() {
		if u, ok := a.(k8stesting.UpdateActionImpl); ok {
			if fm := u.UpdateOptions.FieldManager; fm != executorReleasesFieldManager {
				t.Errorf("update under field manager %q", fm)
			}
			if fv := u.UpdateOptions.FieldValidation; fv != "Strict" {
				t.Errorf("update with field validation %q, want Strict", fv)
			}
		}
	}
	if !strings.Contains(out.String(), "Approved release v1.16.0") {
		t.Errorf("output: %q", out.String())
	}

	// The same release again is a no-op, not a second entry.
	before := countUpdates(dyn)
	out.Reset()
	if err := AllowExecutorRelease(context.Background(), "", false, &out); err != nil {
		t.Fatal(err)
	}
	if countUpdates(dyn) != before || len(approvedOn(t, dyn)) != 1 || !strings.Contains(out.String(), "already approved") {
		t.Fatalf("re-approval wrote: updates %d -> %d, %q", before, countUpdates(dyn), out.String())
	}

	// A later release appends and keeps the earlier one.
	stampRelease(t, testReleaseManifest("v1.17.0", 'b'))
	if err := AllowExecutorRelease(context.Background(), "", false, &out); err != nil {
		t.Fatal(err)
	}
	if list := approvedOn(t, dyn); len(list) != 2 || list[0].(map[string]interface{})["release"] != "v1.16.0" {
		t.Fatalf("approved = %v", list)
	}
}

func TestAllowExecutorReleaseRefuses(t *testing.T) {
	stamped := testReleaseManifest("v1.16.0", 'a')
	existing := func(digest byte) interface{} {
		raw, err := toUnstructuredList([]dcapi.ApprovedRelease{approvedReleaseFrom(testReleaseManifest("v1.16.0", digest))})
		if err != nil {
			t.Fatal(err)
		}
		return raw[0]
	}
	for name, tc := range map[string]struct {
		stamp   bool
		objects []runtime.Object
		want    string
	}{
		"not a release build":          {stamp: false, objects: []runtime.Object{executorNamespaceObject(true), executorEnrollmentObject()}, want: "run the dcctl of the release"},
		"not enrolled":                 {stamp: true, objects: nil, want: "no executor is enrolled"},
		"namespace without enrollment": {stamp: true, objects: []runtime.Object{executorNamespaceObject(true)}, want: "no executor is enrolled"},
		"namespace not dcctl's":        {stamp: true, objects: []runtime.Object{executorNamespaceObject(false), executorEnrollmentObject()}, want: "not owned by dcctl"},
		"approved with other digests":  {stamp: true, objects: []runtime.Object{executorNamespaceObject(true), executorEnrollmentObject(existing('c'))}, want: "different digests"},
		"protocol 1 enrollment":        {stamp: true, objects: []runtime.Object{executorNamespaceObject(true), protocolOneEnrollment()}, want: "executor protocol 1"},
	} {
		t.Run(name, func(t *testing.T) {
			if tc.stamp {
				stampRelease(t, stamped)
			} else {
				stampRelease(t, stamped)
				DefaultReleaseManifest = ""
			}
			dyn := executorTestDynamic(tc.objects...)
			useExecutorDynamic(t, dyn)
			err := AllowExecutorRelease(context.Background(), "", false, nil)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want containing %q", err, tc.want)
			}
			if countUpdates(dyn) != 0 {
				t.Fatal("a refused approval wrote the enrollment")
			}
		})
	}

	// A stamp for another release than this dcctl's is refused before any cluster read.
	stampRelease(t, stamped)
	DefaultImageVersion = "v1.15.0"
	dyn := executorTestDynamic(executorNamespaceObject(true), executorEnrollmentObject())
	useExecutorDynamic(t, dyn)
	if err := AllowExecutorRelease(context.Background(), "", false, nil); err == nil || len(dyn.Actions()) != 0 {
		t.Fatalf("mismatched stamp: err = %v, actions %v", err, dyn.Actions())
	}

	// Control: the same enrollment with the same digests is accepted as already approved.
	stampRelease(t, stamped)
	dyn = executorTestDynamic(executorNamespaceObject(true), executorEnrollmentObject(existing('a')))
	useExecutorDynamic(t, dyn)
	if err := AllowExecutorRelease(context.Background(), "", false, nil); err != nil {
		t.Fatalf("identical approval refused: %v", err)
	}
}

func TestAllowExecutorReleaseDryRunWritesNothing(t *testing.T) {
	stampRelease(t, testReleaseManifest("v1.16.0", 'a'))
	dyn := executorTestDynamic(executorNamespaceObject(true), executorEnrollmentObject())
	useExecutorDynamic(t, dyn)
	var out bytes.Buffer
	if err := AllowExecutorRelease(context.Background(), "", true, &out); err != nil {
		t.Fatal(err)
	}
	if countUpdates(dyn) != 0 || len(approvedOn(t, dyn)) != 0 || !strings.Contains(out.String(), "[dry-run] would approve release v1.16.0") {
		t.Fatalf("dry run: updates %d, %q", countUpdates(dyn), out.String())
	}
}

func TestAllowExecutorReleaseConflictIsAnError(t *testing.T) {
	stampRelease(t, testReleaseManifest("v1.16.0", 'a'))
	dyn := executorTestDynamic(executorNamespaceObject(true), executorEnrollmentObject())
	dyn.PrependReactor("update", "executorenrollments", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("the object has been modified")
	})
	useExecutorDynamic(t, dyn)
	if err := AllowExecutorRelease(context.Background(), "", false, nil); err == nil || !strings.Contains(err.Error(), "modified") {
		t.Fatalf("err = %v", err)
	}
}

// The old-definition hint follows only strict validation refusing the field itself, never a
// conflict, a permission error or a rule of the current definition such as the approval cap.
func TestAllowExecutorReleaseHintsAnOldDefinitionOnlyWhenTheFieldIsRefused(t *testing.T) {
	gr := schema.GroupResource{Group: "core.devicechain.io", Resource: "executorenrollments"}
	for name, tc := range map[string]struct {
		err  error
		hint bool
	}{
		"conflict":          {apierrors.NewConflict(gr, "cluster", errors.New("modified")), false},
		"forbidden":         {apierrors.NewForbidden(gr, "cluster", errors.New("no")), false},
		"unknown":           {apierrors.NewBadRequest(`strict decoding error: unknown field "spec.approvedReleases"`), true},
		"invalid":           {apierrors.NewInvalid(schema.GroupKind{Group: gr.Group, Kind: "ExecutorEnrollment"}, "cluster", nil), false},
		"too many":          {apierrors.NewInvalid(schema.GroupKind{Group: gr.Group, Kind: "ExecutorEnrollment"}, "cluster", field.ErrorList{field.TooMany(field.NewPath("spec", "approvedReleases"), 33, 32)}), false},
		"bad request":       {apierrors.NewBadRequest("the body could not be decoded"), false},
		"unrelated unknown": {apierrors.NewBadRequest(`strict decoding error: unknown field "spec.unrelated"`), false},
		"duplicate only":    {apierrors.NewBadRequest(`strict decoding error: duplicate field "spec.approvedReleases"`), false},
	} {
		t.Run(name, func(t *testing.T) {
			stampRelease(t, testReleaseManifest("v1.16.0", 'a'))
			dyn := executorTestDynamic(executorNamespaceObject(true), executorEnrollmentObject())
			dyn.PrependReactor("update", "executorenrollments", func(k8stesting.Action) (bool, runtime.Object, error) {
				return true, nil, tc.err
			})
			useExecutorDynamic(t, dyn)
			err := AllowExecutorRelease(context.Background(), "", false, nil)
			if !errors.Is(err, tc.err) || strings.Contains(err.Error(), "install first") != tc.hint {
				t.Fatalf("err = %v, want hint %v", err, tc.hint)
			}
		})
	}
}

// Images are a map keyed by name: their order does not matter, and a list naming one image twice
// is never the same approval.
func TestSameApprovalIsAMapComparison(t *testing.T) {
	img := func(name string, d byte) dcapi.ApprovedImage {
		return dcapi.ApprovedImage{Name: name, Digest: "sha256:" + strings.Repeat(string(d), 64)}
	}
	r := func(images ...dcapi.ApprovedImage) dcapi.ApprovedRelease {
		return dcapi.ApprovedRelease{Release: "v1.16.0", ChartDigest: "sha256:" + strings.Repeat("c", 64), Images: images}
	}
	a := r(img("one", 'a'), img("two", 'b'))
	if !sameApproval(a, r(img("two", 'b'), img("one", 'a'))) {
		t.Error("reordered images are the same approval")
	}
	for name, b := range map[string]dcapi.ApprovedRelease{
		"other digest":     r(img("one", 'a'), img("two", 'c')),
		"duplicate in b":   r(img("one", 'a'), img("one", 'a')),
		"missing an image": r(img("one", 'a')),
	} {
		if sameApproval(a, b) || sameApproval(b, a) {
			t.Errorf("%s: matched", name)
		}
	}
	dup := r(img("one", 'a'), img("one", 'a'))
	if sameApproval(dup, dup) {
		t.Error("a list naming an image twice matched itself")
	}
}

func TestEnrollmentDeclaresThisReleasesProtocol(t *testing.T) {
	if got := executorEnrollmentInput("ops").ProtocolVersion; got != dcapi.ExecutorProtocolVersion || dcapi.ExecutorProtocolVersion != 2 {
		t.Fatalf("enrollment protocol = %d", got)
	}
}

// The API server stores images as a map keyed by name, so an approval whose images come back in
// another order is the same approval: a re-approval is a no-op, not "different digests".
func TestAllowExecutorReleaseIgnoresImageOrder(t *testing.T) {
	m := testReleaseManifest("v1.16.0", 'a')
	stampRelease(t, m)
	entry := approvedReleaseFrom(m)
	entry.Images[0], entry.Images[1] = entry.Images[1], entry.Images[0]
	raw, err := toUnstructuredList([]dcapi.ApprovedRelease{entry})
	if err != nil {
		t.Fatal(err)
	}
	dyn := executorTestDynamic(executorNamespaceObject(true), executorEnrollmentObject(raw[0]))
	useExecutorDynamic(t, dyn)
	var out bytes.Buffer
	if err := AllowExecutorRelease(context.Background(), "", false, &out); err != nil || !strings.Contains(out.String(), "already approved") {
		t.Fatalf("reordered approval: err = %v, out %q", err, out.String())
	}
	// Control: one changed digest in the same reordered list is refused.
	entry.Images[0].Digest = "sha256:" + strings.Repeat("e", 64)
	raw, _ = toUnstructuredList([]dcapi.ApprovedRelease{entry})
	dyn = executorTestDynamic(executorNamespaceObject(true), executorEnrollmentObject(raw[0]))
	useExecutorDynamic(t, dyn)
	if err := AllowExecutorRelease(context.Background(), "", false, nil); err == nil || !strings.Contains(err.Error(), "different digests") {
		t.Fatalf("changed digest: err = %v", err)
	}
}

// A cluster whose ExecutorEnrollment definition predates approvals prunes the field and accepts
// the update. The command must not report an approval the cluster did not store.
func TestAllowExecutorReleaseRefusesAPrunedWrite(t *testing.T) {
	stampRelease(t, testReleaseManifest("v1.16.0", 'a'))
	dyn := executorTestDynamic(executorNamespaceObject(true), executorEnrollmentObject())
	dyn.PrependReactor("update", "executorenrollments", func(a k8stesting.Action) (bool, runtime.Object, error) {
		obj := a.(k8stesting.UpdateAction).GetObject().(*unstructured.Unstructured).DeepCopy()
		unstructured.RemoveNestedField(obj.Object, "spec", "approvedReleases")
		return true, obj, nil
	})
	useExecutorDynamic(t, dyn)
	var out bytes.Buffer
	err := AllowExecutorRelease(context.Background(), "", false, &out)
	if err == nil || !strings.Contains(err.Error(), "did not store the approval") || strings.Contains(out.String(), "Approved release") {
		t.Fatalf("pruned write: err = %v, out %q", err, out.String())
	}
}
