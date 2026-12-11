// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"bytes"
	"context"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"

	authorizationv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes"
	kubefake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

func betaStorageCRD() *apiextensionsv1.CustomResourceDefinition {
	return &apiextensionsv1.CustomResourceDefinition{
		TypeMeta:   metav1.TypeMeta{APIVersion: "apiextensions.k8s.io/v1", Kind: "CustomResourceDefinition"},
		ObjectMeta: metav1.ObjectMeta{Name: instanceCRDName, UID: "live-crd"},
		Spec: apiextensionsv1.CustomResourceDefinitionSpec{
			Versions: []apiextensionsv1.CustomResourceDefinitionVersion{
				{Name: "v1", Served: true},
				{Name: "v1beta1", Served: true, Storage: true},
			},
		},
		Status: apiextensionsv1.CustomResourceDefinitionStatus{
			Conditions: []apiextensionsv1.CustomResourceDefinitionCondition{
				{Type: apiextensionsv1.Established, Status: apiextensionsv1.ConditionTrue},
			},
			StoredVersions: []string{"v1beta1"},
		},
	}
}

func storagePreflightDynamic(t *testing.T, crd *apiextensionsv1.CustomResourceDefinition) *dynamicfake.FakeDynamicClient {
	t.Helper()
	if crd == nil {
		return dynamicfake.NewSimpleDynamicClient(runtime.NewScheme())
	}
	obj, err := runtime.DefaultUnstructuredConverter.ToUnstructured(crd)
	if err != nil {
		t.Fatal(err)
	}
	return dynamicfake.NewSimpleDynamicClient(runtime.NewScheme(), &unstructured.Unstructured{Object: obj})
}

func storageSnapshotReceipt() *corev1.ConfigMap {
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: instanceSnapshotReceipt, Namespace: testClaimNS},
		Data:       map[string]string{"snapshotRef": "backup-123", "crdUID": "live-crd", "restoreVerified": "true"},
	}
}

func TestInstanceStoragePreflightOnlyReads(t *testing.T) {
	dyn := storagePreflightDynamic(t, betaStorageCRD())
	typed := kubefake.NewClientset(storageSnapshotReceipt())
	allowExecutorReviews(typed, func(*authorizationv1.SelfSubjectAccessReview) bool { return true })
	if err := preflightInstanceStorage(t.Context(), dyn, typed, testClaimNS, false); err != nil {
		t.Fatal(err)
	}
	if actions := dyn.Actions(); len(actions) != 1 || !actions[0].Matches("get", "customresourcedefinitions") {
		t.Fatalf("expected only a CRD read, got %v", actions)
	}
	var reviews []authorizationv1.ResourceAttributes
	for _, action := range typed.Actions() {
		switch {
		case action.Matches("get", "configmaps"):
		case action.Matches("create", "selfsubjectaccessreviews"):
			attrs := action.(k8stesting.CreateAction).GetObject().(*authorizationv1.SelfSubjectAccessReview).Spec.ResourceAttributes
			reviews = append(reviews, *attrs)
		default:
			t.Fatalf("unexpected cluster action: %v", action)
		}
	}
	want := []authorizationv1.ResourceAttributes{
		{Verb: "list", Group: "core.devicechain.io", Version: "v1", Resource: "instances"},
		{Verb: "get", Group: "core.devicechain.io", Version: "v1", Resource: "instances"},
		{Verb: "update", Group: "core.devicechain.io", Version: "v1", Resource: "instances"},
		{Verb: "get", Version: "v1", Resource: "configmaps", Namespace: testClaimNS, Name: instanceStorageCheckpoint},
		{Verb: "create", Version: "v1", Resource: "configmaps", Namespace: testClaimNS},
		{Verb: "update", Version: "v1", Resource: "configmaps", Namespace: testClaimNS, Name: instanceStorageCheckpoint},
		{Verb: "patch", Group: "apiextensions.k8s.io", Version: "v1", Resource: "customresourcedefinitions", Subresource: "status", Name: instanceCRDName},
	}
	if !reflect.DeepEqual(reviews, want) {
		t.Fatalf("access reviews = %+v, want %+v", reviews, want)
	}
}

func TestInstanceStoragePreflightRejectsLiveCRDProblems(t *testing.T) {
	for _, tt := range []struct {
		name string
		edit func(*apiextensionsv1.CustomResourceDefinition)
		want string
	}{
		{"unestablished", func(c *apiextensionsv1.CustomResourceDefinition) { c.Status.Conditions = nil }, "must be established"},
		{"terminating", func(c *apiextensionsv1.CustomResourceDefinition) { c.DeletionTimestamp = new(metav1.Now()) }, "outside deletion"},
		{"beta endpoint missing", func(c *apiextensionsv1.CustomResourceDefinition) { c.Spec.Versions[1].Served = false }, "serve both"},
		{"v1 endpoint missing", func(c *apiextensionsv1.CustomResourceDefinition) { c.Spec.Versions[0].Served = false }, "serve both"},
		{"webhook conversion", func(c *apiextensionsv1.CustomResourceDefinition) {
			c.Spec.Conversion = &apiextensionsv1.CustomResourceConversion{Strategy: apiextensionsv1.WebhookConverter}
		}, "None conversion"},
		{"storage already flipped", func(c *apiextensionsv1.CustomResourceDefinition) {
			c.Spec.Versions[0].Storage, c.Spec.Versions[1].Storage = true, false
		}, "only storage version"},
		{"stored versions changed", func(c *apiextensionsv1.CustomResourceDefinition) {
			c.Status.StoredVersions = append(c.Status.StoredVersions, "v1")
		}, "sole stored version"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			crd := betaStorageCRD()
			tt.edit(crd)
			typed := kubefake.NewClientset(storageSnapshotReceipt())
			err := preflightInstanceStorage(t.Context(), storagePreflightDynamic(t, crd), typed, testClaimNS, false)
			if err == nil || !strings.Contains(err.Error(), tt.want) || len(typed.Actions()) != 0 {
				t.Fatalf("preflight=%v, actions=%v; want CRD refusal containing %q", err, typed.Actions(), tt.want)
			}
		})
	}
}

func TestInstanceStoragePreflightDistinguishesMissingCRDFromFreshInstall(t *testing.T) {
	dyn := storagePreflightDynamic(t, nil)
	typed := kubefake.NewClientset()
	if err := preflightInstanceStorage(t.Context(), dyn, typed, testClaimNS, false); !apierrors.IsNotFound(err) {
		t.Fatalf("missing CRD on installed cluster: %v", err)
	}
	if err := preflightInstanceStorage(t.Context(), dyn, typed, testClaimNS, true); err != nil {
		t.Fatalf("fresh cluster should install its first CRD: %v", err)
	}
	forbidden := apierrors.NewForbidden(schema.GroupResource{Resource: "customresourcedefinitions"}, instanceCRDName, errors.New("denied"))
	dyn.PrependReactor("get", "customresourcedefinitions", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, forbidden
	})
	if err := preflightInstanceStorage(t.Context(), dyn, typed, testClaimNS, true); !apierrors.IsForbidden(err) {
		t.Fatalf("an unreadable CRD was treated as a fresh cluster: %v", err)
	}
}

func TestInstanceSnapshotReceiptRejectsMissingEvidence(t *testing.T) {
	crd, err := readInstanceStorageCRD(t.Context(), storagePreflightDynamic(t, betaStorageCRD()), false)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"receipt", "crdUID", "snapshotRef", "restoreVerified"} {
		t.Run(key, func(t *testing.T) {
			typed := kubefake.NewClientset()
			if key != "receipt" {
				cm := storageSnapshotReceipt()
				delete(cm.Data, key)
				typed = kubefake.NewClientset(cm)
			}
			allowExecutorReviews(typed, func(*authorizationv1.SelfSubjectAccessReview) bool { return true })
			err := checkInstanceSnapshotReceipt(t.Context(), typed, testClaimNS, crd)
			if err == nil || !strings.Contains(err.Error(), "control-plane snapshot") ||
				!strings.Contains(err.Error(), instanceSnapshotReceipt) {
				t.Fatalf("receipt check=%v, want an actionable snapshot finding", err)
			}
			// This release moves no storage: a missing receipt is reported, and the
			// install or upgrade of an existing, healthy instance goes on.
			var stderr bytes.Buffer
			ctx := withRun(t.Context(), &installRun{con: console{out: io.Discard, err: &stderr}})
			dyn := storagePreflightDynamic(t, betaStorageCRD())
			typed.ClearActions()
			if err := preflightInstanceStorage(ctx, dyn, typed, testClaimNS, false); err != nil {
				t.Fatalf("preflight refused a healthy instance over its snapshot receipt: %v", err)
			}
			if !strings.Contains(stderr.String(), "Warning:") || !strings.Contains(stderr.String(), instanceSnapshotReceipt) {
				t.Fatalf("preflight did not report the missing receipt: %q", stderr.String())
			}
			if actions := dyn.Actions(); len(actions) != 1 || !actions[0].Matches("get", "customresourcedefinitions") {
				t.Fatalf("expected only a CRD read, got %v", actions)
			}
			for _, action := range typed.Actions() {
				if !action.Matches("get", "configmaps") && !action.Matches("create", "selfsubjectaccessreviews") {
					t.Errorf("preflight made an unexpected cluster request: %s %s", action.GetVerb(), action.GetResource())
				}
			}
			if _, err := typed.CoreV1().ConfigMaps(testClaimNS).Get(ctx, instanceStorageCheckpoint, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
				t.Errorf("expected no checkpoint ConfigMap after preflight, got %v", err)
			}
		})
	}
}

func TestInstanceStoragePreflightRejectsEachMissingPermission(t *testing.T) {
	for _, missing := range []struct {
		verb     string
		resource string
		target   string
	}{
		{"list", "instances", "instances.core.devicechain.io"},
		{"get", "instances", "instances.core.devicechain.io"},
		{"update", "instances", "instances.core.devicechain.io"},
		{"get", "configmaps", "the checkpoint ConfigMap"},
		{"create", "configmaps", "the checkpoint ConfigMap"},
		{"update", "configmaps", "the checkpoint ConfigMap"},
		{"patch", "customresourcedefinitions", "the CRD instances.core.devicechain.io/status"},
	} {
		t.Run(missing.verb+" "+missing.resource, func(t *testing.T) {
			typed := kubefake.NewClientset(storageSnapshotReceipt())
			allowExecutorReviews(typed, func(review *authorizationv1.SelfSubjectAccessReview) bool {
				attrs := review.Spec.ResourceAttributes
				return attrs.Verb != missing.verb || attrs.Resource != missing.resource
			})
			err := preflightInstanceStorage(t.Context(), storagePreflightDynamic(t, betaStorageCRD()), typed, testClaimNS, false)
			if err == nil || !strings.Contains(err.Error(), "to "+missing.verb+" "+missing.target) ||
				!strings.Contains(err.Error(), "RBAC") {
				t.Fatalf("preflight=%v, want refusal naming %s %s and RBAC", err, missing.verb, missing.target)
			}
		})
	}
}

func TestInstanceStoragePreflightRejectsFailedAccessReview(t *testing.T) {
	for _, tt := range []struct {
		name   string
		status authorizationv1.SubjectAccessReviewStatus
		err    error
	}{
		{name: "API error", err: errors.New("review unavailable")},
		{name: "evaluation error", status: authorizationv1.SubjectAccessReviewStatus{Allowed: true, EvaluationError: "authorizer unavailable"}},
		{name: "explicit denial", status: authorizationv1.SubjectAccessReviewStatus{Allowed: true, Denied: true}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			typed := kubefake.NewClientset(storageSnapshotReceipt())
			typed.PrependReactor("create", "selfsubjectaccessreviews", func(k8stesting.Action) (bool, runtime.Object, error) {
				return true, &authorizationv1.SelfSubjectAccessReview{Status: tt.status}, tt.err
			})
			err := preflightInstanceStorage(t.Context(), storagePreflightDynamic(t, betaStorageCRD()), typed, testClaimNS, false)
			if err == nil || !strings.Contains(err.Error(), "permission to list instances.core.devicechain.io") {
				t.Fatalf("preflight=%v, want refusal on unconfirmed list permission", err)
			}
		})
	}
}

func TestInstallPreflightRefusalHandsBackNoWriteClients(t *testing.T) {
	dyn := storagePreflightDynamic(t, betaStorageCRD())
	typed := kubefake.NewClientset(storageSnapshotReceipt())
	allowExecutorReviews(typed, func(review *authorizationv1.SelfSubjectAccessReview) bool {
		return review.Spec.ResourceAttributes.Resource != "instances"
	})
	orig := installClients
	t.Cleanup(func() { installClients = orig })
	installClients = func(string) (dynamic.Interface, kubernetes.Interface, error) { return dyn, typed, nil }
	st := &State{OperatorNamespace: testClaimNS}
	gotDyn, gotTyped, err := connectAndRefuse(t.Context(), st, installSettingsFor(st), stateHere())
	// An installer that cannot prove its Instance permissions is refused, and gets no
	// write clients back.
	if err == nil || !strings.Contains(err.Error(), "RBAC") || gotDyn != nil || gotTyped != nil {
		t.Fatalf("install preflight returned write clients or omitted the permission refusal: %v", err)
	}
}

func TestUpgradeClaimRefusesLossAndUnconfirmedLeaseBeforeFirstWrite(t *testing.T) {
	for _, fault := range []string{"lost", "unconfirmed"} {
		t.Run(fault, func(t *testing.T) {
			typed := kubefake.NewClientset()
			orig := claimClientsFor
			t.Cleanup(func() { claimClientsFor = orig })
			claimClientsFor = func(string) (string, kubernetes.Interface, error) { return testClaimNS, typed, nil }
			unavailable := errors.New("Lease read unavailable")
			claim, err := takeUpgradeClaim(t.Context(), testKubeContext, "prod", func(ctx context.Context) error {
				if fault == "lost" {
					return typed.CoordinationV1().Leases(testClaimNS).Delete(ctx, claimLeaseName, metav1.DeleteOptions{})
				}
				typed.PrependReactor("get", "leases", func(action k8stesting.Action) (bool, runtime.Object, error) {
					return true, nil, unavailable
				})
				return nil
			})
			want := ErrClaimLost
			if fault == "unconfirmed" {
				want = unavailable
			}
			if claim != nil {
				claim.Release(t.Context())
			}
			if claim != nil || !errors.Is(err, want) {
				t.Fatalf("upgrade reached its write boundary with claim=%v, err=%v; want %v", claim, err, want)
			}
		})
	}
}

func TestUpgradeStopsBeforeHelmAfterLeaseLoss(t *testing.T) {
	ctx := t.Context()
	typed := kubefake.NewClientset()
	claim, err := AcquireClaim(ctx, typed, testClaimNS, "prod", testKubeContext)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { claim.Release(context.Background()) })
	st := &State{Claim: claim}
	if err := stillHoldsTheCluster(ctx, st, "applying the instance infrastructure"); err != nil {
		t.Fatalf("the acquired claim cannot pass the pre-apply fence: %v", err)
	}

	leases := typed.CoordinationV1().Leases(testClaimNS)
	lease, err := leases.Get(ctx, claimLeaseName, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	lease.Spec.HolderIdentity = new("new-holder")
	if _, err := leases.Update(ctx, lease, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	err = stillHoldsTheCluster(ctx, st, "applying the instance release")
	if !errors.Is(err, ErrClaimLost) {
		t.Fatalf("the pre-Helm fence returned %v, want ErrClaimLost", err)
	}
	dyn := storagePreflightDynamic(t, betaStorageCRD())
	if err := finishUpgradePhase(ctx, dyn, "prod", st, claim, err); !errors.Is(err, ErrClaimLost) {
		t.Fatalf("upgrade finalization returned %v, want ErrClaimLost", err)
	}
	if len(dyn.Actions()) != 0 {
		t.Errorf("upgrade finalization touched the declaration after Lease loss: %v", dyn.Actions())
	}
}

func TestInstanceStorageFencesFinalizationOnUnconfirmedLease(t *testing.T) {
	for _, verb := range []string{"install", "upgrade"} {
		t.Run(verb, func(t *testing.T) {
			typed := kubefake.NewClientset()
			claim, err := AcquireClaim(t.Context(), typed, testClaimNS, "prod", testKubeContext)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { claim.Release(context.Background()) })
			unavailable := errors.New("Lease read unavailable")
			typed.PrependReactor("get", "leases", func(k8stesting.Action) (bool, runtime.Object, error) {
				return true, nil, unavailable
			})
			st := &State{Claim: claim, UnfinishedBootstrap: true}
			dyn := storagePreflightDynamic(t, betaStorageCRD())
			if verb == "install" {
				err = recordInstallAndWaitForStore(t.Context(), st, typed, dyn, InstallRecord{}, 0, 0)
			} else {
				err = finishUpgradePhase(t.Context(), dyn, "prod", st, claim, nil)
			}
			if !errors.Is(err, unavailable) || len(dyn.Actions()) != 0 {
				t.Fatalf("%s went past the unconfirmed Lease: error=%v, dynamic actions=%v", verb, err, dyn.Actions())
			}
			for _, action := range typed.Actions() {
				if action.GetResource().Resource == "configmaps" {
					t.Fatalf("%s touched the install record after Lease confirmation failed: %v", verb, action)
				}
			}
		})
	}
}
