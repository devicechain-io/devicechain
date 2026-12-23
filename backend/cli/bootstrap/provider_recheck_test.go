// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	apps "k8s.io/api/apps/v1"
	v1 "k8s.io/api/core/v1"
	discovery "k8s.io/api/discovery/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	kt "k8s.io/client-go/testing"
)

// recheckCase breaks a completed publication before its recheck. undo, when
// the break outlives the run, restores it for the pass that follows.
type recheckCase struct {
	name, want string
	arrange    func(*rolloutFixture) (undo func())
}

func (f *rolloutFixture) editPod(name string, change func(*v1.Pod)) {
	api := f.k.CoreV1().Pods("fleet")
	pod, err := api.Get(f.t.Context(), name, metav1.GetOptions{})
	require.NoError(f.t, err)
	pod = pod.DeepCopy()
	change(pod)
	_, err = api.Update(f.t.Context(), pod, metav1.UpdateOptions{})
	require.NoError(f.t, err)
}

func (f *rolloutFixture) editSlice(change func(*discovery.EndpointSlice)) {
	api := f.k.DiscoveryV1().EndpointSlices("fleet")
	s, err := api.Get(f.t.Context(), identityService+"-slice", metav1.GetOptions{})
	require.NoError(f.t, err)
	s = s.DeepCopy()
	change(s)
	_, err = api.Update(f.t.Context(), s, metav1.UpdateOptions{})
	require.NoError(f.t, err)
}

func (f *rolloutFixture) editDeployment(change func(*apps.Deployment)) {
	api := f.k.AppsV1().Deployments("fleet")
	d, err := api.Get(f.t.Context(), identityService, metav1.GetOptions{})
	require.NoError(f.t, err)
	d = d.DeepCopy()
	change(d)
	_, err = api.Update(f.t.Context(), d, metav1.UpdateOptions{})
	require.NoError(f.t, err)
}

func (f *rolloutFixture) editPolicy(change func(spec map[string]any)) {
	gvr := gatewayGVR.GroupVersion().WithResource("backendtlspolicies")
	obj, err := f.d.Tracker().Get(gvr, "fleet", "identity")
	require.NoError(f.t, err)
	live := obj.(*unstructured.Unstructured).DeepCopy()
	change(live.Object["spec"].(map[string]any))
	require.NoError(f.t, f.d.Tracker().Update(gvr, live, "fleet"))
}

// serve answers the public hostnames with the published certificates, and
// sends the recheck through the same request code a real Gateway sees.
func (f *rolloutFixture) serve(i int, path string, status int, answer http.HandlerFunc) *httptest.Server {
	name := []string{"fleet-identity-tls", "fleet-tls"}[i]
	s, err := f.k.CoreV1().Secrets("fleet").Get(f.t.Context(), name, metav1.GetOptions{})
	require.NoError(f.t, err)
	pair, err := tls.X509KeyPair(s.Data["tls.crt"], s.Data["tls.key"])
	require.NoError(f.t, err)
	server := httptest.NewUnstartedServer(answer)
	server.TLS = &tls.Config{Certificates: []tls.Certificate{pair}}
	server.StartTLS()
	f.t.Cleanup(server.Close)
	f.serving = func(ctx context.Context) error {
		return f.r.request(ctx, i, server.Listener.Addr().String(), path, status, false)
	}
	return server
}

func (f *rolloutFixture) unavailable(verb, resource string) func() {
	broken := true
	prependFakeReactor(&f.k.Fake, verb, resource, func(kt.Action) (bool, runtime.Object, error) {
		if broken && f.final {
			return true, nil, apierrors.NewTooManyRequests("busy", 1)
		}
		return false, nil, nil
	})
	return func() { broken = false }
}

func TestProviderRecheck(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	foreign := func(p *v1.Pod) { p.OwnerReferences[0].UID = "customer" }

	// Each of these read something the publication excludes. The routes close.
	for _, tc := range []recheckCase{
		{"foreign pod", "ownership", func(f *rolloutFixture) func() {
			f.editPod("user-management-1", foreign)
			return nil
		}},
		{"foreign pod behind an unready rollout", "ownership", func(f *rolloutFixture) func() {
			f.editDeployment(func(d *apps.Deployment) { d.Status.ReadyReplicas = 1 })
			f.editPod("user-management-0", func(p *v1.Pod) { p.Status.Conditions = nil })
			f.editPod("user-management-1", foreign)
			return nil
		}},
		{"changed image", "stamped image", func(f *rolloutFixture) func() {
			f.editPod("provider-1", func(p *v1.Pod) { p.Status.ContainerStatuses[0].ImageID = "sha256:other" })
			return nil
		}},
		{"changed pod template", "pod template", func(f *rolloutFixture) func() {
			f.editPod("user-management-1", func(p *v1.Pod) { p.Spec.Containers[0].ReadinessProbe = nil })
			return nil
		}},
		{"changed Deployment template", "pod template", func(f *rolloutFixture) func() {
			f.editDeployment(func(d *apps.Deployment) { d.Spec.Template.Spec.Containers[0].Args = []string{"other"} })
			return nil
		}},
		{"foreign endpoint address", "EndpointSlice", func(f *rolloutFixture) func() {
			f.editSlice(func(s *discovery.EndpointSlice) { s.Endpoints[1].Addresses = []string{"10.9.9.9"} })
			return nil
		}},
		{"endpoint without a pod", "EndpointSlice", func(f *rolloutFixture) func() {
			f.editSlice(func(s *discovery.EndpointSlice) { s.Endpoints[1].TargetRef = nil })
			return nil
		}},
		{"endpoint of a foreign pod", "EndpointSlice", func(f *rolloutFixture) func() {
			require.NoError(t, f.k.Tracker().Add(&v1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "other", Namespace: "fleet", UID: "other"}, Status: v1.PodStatus{PodIP: "10.9.9.9"}}))
			f.editSlice(func(s *discovery.EndpointSlice) {
				s.Endpoints = append(s.Endpoints, discovery.Endpoint{Addresses: []string{"10.9.9.9"}, TargetRef: &v1.ObjectReference{Kind: "Pod", Namespace: "fleet", Name: "other", UID: "other"}})
			})
			return nil
		}},
		{"foreign EndpointSlice", "EndpointSlice", func(f *rolloutFixture) func() {
			f.editSlice(func(s *discovery.EndpointSlice) { s.OwnerReferences = nil })
			return nil
		}},
		{"backend TLS hostname", "BackendTLSPolicy", func(f *rolloutFixture) func() {
			f.editPolicy(func(spec map[string]any) { spec["validation"].(map[string]any)["hostname"] = "other.example.org" })
			return nil
		}},
		{"backend TLS policy absent", "BackendTLSPolicy", func(f *rolloutFixture) func() {
			require.NoError(t, f.d.Tracker().Delete(gatewayGVR.GroupVersion().WithResource("backendtlspolicies"), "fleet", "identity"))
			return nil
		}},
		{"overlapping route", "overlapping", func(f *rolloutFixture) func() {
			obj := f.r.route(1)
			obj.SetName("other")
			require.NoError(t, f.d.Tracker().Create(tlsRouteGVR, obj, "fleet"))
			return nil
		}},
		{"open private path", "Gateway HTTPS /provider/enroll", func(f *rolloutFixture) func() {
			f.serve(0, "/provider/enroll", 404, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(403) })
			return nil
		}},
		{"other signer", "Gateway HTTPS /auth/session", func(f *rolloutFixture) func() {
			f.r.signer = "published"
			f.serve(1, "/auth/session", 204, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("X-Fleet-Builtin-Signer", "other")
				w.WriteHeader(204)
			})
			return nil
		}},
		{"foreign pod behind an unready broker", "ownership", func(f *rolloutFixture) func() {
			api := f.k.AppsV1().StatefulSets("fleet")
			b, err := api.Get(f.t.Context(), brokerService, metav1.GetOptions{})
			require.NoError(f.t, err)
			b.Status.ReadyReplicas = 0
			_, err = api.Update(f.t.Context(), b, metav1.UpdateOptions{})
			require.NoError(f.t, err)
			f.editPod("provider-1", foreign)
			return nil
		}},
		{"wildcard route on this Gateway", "wildcard route", func(f *rolloutFixture) func() {
			f.wildcardRoute("fleet")
			return nil
		}},
		{"finalization absent", "private rollout ready", func(f *rolloutFixture) func() {
			f.bad = "awaiting"
			return nil
		}},
		{"row security off", "row security", func(f *rolloutFixture) func() {
			f.checks = func(context.Context, bool) error { return contradicts(errors.New("row security is disabled")) }
			return nil
		}},
	} {
		t.Run("confirmed/"+tc.name, func(t *testing.T) {
			f := newRolloutFixture(t, h)
			f.judge("")
			tc.arrange(f)
			err := f.run()
			require.ErrorContains(t, err, tc.want)
			require.NotContains(t, err.Error(), "left both routes in place")
			require.False(t, err == ErrAwaitingEnrollment, "a failure passed for the planned stop")
			for _, target := range f.r.routes {
				_, e := f.d.Tracker().Get(target.gvr, "fleet", target.name)
				require.True(t, apierrors.IsNotFound(e), "%s still open", target.name)
			}
		})
	}

	// None of these read anything that contradicts it. The routes stay, nothing
	// is written, and the next pass succeeds.
	for _, tc := range []recheckCase{
		{"lost connection", "Gateway HTTPS", func(f *rolloutFixture) func() {
			f.serve(1, "/auth/session", 204, nil).Close()
			return func() { f.serving = nil }
		}},
		{"cut response", "Gateway HTTPS", func(f *rolloutFixture) func() {
			f.serve(0, oidcPaths[0], 200, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Length", "100")
				_, _ = io.WriteString(w, "{")
			})
			return func() { f.serving = nil }
		}},
		{"cut response without a length", "Gateway HTTPS", func(f *rolloutFixture) func() {
			f.serve(0, oidcPaths[0], 200, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Connection", "close")
				w.(http.Flusher).Flush() // no Content-Length can follow
				_, _ = io.WriteString(w, `{"issuer":"https://login`)
			})
			return func() { f.serving = nil }
		}},
		{"failing Gateway", "Gateway HTTPS", func(f *rolloutFixture) func() {
			f.serve(0, "/provider/enroll", 404, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) })
			return func() { f.serving = nil }
		}},
		{"timeout", "Gateway HTTPS", func(f *rolloutFixture) func() {
			f.serve(1, "/auth/session", 204, func(_ http.ResponseWriter, req *http.Request) { <-req.Context().Done() })
			ask := f.serving
			f.serving = func(ctx context.Context) error {
				ctx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
				defer cancel()
				return ask(ctx)
			}
			return func() { f.serving = nil }
		}},
		{"cancelled run", "", func(f *rolloutFixture) func() {
			ctx, cancel := context.WithCancel(f.t.Context())
			f.ctx = ctx
			f.serve(1, "/auth/session", 204, func(http.ResponseWriter, *http.Request) {})
			ask := f.serving
			f.serving = func(ctx context.Context) error {
				cancel()
				return ask(ctx)
			}
			return func() { f.serving, f.ctx = nil, nil }
		}},
		{"unreadable pods", "", func(f *rolloutFixture) func() { return f.unavailable("list", "pods") }},
		{"unreadable endpoints", "", func(f *rolloutFixture) func() { return f.unavailable("list", "endpointslices") }},
		{"unreadable Service", "", func(f *rolloutFixture) func() { return f.unavailable("get", "services") }},
		{"unreadable Ingresses", "inventory incomplete", func(f *rolloutFixture) func() { return f.unavailable("list", "ingresses") }},
		{"unready pod", "readiness", func(f *rolloutFixture) func() {
			var before []v1.PodCondition
			f.editPod("user-management-1", func(p *v1.Pod) { before, p.Status.Conditions = p.Status.Conditions, nil })
			return func() { f.editPod("user-management-1", func(p *v1.Pod) { p.Status.Conditions = before }) }
		}},
		{"endpoint of a pod that is gone", "EndpointSlice", func(f *rolloutFixture) func() {
			stale := discovery.Endpoint{Addresses: []string{"10.1.2.3"}, TargetRef: &v1.ObjectReference{Kind: "Pod", Namespace: "fleet", Name: "gone", UID: "gone"}}
			f.editSlice(func(s *discovery.EndpointSlice) { s.Endpoints = append(s.Endpoints, stale) })
			return func() { f.editSlice(func(s *discovery.EndpointSlice) { s.Endpoints = s.Endpoints[:2] }) }
		}},
		{"silent database", errProviderDB.Error(), func(f *rolloutFixture) func() {
			f.checks = func(context.Context, bool) error { return errProviderDB }
			return func() { f.checks = nil }
		}},
	} {
		t.Run("inconclusive/"+tc.name, func(t *testing.T) {
			f := newRolloutFixture(t, h)
			f.judge("")
			writes := len(f.writes)
			undo := tc.arrange(f)
			err := f.run()
			require.ErrorContains(t, err, tc.want)
			require.ErrorContains(t, err, "left both routes in place")
			undo()
			require.Len(t, f.writes, writes)
			require.NoError(t, f.r.exposure(t.Context(), 2))
			require.Equal(t, completedPhase, f.r.fence.lifecycle.state.Operation.Phase)
			f.judge("")
			require.Len(t, f.writes, writes)
		})
	}
}

// Another namespace may have a Gateway of the same name. A route without
// hostnames on that one says nothing about this console.
func TestProviderForeignGatewayRoute(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	f := newRolloutFixture(t, h)
	f.judge("")
	f.wildcardRoute("other")
	f.judge("")
}

// wildcardRoute adds a route without hostnames to the Gateway named like the
// provider's in the given namespace. Its own namespace is another one.
func (f *rolloutFixture) wildcardRoute(gateway string) {
	obj := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "gateway.networking.k8s.io/v1", "kind": "HTTPRoute",
		"metadata": map[string]any{"name": "wildcard", "namespace": "other"},
		"spec":     map[string]any{"parentRefs": []any{map[string]any{"name": providerGateway, "namespace": gateway}}},
	}}
	if gateway == "other" {
		// The route's own namespace is the default.
		unstructured.RemoveNestedField(obj.Object["spec"].(map[string]any)["parentRefs"].([]any)[0].(map[string]any), "namespace")
	}
	require.NoError(f.t, f.d.Tracker().Create(httpRouteGVR, obj, "other"))
}

// A peer with a trusted certificate that is not the published one is judged
// in the handshake, even if it then never answers.
func TestProviderWrongLeafWithoutAnswer(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	f := newRolloutFixture(t, h)
	f.judge("")
	f.serve(1, "/auth/session", 204, func(_ http.ResponseWriter, req *http.Request) { <-req.Context().Done() })
	ask := func() error {
		ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
		defer cancel()
		return f.serving(ctx)
	}
	err := ask()
	require.Error(t, err)
	require.False(t, contradicted(err), "the published certificate, and no answer")
	f.r.certs[1].leaf = []byte("another leaf")
	require.True(t, contradicted(ask()))
}

// Once a poll has read drift, a later poll that stops earlier must not turn
// it into an inconclusive timeout. A complete check that passes does.
func TestProviderPollKeepsContradiction(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	f := newRolloutFixture(t, h)
	f.r.timeout = 1500 * time.Millisecond
	poll := func(later error) (int, error) {
		calls := 0
		err := f.r.until(t.Context(), func(context.Context) error {
			if calls++; calls == 1 {
				return contradicts(errors.New("drift"))
			}
			return later
		})
		return calls, err
	}
	calls, err := poll(errors.New("broker not ready"))
	require.Greater(t, calls, 1)
	require.True(t, contradicted(err), "%v", err)
	require.ErrorContains(t, err, "drift")
	_, err = poll(nil)
	require.NoError(t, err)
}

// Install verifies the databases before it takes the cluster lease. A
// failure there leaves the routes as they are, as the guides say.
func TestProviderFailureBeforeLease(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	f := newRolloutFixture(t, h)
	f.judge("")
	held := f.r.fence
	defer func() { f.r.fence = held }()
	require.NoError(t, held.claim.ReleaseChecked(t.Context()))
	f.r.fence = &providerInstallFence{k: f.k, uid: f.r.p.ClusterUID}
	f.r.verify = func(context.Context, bool) error { return contradicts(errors.New("isolation broken")) }
	writes := len(f.writes)
	require.ErrorContains(t, f.r.deploy(t.Context(), io.Discard, providerInstallSteps{}), "isolation broken")
	require.Len(t, f.writes, writes)
	require.NoError(t, f.r.exposure(t.Context(), 2))
}

func TestProviderRefusalClass(t *testing.T) {
	refusal := errors.New("refused")
	gone := apierrors.NewNotFound(v1.Resource("pods"), "x")
	require.True(t, contradicted(refuse(nil, refusal)))
	require.True(t, contradicted(refuse(gone, refusal)))
	require.True(t, contradicted(fmt.Errorf("wrapped: %w", errors.Join(refusal, contradicts(refusal)))))
	require.NoError(t, contradicts(nil))
	for _, read := range []error{context.Canceled, context.DeadlineExceeded, errors.New("connection refused"), apierrors.NewForbidden(v1.Resource("pods"), "x", refusal), apierrors.NewUnauthorized("x")} {
		err := refuse(read, refusal)
		require.False(t, contradicted(err), "%v", read)
		require.ErrorIs(t, err, refusal)
	}
	for code, want := range map[int]bool{200: true, 302: true, 401: true, 403: true, 404: true, 408: false, 429: false, 500: false, 502: false, 503: false, 504: false} {
		require.Equal(t, want, contradicted(refuseStatus(code, refusal)), "%d", code)
	}
}
