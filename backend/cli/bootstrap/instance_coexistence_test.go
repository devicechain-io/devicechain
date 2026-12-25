// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package bootstrap

import (
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	dcv1 "github.com/devicechain-io/dc-k8s/api/v1"
	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
)

type declarationRoundTripFunc func(*http.Request) (*http.Response, error)

func (f declarationRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestV1DeclarationWriterCoexistsWithBetaStatus(t *testing.T) {
	env := &envtest.Environment{
		UseExistingCluster: new(false),
		CRDDirectoryPaths: []string{
			filepath.Join("..", "..", "k8s", "testdata", "v1.15", "core.devicechain.io_instances.yaml"),
		},
		ErrorIfCRDPathMissing: true,
	}
	cfg, err := env.Start()
	if err != nil {
		t.Fatalf("starting the v1.15 Instance API server: %v (KUBEBUILDER_ASSETS=%q). Install it with: %s",
			err, os.Getenv("KUBEBUILDER_ASSETS"), envtestVersionHint)
	}
	t.Cleanup(func() {
		if err := env.Stop(); err != nil {
			t.Error(err)
		}
	})
	dyn, err := dynamic.NewForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}

	const name = "overlap"
	ctx := t.Context()
	initial := desiredSpec()
	initial.ImageVersion = "v1.15.0"
	recovery := &dcv1beta1.RecoverySpec{
		BackupPolicyRef: &dcv1beta1.RecoveryPolicyReference{Name: "daily", Version: "v2"},
		EscrowPolicyRef: &dcv1beta1.RecoveryPolicyReference{Name: "offline", Version: "v1"},
	}
	seed := declaredInstance(t, name, func(inst *dcv1beta1.Instance) {
		inst.Spec = initial
		inst.Spec.Recovery = recovery
		inst.Finalizers = append(inst.Finalizers, "test.devicechain.io/retain")
	})
	seed, err = dyn.Resource(instanceGVR).Create(ctx, seed, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if seed.GetUID() == "" {
		t.Fatal("v1 create returned an empty UID")
	}

	betaResource := dyn.Resource(dcv1beta1.GroupVersion.WithResource("instances"))
	// The path is spelled from the v1 group version, not from instanceGVR, so a dcctl that
	// wrote through another version would never reach the interceptor and fail the test.
	declarationPath := "/apis/" + dcv1.GroupVersion.String() + "/instances/" + name
	const statusPatch = `{"status":{"observedGeneration":1,"version":{"requested":"v1.15.0","running":"v1.15.0"}}}`
	var updateCodes []int
	injected := false
	writerCfg := rest.CopyConfig(cfg)
	writerCfg.Wrap(func(next http.RoundTripper) http.RoundTripper {
		return declarationRoundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.Method != http.MethodPut || req.URL.Path != declarationPath {
				return next.RoundTrip(req)
			}
			if len(updateCodes) == 0 {
				injected = true
				if _, err := betaResource.Patch(req.Context(), name, types.MergePatchType, []byte(statusPatch),
					metav1.PatchOptions{}, "status"); err != nil {
					t.Fatalf("writing concurrent v1beta1 status: %v", err)
				}
			}
			res, err := next.RoundTrip(req)
			if res != nil {
				updateCodes = append(updateCodes, res.StatusCode)
			}
			return res, err
		})
	})
	writer, err := dynamic.NewForConfig(writerCfg)
	if err != nil {
		t.Fatal(err)
	}
	desired := initial
	desired.ImageVersion = "v1.16.0"
	write := func() error {
		return writeInstanceDecl(ctx, writer, name, desired, "v1.15.0", dcv1beta1.PhaseUpgrading, markCarried)
	}
	if err := write(); err == nil || !strings.Contains(err.Error(), "changed while this run was writing it") {
		t.Fatalf("v1 declaration writer should refuse the concurrent v1beta1 status write, got %v", err)
	}
	if err := write(); err != nil {
		t.Fatalf("rerunning the v1 declaration write: %v", err)
	}
	if !injected {
		t.Fatal("the interceptor never saw a v1 declaration PUT, so no concurrent v1beta1 status write happened")
	}
	if !slices.Equal(updateCodes, []int{http.StatusConflict, http.StatusOK}) {
		t.Fatalf("v1 declaration PUT responses = %v, want [409 200]", updateCodes)
	}

	got, err := readInstanceCR(ctx, dyn, name)
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || got.UID != seed.GetUID() || !slices.Equal(got.Finalizers, seed.GetFinalizers()) {
		t.Fatalf("v1 declaration write lost the original UID or finalizer: %+v", got)
	}
	desired.Recovery = recovery
	if !reflect.DeepEqual(got.Spec, desired) {
		t.Fatalf("v1 declaration spec = %+v, want %+v", got.Spec, desired)
	}
	if got.Status.ObservedGeneration != 1 || got.Status.Version == nil || got.Status.Version.Running != initial.ImageVersion {
		t.Fatalf("v1 declaration write lost the v1beta1 status: %+v", got.Status)
	}
	beta, err := betaResource.Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if beta.GetAPIVersion() != dcv1beta1.GroupVersion.String() || beta.GetUID() != got.UID ||
		beta.GetResourceVersion() != got.ResourceVersion {
		t.Fatalf("v1beta1 did not read the same updated declaration: %v", beta.Object)
	}
}
