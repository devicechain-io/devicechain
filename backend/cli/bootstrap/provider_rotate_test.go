// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/stretchr/testify/require"
	apps "k8s.io/api/apps/v1"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	kt "k8s.io/client-go/testing"
	certutil "k8s.io/client-go/util/cert"
)

func TestProviderRotateRefusesBeforeWithdrawal(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	f := newRolloutFixture(t, h)
	f.judge("")
	o := ProviderRotateOptions{ProviderInstallOptions: h.o, Credential: "identity-db", CandidateSecret: "candidate"}
	o.Request = "rotate-db"
	yes := true
	candidate := &v1.Secret{ObjectMeta: metav1.ObjectMeta{Name: o.CandidateSecret, Namespace: "fleet", UID: "candidate"}, Immutable: &yes, Data: map[string][]byte{"plan": []byte(h.p.digest()), "request": []byte(o.Request), "candidate": []byte("short")}}
	require.NoError(t, f.k.Tracker().Add(candidate))
	check := func(t *testing.T, want string) {
		writes := len(f.writes)
		x := &rotationRun{r: f.r, o: o, checkDB: func(context.Context, bool) error { return errors.New("unexpected database call") }}
		err := x.inspect(t.Context())
		require.ErrorContains(t, err, want)
		require.NotContains(t, err.Error(), providerDryRunCanary)
		require.Len(t, f.writes, writes)
		require.NoError(t, f.r.exposure(t.Context(), 2))
	}
	t.Run("wrong-password", func(t *testing.T) { check(t, "candidate refused") })
	candidate.Data["candidate"] = []byte(strings.Repeat("x", 32))
	require.NoError(t, f.k.Tracker().Update(v1.SchemeGroupVersion.WithResource("secrets"), candidate, "fleet"))
	t.Run("foreign-generation", func(t *testing.T) {
		name := providerGenerations{"fleet-identity-db": o.Request}.name("fleet-identity-db")
		require.NoError(t, f.k.Tracker().Add(&v1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "fleet", UID: "foreign"}, Immutable: &yes}))
		check(t, name)
	})
	t.Run("untrusted-ca", func(t *testing.T) {
		o.Credential = "trust"
		o.CandidateSecret = ""
		wrong := t.TempDir() + "/ca"
		unrelated, _, e := certutil.GenerateSelfSignedCertKey("login.example.org", nil, nil)
		require.NoError(t, e)
		require.NoError(t, os.WriteFile(wrong, unrelated, 0600))
		f.r.o.BuiltinCA = wrong
		check(t, "candidate refused")
	})
}

func TestProviderRotateOldSigner(t *testing.T) {
	k, err := auth.GenerateKeyPair()
	require.NoError(t, err)
	raw, err := json.Marshal(auth.PublicKeyToJWK(&k.PublicKey))
	require.NoError(t, err)
	kid := auth.Thumbprint(&k.PublicKey)
	require.True(t, matchesProviderSigner([]json.RawMessage{raw}, kid))
	require.False(t, matchesProviderSigner([]json.RawMessage{raw}, "different"))
	require.False(t, matchesProviderSigner([]json.RawMessage{raw, raw}, kid))
}

func TestProviderRotateGenerations(t *testing.T) {
	for _, kind := range []string{"trust", "identity-db", "fleet-db", "signing", "adoption"} {
		t.Run(kind, func(t *testing.T) {
			o := ProviderRotateOptions{Credential: kind, Compromised: true}
			o.Request = "rotate"
			s := providerReceipt{Revision: 4, Operation: providerOperation{Request: "initial", Phase: completedPhase}}
			next, e := s.nextRotation(o, "tag", "kid", map[types.UID]bool{})
			require.NoError(t, e)
			require.True(t, next.validRotation())
			next.Generations["fleet-browser"] = "foreign"
			require.False(t, next.validRotation())
			next.Generations["fleet-browser"] = o.Request
			require.Equal(t, "initial", next.installID())
			require.NotEqual(t, "fleet-browser", next.Generations.name("fleet-browser"))
			for _, base := range o.replacements() {
				require.Equal(t, "rotate", next.outputNames()[next.Generations.name(base)])
				require.Equal(t, "initial", next.outputNames()[base])
			}
			next.Operation.Phase = completedPhase
			require.False(t, next.validRotation())
			next.Rotation.Step = "retired"
			require.True(t, next.validRotation())
			_, e = next.nextRotation(o, "tag", "kid", nil)
			require.Error(t, e)
			o.Request = "again"
			later, e := next.nextRotation(o, "tag2", "kid2", map[types.UID]bool{})
			require.NoError(t, e)
			require.True(t, later.validRotation())
			later.Operation.Phase = completedPhase
			later.Rotation.Step = "retired"
			o.Request = "rotate"
			_, e = later.nextRotation(o, "tag", "kid", nil)
			require.Error(t, e)
		})
	}
}

// Extend the install fixture with scale-to-zero and new pod identities.
// Leave every ownership, Secret, route and Helm write on the production path.
func rotationController(t *testing.T, f *rolloutFixture) {
	saved := map[string][]v1.Pod{}
	f.d.PrependReactor("update", "deployments", func(a kt.Action) (bool, runtime.Object, error) {
		obj := a.(kt.UpdateAction).GetObject().(*unstructured.Unstructured)
		n, _, _ := unstructured.NestedInt64(obj.Object, "spec", "replicas")
		name := obj.GetName()
		ctx := t.Context()
		pods := f.k.CoreV1().Pods("fleet")
		deps := f.k.AppsV1().Deployments("fleet")
		dep, err := deps.Get(ctx, name, metav1.GetOptions{})
		require.NoError(t, err)
		count := int32(2)
		if n == 0 {
			count = 0
			list, err := pods.List(ctx, metav1.ListOptions{LabelSelector: "app.kubernetes.io/name=" + name})
			require.NoError(t, err)
			saved[name] = list.Items
			for _, pod := range list.Items {
				require.NoError(t, pods.Delete(ctx, pod.Name, metav1.DeleteOptions{}))
			}
		} else {
			slices := f.k.DiscoveryV1().EndpointSlices("fleet")
			es, err := slices.Get(ctx, name+"-slice", metav1.GetOptions{})
			require.NoError(t, err)
			for _, pod := range saved[name] {
				pod.UID += "new"
				_, err := pods.Create(ctx, &pod, metav1.CreateOptions{})
				require.NoError(t, err)
				for i := range es.Endpoints {
					if es.Endpoints[i].TargetRef.Name == pod.Name {
						es.Endpoints[i].TargetRef.UID = pod.UID
					}
				}
			}
			_, err = slices.Update(ctx, es, metav1.UpdateOptions{})
			require.NoError(t, err)
		}
		dep.Spec.Replicas = &count
		dep.Status = apps.DeploymentStatus{ObservedGeneration: 1, Replicas: count, UpdatedReplicas: count, ReadyReplicas: count, AvailableReplicas: count}
		_, err = deps.Update(ctx, dep, metav1.UpdateOptions{})
		require.NoError(t, err)
		sets := f.k.AppsV1().ReplicaSets("fleet")
		rs, err := sets.Get(ctx, name+"-rs", metav1.GetOptions{})
		require.NoError(t, err)
		rs.Spec.Replicas = &count
		_, err = sets.Update(ctx, rs, metav1.UpdateOptions{})
		require.NoError(t, err)
		return false, nil, nil
	})
	prependFakeReactor(&f.k.Fake, "create", "secrets", func(a kt.Action) (bool, runtime.Object, error) {
		s := a.(kt.CreateAction).GetObject().(*v1.Secret)
		if strings.HasPrefix(s.Name, "sh.helm.") {
			return false, nil, nil
		}
		s.UID = types.UID(s.Name)
		s.ResourceVersion = "1"
		require.NoError(t, f.k.Tracker().Create(a.GetResource(), s, "fleet"))
		return true, s, nil
	})
}

func TestProviderRotateInterruptions(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	f := newRolloutFixture(t, h)
	f.judge("")
	rotationController(t, f)
	o := ProviderRotateOptions{ProviderInstallOptions: h.o, Credential: "signing", Compromised: true}
	o.Request = "rotate-1"
	o.Operation = "rotate"
	ctx := t.Context()
	seen := map[string]bool{}
	prependFakeReactor(&f.k.Fake, "update", "configmaps", func(a kt.Action) (bool, runtime.Object, error) {
		cm := a.(kt.UpdateAction).GetObject().(*v1.ConfigMap)
		var s providerReceipt
		require.NoError(t, json.Unmarshal([]byte(cm.Data[lifecycleKey]), &s))
		if s.Rotation != nil {
			step := s.Rotation.Step
			if !seen[step] {
				seen[step] = true
				f.record(a)
				panic("cut")
			}
		}
		return false, nil, nil
	})
	commits := 0
	attempt := func() {
		r := f.r
		r.previous = nil
		r.versions = nil
		r.retiredPods = nil
		r.o = o.ProviderInstallOptions
		x := &rotationRun{o: o, r: r}
		x.checkDB = func(ctx context.Context, apply bool) error {
			if apply && commits == 0 {
				require.NoError(t, x.offline(ctx))
				commits++
				panic("cut")
			}
			r.signer = "old"
			if commits > 0 {
				r.signer = "new"
			}
			return nil
		}
		require.NoError(t, x.inspect(ctx))
		if r.fence.lifecycle.state.Operation.Request != o.Request || r.fence.lifecycle.state.Operation.Phase != completedPhase {
			require.NoError(t, x.held(ctx))
		}
	}
	for range 7 {
		require.PanicsWithValue(t, "cut", attempt)
	}
	attempt()
	n := len(f.writes)
	attempt()
	require.Len(t, f.writes, n)
	require.Equal(t, 1, commits)
	require.Equal(t, completedPhase, f.r.fence.lifecycle.state.Operation.Phase)
	require.NoError(t, f.r.exposure(ctx, 2))
	require.Len(t, seen, 6)
}

func TestProviderRotateSurvivingSignerPod(t *testing.T) {
	ctx := t.Context()
	// A draining pod that lost the Service label still holds signing authority.
	pod := &v1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "old", Namespace: "fleet", UID: "old-uid"}}
	k := fake.NewClientset(pod)
	r := providerRollout{p: providerPlan{Namespace: "fleet"}, c: providerInstallCluster{typed: k},
		fence: &providerInstallFence{lifecycle: &providerLifecycle{state: providerReceipt{Rotation: &providerRotation{}}}}, retiredPods: map[types.UID]bool{"old-uid": true}}
	require.True(t, providerWritersOffline(ctx, k, "fleet"))
	require.Error(t, r.rotationConsumers(ctx, nil))
	delete(r.retiredPods, pod.UID)
	pod.Spec.Volumes = []v1.Volume{{Name: "root", VolumeSource: v1.VolumeSource{Secret: &v1.SecretVolumeSource{SecretName: providerRoot}}}}
	_, err := k.CoreV1().Pods("fleet").Update(ctx, pod, metav1.UpdateOptions{})
	require.NoError(t, err)
	require.Error(t, r.rotationConsumers(ctx, &privateInventory{}))
	x := rotationRun{r: &r}
	_, err = x.oldConsumers(ctx)
	require.Error(t, err)
	require.NoError(t, k.CoreV1().Pods("fleet").Delete(ctx, "old", metav1.DeleteOptions{}))
	require.NoError(t, r.rotationConsumers(ctx, nil))
}

// A compromised rotation may find the candidate password already set by an
// administrator who locked out the holder of the leaked one. An ordinary
// rotation still refuses a database it did not change.
func TestProviderRotateAcceptsAnAdministratorSetCandidate(t *testing.T) {
	run := func(compromised, fresh bool, step string) *rotationRun {
		r := &providerRollout{fence: &providerInstallFence{lifecycle: &providerLifecycle{}}}
		r.fence.lifecycle.state.Rotation = &providerRotation{Step: step}
		return &rotationRun{o: ProviderRotateOptions{Credential: "fleet-db", Compromised: compromised}, r: r, fresh: fresh}
	}
	for _, apply := range []bool{false, true} {
		require.False(t, run(false, true, "").acceptsPassword(true, apply))
		require.True(t, run(true, true, "").acceptsPassword(true, apply))
		require.True(t, run(true, true, "").acceptsPassword(false, apply))
		require.False(t, run(false, false, "staging").acceptsPassword(true, false))
		require.True(t, run(true, false, "staging").acceptsPassword(true, false))
	}
	// After the switch the candidate must be the one that works, compromised or not.
	require.False(t, run(true, false, "switching").acceptsPassword(false, false))
	require.False(t, run(true, false, "staging").acceptsPassword(false, true))
}

// An operator who suspects a leak may close traffic before rotating. That
// must not block a compromised rotation, while an ordinary rotation still
// needs the published install it found.
func TestProviderRotateCompromisedAfterTrafficClosed(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	f := newRolloutFixture(t, h)
	f.judge("")
	rotationController(t, f)
	ctx := t.Context()
	// Closed outside dcctl, as the ambiguous-route advice tells the operator to.
	require.NoError(t, f.d.Tracker().Delete(tlsRouteGVR, "fleet", consoleRoute))
	run := func(compromised bool) (*rotationRun, error) {
		o := ProviderRotateOptions{ProviderInstallOptions: h.o, Credential: "signing", Compromised: compromised}
		o.Request, o.Operation = "rotate-closed", "rotate"
		r := f.r
		r.previous, r.versions, r.retiredPods = nil, nil, nil
		r.o = o.ProviderInstallOptions
		x := &rotationRun{o: o, r: r}
		committed := false
		x.checkDB = func(ctx context.Context, apply bool) error {
			if apply && !committed {
				require.NoError(t, x.offline(ctx))
				committed = true
			}
			r.signer = "old"
			if committed {
				r.signer = "new"
			}
			return nil
		}
		if err := x.inspect(ctx); err != nil {
			return x, err
		}
		return x, x.held(ctx)
	}
	writes := len(f.writes)
	_, err := run(false)
	require.ErrorContains(t, err, "TLSRoute/"+consoleRoute)
	require.Len(t, f.writes, writes)
	// A route of the same name that this install did not create is foreign,
	// compromised or not.
	foreign := &unstructured.Unstructured{}
	foreign.SetAPIVersion(tlsRouteGVR.GroupVersion().String())
	foreign.SetKind("TLSRoute")
	foreign.SetName(consoleRoute)
	foreign.SetNamespace("fleet")
	foreign.SetUID("foreign-route")
	require.NoError(t, f.d.Tracker().Add(foreign))
	_, err = run(true)
	require.ErrorContains(t, err, consoleRoute)
	require.Len(t, f.writes, writes)
	require.NoError(t, f.d.Tracker().Delete(tlsRouteGVR, "fleet", consoleRoute))
	_, err = run(true)
	require.NoError(t, err)
	s := f.r.fence.lifecycle.state
	require.Equal(t, "rotate-closed", s.Operation.Request)
	require.Equal(t, completedPhase, s.Operation.Phase)
	require.NoError(t, f.r.exposure(ctx, 2))
}
