// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/release"
	apps "k8s.io/api/apps/v1"
	v1 "k8s.io/api/core/v1"
	discovery "k8s.io/api/discovery/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	typed "k8s.io/client-go/kubernetes/typed/core/v1"
	kt "k8s.io/client-go/testing"
	certutil "k8s.io/client-go/util/cert"
)

func TestProviderSliceCompleteness(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	f := newRolloutFixture(t, h)
	inv := providerInventory{service: providerService, endpoints: map[types.UID]providerEndpoint{
		"provider-0": {name: "provider-0", ip: "10.1.1.1"},
		"provider-1": {name: "provider-1", ip: "10.1.1.2"},
	}}
	ctx := t.Context()
	api := f.k.DiscoveryV1().EndpointSlices("fleet")
	first, err := api.Get(ctx, providerService+"-slice", metav1.GetOptions{})
	require.NoError(t, err)
	second := first.DeepCopy()
	second.Name += "2"
	second.UID = "slice-2"
	second.Endpoints = second.Endpoints[1:]
	first.Endpoints = first.Endpoints[:1]
	_, err = api.Update(ctx, first, metav1.UpdateOptions{})
	require.NoError(t, err)
	_, err = api.Create(ctx, second, metav1.CreateOptions{})
	require.NoError(t, err)
	check := func() error { return f.r.endpointSlices(ctx, providerService, &inv) }
	require.NoError(t, check())
	yes := true
	second.Endpoints[0].Conditions.Terminating = &yes
	_, err = api.Update(ctx, second, metav1.UpdateOptions{})
	require.NoError(t, err)
	require.ErrorContains(t, check(), "EndpointSlice", "terminating but still Ready")
	second.Endpoints[0].Conditions.Terminating = nil
	f.k.PrependReactor("list", "endpointslices", func(kt.Action) (bool, runtime.Object, error) {
		return true, &discovery.EndpointSliceList{ListMeta: metav1.ListMeta{Continue: "more"}, Items: []discovery.EndpointSlice{*first, *second}}, nil
	})
	require.ErrorContains(t, check(), "EndpointSlice", "all expected pods on an incomplete page")
}

func TestProviderReplacementTemplate(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	for _, when := range []string{"restart", "before", "after", "deployed", "secret", "config", "replicaset"} {
		t.Run(when, func(t *testing.T) {
			f := newRolloutFixture(t, h)
			ctx := t.Context()
			replace := func() {
				api := f.k.CoreV1().Pods("fleet")
				pod, e := api.Get(ctx, "user-management-1", metav1.GetOptions{})
				require.NoError(t, e)
				pod.UID = "replacement"
				pod.Status.ContainerStatuses[0].ContainerID = "new"
				if when != "restart" {
					pod.Spec.Containers[0].ReadinessProbe = nil
				}
				_, e = api.Update(ctx, pod, metav1.UpdateOptions{})
				require.NoError(t, e)
				slices := f.k.DiscoveryV1().EndpointSlices("fleet")
				s, e := slices.Get(ctx, identityService+"-slice", metav1.GetOptions{})
				require.NoError(t, e)
				s.Endpoints[1].TargetRef.UID = pod.UID
				s.ResourceVersion = "2"
				_, e = slices.Update(ctx, s, metav1.UpdateOptions{})
				require.NoError(t, e)
			}
			switch when {
			case "restart":
				f.afterProbe = replace
				f.judge("")
				f.judge("")
				return
			case "before":
				f.afterProbe = replace
			case "after":
				f.afterOpen = replace
			case "deployed":
				// Refused, but the console an earlier run completed stays up.
				f.judge("")
				replace()
				require.ErrorContains(t, f.run(), "template")
				require.NoError(t, f.r.exposure(ctx, 2))
				return
			case "replicaset":
				f.afterProbe = func() {
					sets := f.k.AppsV1().ReplicaSets("fleet")
					rs, e := sets.Get(ctx, identityService+"-rs", metav1.GetOptions{})
					require.NoError(t, e)
					rs.Spec.Template.Spec.Containers[0].Args = []string{"other"}
					_, e = sets.Update(ctx, rs, metav1.UpdateOptions{})
					require.NoError(t, e)
				}
				f.judge("ownership")
				return
			case "secret":
				f.afterProbe = func() {
					s, e := f.k.CoreV1().Secrets("fleet").Get(ctx, consoleTrust, metav1.GetOptions{})
					require.NoError(t, e)
					s.UID = "replacement"
					require.NoError(t, f.k.Tracker().Update(v1.SchemeGroupVersion.WithResource("secrets"), s, "fleet"))
				}
				f.judge("Secret versions")
				return
			case "config":
				f.afterProbe = func() {
					cms := f.k.CoreV1().ConfigMaps("fleet")
					cm, e := cms.Get(ctx, brokerService, metav1.GetOptions{})
					require.NoError(t, e)
					cm.ResourceVersion = "2"
					_, e = cms.Update(ctx, cm, metav1.UpdateOptions{})
					require.NoError(t, e)
				}
				f.judge("immutable inputs")
				return
			}
			f.judge("template")
			if when == "before" {
				require.NotContains(t, f.writes, "create "+issuerRoute)
			}
		})
	}
}

// What a real cluster adds to a running pod must not stop publication, and what could
// change its selection or its inputs must.
func TestProviderPodMetadata(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	for name, tc := range map[string]struct {
		change func(*v1.Pod)
		want   string
	}{
		"network plugin annotation": {func(p *v1.Pod) { p.Annotations["cni.projectcalico.org/podIP"] = "10.1.2.2/32" }, ""},
		"node topology label":       {func(p *v1.Pod) { p.Labels["topology.kubernetes.io/zone"] = "a" }, ""},
		"other label":               {func(p *v1.Pod) { p.Labels["app"] = "public" }, "pod template"},
		"input annotation":          {func(p *v1.Pod) { p.Annotations["devicechain.io/provider-inputs"] = "other" }, "pod template"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newRolloutFixture(t, h)
			f.afterProbe = func() {
				api := f.k.CoreV1().Pods("fleet")
				pod, err := api.Get(t.Context(), "user-management-1", metav1.GetOptions{})
				require.NoError(t, err)
				pod = pod.DeepCopy()
				tc.change(pod)
				_, err = api.Update(t.Context(), pod, metav1.UpdateOptions{})
				require.NoError(t, err)
			}
			f.judge(tc.want)
		})
	}
}

// A Deployment edited together with its ReplicaSet and pods is internally consistent.
// Only the comparison with the verified chart refuses it.
func TestProviderEditedDeployment(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	f := newRolloutFixture(t, h)
	f.afterProbe = func() {
		ctx, api, pods := t.Context(), f.k.AppsV1(), f.k.CoreV1().Pods("fleet")
		args := []string{"other"}
		dep, err := api.Deployments("fleet").Get(ctx, identityService, metav1.GetOptions{})
		require.NoError(t, err)
		dep.Spec.Template.Spec.Containers[0].Args = args
		_, err = api.Deployments("fleet").Update(ctx, dep, metav1.UpdateOptions{})
		require.NoError(t, err)
		rs, err := api.ReplicaSets("fleet").Get(ctx, identityService+"-rs", metav1.GetOptions{})
		require.NoError(t, err)
		rs.Spec.Template.Spec.Containers[0].Args = args
		_, err = api.ReplicaSets("fleet").Update(ctx, rs, metav1.UpdateOptions{})
		require.NoError(t, err)
		list, err := pods.List(ctx, metav1.ListOptions{LabelSelector: "app.kubernetes.io/name=" + identityService})
		require.NoError(t, err)
		require.NotEmpty(t, list.Items)
		for i := range list.Items {
			list.Items[i].Spec.Containers[0].Args = args
			_, err = pods.Update(ctx, &list.Items[i], metav1.UpdateOptions{})
			require.NoError(t, err)
		}
	}
	f.judge("pod template differs from verified chart")
}

// Repeating install on a live console must not close it for a mistyped file or for a pod
// that is being replaced.
func TestProviderRecheckKeepsALiveConsole(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	t.Run("mistyped input", func(t *testing.T) {
		for _, flag := range []string{"--console-ca", "--builtin-ca"} {
			f := newRolloutFixture(t, h)
			f.judge("")
			writes := len(f.writes)
			crt, _, err := certutil.GenerateSelfSignedCertKey("other.example.org", nil, nil)
			require.NoError(t, err)
			wrong := t.TempDir() + "/ca"
			require.NoError(t, os.WriteFile(wrong, crt, 0600))
			good := f.r.o
			if flag == "--console-ca" {
				f.r.o.ConsoleCA = wrong
			} else {
				f.r.o.BuiltinCA = wrong
			}
			require.ErrorContains(t, f.run(), flag)
			require.Len(t, f.writes, writes)
			require.NoError(t, f.r.exposure(t.Context(), 2))
			f.r.o = good
			f.judge("")
		}
	})
	t.Run("pod being replaced", func(t *testing.T) {
		f := newRolloutFixture(t, h)
		f.judge("")
		writes := len(f.writes)
		reads := 0
		f.k.PrependReactor("get", "deployments", func(a kt.Action) (bool, runtime.Object, error) {
			if a.(kt.GetAction).GetName() != providerService {
				return false, nil, nil
			}
			obj, err := f.k.Tracker().Get(a.GetResource(), "fleet", providerService)
			require.NoError(t, err)
			dep := obj.(*apps.Deployment).DeepCopy()
			if reads++; reads == 1 {
				dep.Status.ReadyReplicas, dep.Status.AvailableReplicas, dep.Status.UnavailableReplicas = 1, 1, 1
			}
			return true, dep, nil
		})
		require.NoError(t, f.runFor(3*time.Second))
		require.Greater(t, reads, 1)
		require.Len(t, f.writes, writes)
	})
}

// A console an earlier run completed is not this run's to take back. Whatever
// check fails, both routes stay, nothing is written and the next run passes.
func TestProviderFailedRecheckKeepsRoutes(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	for bad, want := range map[string]string{
		"adoption": "adoption", "receipt": "finalization", "awaiting": "private rollout ready",
		"one": "provider-1", "issuer": "issuer endpoint refused", "https": "Gateway HTTPS",
	} {
		t.Run(bad, func(t *testing.T) {
			f := newRolloutFixture(t, h)
			f.judge("")
			writes := len(f.writes)
			f.bad = bad
			err := f.run()
			require.ErrorContains(t, err, want)
			require.ErrorContains(t, err, "left both routes in place")
			require.False(t, err == ErrAwaitingEnrollment, "a failure passed for the planned stop")
			require.Len(t, f.writes, writes)
			require.NoError(t, f.r.exposure(t.Context(), 2))
			require.Equal(t, completedPhase, f.r.fence.lifecycle.state.Operation.Phase)
			f.bad = ""
			f.judge("")
			require.Len(t, f.writes, writes)
		})
	}
	t.Run("unreadable route", func(t *testing.T) {
		f := newRolloutFixture(t, h)
		f.judge("")
		writes := len(f.writes)
		// inspect and start each read the route first. Fail only run's own read.
		reads := 0
		f.d.PrependReactor("get", "tlsroutes", func(kt.Action) (bool, runtime.Object, error) {
			if reads++; reads == 3 {
				return true, nil, apierrors.NewTooManyRequests("busy", 1)
			}
			return false, nil, nil
		})
		require.ErrorContains(t, f.run(), "dcctl changed neither route")
		require.Len(t, f.writes, writes)
		require.NoError(t, f.r.exposure(t.Context(), 2))
	})
	// Helm says deployed, but the run died before the receipt completed. That
	// publication was never verified, so a failure still closes it.
	t.Run("unfinished publication", func(t *testing.T) {
		clean := newRolloutFixture(t, h)
		clean.judge("")
		f := newRolloutFixture(t, h)
		f.cut = len(clean.writes) - 1
		require.PanicsWithValue(t, "interrupted after write", func() { _ = f.run() })
		f.cut = 0
		last, err := f.r.history(t.Context(), nil).Last(FleetManagerReleaseName)
		require.NoError(t, err)
		require.Equal(t, release.StatusDeployed, last.Info.Status)
		require.NotEqual(t, completedPhase, f.r.fence.lifecycle.state.Operation.Phase)
		f.bad = "receipt"
		f.judge("finalization")
	})
}

func TestProviderRouteRecovery(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	for mask, name := range []string{"neither", "issuer", "console", "both"} {
		t.Run(name, func(t *testing.T) {
			f := newRolloutFixture(t, h)
			f.bad = "interrupt"
			require.PanicsWithValue(t, "interrupted after write", func() { _ = f.run() })
			old := f.r.record.Operation
			for i, target := range f.r.routes {
				if mask&(1<<i) == 0 {
					require.NoError(t, f.d.Tracker().Delete(target.gvr, "fleet", target.name))
				}
			}
			if mask&2 != 0 {
				f.bad = ""
				require.ErrorContains(t, f.run(), "API audit logs")
				require.NoError(t, f.d.Tracker().Delete(tlsRouteGVR, "fleet", consoleRoute))
			}
			f.bad = "receipt"
			f.judge("finalization")
			f.bad = ""
			f.judge("")
			require.NotEqual(t, old, f.r.record.Operation)
		})
	}
	t.Run("deployed with a missing route", func(t *testing.T) {
		f := newRolloutFixture(t, h)
		f.judge("")
		old := f.r.record.Operation
		require.NoError(t, f.d.Tracker().Delete(tlsRouteGVR, "fleet", consoleRoute))
		f.judge("")
		require.NotEqual(t, old, f.r.record.Operation)
	})
	t.Run("half withdrawn deployed", func(t *testing.T) {
		f := newRolloutFixture(t, h)
		f.judge("")
		require.NoError(t, f.d.Tracker().Delete(tlsRouteGVR, "fleet", consoleRoute))
		f.bad = "receipt"
		f.judge("finalization")
		f.bad = ""
		f.judge("")
	})
}

// The API server can apply a route creation after the client has given up on it.
func TestProviderDelayedCreation(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	f := newRolloutFixture(t, h)
	committed := make(chan error, 1)
	f.d.PrependReactor("create", "tlsroutes", func(a kt.Action) (bool, runtime.Object, error) {
		if f.r.phase != providerPublishPhase {
			return false, nil, nil // server dry run
		}
		o := a.(kt.CreateAction).GetObject().(*unstructured.Unstructured).DeepCopy()
		o.SetUID("delayed")
		o.SetResourceVersion("1")
		time.AfterFunc(time.Second, func() { committed <- f.d.Tracker().Create(tlsRouteGVR, o, "fleet") })
		return true, nil, errors.New("timed out")
	})
	err := f.run()
	require.NoError(t, <-committed)
	require.ErrorContains(t, err, "acknowledgement lost")
	// Only a recorded UID permits deletion. Waiting for the late route is what lets the error name
	// it, so the operator learns that it is public. The acknowledged issuer route is closed.
	require.ErrorContains(t, err, "unacknowledged TLSRoute/"+consoleRoute)
	_, err = f.d.Tracker().Get(tlsRouteGVR, "fleet", consoleRoute)
	require.NoError(t, err)
	_, err = f.d.Tracker().Get(httpRouteGVR, "fleet", issuerRoute)
	require.True(t, apierrors.IsNotFound(err), "issuer still public")
	// Once the operator has closed it, the same request finishes.
	require.NoError(t, f.d.Tracker().Delete(tlsRouteGVR, "fleet", consoleRoute))
	f.d.ReactionChain = f.d.ReactionChain[1:]
	f.judge("")
}

func TestProviderRouteOwnership(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	for _, which := range []string{"acknowledged", "lost operation", "lost spec", "copied stamp"} {
		t.Run(which, func(t *testing.T) {
			f := newRolloutFixture(t, h)
			f.bad = "interrupt"
			require.PanicsWithValue(t, "interrupted after write", func() { _ = f.run() })
			i := 1
			if which == "acknowledged" {
				i = 0
			}
			target := f.r.routes[i]
			api := f.d.Resource(target.gvr).Namespace("fleet")
			live, e := api.Get(t.Context(), target.name, metav1.GetOptions{})
			require.NoError(t, e)
			live.SetUID("replacement")
			if which == "lost operation" {
				a := live.GetAnnotations()
				a[operationKey] = "different"
				live.SetAnnotations(a)
			}
			if which == "lost spec" {
				require.NoError(t, unstructured.SetNestedStringSlice(live.Object, []string{"elsewhere.example"}, "spec", "hostnames"))
			}
			require.NoError(t, f.d.Tracker().Update(target.gvr, live, "fleet"))
			f.bad = ""
			require.ErrorContains(t, f.run(), target.name)
			saved, e := api.Get(t.Context(), target.name, metav1.GetOptions{})
			require.NoError(t, e)
			require.EqualValues(t, "replacement", saved.GetUID())
			other := f.r.routes[1-i]
			_, e = f.d.Tracker().Get(other.gvr, "fleet", other.name)
			if i == 0 {
				require.NoError(t, e)
			} else {
				require.True(t, apierrors.IsNotFound(e))
			}
		})
	}
}

func TestProviderDeletePreconditions(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	for _, change := range []string{"uid", "version"} {
		t.Run(change, func(t *testing.T) {
			f := newRolloutFixture(t, h)
			f.judge("")
			f.d.PrependReactor("delete", "tlsroutes", func(a kt.Action) (bool, runtime.Object, error) {
				live, e := f.d.Tracker().Get(tlsRouteGVR, "fleet", consoleRoute)
				require.NoError(t, e)
				o := live.(*unstructured.Unstructured)
				if change == "uid" {
					o.SetUID("replacement")
				} else {
					o.SetResourceVersion("newer")
				}
				require.NoError(t, f.d.Tracker().Update(tlsRouteGVR, o, "fleet"))
				return false, nil, nil
			})
			require.ErrorContains(t, f.r.withdraw(t.Context()), consoleRoute+" withdrawal failed")
			_, err := f.d.Tracker().Get(tlsRouteGVR, "fleet", consoleRoute)
			require.NoError(t, err)
		})
	}
}

// A DELETE that answers success is not a withdrawal. The route is read back,
// and while it is still there the publication is not returned to private.
func TestProviderWithdrawalConfirmsTheDelete(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	f := newRolloutFixture(t, h)
	f.judge("")
	f.d.PrependReactor("delete", "tlsroutes", func(kt.Action) (bool, runtime.Object, error) {
		return true, nil, nil
	})
	before := len(f.writes)
	require.ErrorContains(t, f.r.withdraw(t.Context()), consoleRoute+" withdrawal unconfirmed")
	// The receipt records the withdrawal and the issuer route goes. No Helm
	// write follows while the console route is still there.
	require.Equal(t, []string{"update " + lifecycleName, "delete " + issuerRoute}, f.writes[before:])
	_, err := f.d.Tracker().Get(tlsRouteGVR, "fleet", consoleRoute)
	require.NoError(t, err)
}

func TestProviderGatewayBindings(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	f := newRolloutFixture(t, h)
	ctx := t.Context()
	r := f.r
	var err error
	r.trust, err = r.o.consoleTrust(r.p)
	require.NoError(t, err)
	g, err := r.gateway(ctx)
	require.NoError(t, err)
	require.NoError(t, r.backendTLS(ctx, g))
	gvr := gatewayGVR.GroupVersion().WithResource("backendtlspolicies")
	obj, e := f.d.Tracker().Get(gvr, "fleet", "identity")
	require.NoError(t, e)
	policy := obj.(*unstructured.Unstructured)
	ancestor := policy.Object["status"].(map[string]any)["ancestors"].([]any)[0].(map[string]any)
	for _, key := range []string{"group", "kind", "name", "namespace", "sectionName", "port"} {
		ref := map[string]any{"name": providerGateway, key: "wrong"}
		ancestor["ancestorRef"] = ref
		require.NoError(t, f.d.Tracker().Update(gvr, policy, "fleet"))
		require.ErrorContains(t, r.backendTLS(ctx, g), "BackendTLSPolicy", key)
	}
	ancestor["ancestorRef"] = map[string]any{"name": providerGateway}
	require.NoError(t, f.d.Tracker().Update(gvr, policy, "fleet"))
	require.NoError(t, r.backendTLS(ctx, g))
	refs, _, _ := unstructured.NestedSlice(policy.Object, "spec", "validation", "caCertificateRefs")
	cms := f.k.CoreV1().ConfigMaps("fleet")
	cm, err := cms.Get(ctx, refs[0].(map[string]any)["name"].(string), metav1.GetOptions{})
	require.NoError(t, err)
	frozen := cm.Immutable
	// Inject customer-side changes outside dcctl's write recorder. A
	// replacement with the same CA must still fail the pinned version.
	configs := v1.SchemeGroupVersion.WithResource("configmaps")
	original := cm.DeepCopy()
	cm.Immutable = nil
	require.NoError(t, f.k.Tracker().Update(configs, cm, "fleet"))
	require.ErrorContains(t, r.backendTLS(ctx, g), "BackendTLSPolicy")
	cm.Immutable = frozen
	cm.UID = "replacement"
	require.NoError(t, f.k.Tracker().Update(configs, cm, "fleet"))
	require.ErrorContains(t, r.backendTLS(ctx, g), "BackendTLSPolicy")
	require.NoError(t, f.k.Tracker().Update(configs, original, "fleet"))
	r.policyCA = "" // the repaired ConfigMap is a new version, and a run accepts only one
	require.NoError(t, r.backendTLS(ctx, g))
	gw := rolloutGateway()
	tls := gw.Object["spec"].(map[string]any)["listeners"].([]any)[1].(map[string]any)["tls"].(map[string]any)
	tls["certificateRefs"] = []any{map[string]any{"name": "fleet-identity-tls", "namespace": "other"}}
	require.NoError(t, f.d.Tracker().Update(gatewayGVR, gw, "fleet"))
	require.ErrorContains(t, f.run(), "fleet-identity-tls")
	require.Empty(t, f.writes)
}

type providerSecretRequests struct {
	typed.SecretInterface
	observe func(context.Context)
}

func (s providerSecretRequests) Create(ctx context.Context, obj *v1.Secret, _ metav1.CreateOptions) (*v1.Secret, error) {
	s.observe(ctx)
	return obj, nil
}

func (s providerSecretRequests) Update(ctx context.Context, obj *v1.Secret, _ metav1.UpdateOptions) (*v1.Secret, error) {
	s.observe(ctx)
	return obj, nil
}

func TestProviderBoundedWrites(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	f := newRolloutFixture(t, h)
	type key struct{}
	work, cancel := context.WithCancel(context.WithValue(t.Context(), key{}, "work"))
	defer cancel()
	claim := f.r.fence.claim
	claim.cancelWorkOnLoss(cancel)
	seen := 0
	check := func(ctx context.Context) {
		seen++
		require.Equal(t, "work", ctx.Value(key{}))
		deadline, ok := ctx.Deadline()
		require.True(t, ok)
		require.LessOrEqual(t, time.Until(deadline), providerRequestLimit)
		require.Less(t, providerRequestLimit, claimLeaseDuration/3)
	}
	old := &v1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "record", UID: "record", ResourceVersion: "1"}}
	api := revisionSecrets{SecretInterface: providerSecretRequests{observe: check}, claim: claim, work: work, expected: old}
	_, err := api.Create(context.Background(), old, metav1.CreateOptions{})
	require.NoError(t, err)
	_, err = api.Update(context.Background(), old, metav1.UpdateOptions{})
	require.NoError(t, err)
	require.Equal(t, 2, seen)
	require.NoError(t, providerWrite(work, claim, "test", func(ctx context.Context) error {
		check(ctx)
		claim.setLost(ErrClaimLost)
		require.ErrorIs(t, ctx.Err(), context.Canceled)
		return nil
	}))
	require.Error(t, providerWrite(work, claim, "test", func(context.Context) error { t.Fatal("write after loss"); return errors.New("lost") }))
}

func TestProviderFinalInventoryNeedsBothRoutes(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	for i, name := range []string{issuerRoute, consoleRoute} {
		t.Run(name, func(t *testing.T) {
			f := newRolloutFixture(t, h)
			target := f.r.routes[i]
			removed := false
			f.d.PrependReactor("get", target.gvr.Resource, func(a kt.Action) (bool, runtime.Object, error) {
				if !removed && f.r.phase == providerPublishPhase && f.r.last.Info.Status == "deployed" {
					require.NoError(t, f.d.Tracker().Delete(target.gvr, "fleet", name))
					removed = true
				}
				return false, nil, nil
			})
			f.judge(name)
			require.True(t, removed)
			require.NotEqual(t, completedPhase, f.r.fence.lifecycle.state.Operation.Phase)
		})
	}
}

func TestProviderWithdrawalBeforePreflight(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	f := newRolloutFixture(t, h)
	f.judge("")
	ctx := t.Context()
	// Crash after the console delete, before the issuer delete.
	f.d.PrependReactor("delete", "httproutes", func(kt.Action) (bool, runtime.Object, error) {
		panic("interrupted withdrawal")
	})
	require.PanicsWithValue(t, "interrupted withdrawal", func() { _ = f.r.withdraw(ctx) })
	f.d.ReactionChain = f.d.ReactionChain[1:]
	require.NoError(t, f.r.fence.claim.ReleaseChecked(ctx))
	_, err := f.d.Tracker().Get(httpRouteGVR, "fleet", issuerRoute)
	require.NoError(t, err)
	ns, err := f.k.CoreV1().Namespaces().Get(ctx, "fleet", metav1.GetOptions{})
	require.NoError(t, err)
	delete(ns.Annotations, providerPolicyAttestation)
	require.NoError(t, f.k.Tracker().Update(v1.SchemeGroupVersion.WithResource("namespaces"), ns, ""))
	f.k.PrependReactor("list", "storageclasses", func(kt.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("storage offline")
	})
	f.k.PrependReactor("*", "secrets", func(kt.Action) (bool, runtime.Object, error) {
		t.Fatal("withdrawal depended on Helm or database credentials")
		return false, nil, nil
	})
	setPinTestStamp(t, "v2.0.0", "")
	o := ProviderInstallOptions{ProviderOptions: ProviderOptions{Namespace: "fleet", Context: h.o.Context, Request: h.o.Request}}
	retry := func() error {
		return installProvider(ctx, o, io.Discard, func(string) (providerInstallCluster, error) { return f.r.c, nil })
	}
	o.DryRun = true
	require.Error(t, retry())
	_, err = f.d.Tracker().Get(httpRouteGVR, "fleet", issuerRoute)
	require.NoError(t, err)
	o.DryRun = false
	require.ErrorContains(t, retry(), "broker storage")
	_, err = f.d.Tracker().Get(httpRouteGVR, "fleet", issuerRoute)
	require.True(t, apierrors.IsNotFound(err), "issuer still public")
}

// Replay each durable boundary from the first route POST through receipt
// completion or rollback. Only the API, original selectors and lease remain.
func TestProviderPublicationBeforePreflight(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	for _, failure := range []string{"", "last"} {
		sample := newRolloutFixture(t, h)
		sample.bad = failure
		if failure == "" {
			sample.judge("")
		} else {
			sample.judge("final check failed")
		}
		publishing := false
		for i, write := range sample.writes {
			publishing = publishing || write == "create "+issuerRoute
			if !publishing {
				continue
			}
			t.Run(fmt.Sprintf("%s-cut-%02d-%s", failure, i, write), func(t *testing.T) {
				f := newRolloutFixture(t, h)
				f.bad, f.cut = failure, i+1
				require.PanicsWithValue(t, "interrupted after write", func() { _ = f.run() })
				f.cut = 0
				ctx := t.Context()
				chain := f.k.ReactionChain
				require.NoError(t, f.r.fence.claim.ReleaseChecked(ctx))
				ns, err := f.k.CoreV1().Namespaces().Get(ctx, "fleet", metav1.GetOptions{})
				require.NoError(t, err)
				delete(ns.Annotations, providerPolicyAttestation)
				require.NoError(t, f.k.Tracker().Update(v1.SchemeGroupVersion.WithResource("namespaces"), ns, ""))
				f.k.PrependReactor("list", "storageclasses", func(kt.Action) (bool, runtime.Object, error) {
					return true, nil, errors.New("storage offline")
				})
				f.k.PrependReactor("*", "secrets", func(kt.Action) (bool, runtime.Object, error) {
					t.Fatal("recovery required Helm or database credentials")
					return false, nil, nil
				})
				o := ProviderInstallOptions{ProviderOptions: ProviderOptions{Namespace: "fleet", Context: h.o.Context, Request: h.o.Request}}
				synctest.Test(t, func(t *testing.T) {
					err = installProvider(t.Context(), o, io.Discard, func(string) (providerInstallCluster, error) { return f.r.c, nil })
				})
				completed := failure == "" && i == len(sample.writes)-1
				for _, target := range f.r.routes {
					_, e := f.d.Tracker().Get(target.gvr, "fleet", target.name)
					if write == "create "+target.name {
						require.NoError(t, e, "deleted route without durable acknowledgement")
						require.ErrorContains(t, err, "API audit logs")
					} else if completed {
						require.NoError(t, e, "withdrew verified installation")
					} else {
						require.True(t, apierrors.IsNotFound(e), "%s still public after %v", target.name, err)
					}
				}
				if write != "create "+issuerRoute && write != "create "+consoleRoute {
					require.ErrorContains(t, err, "broker storage")
					require.ErrorContains(t, err, "NetworkPolicy enforcement")
				}
				// With the prerequisites back, the same request must still finish.
				f.k.ReactionChain = chain
				ns.Annotations[providerPolicyAttestation] = "true"
				require.NoError(t, f.k.Tracker().Update(v1.SchemeGroupVersion.WithResource("namespaces"), ns, ""))
				for _, target := range f.r.routes {
					if write == "create "+target.name {
						require.NoError(t, f.d.Tracker().Delete(target.gvr, "fleet", target.name))
					}
				}
				f.bad = ""
				f.judge("")
			})
		}
		require.True(t, publishing)
	}
}

// The command compares the planned stop with ==, so it must arrive unwrapped from a private rollout,
// on the first run and on a repeat, and never unaccompanied once something else went wrong.
func TestProviderAwaitingEnrollment(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	f := newRolloutFixture(t, h)
	var out strings.Builder
	deploy := func() error {
		out.Reset()
		return f.r.report(&out, f.run())
	}
	f.bad = "awaiting"
	for range 2 {
		require.True(t, deploy() == ErrAwaitingEnrollment)
		require.Equal(t, providerPrivatePhase, f.r.phase)
		require.Empty(t, out.String())
	}
	f.bad = ""
	f.judge("")
	// A published console whose receipt vanished is a failure, not the planned stop.
	f.bad = "awaiting"
	err := deploy()
	require.ErrorIs(t, err, ErrAwaitingEnrollment)
	require.False(t, err == ErrAwaitingEnrollment)
}

func TestProviderPolicyLossBeforeWithdrawal(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	f := newRolloutFixture(t, h)
	f.afterOpen = func() {
		ns, err := f.k.CoreV1().Namespaces().Get(t.Context(), "fleet", metav1.GetOptions{})
		require.NoError(t, err)
		delete(ns.Annotations, providerPolicyAttestation)
		require.NoError(t, f.k.Tracker().Update(v1.SchemeGroupVersion.WithResource("namespaces"), ns, ""))
	}
	require.ErrorIs(t, f.run(), errTarget)
	for _, target := range f.r.routes {
		_, err := f.d.Tracker().Get(target.gvr, "fleet", target.name)
		require.True(t, apierrors.IsNotFound(err), "%s still public", target.name)
	}
}

func TestProviderCrashBeforeWithdrawalIntent(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	f := newRolloutFixture(t, h)
	f.bad = "last"
	f.k.PrependReactor("update", "configmaps", func(a kt.Action) (bool, runtime.Object, error) {
		cm := a.(kt.UpdateAction).GetObject().(*v1.ConfigMap)
		var receipt providerReceipt
		require.NoError(t, json.Unmarshal([]byte(cm.Data[lifecycleKey]), &receipt))
		if receipt.Operation.Phase == "withdrawing" {
			panic("verification failed before intent")
		}
		return false, nil, nil
	})
	require.PanicsWithValue(t, "verification failed before intent", func() { _ = f.run() })
	f.k.ReactionChain = f.k.ReactionChain[1:]
	require.Equal(t, "publishing", f.r.fence.lifecycle.state.Operation.Phase)
	require.NoError(t, f.r.fence.claim.ReleaseChecked(t.Context()))
	for _, target := range f.r.routes {
		_, err := f.d.Tracker().Get(target.gvr, "fleet", target.name)
		require.NoError(t, err)
	}

	// Valid plan, storage and policy. An unavailable database must only
	// matter after withdrawal. Stop at the database CA check before dialing.
	t.Setenv("PGSSLROOTCERT", "")
	connect := func(string) (providerInstallCluster, error) { return f.r.c, nil }
	wrong := h.o
	wrong.Request = "different"
	require.ErrorContains(t, installProvider(t.Context(), wrong, io.Discard, connect), "provider install --request "+h.o.Request)
	for _, target := range f.r.routes {
		_, err := f.d.Tracker().Get(target.gvr, "fleet", target.name)
		require.NoError(t, err)
	}
	require.ErrorIs(t, installProvider(t.Context(), h.o, io.Discard, connect), errProviderDB)
	for _, target := range f.r.routes {
		_, err := f.d.Tracker().Get(target.gvr, "fleet", target.name)
		require.True(t, apierrors.IsNotFound(err), "%s still public", target.name)
	}
	// A subsequent healthy rollout must still reconcile the Helm revision.
	t.Setenv("PGSSLROOTCERT", h.o.BuiltinCA)
	f.bad = ""
	f.judge("")
}
