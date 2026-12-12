// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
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

	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	kubefake "k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/kubernetes/scheme"
	k8stesting "k8s.io/client-go/testing"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

func TestInstallStopsBeforeOperatorApplyWhenApplyingRecordLosesLease(t *testing.T) {
	fakeHome(t)
	stubIdentifyCluster(t, "install-claim-test", nil)
	typed := kubefake.NewClientset()
	dyn := storagePreflightDynamic(t, nil)
	originalClients, originalApply := installClients, applyOperatorManifests
	t.Cleanup(func() { installClients, applyOperatorManifests = originalClients, originalApply })
	installClients = func(string) (dynamic.Interface, kubernetes.Interface, error) { return dyn, typed, nil }
	applyCalled := false
	applyOperatorManifests = func(context.Context, dynamic.Interface, discovery.DiscoveryInterface, []byte, func(context.Context, *unstructured.Unstructured) error) error {
		applyCalled = true
		return errors.New("test stopped operator apply")
	}

	var revoked atomic.Bool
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
		case r.Method == http.MethodGet && lease != nil && !revoked.Load() &&
			r.URL.Path == leaseAPI+lease.Namespace+"/leases/"+claimLeaseName:
			response = lease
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

	provider := &fakeProvider{name: "local", ensureBind: ClusterBinding{KubeContext: kubeContext}}
	opts := InstallOptions{
		Options:      Options{ImageRegistry: "example.invalid/dc", ImageVersion: "v1.16.0"},
		NoMonitoring: true,
	}
	err := Install(t.Context(), provider, opts)
	if !revoked.Load() || !errors.Is(err, ErrClaimLost) || applyCalled {
		t.Fatalf("install after writing applying: lease revoked=%t, operator apply called=%t, error=%v", revoked.Load(), applyCalled, err)
	}
}
