// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package bootstrap

import (
	"context"
	"io"
	"path/filepath"
	"strings"
	"testing"

	dcapply "github.com/devicechain-io/dc-k8s/apply"
	operatorconfig "github.com/devicechain-io/dc-k8s/config"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/dynamic"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
)

// CI supplies envtest binaries. In addition to chart profile validation, submit
// the real executor overlay against the real release CRDs and API validation.
func TestExecutorOverlayIsAcceptedByAnAPIServer(t *testing.T) {
	t.Parallel()
	env := &envtest.Environment{
		CRDDirectoryPaths:     []string{filepath.Join("..", "..", "k8s", "config", "crd", "bases")},
		ErrorIfCRDPathMissing: true,
	}
	cfg, err := env.Start()
	if err != nil {
		t.Fatalf("starting the executor test API server: %v; install envtest with: %s", err, envtestVersionHint)
	}
	t.Cleanup(func() { _ = env.Stop() })
	dyn, err := dynamic.NewForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	disco, err := discovery.NewDiscoveryClientForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	mapper, err := dcapply.NewApplyOptions(dyn, disco).ToRESTMapper()
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := operatorconfig.RenderExecutor(executorTestImage(), executorEnrollmentInput("ops"))
	if err != nil {
		t.Fatal(err)
	}
	objects, err := dcapply.Decode(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := applyExecutorObjects(t.Context(), dyn, mapper, objects, io.Discard); err != nil {
		t.Fatal(err)
	}
	c, err := client.New(cfg, client.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if missing := everyObjectIsThere(t, c, string(manifest)); len(missing) != 0 {
		t.Fatalf("executor objects were not applied: %v", missing)
	}
}

// enrollOnAPIServer renders this release's executor overlay with image and enrollment input
// and applies it as dcctl executor enroll does, after the same compatibility check.
func enrollOnAPIServer(t *testing.T, dyn dynamic.Interface, mapper meta.RESTMapper, image string, input operatorconfig.EnrollmentInput) error {
	t.Helper()
	manifest, err := operatorconfig.RenderExecutor(image, input)
	if err != nil {
		t.Fatal(err)
	}
	objects, err := dcapply.Decode(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := requireCompatibleExecutorEnrollment(t.Context(), dyn, objects); err != nil {
		return err
	}
	return applyExecutorObjects(t.Context(), dyn, mapper, objects, io.Discard)
}

// Against a real API server: enroll, approve, enroll again with a new executor image. The
// approval survives the re-enroll (another field manager owns it, and the Strict write is
// accepted by the real definition), an earlier release's protocol is refused both by dcctl and,
// written directly, by the definition, and so is an approval on a protocol-1 enrollment.
//
// Not parallel: it stubs the package's client hook and release stamp.
func TestReEnrollKeepsApprovalsAndTheProtocolNeverGoesDownOnAnAPIServer(t *testing.T) {
	env := &envtest.Environment{
		CRDDirectoryPaths:     []string{filepath.Join("..", "..", "k8s", "config", "crd", "bases")},
		ErrorIfCRDPathMissing: true,
	}
	cfg, err := env.Start()
	if err != nil {
		t.Fatalf("starting the executor test API server: %v; install envtest with: %s", err, envtestVersionHint)
	}
	t.Cleanup(func() { _ = env.Stop() })
	dyn, err := dynamic.NewForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	disco, err := discovery.NewDiscoveryClientForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	mapper, err := dcapply.NewApplyOptions(dyn, disco).ToRESTMapper()
	if err != nil {
		t.Fatal(err)
	}
	// A cluster an earlier release enrolled at protocol 1 is re-enrolled in place at protocol 2...
	old := operatorconfig.EnrollmentInput{Owner: "ops", ProtocolVersion: 1}
	if err := enrollOnAPIServer(t, dyn, mapper, executorTestImage(), old); err != nil {
		t.Fatalf("enroll at protocol 1: %v", err)
	}
	if err := enrollOnAPIServer(t, dyn, mapper, executorTestImage(), executorEnrollmentInput("ops")); err != nil {
		t.Fatalf("re-enroll at protocol 2: %v", err)
	}
	// ...and from there the protocol alone cannot go down, before any approval exists.
	enrollment := getEnrollment(t, dyn)
	_ = unstructured.SetNestedField(enrollment.Object, int64(1), "spec", "protocolVersion")
	if _, err := dyn.Resource(enrollmentGVR).Update(context.Background(), enrollment, metav1.UpdateOptions{}); err == nil ||
		!strings.Contains(err.Error(), "protocolVersion cannot decrease") {
		t.Fatalf("protocol lowered with no approval: %v", err)
	}
	stampRelease(t, testReleaseManifest("v1.16.0", 'a'))
	useExecutorDynamic(t, dyn)
	if err := AllowExecutorRelease(t.Context(), "", false, io.Discard); err != nil {
		t.Fatalf("approval refused by the real definition: %v", err)
	}

	newImage := "ghcr.io/devicechain-io/operator@sha256:" + strings.Repeat("b", 64)
	if err := enrollOnAPIServer(t, dyn, mapper, newImage, executorEnrollmentInput("ops")); err != nil {
		t.Fatalf("re-enroll: %v", err)
	}
	enrollment = getEnrollment(t, dyn)
	if image, _, _ := unstructured.NestedString(enrollment.Object, "spec", "executorImage"); image != newImage {
		t.Fatalf("re-enroll did not move the image: %s", image)
	}
	if approved := approvedOn(t, dyn); len(approved) != 1 || approved[0].(map[string]interface{})["release"] != "v1.16.0" {
		t.Fatalf("re-enroll lost the approval: %v", approved)
	}

	// An earlier release's enroll, at protocol 1: dcctl refuses it before writing...
	if err := enrollOnAPIServer(t, dyn, mapper, executorTestImage(), old); err == nil || !strings.Contains(err.Error(), "executor protocol 2") {
		t.Fatalf("protocol downgrade by dcctl: %v", err)
	}
	// ...and the definition refuses the same write made directly.
	enrollment = getEnrollment(t, dyn)
	_ = unstructured.SetNestedField(enrollment.Object, int64(1), "spec", "protocolVersion")
	if _, err := dyn.Resource(enrollmentGVR).Update(context.Background(), enrollment, metav1.UpdateOptions{}); err == nil ||
		!strings.Contains(err.Error(), "protocolVersion") {
		t.Fatalf("protocol downgrade written directly: %v", err)
	}
	if approved := approvedOn(t, dyn); len(approved) != 1 {
		t.Fatalf("approval changed: %v", approved)
	}
}

func getEnrollment(t *testing.T, dyn dynamic.Interface) *unstructured.Unstructured {
	t.Helper()
	e, err := dyn.Resource(enrollmentGVR).Get(context.Background(), "cluster", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return e
}
