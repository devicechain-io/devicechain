// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"strings"
	"testing"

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

func v1StorageCRD(storedVersions ...string) *apiextensionsv1.CustomResourceDefinition {
	crd := betaStorageCRD()
	crd.Spec.Versions[0].Storage, crd.Spec.Versions[1].Storage = true, false
	crd.Status.StoredVersions = storedVersions
	return crd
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
	if err := preflightInstanceStorage(t.Context(), dyn, typed, testClaimNS, false, true); err != nil {
		t.Fatal(err)
	}
	if actions := dyn.Actions(); len(actions) != 1 || !actions[0].Matches("get", "customresourcedefinitions") {
		t.Fatalf("expected only a CRD read, got %v", actions)
	}
	// Install and upgrade write no checkpoint and no CRD status, so the preflight asks
	// for no permission to: it reads the receipt and nothing else. The rewrite's own
	// permissions belong to the command that rewrites.
	if actions := typed.Actions(); len(actions) != 1 || !actions[0].Matches("get", "configmaps") {
		t.Fatalf("expected only the receipt read, got %v", actions)
	}
}

func TestInstanceStoragePreflightReflipsARevertedBetaMarkerBehindTheReceipt(t *testing.T) {
	crd := betaStorageCRD()
	crd.Status.StoredVersions = []string{"v1beta1", "v1"}
	typed := kubefake.NewClientset()
	err := preflightInstanceStorage(t.Context(), storagePreflightDynamic(t, crd), typed, testClaimNS, false, true)
	if err == nil || !strings.Contains(err.Error(), "control-plane snapshot") {
		t.Fatalf("a reverted beta marker flipped again without a receipt: %v", err)
	}
	typed = kubefake.NewClientset(storageSnapshotReceipt())
	if err := preflightInstanceStorage(t.Context(), storagePreflightDynamic(t, crd), typed, testClaimNS, false, true); err != nil {
		t.Fatalf("a reverted beta marker with v1 history could not be flipped again behind its receipt: %v", err)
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
		{"two storage versions", func(c *apiextensionsv1.CustomResourceDefinition) {
			c.Spec.Versions[0].Storage = true
		}, "exactly one storage version"},
		{"v1 missing from storage history after flip", func(c *apiextensionsv1.CustomResourceDefinition) {
			*c = *v1StorageCRD("v1beta1")
		}, "must report v1"},
		{"beta storage without beta history", func(c *apiextensionsv1.CustomResourceDefinition) {
			c.Status.StoredVersions = []string{"v1"}
		}, "must report v1beta1"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			crd := betaStorageCRD()
			tt.edit(crd)
			typed := kubefake.NewClientset(storageSnapshotReceipt())
			err := preflightInstanceStorage(t.Context(), storagePreflightDynamic(t, crd), typed, testClaimNS, false, true)
			if err == nil || !strings.Contains(err.Error(), tt.want) || len(typed.Actions()) != 0 {
				t.Fatalf("preflight=%v, actions=%v; want CRD refusal containing %q", err, typed.Actions(), tt.want)
			}
		})
	}
}

func TestInstanceStoragePreflightDistinguishesMissingCRDFromFreshInstall(t *testing.T) {
	dyn := storagePreflightDynamic(t, nil)
	typed := kubefake.NewClientset()
	if err := preflightInstanceStorage(t.Context(), dyn, typed, testClaimNS, false, true); !apierrors.IsNotFound(err) {
		t.Fatalf("missing CRD on installed cluster: %v", err)
	}
	if err := preflightInstanceStorage(t.Context(), dyn, typed, testClaimNS, true, true); err != nil {
		t.Fatalf("fresh cluster should install its first CRD: %v", err)
	}
	forbidden := apierrors.NewForbidden(schema.GroupResource{Resource: "customresourcedefinitions"}, instanceCRDName, errors.New("denied"))
	dyn.PrependReactor("get", "customresourcedefinitions", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, forbidden
	})
	if err := preflightInstanceStorage(t.Context(), dyn, typed, testClaimNS, true, true); !apierrors.IsForbidden(err) {
		t.Fatalf("an unreadable CRD was treated as a fresh cluster: %v", err)
	}
}

func TestInstallRefusesMissingSnapshotBeforeStorageFlip(t *testing.T) {
	for _, key := range []string{"receipt", "crdUID", "snapshotRef", "restoreVerified", "unreadable"} {
		t.Run(key, func(t *testing.T) {
			typed := kubefake.NewClientset()
			if key != "receipt" {
				cm := storageSnapshotReceipt()
				delete(cm.Data, key)
				typed = kubefake.NewClientset(cm)
			}
			if key == "unreadable" {
				typed.PrependReactor("get", "configmaps", func(action k8stesting.Action) (bool, runtime.Object, error) {
					if action.(k8stesting.GetAction).GetName() != instanceSnapshotReceipt {
						return false, nil, nil
					}
					return true, nil, errors.New("receipt read denied")
				})
			}
			dyn := storagePreflightDynamic(t, betaStorageCRD())
			orig := installClients
			t.Cleanup(func() { installClients = orig })
			installClients = func(string) (dynamic.Interface, kubernetes.Interface, error) { return dyn, typed, nil }
			st := &State{OperatorNamespace: testClaimNS}
			gotDyn, gotTyped, err := connectAndRefuse(t.Context(), st, installSettingsFor(st), stateHere())
			if gotDyn != nil || gotTyped != nil || err == nil {
				t.Fatalf("install reached its write boundary with snapshot evidence %s missing: %v", key, err)
			}
			for _, want := range []string{"control-plane snapshot", testClaimNS + "/" + instanceSnapshotReceipt, "snapshotRef", "crdUID", "restoreVerified=true"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("receipt refusal %q lacks remedy detail %q", err, want)
				}
			}
			for _, action := range actionsOf(typed, dyn) {
				if verb := action.GetVerb(); verb != "get" && verb != "list" {
					t.Errorf("install wrote to the cluster before refusing: %v", action)
				}
			}
		})
	}
}

func TestInstanceStoragePreflightWithoutAFlipNeedsNoReceipt(t *testing.T) {
	for _, tt := range []struct {
		name       string
		crd        *apiextensionsv1.CustomResourceDefinition
		appliesCRD bool
	}{
		{"upgrade checks without applying the CRD", betaStorageCRD(), false},
		{"reinstall with beta history", v1StorageCRD("v1beta1", "v1"), true},
		{"reinstall with v1 history", v1StorageCRD("v1"), true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			typed := kubefake.NewClientset()
			dyn := storagePreflightDynamic(t, tt.crd)
			err := preflightInstanceStorage(t.Context(), dyn, typed, testClaimNS, false, tt.appliesCRD)
			if err != nil {
				t.Fatal(err)
			}
			for _, action := range typed.Actions() {
				if action.Matches("get", "configmaps") {
					t.Errorf("preflight looked up a receipt without a storage flip: %v", action)
				}
			}
			if actions := dyn.Actions(); len(actions) != 1 || !actions[0].Matches("get", "customresourcedefinitions") {
				t.Fatalf("expected only a CRD read, got %v", actions)
			}
			for _, action := range typed.Actions() {
				if !action.Matches("get", "configmaps") {
					t.Errorf("preflight made an unexpected cluster request: %s %s", action.GetVerb(), action.GetResource())
				}
			}
			if _, err := typed.CoreV1().ConfigMaps(testClaimNS).Get(t.Context(), instanceStorageCheckpoint, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
				t.Errorf("expected no checkpoint ConfigMap after preflight, got %v", err)
			}
		})
	}
}

func TestInstallPreflightRefusalHandsBackNoWriteClients(t *testing.T) {
	dyn := storagePreflightDynamic(t, betaStorageCRD())
	typed := kubefake.NewClientset() // no snapshot receipt
	orig := installClients
	t.Cleanup(func() { installClients = orig })
	installClients = func(string) (dynamic.Interface, kubernetes.Interface, error) { return dyn, typed, nil }
	st := &State{OperatorNamespace: testClaimNS}
	gotDyn, gotTyped, err := connectAndRefuse(t.Context(), st, installSettingsFor(st), stateHere())
	// An install that would flip storage without its snapshot receipt is refused, and
	// gets no write clients back.
	if err == nil || !strings.Contains(err.Error(), "control-plane snapshot") || gotDyn != nil || gotTyped != nil {
		t.Fatalf("install preflight returned write clients or omitted the receipt refusal: %v", err)
	}
}

// connectAndRefuse remembers the CRD it judged, and the recheck before the apply refuses one
// deleted or replaced since, even on a first install, where a missing CRD would otherwise
// read as one the install is about to create.
func TestInstallRecheckRefusesADeletedOrReplacedCRD(t *testing.T) {
	for _, change := range []string{"none", "deleted", "replaced"} {
		t.Run(change, func(t *testing.T) {
			dyn := storagePreflightDynamic(t, betaStorageCRD())
			typed := kubefake.NewClientset(storageSnapshotReceipt())
			orig := installClients
			t.Cleanup(func() { installClients = orig })
			installClients = func(string) (dynamic.Interface, kubernetes.Interface, error) { return dyn, typed, nil }
			st := &State{OperatorNamespace: testClaimNS}
			if _, _, err := connectAndRefuse(t.Context(), st, installSettingsFor(st), stateHere()); err != nil {
				t.Fatal(err)
			}
			crds := dyn.Resource(apiextensionsv1.SchemeGroupVersion.WithResource("customresourcedefinitions"))
			switch change {
			case "deleted":
				if err := crds.Delete(t.Context(), instanceCRDName, metav1.DeleteOptions{}); err != nil {
					t.Fatal(err)
				}
			case "replaced":
				if err := crds.Delete(t.Context(), instanceCRDName, metav1.DeleteOptions{}); err != nil {
					t.Fatal(err)
				}
				replacement := betaStorageCRD()
				replacement.UID = "replacement-crd"
				obj, err := runtime.DefaultUnstructuredConverter.ToUnstructured(replacement)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := crds.Create(t.Context(), &unstructured.Unstructured{Object: obj}, metav1.CreateOptions{}); err != nil {
					t.Fatal(err)
				}
				// A receipt for the replacement does not make it the CRD the install judged.
				receipt := storageSnapshotReceipt()
				receipt.Data["crdUID"] = "replacement-crd"
				if _, err := typed.CoreV1().ConfigMaps(testClaimNS).Update(t.Context(), receipt, metav1.UpdateOptions{}); err != nil {
					t.Fatal(err)
				}
			}
			judged, err := recheckInstanceStorage(t.Context(), dyn, typed, st)
			if change == "none" {
				if err != nil {
					t.Fatalf("recheck of the unchanged CRD = %v", err)
				}
				// The operator apply is pinned to exactly the CRD this recheck judged.
				if pin := st.instanceStorageCRDPin; pin == nil || pin.uid != "live-crd" || pin.resourceVersion != judged.ResourceVersion {
					t.Fatalf("recheck pinned %+v, want the judged CRD live-crd at %q", pin, judged.ResourceVersion)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "deleted or replaced") || !strings.Contains(err.Error(), "live-crd") {
				t.Fatalf("recheck after the CRD was %s = %v, want a refusal naming the UID first read", change, err)
			}
		})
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

// A CRD that appeared after the first check found none was judged by nothing since, however
// good its receipt: the recheck refuses it rather than pinning the apply to it.
func TestInstallRecheckRefusesACRDThatAppeared(t *testing.T) {
	dyn := storagePreflightDynamic(t, nil)
	typed := kubefake.NewClientset(storageSnapshotReceipt())
	orig := installClients
	t.Cleanup(func() { installClients = orig })
	installClients = func(string) (dynamic.Interface, kubernetes.Interface, error) { return dyn, typed, nil }
	st := &State{OperatorNamespace: testClaimNS}
	if _, _, err := connectAndRefuse(t.Context(), st, installSettingsFor(st), stateHere()); err != nil {
		t.Fatal(err)
	}
	obj, err := runtime.DefaultUnstructuredConverter.ToUnstructured(betaStorageCRD())
	if err != nil {
		t.Fatal(err)
	}
	crds := dyn.Resource(apiextensionsv1.SchemeGroupVersion.WithResource("customresourcedefinitions"))
	if _, err := crds.Create(t.Context(), &unstructured.Unstructured{Object: obj}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	_, err = recheckInstanceStorage(t.Context(), dyn, typed, st)
	if err == nil || !strings.Contains(err.Error(), "created by something else") {
		t.Fatalf("recheck of a CRD that appeared after the first check = %v", err)
	}
	if st.instanceStorageCRDPin != nil {
		t.Fatalf("the apply was pinned to a CRD nothing judged: %+v", st.instanceStorageCRDPin)
	}
}
