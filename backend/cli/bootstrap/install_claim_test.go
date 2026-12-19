// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/devicechain-io/dcctl/operator"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/yaml"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	kubefake "k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/kubernetes/scheme"
	k8stesting "k8s.io/client-go/testing"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

func TestInstallExecutorInterlocks(t *testing.T) {
	for _, tc := range []struct {
		name string
		at   int
	}{
		{"cluster install before claim", 1},
		{"instance request under claim", 2},
		{"instance request after preparation", 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			typed := kubefake.NewClientset()
			dyn := executorTestDynamic()
			provider, applied := installClaimFixture(t, dyn, typed, &atomic.Bool{})
			reads := 0
			dyn.PrependReactor("list", "instanceoperations", func(k8stesting.Action) (bool, runtime.Object, error) {
				reads++
				if reads != tc.at {
					return false, nil, nil
				}
				op := executorTestOperation("live-request", "prod", "Pending")
				if tc.at == 1 {
					require.Empty(t, typed.Actions())
					unstructured.RemoveNestedField(op.Object, "spec", "instance")
					require.NoError(t, unstructured.SetNestedField(op.Object, "Install", "spec", "action"))
				}
				return true, &unstructured.UnstructuredList{Items: []unstructured.Unstructured{op}}, nil
			})
			require.ErrorContains(t, Install(t.Context(), provider, installClaimOptions(true)), "live-request")
			require.False(t, *applied)
			require.Empty(t, writesOn(actionsOf(typed, dyn)))
		})
	}
}

func TestInstallRefusesTargetCustody(t *testing.T) {
	ns, err := operator.Namespace()
	require.NoError(t, err)
	dyn := executorTestDynamic(&unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "ConfigMap",
		"metadata": map[string]any{"name": custodyRecord, "namespace": ns},
		"data":     map[string]any{"version": "1", "instance.prod": "target"},
	}})
	typed := kubefake.NewClientset()
	provider, applied := installClaimFixture(t, dyn, typed, &atomic.Bool{})
	require.ErrorContains(t, Install(t.Context(), provider, installClaimOptions(true)), "hand back")
	require.False(t, *applied)
	require.Empty(t, writesOn(actionsOf(typed, dyn)))
}

func TestInstallStopsBeforeOperatorApplyWhenApplyingRecordLosesLease(t *testing.T) {
	typed := kubefake.NewClientset()
	dyn := storagePreflightDynamic(t, nil)
	var revoked atomic.Bool
	provider, applyCalled := installClaimFixture(t, dyn, typed, &revoked)
	typed.PrependReactor("create", "configmaps", func(action k8stesting.Action) (bool, runtime.Object, error) {
		cm := action.(k8stesting.CreateAction).GetObject().(*corev1.ConfigMap)
		if cm.Name != installRecordName || cm.Namespace != infraNamespace {
			return false, nil, nil
		}
		var rec InstallRecord
		if err := json.Unmarshal([]byte(cm.Data[installRecordKey]), &rec); err != nil || rec.Phase != installPhaseApplying {
			t.Fatalf("expected an applying record, got %+v (%v)", rec, err)
		}
		if err := typed.Tracker().Create(corev1.SchemeGroupVersion.WithResource("configmaps"), cm, cm.Namespace); err != nil {
			return true, nil, err
		}
		revoked.Store(true)
		return true, cm, nil
	})

	err := Install(t.Context(), provider, installClaimOptions(true))
	if !revoked.Load() || !errors.Is(err, ErrClaimLost) || *applyCalled {
		t.Fatalf("install after writing applying: lease revoked=%t, operator apply called=%t, error=%v", revoked.Load(), *applyCalled, err)
	}
}

func TestInstallStopsBeforeApplyingWhenBetaStorageAppearsWithoutAReceipt(t *testing.T) {
	typed := kubefake.NewClientset()
	dyn := storagePreflightDynamic(t, nil)
	provider, applyCalled := installClaimFixture(t, dyn, typed, &atomic.Bool{})
	reads := 0
	dyn.PrependReactor("get", "customresourcedefinitions", func(k8stesting.Action) (bool, runtime.Object, error) {
		reads++
		if reads == 2 {
			// The initial preflight saw no CRD. Another writer has now installed the beta-storage CRD.
			beta := betaStorageCRD()
			obj, err := runtime.DefaultUnstructuredConverter.ToUnstructured(beta)
			if err != nil {
				return true, nil, err
			}
			if err := dyn.Tracker().Create(instanceCRDResource, &unstructured.Unstructured{Object: obj}, ""); err != nil {
				return true, nil, err
			}
		}
		return false, nil, nil
	})

	err := Install(t.Context(), provider, installClaimOptions(true))
	require.GreaterOrEqual(t, reads, 2)
	require.ErrorContains(t, err, "cannot read the control-plane snapshot receipt")
	require.False(t, *applyCalled, "the operator and CRD apply ran")
	for _, a := range typed.Actions() {
		if a.Matches("create", "configmaps") {
			cm := a.(k8stesting.CreateAction).GetObject().(*corev1.ConfigMap)
			require.NotEqual(t, installRecordName, cm.Name, "install attempted to record an apply")
		}
	}
}

func TestInstallDoesNotWriteAlertRoutingAfterLeaseTakeover(t *testing.T) {
	typed := kubefake.NewClientset()
	dyn := storagePreflightDynamic(t, nil)
	var revoked atomic.Bool
	provider, applyCalled := installClaimFixture(t, dyn, typed, &revoked)
	opts := installClaimOptions(false)
	opts.NoCNPG = true
	typed.PrependReactor("create", "secrets", func(a k8stesting.Action) (bool, runtime.Object, error) {
		secret := a.(k8stesting.CreateAction).GetObject().(*corev1.Secret)
		if secret.Namespace == monitoringNamespace && secret.Name == grafanaSecretName {
			revoked.Store(true)
		}
		return false, nil, nil
	})

	err := Install(t.Context(), provider, opts)
	require.True(t, revoked.Load(), "install did not reach the last cluster credential write")
	require.ErrorIs(t, err, ErrClaimLost)
	require.False(t, *applyCalled)
	for _, a := range typed.Actions() {
		if a.Matches("create", "secrets") {
			secret := a.(k8stesting.CreateAction).GetObject().(*corev1.Secret)
			require.NotEqual(t, alertConfigSecretName, secret.Name, "install attempted a routing Secret write after takeover")
		}
	}
}

func TestInstallRendersOperatorFromReleaseIndex(t *testing.T) {
	const version = "v1.18.1"
	m := pinTestManifest(version, operator.ImageName)
	artifact := &m.Artifacts[1]
	artifact.Repository = "release/operator"
	stampPinTestManifest(t, m)
	want := DefaultImageRegistry + "/" + artifact.Repository + ":" + version + "@" + artifact.Digest

	typed := kubefake.NewClientset()
	provider, _ := installClaimFixture(t, storagePreflightDynamic(t, nil), typed, &atomic.Bool{})
	opts := installClaimOptions(true)
	opts.ImageRegistry, opts.ImageVersion = DefaultImageRegistry, version
	stop := errors.New("stop before writing rendered operator manifests")
	applyOperatorManifests = func(_ context.Context, _ dynamic.Interface, _ discovery.DiscoveryInterface, manifests []byte,
		_ func(context.Context, *unstructured.Unstructured) error,
	) error {
		decoder := yaml.NewYAMLOrJSONDecoder(bytes.NewReader(manifests), 4096)
		for {
			var deployment appsv1.Deployment
			err := decoder.Decode(&deployment)
			if errors.Is(err, io.EOF) {
				t.Fatal("operator render contained no Deployment")
			}
			require.NoError(t, err)
			if deployment.Kind == "Deployment" {
				require.NotEmpty(t, deployment.Spec.Template.Spec.Containers)
				require.Equal(t, want, deployment.Spec.Template.Spec.Containers[0].Image)
				return stop
			}
		}
	}
	require.ErrorIs(t, Install(t.Context(), provider, opts), stop)
}

func installClaimOptions(noMonitoring bool) InstallOptions {
	return InstallOptions{
		Options:      Options{ImageRegistry: "example.invalid/dc", ImageVersion: "v1.16.0"},
		NoMonitoring: noMonitoring,
	}
}

func installClaimFixture(t *testing.T, dyn dynamic.Interface, typed kubernetes.Interface, revoked *atomic.Bool) (*fakeProvider, *bool) {
	t.Helper()
	fakeHome(t)
	stubIdentifyCluster(t, "install-claim-test", nil)
	useExecutorDynamic(t, dyn)
	originalClients, originalApply, originalPrepare := installClients, applyOperatorManifests, prepareClusterPrereqs
	t.Cleanup(func() {
		installClients, applyOperatorManifests, prepareClusterPrereqs = originalClients, originalApply, originalPrepare
	})
	// These interlocks stop before invoking the cluster-root apply.
	prepareClusterPrereqs = func(context.Context, *State, []string) (*tofuExec, error) { return nil, nil }
	installClients = func(string) (dynamic.Interface, kubernetes.Interface, error) { return dyn, typed, nil }
	applyCalled := false
	applyOperatorManifests = func(context.Context, dynamic.Interface, discovery.DiscoveryInterface, []byte, func(context.Context, *unstructured.Unstructured) error) error {
		applyCalled = true
		return errors.New("test stopped operator apply")
	}

	// ClaimCluster and the store-owner read build clients from kubeconfig.
	// Serve only the fresh-cluster responses they need.
	var mu sync.Mutex
	var lease *coordinationv1.Lease
	const leaseAPI = "/apis/coordination.k8s.io/v1/namespaces/"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		var response any
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/namespaces":
			response = &corev1.Namespace{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Namespace"}}
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, leaseAPI) && strings.HasSuffix(r.URL.Path, "/leases"):
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			lease = &coordinationv1.Lease{}
			if _, _, err := scheme.Codecs.UniversalDeserializer().Decode(body, nil, lease); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			lease.TypeMeta = metav1.TypeMeta{APIVersion: "coordination.k8s.io/v1", Kind: "Lease"}
			response = lease
		case r.Method == http.MethodGet && lease != nil &&
			r.URL.Path == leaseAPI+lease.Namespace+"/leases/"+claimLeaseName:
			live := lease.DeepCopy()
			if revoked.Load() {
				successor := "successor"
				live.Spec.HolderIdentity = &successor
			}
			response = live
		default:
			w.WriteHeader(http.StatusNotFound)
			response = &metav1.Status{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Status"},
				Status: metav1.StatusFailure, Reason: metav1.StatusReasonNotFound, Code: http.StatusNotFound}
		}
		if err := json.NewEncoder(w).Encode(response); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(server.Close)
	const kubeContext = "kind-install-claim-test"
	config := clientcmdapi.Config{
		Clusters:       map[string]*clientcmdapi.Cluster{"test": {Server: server.URL}},
		Contexts:       map[string]*clientcmdapi.Context{kubeContext: {Cluster: "test"}},
		CurrentContext: kubeContext,
	}
	path := filepath.Join(t.TempDir(), "kubeconfig")
	if err := clientcmd.WriteToFile(config, path); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KUBECONFIG", path)

	return &fakeProvider{name: "local", ensureBind: ClusterBinding{KubeContext: kubeContext}}, &applyCalled
}
