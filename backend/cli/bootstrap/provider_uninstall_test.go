// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/release"
	apps "k8s.io/api/apps/v1"
	v1 "k8s.io/api/core/v1"
	discovery "k8s.io/api/discovery/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	kt "k8s.io/client-go/testing"
)

// Mirror foreground garbage collection into the fixture's separate typed
// tracker. Never simulate deletion of the claim or any generated Secret.
func publishedForRemoval(t *testing.T) *rolloutFixture {
	t.Helper()
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	f := newRolloutFixture(t, h)
	f.judge("")
	f.removalController()
	return f
}

func (f *rolloutFixture) removalController() {
	t := f.t
	f.writes = nil
	r := f.r
	r.o.Operation, r.o.Request, r.o.TemporaryFile = "uninstall", "remove-1", ""
	r.verify = func(ctx context.Context, final bool) error {
		f.final = final
		run, key, _, err := r.custody(ctx)
		if err != nil {
			return err
		}
		if err = run.publish(ctx, key); err != nil {
			return err
		}
		return r.checkSessionKey(ctx, run.s)
	}
	f.d.PrependReactor("delete", "*", func(a kt.Action) (bool, runtime.Object, error) {
		gvr := a.GetResource()
		del := a.(kt.DeleteAction)
		name := del.GetName()
		if name == issuerRoute || name == consoleRoute {
			return false, nil, nil
		}
		obj, err := f.d.Tracker().Get(gvr, "fleet", name)
		require.NoError(t, err)
		u := obj.(*unstructured.Unstructured)
		pre := del.GetDeleteOptions().Preconditions
		require.NotNil(t, pre)
		require.Equal(t, u.GetUID(), *pre.UID)
		require.Equal(t, u.GetResourceVersion(), *pre.ResourceVersion)
		require.Equal(t, "delete "+u.GetKind()+"/"+name, r.fence.lifecycle.state.Operation.Pending)
		require.Equal(t, providerPrivatePhase, r.phase)
		require.NoError(t, f.d.Tracker().Delete(gvr, "fleet", name))
		k := f.k.Tracker()
		switch u.GetKind() {
		case "Deployment":
			require.NoError(t, k.Delete(gvr, "fleet", name))
			require.NoError(t, k.Delete(apps.SchemeGroupVersion.WithResource("replicasets"), "fleet", name+"-rs"))
			require.NoError(t, k.Delete(discovery.SchemeGroupVersion.WithResource("endpointslices"), "fleet", name+"-slice"))
			prefix := "provider"
			if name == identityService {
				prefix = "user-management"
			}
			for i := range 2 {
				require.NoError(t, k.Delete(v1.SchemeGroupVersion.WithResource("pods"), "fleet", fmt.Sprintf("%s-%d", prefix, i)))
			}
		case "StatefulSet":
			require.NoError(t, k.Delete(gvr, "fleet", name))
			require.NoError(t, k.Delete(v1.SchemeGroupVersion.WithResource("pods"), "fleet", brokerService+"-0"))
		case "Service", "ConfigMap":
			if name != brokerService || u.GetKind() == "ConfigMap" {
				require.NoError(t, k.Delete(gvr, "fleet", name))
			}
		}
		f.writes = append(f.writes, "delete "+name)
		if f.bad == "lost private delete" {
			f.bad = ""
			return true, nil, errors.New(providerDryRunCanary)
		}
		return true, nil, nil
	})
}

func (f *rolloutFixture) sessionController() {
	r := f.r
	prependFakeReactor(&f.k.Fake, "create", "secrets", func(a kt.Action) (bool, runtime.Object, error) {
		sec := a.(kt.CreateAction).GetObject().(*v1.Secret)
		if sec.Name != r.img.browser() {
			return false, nil, nil
		}
		sec.UID = types.UID(sec.Name)
		sec.Namespace, sec.ResourceVersion = "fleet", "1"
		return true, sec, f.k.Tracker().Add(sec)
	})
}

func (f *rolloutFixture) remove() error {
	ctx := f.t.Context()
	if err := f.r.inspect(ctx); err != nil {
		return err
	}
	return f.r.uninstall(ctx)
}

func TestProviderUninstallRetainAndReattach(t *testing.T) {
	ctx := t.Context()
	f := publishedForRemoval(t)
	r := f.r
	require.NoError(t, f.remove())
	var out strings.Builder
	require.NoError(t, r.report(&out, nil))
	for _, item := range append([]string{brokerClaim, reservationName, lifecycleName, r.p.Identity.Database, r.p.Fleet.Database, "escrow"}, providerOutputs...) {
		require.Contains(t, out.String(), item)
	}
	require.True(t, observerRelease(r.last, r.p.Namespace))
	require.Equal(t, release.StatusPendingUpgrade, r.last.Info.Status)
	require.Equal(t, completedPhase, r.fence.lifecycle.state.Operation.Phase)
	require.Len(t, r.fence.lifecycle.state.Objects, len(providerOutputs)+1)
	f.writes = nil
	require.NoError(t, f.remove())
	require.Empty(t, f.writes)
	r.o.Operation, r.o.Request = "", "attach-1"
	require.NoError(t, r.inspect(ctx))
	require.NoError(t, r.checkRetained(ctx))
	require.NotEqual(t, "fleet-browser", r.img.browser())
	require.Contains(t, r.phases[providerPrivatePhase].manifest, r.img.browser())
	require.Contains(t, r.phases[providerIdentityPhase].manifest, "/data/session-")
	f.sessionController()
	require.NoError(t, r.attach(ctx))
	api := f.k.CoreV1().Secrets("fleet")
	old, err := api.Get(ctx, "fleet-browser", metav1.GetOptions{})
	require.NoError(t, err)
	now, err := api.Get(ctx, r.img.browser(), metav1.GetOptions{})
	require.NoError(t, err)
	require.True(t, string(old.Data["cookie-key"]) != string(now.Data["cookie-key"]))
	// Resume from the durable key creation. Simulate controller activity
	// only once staging begins, after the offline proof.
	restored := false
	external := r.external
	r.external = func(ctx context.Context, g gatewayProof, n int) error {
		if r.started && !restored {
			restored = true
			f.workloads()
		}
		return external(ctx, g, n)
	}
	require.NoError(t, r.inspect(ctx))
	require.NoError(t, r.run(ctx))
	require.True(t, restored)
	require.Equal(t, providerPublishPhase, r.phase)
	require.Equal(t, completedPhase, r.fence.lifecycle.state.Operation.Phase)
	require.Equal(t, types.UID("pvc"), r.fence.lifecycle.state.Objects["PersistentVolumeClaim/"+brokerClaim])
	require.Equal(t, now.UID, r.fence.lifecycle.state.Objects["Secret/"+now.Name])

	// Upgrade and rotation do not carry a reattached lineage's session and
	// origin yet. Both refuse it before any write, with traffic left alone.
	attached := r.o
	before := len(f.writes)
	o := ProviderRotateOptions{ProviderInstallOptions: attached, Credential: "signing"}
	o.Request, o.Operation = "rotate-after-attach", "rotate"
	r.o = o.ProviderInstallOptions
	x := &rotationRun{o: o, r: r, checkDB: func(context.Context, bool) error { return errors.New("unexpected database call") }}
	err = x.inspect(ctx)
	require.ErrorContains(t, err, "already records completed provider install request attach-1")
	require.Len(t, f.writes, before)
	r.o = attached
	err = f.upgrade("upgrade-after-attach", r.img, nil, f.upgradeDB)
	require.ErrorIs(t, err, errReceipt)
	require.Len(t, f.writes, before)
	for _, route := range []struct {
		gvr  schema.GroupVersionResource
		name string
	}{{httpRouteGVR, issuerRoute}, {tlsRouteGVR, consoleRoute}} {
		_, err = f.d.Tracker().Get(route.gvr, "fleet", route.name)
		require.NoError(t, err, route.name)
	}
}

func TestProviderUninstallResume(t *testing.T) {
	for _, stop := range []string{"publishing", "withdrawing", "private", "lost private delete", "preparing", completedPhase} {
		t.Run(stop, func(t *testing.T) {
			f := publishedForRemoval(t)
			if stop == "lost private delete" {
				f.bad = stop
				err := f.remove()
				require.Error(t, err)
				require.NotContains(t, err.Error(), providerDryRunCanary)
			} else {
				interrupted := false
				prependFakeReactor(&f.k.Fake, "update", "configmaps", func(a kt.Action) (bool, runtime.Object, error) {
					var s providerReceipt
					require.NoError(t, json.Unmarshal([]byte(a.(kt.UpdateAction).GetObject().(*v1.ConfigMap).Data[lifecycleKey]), &s))
					if !interrupted && s.Operation.Phase == stop {
						interrupted = true
						_, _, _ = f.record(a)
						return true, nil, errors.New(providerDryRunCanary)
					}
					return false, nil, nil
				})
				require.ErrorIs(t, f.remove(), errReceipt)
				require.True(t, interrupted)
			}
			require.NoError(t, f.remove())
			require.Equal(t, providerObserverPhase, f.r.phase)
			require.Equal(t, completedPhase, f.r.fence.lifecycle.state.Operation.Phase)
		})
	}
}

func TestProviderUninstallRefusesBeforeWrite(t *testing.T) {
	for _, bad := range []string{"foreign", "wrong escrow", "old pod", "unlabelled pod", "claim policy"} {
		t.Run(bad, func(t *testing.T) {
			f := publishedForRemoval(t)
			r := f.r
			switch bad {
			case "foreign", "claim policy":
				gvr := apps.SchemeGroupVersion.WithResource("statefulsets")
				obj, err := f.d.Tracker().Get(gvr, "fleet", brokerService)
				require.NoError(t, err)
				u := obj.(*unstructured.Unstructured)
				if bad == "foreign" {
					u.SetUID("foreign")
				} else {
					require.NoError(t, unstructured.SetNestedField(u.Object, "Delete", "spec", "persistentVolumeClaimRetentionPolicy", "whenDeleted"))
				}
				require.NoError(t, f.d.Tracker().Update(gvr, u, "fleet"))
			case "wrong escrow":
				r.o.Escrow += ".other"
				_, _, err := providerEscrow(r.o.Escrow, r.o.PassphraseFile, r.p.binding(), true)
				require.NoError(t, err)
			case "unlabelled pod":
				require.NoError(t, f.k.Tracker().Add(&v1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "old", Namespace: "fleet"}}))
			case "old pod":
				require.NoError(t, f.k.Tracker().Add(&v1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "old", Namespace: "fleet", Labels: map[string]string{"app.kubernetes.io/name": identityService}}, Status: v1.PodStatus{Phase: v1.PodRunning}}))
			}
			require.Error(t, f.remove())
			require.Empty(t, f.writes)
			require.NoError(t, r.exposure(t.Context(), 2))
		})
	}
}

// Foreground deletion lets the garbage collector take anything a deleted
// controller owns. A retained Secret, claim or lifecycle record that has
// gained an owner reference would go with it, the escrow key seed included,
// so uninstall refuses before its first deletion and again before each one.
func TestProviderUninstallRefusesOwnedRetainedObjects(t *testing.T) {
	owner := []metav1.OwnerReference{{APIVersion: "apps/v1", Kind: "Deployment", Name: providerService, UID: "provider"}}
	// Edit through the tracker: these are another controller's writes.
	own := func(t *testing.T, f *rolloutFixture, kind, name string) {
		t.Helper()
		gvr := v1.SchemeGroupVersion.WithResource(strings.ToLower(kind) + "s")
		obj, err := f.k.Tracker().Get(gvr, "fleet", name)
		require.NoError(t, err)
		m, err := meta.Accessor(obj)
		require.NoError(t, err)
		m.SetOwnerReferences(owner)
		require.NoError(t, f.k.Tracker().Update(gvr, obj, "fleet"))
	}
	deployments := apps.SchemeGroupVersion.WithResource("deployments")
	for _, tc := range []struct{ kind, name string }{
		{"Secret", "fleet-provider-intent"},
		{"Secret", providerRoot},
		{"Secret", "fleet-tls"},
		{"Secret", "fleet-provider-operator"},
		{"ConfigMap", lifecycleName},
		{"ConfigMap", reservationName},
		{"PersistentVolumeClaim", brokerClaim},
	} {
		t.Run(tc.kind+"/"+tc.name, func(t *testing.T) {
			f := publishedForRemoval(t)
			own(t, f, tc.kind, tc.name)
			f.writes = nil
			require.Error(t, f.remove())
			require.Empty(t, f.writes)
			_, err := f.d.Tracker().Get(deployments, "fleet", providerService)
			require.NoError(t, err)
		})
	}
	t.Run("owned after withdrawal", func(t *testing.T) {
		f := publishedForRemoval(t)
		owned := false
		f.d.PrependReactor("delete", "*", func(a kt.Action) (bool, runtime.Object, error) {
			if name := a.(kt.DeleteAction).GetName(); (name == issuerRoute || name == consoleRoute) && !owned {
				owned = true
				own(t, f, "Secret", "fleet-provider-intent")
			}
			return false, nil, nil
		})
		require.ErrorContains(t, f.remove(), "Secret/fleet-provider-intent")
		require.True(t, owned)
		for _, name := range []string{providerService, identityService} {
			_, err := f.d.Tracker().Get(deployments, "fleet", name)
			require.NoError(t, err, name)
		}
	})
}

func TestProviderUninstallRefusesOwnedFinalizer(t *testing.T) {
	f := publishedForRemoval(t)
	require.NoError(t, f.k.Tracker().Add(&v1.Secret{ObjectMeta: metav1.ObjectMeta{
		Name: "fleet-provider-finalizer", Namespace: "fleet",
		OwnerReferences: []metav1.OwnerReference{{Kind: "TLSRoute", Name: consoleRoute, UID: f.r.record.UID[1]}},
	}}))
	require.ErrorContains(t, f.remove(), "Secret/fleet-provider-finalizer")
	require.Empty(t, f.writes)
}

// Recovery checks the original plan but needs no escrow or database access.
func TestProviderUninstallWithdrawalBeforePreflight(t *testing.T) {
	f := publishedForRemoval(t)
	ctx := t.Context()
	// Crash after the console delete, before the issuer delete.
	f.d.PrependReactor("delete", "httproutes", func(kt.Action) (bool, runtime.Object, error) {
		panic("interrupted withdrawal")
	})
	require.PanicsWithValue(t, "interrupted withdrawal", func() { _ = f.remove() })
	f.d.ReactionChain = f.d.ReactionChain[1:]
	require.NoError(t, f.r.fence.claim.ReleaseChecked(ctx))
	require.Equal(t, "withdrawing", f.r.fence.lifecycle.state.Operation.Phase)
	_, err := f.d.Tracker().Get(httpRouteGVR, "fleet", issuerRoute)
	require.NoError(t, err)
	_, err = f.d.Tracker().Get(tlsRouteGVR, "fleet", consoleRoute)
	require.True(t, apierrors.IsNotFound(err))
	o := ProviderInstallOptions{ProviderOptions: ProviderOptions{Namespace: "fleet", Context: f.r.o.Context, Request: "other-1", Plan: f.r.o.Plan}}
	retry := func() error {
		return uninstallProvider(ctx, o, io.Discard, func(string) (providerInstallCluster, error) { return f.r.c, nil })
	}
	// Another request neither closes nor takes over the recorded withdrawal.
	require.ErrorContains(t, retry(), "open provider uninstall request remove-1")
	o.Request = "remove-1"
	bad := o
	bad.Context = ""
	require.ErrorIs(t, uninstallProvider(ctx, bad, io.Discard, nil), errTarget)
	bad.Context, bad.Namespace = o.Context, "dc-fleet"
	require.ErrorContains(t, uninstallProvider(ctx, bad, io.Discard, nil), "namespace dc-fleet")
	require.ErrorContains(t, o.recoverPublication(ctx, f.r.c, f.r.p), "open provider uninstall request remove-1")
	_, err = f.d.Tracker().Get(httpRouteGVR, "fleet", issuerRoute)
	require.NoError(t, err)
	require.Error(t, retry())
	_, err = f.d.Tracker().Get(httpRouteGVR, "fleet", issuerRoute)
	require.True(t, apierrors.IsNotFound(err), "issuer still public")
}

// The guide tells an operator to delete a verified route by hand when dcctl
// cannot close it. The uninstall that follows must accept that.
func TestProviderUninstallAfterManualClosure(t *testing.T) {
	for name, closed := range map[string][]int{"issuer": {0}, "console": {1}, "both": {0, 1}} {
		t.Run(name, func(t *testing.T) {
			f := publishedForRemoval(t)
			for _, i := range closed {
				target := f.r.routes[i]
				require.NoError(t, f.d.Tracker().Delete(target.gvr, "fleet", target.name))
			}
			require.NoError(t, f.remove())
			for _, target := range f.r.routes {
				_, err := f.d.Tracker().Get(target.gvr, "fleet", target.name)
				require.True(t, apierrors.IsNotFound(err), target.name)
			}
			require.Equal(t, completedPhase, f.r.fence.lifecycle.state.Operation.Phase)
		})
	}
}

func TestProviderUninstallUnacknowledgedRoute(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	for _, foreign := range []bool{false, true} {
		t.Run(fmt.Sprintf("foreign=%t", foreign), func(t *testing.T) {
			f := newRolloutFixture(t, h)
			f.bad = "interrupt" // TLSRoute exists, but its UID has no acknowledgement.
			require.PanicsWithValue(t, "interrupted after write", func() { _ = f.run() })
			require.NoError(t, f.r.fence.claim.ReleaseChecked(t.Context()))
			require.Empty(t, f.r.fence.lifecycle.state.Operation.Withdrawal.UID[1])
			if foreign {
				obj, err := f.d.Tracker().Get(tlsRouteGVR, "fleet", consoleRoute)
				require.NoError(t, err)
				obj.(*unstructured.Unstructured).SetLabels(nil)
				require.NoError(t, f.d.Tracker().Update(tlsRouteGVR, obj, "fleet"))
			}
			o := ProviderInstallOptions{ProviderOptions: ProviderOptions{Namespace: "fleet", Context: h.o.Context, Request: "remove-1", Plan: h.o.Plan}}
			var err error
			synctest.Test(t, func(t *testing.T) {
				err = uninstallProvider(t.Context(), o, io.Discard, func(string) (providerInstallCluster, error) { return f.r.c, nil })
			})
			require.ErrorContains(t, err, "open provider install request "+h.o.Request)
			_, e := f.d.Tracker().Get(httpRouteGVR, "fleet", issuerRoute)
			require.NoError(t, e)
			_, e = f.d.Tracker().Get(tlsRouteGVR, "fleet", consoleRoute)
			require.NoError(t, e)
			require.ErrorContains(t, h.o.recoverPublication(t.Context(), f.r.c, h.p), "API audit logs")
		})
	}
}

func TestSessionBrowserKeyIgnoresRotationGenerations(t *testing.T) {
	require.True(t, sessionBrowserKey("Secret/fleet-browser-7"))
	require.True(t, sessionBrowserKey("Secret/fleet-browser-12"))
	generation := "Secret/" + providerGenerations{"fleet-browser": "rotate-1"}.name("fleet-browser")
	for _, key := range []string{generation, "Secret/fleet-browser", "Secret/fleet-browser-", "Secret/fleet-browser-07", "Secret/fleet-browser-123456789012345678901234", "Secret/fleet-auth-3"} {
		require.False(t, sessionBrowserKey(key), key)
	}
	s := providerReceipt{Objects: map[string]types.UID{generation: "g", "Secret/fleet-browser-7": "s"}}
	require.Contains(t, s.outputs(), "fleet-browser-7")
	require.NotContains(t, s.outputs(), strings.TrimPrefix(generation, "Secret/"))
}

func TestProviderOpeningWithdrawal(t *testing.T) {
	f := publishedForRemoval(t)
	r, ctx := f.r, t.Context()
	require.NoError(t, f.d.Tracker().Delete(httpRouteGVR, "fleet", issuerRoute))
	f.cut = 2 // pending Helm guard, then the opening receipt
	require.PanicsWithValue(t, "interrupted after write", func() { _ = f.remove() })
	require.NoError(t, r.fence.claim.ReleaseChecked(ctx))
	o, wrong := r.o, r.p
	wrong.Project = "another"
	o.Plan = providerInstallTestOptions(t, wrong).Plan
	var out strings.Builder
	require.ErrorContains(t, uninstallProvider(ctx, o, &out, func(string) (providerInstallCluster, error) { return r.c, nil }), "plan does not match")
	require.Contains(t, out.String(), "namespace fleet")
	retry := func() error { return r.o.recoverPublication(ctx, r.c, r.p) }
	for _, name := range []string{helmReleaseSecretName(FleetManagerReleaseName, r.last.Version), "fleet-provider-operator", "fleet-tls", providerRoot} {
		obj, err := f.k.Tracker().Get(secretsResource, "fleet", name)
		require.NoError(t, err)
		owned := obj.(*v1.Secret).DeepCopy()
		owned.OwnerReferences = []metav1.OwnerReference{{Kind: "TLSRoute", Name: consoleRoute, UID: r.record.UID[1]}}
		require.NoError(t, f.k.Tracker().Update(secretsResource, owned, "fleet"))
		require.ErrorContains(t, retry(), name)
		require.NoError(t, f.k.Tracker().Update(secretsResource, obj, "fleet"))
	}
	_, err := f.d.Tracker().Get(tlsRouteGVR, "fleet", consoleRoute)
	require.NoError(t, err)
	require.NoError(t, retry())
	require.NoError(t, r.fence.acquire(ctx, o.Context))
	require.NoError(t, f.handoff("uninstall", o.Request))
	f.editReceipt(func(_ *v1.ConfigMap, s *providerReceipt) { s.Schema = 1 })
	require.ErrorContains(t, f.remove(), "manual removal")
}
