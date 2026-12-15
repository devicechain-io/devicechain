// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package bootstrap

import (
	"bytes"
	"context"
	"io"
	"reflect"
	"strings"
	"testing"

	"helm.sh/helm/v3/pkg/action"
	appsv1 "k8s.io/api/apps/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// fleetHelmInto is helmInto with the release storage in the fleet manager's namespace, as
// fleetHelmConfig sets it up for a real run.
func fleetHelmInto(t *testing.T, kubeconfig, namespace string) *action.Configuration {
	t.Helper()
	flags := genericclioptions.NewConfigFlags(false)
	cache := t.TempDir()
	flags.KubeConfig, flags.Namespace, flags.CacheDir = &kubeconfig, &namespace, &cache
	cfg := new(action.Configuration)
	if err := cfg.Init(flags, namespace, "secret", func(string, ...interface{}) {}); err != nil {
		t.Fatalf("initialising Helm: %v", err)
	}
	return cfg
}

// TestFleetManagerLifecycleOnAnAPIServer installs the embedded fleet manager chart into a real
// API server through the same code path `dcctl fleet-manager install` takes, so the CRD from the
// chart's crds/ is established and the FleetManager is admitted (or refused) by its real schema.
// Waits are off only because envtest runs no controllers.
func TestFleetManagerLifecycleOnAnAPIServer(t *testing.T) {
	c, kubeconfig := renderAPIServer(t)
	restCfg, err := clientcmd.BuildConfigFromFlags("", kubeconfig)
	if err != nil {
		t.Fatal(err)
	}
	dyn, err := dynamic.NewForConfig(restCfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	const ns = DefaultFleetManagerNamespace
	img := fleetImage{Registry: DefaultImageRegistry, Tag: "v1.17.0", Digest: testOperatorDigest}
	opts := FleetManagerInstallOptions{KubeContext: "envtest", Namespace: ns, noWait: true}
	cluster := dynamicFleetCluster{dyn}

	var out bytes.Buffer
	if err := installFleetManager(ctx, fleetHelmInto(t, kubeconfig, ns), cluster, testFleetChart(t, img.Tag), img, opts, &out); err != nil {
		t.Fatalf("install: %v\n%s", err, out.String())
	}

	fm, err := dyn.Resource(fleetManagerGVR).Get(ctx, fleetManagerObjectName, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("the FleetManager was not created: %v", err)
	}
	if spec, _, _ := unstructured.NestedString(fm.Object, "spec", "namespace"); spec != ns {
		t.Fatalf("FleetManager spec.namespace = %q, want %q", spec, ns)
	}
	var dep appsv1.Deployment
	if err := c.Get(ctx, client.ObjectKey{Namespace: ns, Name: "devicechain-fleet-manager"}, &dep); err != nil {
		t.Fatalf("the Deployment was not created: %v", err)
	}
	if got := dep.Spec.Template.Spec.Containers[0].Image; got != img.ref() {
		t.Fatalf("Deployment image = %q, want %q", got, img.ref())
	}
	var role rbacv1.ClusterRole
	if err := c.Get(ctx, client.ObjectKey{Name: "devicechain-fleet-manager"}, &role); err != nil {
		t.Fatal(err)
	}
	wantRules := []rbacv1.PolicyRule{{APIGroups: []string{"core.devicechain.io"}, Resources: []string{"fleetmanagers"}, Verbs: []string{"get", "list", "watch"}}}
	if !reflect.DeepEqual(role.Rules, wantRules) {
		t.Fatalf("ClusterRole rules = %+v", role.Rules)
	}

	// The real schema refuses a second record and a moved namespace.
	other := &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "core.devicechain.io/v1alpha1", "kind": "FleetManager",
		"metadata": map[string]interface{}{"name": "second"},
		"spec":     map[string]interface{}{"namespace": ns},
	}}
	if _, err := dyn.Resource(fleetManagerGVR).Create(ctx, other, metav1.CreateOptions{}); err == nil ||
		!strings.Contains(err.Error(), "must be named cluster") {
		t.Fatalf("a second FleetManager was not refused: %v", err)
	}
	moved := fm.DeepCopy()
	_ = unstructured.SetNestedField(moved.Object, "elsewhere", "spec", "namespace")
	if _, err := dyn.Resource(fleetManagerGVR).Update(ctx, moved, metav1.UpdateOptions{}); err == nil ||
		!strings.Contains(err.Error(), "namespace is immutable") {
		t.Fatalf("moving the FleetManager's namespace was not refused: %v", err)
	}

	// A re-run upgrades the same release; another namespace is refused.
	if err := installFleetManager(ctx, fleetHelmInto(t, kubeconfig, ns), cluster, testFleetChart(t, img.Tag), img, opts, io.Discard); err != nil {
		t.Fatalf("re-run: %v", err)
	}
	if rel, err := fleetHelmInto(t, kubeconfig, ns).Releases.Last(FleetManagerReleaseName); err != nil || rel.Version != 2 {
		t.Fatalf("re-run should leave revision 2: %v %v", rel, err)
	}
	elsewhere := opts
	elsewhere.Namespace = "ops"
	if err := installFleetManager(ctx, fleetHelmInto(t, kubeconfig, "ops"), cluster, testFleetChart(t, img.Tag), img, elsewhere, io.Discard); err == nil ||
		!strings.Contains(err.Error(), "installed in namespace "+ns) {
		t.Fatalf("install into a second namespace was not refused: %v", err)
	}

	// Uninstall removes the release's objects and keeps the CRD.
	if err := uninstallFleetManager(ctx, fleetHelmInto(t, kubeconfig, ns), cluster, ns, false, io.Discard); err != nil {
		t.Fatalf("uninstall: %v", err)
	}
	if _, err := dyn.Resource(fleetManagerGVR).Get(ctx, fleetManagerObjectName, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("the FleetManager survived uninstall: %v", err)
	}
	if err := c.Get(ctx, client.ObjectKey{Name: "devicechain-fleet-manager"}, &rbacv1.ClusterRole{}); !apierrors.IsNotFound(err) {
		t.Fatalf("the ClusterRole survived uninstall: %v", err)
	}
	if present, unusable, err := cluster.crd(ctx); err != nil || !present || unusable != "" {
		t.Fatalf("the CRD must be kept, usable, after uninstall: present=%v unusable=%q err=%v", present, unusable, err)
	}
	// And a second uninstall is a no-op.
	if err := uninstallFleetManager(ctx, fleetHelmInto(t, kubeconfig, ns), cluster, ns, false, io.Discard); err != nil {
		t.Fatalf("second uninstall: %v", err)
	}
}
