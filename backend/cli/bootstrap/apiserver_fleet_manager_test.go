// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package bootstrap

import (
	"context"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/chart"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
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

// TestFleetManagerLifecycleOnAnAPIServer seeds the v1.18 release with its rendered defaults
// and CRD, then uses dcctl's install and uninstall paths against that release. Waits are off
// because envtest runs no controllers.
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
	const ns = "dc-fleet"
	raw, err := clientcmd.LoadFromFile(kubeconfig)
	require.NoError(t, err)
	t.Setenv("KUBECONFIG", kubeconfig)
	t.Setenv("HELM_KUBEAPISERVER", "https://127.0.0.1:1")
	opts := FleetManagerInstallOptions{KubeContext: raw.CurrentContext, Namespace: ns, noWait: true}
	cluster := dynamicFleetCluster{dyn}

	manifest, err := os.ReadFile("testdata/fleet-observer-v1.18.0/manifest.yaml")
	if err != nil {
		t.Fatal(err)
	}
	crd, err := os.ReadFile("testdata/fleet-observer-v1.18.0/crd.yaml")
	if err != nil {
		t.Fatal(err)
	}
	previous := &chart.Chart{
		Metadata:  &chart.Metadata{APIVersion: "v2", Name: "devicechain-fleet", Version: "1.18.0", AppVersion: "v1.18.0"},
		Templates: []*chart.File{{Name: "templates/observer.yaml", Data: manifest}},
		Files:     []*chart.File{{Name: "crds/core.devicechain.io_fleetmanagers.yaml", Data: crd}},
	}
	seed := action.NewInstall(fleetHelmInto(t, kubeconfig, ns))
	seed.ReleaseName, seed.Namespace, seed.CreateNamespace = "devicechain-fleet", ns, true
	if _, err := seed.RunWithContext(ctx, previous, nil); err != nil {
		t.Fatalf("install v1.18 observer: %v", err)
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

	// A re-run upgrades the same release and preserves the observer pod defaults.
	img := fleetImage{Registry: DefaultImageRegistry, Tag: "v2.0.0", Digest: testOperatorDigest}
	opts.ImageTag, opts.ImageDigest = img.Tag, img.Digest
	if err := InstallFleetManager(ctx, opts, io.Discard); err != nil {
		t.Fatalf("re-run: %v", err)
	}
	if rel, err := fleetHelmInto(t, kubeconfig, ns).Releases.Last(FleetManagerReleaseName); err != nil || rel.Version != 2 {
		t.Fatalf("re-run should leave revision 2: %v %v", rel, err)
	}
	var upgraded appsv1.Deployment
	if err := c.Get(ctx, client.ObjectKey{Namespace: ns, Name: "devicechain-fleet-manager"}, &upgraded); err != nil {
		t.Fatal(err)
	}
	wantPod := dep.Spec.Template.Spec.DeepCopy()
	wantPod.Containers[0].Image = img.ref()
	if upgraded.UID != dep.UID || !reflect.DeepEqual(wantPod, &upgraded.Spec.Template.Spec) ||
		!reflect.DeepEqual(dep.Spec.Replicas, upgraded.Spec.Replicas) {
		t.Fatalf("rerun changed the observer identity or pod defaults: %+v", upgraded.Spec)
	}
	elsewhere := opts
	elsewhere.Namespace = "ops"
	if err := installFleetManager(ctx, fleetHelmInto(t, kubeconfig, "ops"), cluster, testFleetChart(t, img.Tag), img, elsewhere, io.Discard); err == nil ||
		!strings.Contains(err.Error(), "installed in namespace "+ns) {
		t.Fatalf("install into a second namespace was not refused: %v", err)
	}

	// Uninstall removes the release's objects and keeps the CRD.
	if err := runFleetObserver(ctx, opts.KubeContext, ns, false, io.Discard,
		func(work context.Context, cfg *action.Configuration, cluster dynamicFleetCluster) error {
			return uninstallFleetManager(work, cfg, cluster, ns, false, io.Discard)
		}); err != nil {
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
	if err := c.Get(ctx, client.ObjectKey{Name: ns}, &corev1.Namespace{}); err != nil {
		t.Fatalf("the namespace must be kept: %v", err)
	}
	// And a second uninstall is a no-op.
	if err := uninstallFleetManager(ctx, fleetHelmInto(t, kubeconfig, ns), cluster, ns, false, io.Discard); err != nil {
		t.Fatalf("second uninstall: %v", err)
	}
}

// v1.18.0 and v2.0 use the same Helm library. With an owned FleetManager
// and a deployed latest revision, v1.18 calls NewUninstall directly.
func TestProviderV118UninstallOnAPIServer(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	f := newRolloutFixture(t, h)
	f.judge("")
	r := f.r
	ctx, ns := t.Context(), h.p.Namespace
	c, kubeconfig := renderAPIServer(t)
	cfg := fleetHelmInto(t, kubeconfig, ns)
	inst := action.NewInstall(cfg)
	inst.Namespace, inst.ReleaseName, inst.CreateNamespace = ns, FleetManagerReleaseName, true
	_, err := inst.RunWithContext(ctx, r.chart, r.phases[providerPrivatePhase].values)
	require.NoError(t, err)
	// Use the actual deployed manifest, including the kept console route.
	require.NoError(t, cfg.Releases.Create(r.last))
	var routes []*unstructured.Unstructured
	for i := range r.routes {
		obj := r.route(i)
		r.stamp(obj, r.last.Version)
		require.NoError(t, c.Create(ctx, obj))
		routes = append(routes, obj)
	}
	before := map[string]*corev1.Secret{}
	for _, name := range append([]string{"fleet-provider-operator", "fleet-tls", "fleet-identity-tls", "fleet-identity-broker-tls"}, providerOutputs...) {
		secret := h.secret(t, name)
		secret.UID, secret.ResourceVersion = "", ""
		require.Empty(t, secret.OwnerReferences)
		require.NoError(t, c.Create(ctx, secret))
		before[name] = secret
	}
	last, err := cfg.Releases.Last(FleetManagerReleaseName)
	require.NoError(t, err)
	require.Equal(t, "deployed", string(last.Info.Status))
	require.Equal(t, r.last.Version, last.Version)
	// Both PostgreSQL databases (including the signing_keys table) are
	// external. No delete hook or database resource can retire them.
	require.Empty(t, last.Hooks)
	objects, err := manifestObjects(last.Manifest)
	require.NoError(t, err)
	console := objects["TLSRoute/"+consoleRoute]
	require.NotNil(t, console)
	require.Equal(t, "keep", console.GetAnnotations()["helm.sh/resource-policy"])
	for _, obj := range objects {
		require.Contains(t, []string{"FleetManager", "ClusterRole", "ClusterRoleBinding", "ServiceAccount", "Deployment", "NetworkPolicy", "Service", "ConfigMap", "StatefulSet", "TLSRoute"}, obj.GetKind())
	}
	// Replay every intermediate latest status through real Helm storage.
	// v1.18 ignores the lease and calls uninstall unless IsPending holds.
	var replayed []int
	for _, step := range handoffRevisions(t) {
		if step.Version > last.Version {
			require.NoError(t, cfg.Releases.Create(step))
			replayed = append(replayed, step.Version)
		} else {
			require.NoError(t, cfg.Releases.Update(step))
		}
		last, err = cfg.Releases.Last(FleetManagerReleaseName)
		require.NoError(t, err)
		require.Equal(t, step.Version, last.Version)
		if !last.Info.Status.IsPending() {
			_, err = action.NewUninstall(cfg).Run(FleetManagerReleaseName)
			t.Fatalf("v1.18 entered uninstall during handoff at %d: %v", last.Version, err)
		}
		require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: ns, Name: "devicechain-fleet-manager"}, &appsv1.Deployment{}))
	}
	// Positive control: the original deployed publication permits it.
	for _, v := range replayed {
		_, err = cfg.Releases.Delete(FleetManagerReleaseName, v)
		require.NoError(t, err)
	}
	un := action.NewUninstall(cfg)
	un.Wait, un.Timeout = true, helmTimeout
	_, err = un.Run(FleetManagerReleaseName)
	require.NoError(t, err)
	for _, old := range routes {
		live := &unstructured.Unstructured{}
		live.SetGroupVersionKind(old.GroupVersionKind())
		require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(old), live), old.GetName())
		require.Equal(t, old.GetUID(), live.GetUID())
	}
	for name, old := range before {
		var live corev1.Secret
		require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &live))
		require.Equal(t, old.UID, live.UID)
		require.True(t, reflect.DeepEqual(old.Data, live.Data), "Secret %s changed", name)
	}
	require.True(t, apierrors.IsNotFound(c.Get(ctx, client.ObjectKey{Namespace: ns, Name: providerService}, &appsv1.Deployment{})))
}
