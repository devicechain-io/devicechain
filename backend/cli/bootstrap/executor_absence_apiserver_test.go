// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package bootstrap

import (
	"path/filepath"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
)

// The fakes decide which 404s name an object. Only an API server can say what
// a missing definition really looks like, so the success path of a cluster
// with no executor ledger is proven here at every stage a real cluster passes
// through: no DeviceChain definitions, an earlier release's Instance definition
// only, then every definition with an empty ledger.
func TestExecutorAbsenceOnAnAPIServer(t *testing.T) {
	crds := filepath.Join("..", "..", "k8s", "config", "crd", "bases")
	env := &envtest.Environment{}
	cfg, err := env.Start()
	if err != nil {
		t.Fatalf("starting the executor test API server: %v; install envtest with: %s", err, envtestVersionHint)
	}
	t.Cleanup(func() { _ = env.Stop() })
	dyn, err := dynamic.NewForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	passes := func(stage string) {
		t.Helper()
		if err := RefuseForPendingOperation(t.Context(), dyn, "", "an install"); err != nil {
			t.Fatalf("%s: an empty cluster refused install: %v", stage, err)
		}
		enrollment, err := readExecutorEnrollment(t.Context(), dyn)
		if err != nil || enrollment != nil {
			t.Fatalf("%s: enrollment = %v, %v; want none", stage, enrollment, err)
		}
	}
	install := func(files ...string) {
		t.Helper()
		paths := make([]string, len(files))
		for i, f := range files {
			paths[i] = filepath.Join(crds, f)
		}
		if _, err := envtest.InstallCRDs(cfg, envtest.CRDInstallOptions{Paths: paths, ErrorIfPathMissing: true}); err != nil {
			t.Fatal(err)
		}
	}

	passes("no definitions")
	install("core.devicechain.io_instances.yaml")
	passes("instance definition only")
	install("core.devicechain.io_instanceoperations.yaml", "core.devicechain.io_executorenrollments.yaml")
	passes("empty ledger")

	// The negative control: the same reads must see a live request.
	op := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "core.devicechain.io/v1beta1", "kind": "InstanceOperation",
		"metadata": map[string]any{"name": "live-request"},
		"spec":     map[string]any{"instance": "prod", "instanceUID": "instance-uid", "action": "Upgrade", "protocolVersion": int64(2), "enrollmentUID": "enrollment"},
	}}
	if _, err := dyn.Resource(operationGVR).Create(t.Context(), op, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := RefuseForPendingOperation(t.Context(), dyn, "", "an install"); err == nil || !strings.Contains(err.Error(), "live-request") {
		t.Fatalf("a pending request did not stop install: %v", err)
	}
}
