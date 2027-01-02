// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controllers_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	ctrlconfig "sigs.k8s.io/controller-runtime/pkg/config"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/yaml"

	dcv1 "github.com/devicechain-io/dc-k8s/api/v1"
	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/devicechain-io/dc-k8s/controllers"
)

func instanceTestScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{scheme.AddToScheme, apiextensionsv1.AddToScheme, dcv1beta1.AddToScheme, dcv1.AddToScheme} {
		if err := add(s); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

func startV115InstanceAPIServer(t *testing.T) (*envtest.Environment, *rest.Config, client.Client, *runtime.Scheme) {
	t.Helper()
	s := instanceTestScheme(t)
	env := &envtest.Environment{
		UseExistingCluster:    new(false),
		CRDDirectoryPaths:     []string{filepath.Join("..", "testdata", "v1.15", "core.devicechain.io_instances.yaml")},
		ErrorIfCRDPathMissing: true,
	}
	cfg, err := env.Start()
	if err != nil {
		t.Fatalf("starting the v1.15 Instance API server: %v (KUBEBUILDER_ASSETS=%q, see backend/k8s/Makefile)",
			err, os.Getenv("KUBEBUILDER_ASSETS"))
	}
	t.Cleanup(func() {
		if err := env.Stop(); err != nil {
			t.Error(err)
		}
	})
	c, err := client.New(cfg, client.Options{Scheme: s})
	if err != nil {
		t.Fatal(err)
	}
	return env, cfg, c, s
}

func seedBetaInstance(t *testing.T, c client.Client, name string, spec dcv1beta1.InstanceSpec) *dcv1beta1.Instance {
	t.Helper()
	inst := &dcv1beta1.Instance{
		ObjectMeta: metav1.ObjectMeta{
			Name:        name,
			Finalizers:  []string{"test.devicechain.io/retain"},
			Labels:      map[string]string{"test.devicechain.io/source": "v1.15"},
			Annotations: map[string]string{dcv1beta1.AnnotationPhase: dcv1beta1.PhaseReady},
		},
		Spec: spec,
	}
	want := inst.DeepCopy()
	if err := c.Create(t.Context(), inst); err != nil {
		t.Fatal(err)
	}
	if inst.UID == "" {
		t.Fatal("beta create returned an empty UID")
	}
	want.UID = inst.UID
	want.Status = statusFixture()
	inst.Status = *want.Status.DeepCopy()
	if err := c.Status().Update(t.Context(), inst); err != nil {
		t.Fatal(err)
	}
	return want
}

func checkInstanceViews(t *testing.T, c client.Client, want *dcv1beta1.Instance) {
	t.Helper()
	for _, version := range []string{versionV1, versionV1beta1} {
		got, err := getThrough(t.Context(), c, version, want.Name)
		if err != nil {
			t.Fatal(err)
		}
		if got.GetAPIVersion() != gvkOf(version).GroupVersion().String() ||
			got.GetUID() != want.UID || got.GetNamespace() != "" ||
			!slices.Equal(got.GetFinalizers(), want.Finalizers) ||
			!reflect.DeepEqual(got.GetLabels(), want.Labels) ||
			!reflect.DeepEqual(got.GetAnnotations(), want.Annotations) {
			t.Errorf("%s %s metadata differs: %v", version, want.Name, got.Object["metadata"])
		}
		for field, expected := range map[string]any{"spec": want.Spec, "status": want.Status} {
			if expected := asMap(t, expected); !reflect.DeepEqual(norm(t, got.Object[field]), expected) {
				t.Errorf("%s %s %s differs:\n got: %v\nwant: %v", version, want.Name, field, got.Object[field], expected)
			}
		}
	}
}

type instanceRoundTripFunc func(*http.Request) (*http.Response, error)

func (f instanceRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

type instanceRequest struct {
	method, path       string
	watch, initialList bool
	code               int
	raced              bool
}

func startInstanceManager(t *testing.T, cfg *rest.Config, options ctrl.Options) func() {
	t.Helper()
	options.Cache = controllers.CacheOptions()
	options.Metrics = metricsserver.Options{BindAddress: "0"}
	options.Controller = ctrlconfig.Controller{SkipNameValidation: new(true)}
	mgr, err := ctrl.NewManager(cfg, options)
	if err != nil {
		t.Fatal(err)
	}
	reconciler := &controllers.InstanceReconciler{Client: mgr.GetClient(), Scheme: mgr.GetScheme()}
	if err := reconciler.SetupWithManager(mgr); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := mgr.Start(ctx); err != nil {
			t.Errorf("running the Instance manager: %v", err)
		}
	}()
	stop := func() { cancel(); <-done }
	t.Cleanup(stop)
	return stop
}

// Exercise the manager's watch registration with only empty lists. The coexistence
// test below exercises how that watch behaves with actual persisted Instances.
func TestInstanceManagerStartsV1Watch(t *testing.T) {
	watched := make(chan string, 1)
	var watchOnce sync.Once
	listKinds := map[string]string{
		"instances": "InstanceList", "deployments": "DeploymentList", "replicasets": "ReplicaSetList", "pods": "PodList",
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		prefix, resource, _ := strings.Cut(strings.TrimPrefix(req.URL.Path, "/"), "/")
		apiVersion, resource, _ := strings.Cut(resource, "/")
		if prefix == "apis" {
			group := apiVersion
			apiVersion, resource, _ = strings.Cut(resource, "/")
			apiVersion = group + "/" + apiVersion
		}
		kind, ok := listKinds[resource]
		if req.Method != http.MethodGet || !ok {
			http.NotFound(w, req)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if req.URL.Query().Get("watch") == "true" {
			if resource == "instances" {
				watchOnce.Do(func() { watched <- req.URL.Path })
			}
			w.WriteHeader(http.StatusOK)
			w.(http.Flusher).Flush()
			<-req.Context().Done()
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"apiVersion": apiVersion, "kind": kind,
			"metadata": map[string]string{"resourceVersion": "1"}, "items": []any{},
		})
	}))
	t.Cleanup(server.Close)
	mapper := meta.NewDefaultRESTMapper([]schema.GroupVersion{
		dcv1.GroupVersion, dcv1beta1.GroupVersion, appsv1.SchemeGroupVersion, corev1.SchemeGroupVersion,
	})
	mapper.Add(gvkOf(versionV1), meta.RESTScopeRoot)
	mapper.Add(gvkOf(versionV1beta1), meta.RESTScopeRoot)
	mapper.Add(appsv1.SchemeGroupVersion.WithKind("Deployment"), meta.RESTScopeNamespace)
	mapper.Add(appsv1.SchemeGroupVersion.WithKind("ReplicaSet"), meta.RESTScopeNamespace)
	mapper.Add(corev1.SchemeGroupVersion.WithKind("Pod"), meta.RESTScopeNamespace)
	startInstanceManager(t, &rest.Config{Host: server.URL}, ctrl.Options{
		Scheme: instanceTestScheme(t),
		MapperProvider: func(*rest.Config, *http.Client) (meta.RESTMapper, error) {
			return mapper, nil
		},
	})
	select {
	case got := <-watched:
		if want := "/apis/core.devicechain.io/v1/instances"; got != want {
			t.Fatalf("manager Instance watch = %s, want %s", got, want)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("manager never started the Instance watch")
	}
}

func TestInstanceManagerUsesV1DuringBetaCoexistence(t *testing.T) {
	env, cfg, c, s := startV115InstanceAPIServer(t)
	fixtures := instanceFixtures()
	// The v1.15 API prunes fields first served in later releases.
	recovered := fixtures["filesystem-ha"]
	recovered.MQTTWebSocket = nil
	target := seedBetaInstance(t, c, "recovered", recovered)
	peer := seedBetaInstance(t, c, "sharded", fixtures["s3-shardgroups"])
	checkInstanceViews(t, c, target)
	checkInstanceViews(t, c, peer)
	etcd := env.ControlPlane.Etcd.URL.String()
	untouched := readInstanceRecord(t, etcd, peer.Name)
	if got := untouched.apiVersion(t); got != dcv1beta1.GroupVersion.String() {
		t.Fatalf("before the flip the peer was stored as %s, want %s", got, dcv1beta1.GroupVersion)
	}
	applyV1StorageCRD(t, c)
	if after := readInstanceRecord(t, etcd, peer.Name); after.ModRevision != untouched.ModRevision {
		t.Fatal("applying the v1 storage CRD rewrote an existing Instance")
	}
	checkInstanceViews(t, c, target)

	// Use the same typed beta status client as the old operator. Wait for a
	// write to show the new encoding in etcd, since the API server observes the
	// CRD update asynchronously. A beta API response alone cannot prove the flip.
	if err := wait.PollUntilContextTimeout(t.Context(), 100*time.Millisecond, 15*time.Second, true, func(ctx context.Context) (bool, error) {
		var beta dcv1beta1.Instance
		if err := c.Get(ctx, client.ObjectKey{Name: target.Name}, &beta); err != nil {
			return false, err
		}
		beta.Status.ObservedGeneration++
		if err := c.Status().Update(ctx, &beta); err != nil {
			return false, err
		}
		target.Status = beta.Status
		return readInstanceRecord(t, etcd, target.Name).apiVersion(t) == dcv1.GroupVersion.String(), nil
	}); err != nil {
		t.Fatalf("beta operator status writes did not reach v1 storage after the CRD apply: %v", err)
	}
	checkInstanceViews(t, c, target)

	const editedVersion, racedVersion = "v1.9.1", "v1.9.2"
	v1Collection := "/apis/" + dcv1.GroupVersion.String() + "/instances"
	betaCollection := "/apis/" + dcv1beta1.GroupVersion.String() + "/instances"
	targetPath := "/" + target.Name
	v1Target := v1Collection + targetPath
	settled := make(chan struct{})
	releaseRetry := make(chan struct{})
	retryRecorded := make(chan struct{})
	var inject atomic.Bool
	var mu sync.Mutex
	var calls []instanceRequest
	var retryPending, reread bool

	// Wrap only the manager's clients, including its informer and direct API reader.
	managerCfg := rest.CopyConfig(cfg)
	managerCfg.Wrap(func(next http.RoundTripper) http.RoundTripper {
		return instanceRoundTripFunc(func(req *http.Request) (*http.Response, error) {
			path := req.URL.Path
			if path != v1Collection && !strings.HasPrefix(path, v1Collection+"/") &&
				path != betaCollection && !strings.HasPrefix(path, betaCollection+"/") {
				return next.RoundTrip(req)
			}
			query := req.URL.Query()
			call := instanceRequest{
				method: req.Method, path: path, watch: query.Get("watch") == "true",
				initialList: query.Get("sendInitialEvents") == "true",
			}
			if req.Method == http.MethodPatch && strings.HasSuffix(path, targetPath+"/status") &&
				inject.CompareAndSwap(true, false) {
				// The fresh attempt must see the settled Deployment even if the
				// first workload event prompted a PATCH before it was ready.
				select {
				case <-settled:
				case <-req.Context().Done():
					return nil, req.Context().Err()
				}
				// Advance the resourceVersion after the manager has built the patch.
				if err := mutateThrough(req.Context(), c, versionV1beta1, target.Name, func(spec map[string]interface{}) {
					spec["imageVersion"] = racedVersion
				}); err != nil {
					t.Errorf("injecting the beta spec edit: %v", err)
					return nil, err
				}
				call.raced = true
			}
			res, err := next.RoundTrip(req)
			if res != nil {
				call.code = res.StatusCode
			}
			mu.Lock()
			if call.raced && call.code == http.StatusConflict {
				retryPending = true
			}
			if retryPending && call.method == http.MethodGet && path == v1Target && call.code == http.StatusOK {
				reread = true
			}
			retried := retryPending && reread && call.method == http.MethodPatch && path == v1Target+"/status" && call.code == http.StatusOK
			if retried {
				retryPending = false
				mu.Unlock()
				// The status is persisted, but the manager has yet to receive
				// its response. Hold it here to exercise the teardown race.
				select {
				case <-releaseRetry:
				case <-req.Context().Done():
					_ = res.Body.Close()
					res, err = nil, req.Context().Err()
					call.code = 0
				}
				mu.Lock()
			}
			calls = append(calls, call)
			mu.Unlock()
			if retried && err == nil {
				close(retryRecorded)
			}
			return res, err
		})
	})
	stop := startInstanceManager(t, managerCfg, ctrl.Options{Scheme: s})
	ctx := t.Context()
	r := &statusRig{c: c}
	for _, inst := range []*dcv1beta1.Instance{target, peer} {
		r.await(t, inst.Name, "initial observation", func(i *dcv1beta1.Instance) bool {
			return i.Status.ObservedGeneration == i.Generation && len(i.Status.Areas) > len(inst.Status.Areas)
		})
	}
	if err := mutateThrough(ctx, c, versionV1beta1, target.Name, func(spec map[string]interface{}) {
		spec["imageVersion"] = editedVersion
	}); err != nil {
		t.Fatal(err)
	}
	r.await(t, target.Name, "beta spec edit observed before workload events", func(i *dcv1beta1.Instance) bool {
		return i.Status.ObservedGeneration == i.Generation && i.Status.Version != nil && i.Status.Version.Requested == editedVersion
	})
	ns := dcv1beta1.InstanceNamespace(target.Name)
	if err := c.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}); err != nil {
		t.Fatal(err)
	}
	inject.Store(true)
	d := r.deployment(t, ns, target.Name, "device-management", "registry.example.com/dc/device-management:"+editedVersion, 1)
	r.settle(t, d, 1)
	close(settled)
	observed := r.await(t, target.Name, "workload and racing beta spec edit", func(i *dcv1beta1.Instance) bool {
		area := areaStatus(i, "device-management")
		return i.Status.ObservedGeneration == i.Generation && i.Status.Version != nil &&
			i.Status.Version.Requested == racedVersion && i.Status.Version.Running == editedVersion &&
			area != nil && area.Deployment != nil && area.Deployment.UID == string(d.UID) &&
			area.DesiredReplicas == 1 && area.ReadyReplicas == 1 && area.AvailableReplicas == 1
	})
	close(releaseRetry)
	select {
	case <-retryRecorded:
	case <-time.After(15 * time.Second):
		t.Fatal("waiting for the successful v1 status PATCH after the fresh v1 GET")
	}
	stop()

	want := target.DeepCopy()
	want.Spec.ImageVersion = racedVersion
	want.Status = observed.Status
	checkInstanceViews(t, c, want)
	peer.Status = r.await(t, peer.Name, "peer observation", func(i *dcv1beta1.Instance) bool {
		return i.Status.ObservedGeneration == i.Generation
	}).Status
	checkInstanceViews(t, c, peer)
	mu.Lock()
	recorded := slices.Clone(calls)
	mu.Unlock()
	checkInstanceRequests(t, recorded, v1Collection, targetPath)
}

func applyV1StorageCRD(t *testing.T, c client.Client) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "config", "crd", "bases", "core.devicechain.io_instances.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var desired, live apiextensionsv1.CustomResourceDefinition
	if err := yaml.Unmarshal(raw, &desired); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(t.Context(), client.ObjectKey{Name: desired.Name}, &live); err != nil {
		t.Fatal(err)
	}
	live.Spec = desired.Spec
	if err := c.Update(t.Context(), &live); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(live.Status.StoredVersions, versionV1beta1) || !slices.Contains(live.Status.StoredVersions, versionV1) {
		t.Fatalf("storedVersions after the flip = %v, want both versions", live.Status.StoredVersions)
	}
}

func checkInstanceRequests(t *testing.T, calls []instanceRequest, collection, target string) {
	t.Helper()
	var watched, listed, read, patched bool
	racedAt := -1
	for idx, call := range calls {
		if call.raced {
			racedAt = idx
		}
		if call.path != collection && !strings.HasPrefix(call.path, collection+"/") {
			t.Errorf("manager used a beta Instance endpoint: %s %s", call.method, call.path)
			continue
		}
		if call.code < 200 || call.code >= 300 {
			continue
		}
		switch {
		case call.method == http.MethodGet && call.path == collection:
			watched = watched || call.watch
			listed = listed || !call.watch || call.initialList
		case call.method == http.MethodGet && call.path == collection+target:
			read = true
		case call.method == http.MethodPatch && call.path == collection+target+"/status":
			patched = true
		}
	}
	if !watched || !listed || !read || !patched {
		t.Errorf("manager v1 Instance traffic: watch=%v list=%v get=%v status patch=%v", watched, listed, read, patched)
	}
	if racedAt < 0 {
		t.Fatal("no status PATCH reached the beta edit injection")
	}
	if got := calls[racedAt].code; got != http.StatusConflict {
		t.Fatalf("stale status patch returned HTTP %d after the beta edit, want %d", got, http.StatusConflict)
	}
	reread := false
	for _, call := range calls[racedAt+1:] {
		if call.method == http.MethodGet && call.path == collection+target && call.code == http.StatusOK {
			reread = true
		}
		if reread && call.method == http.MethodPatch && call.path == collection+target+"/status" && call.code == http.StatusOK {
			return
		}
	}
	t.Errorf("no fresh v1 read followed by a successful v1 status retry after conflict: %+v", calls[racedAt+1:])
}
