// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	authentication "k8s.io/api/authentication/v1"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	kt "k8s.io/client-go/testing"
)

func validProviderPlan() providerPlan {
	return providerPlan{ClusterUID: "cluster", Namespace: "fleet", Project: "project", First: "admin@example.org", Issuer: "https://login.example.org", Client: "fleet", Callback: "https://fleet.example.org/auth/callback/builtin", Identity: providerDatabase{"db.example.org", "identity", 5432}, Fleet: providerDatabase{"db.example.org", "inventory", 5432}}
}

func providerTestInputs() map[string][]byte {
	return map[string][]byte{"identity-owner": []byte(rand.Text()), "identity-runtime": []byte(rand.Text()), "fleet-owner": []byte(rand.Text()), "fleet-runtime": []byte(rand.Text())}
}

func TestProviderPlanRequiresIssuerOrigin(t *testing.T) {
	p := validProviderPlan()
	p.Issuer += ":8443"
	p.ExternalIssuer, p.ExternalClient = "https://external.example.org/realms/fleet", "external-fleet"
	path := filepath.Join(t.TempDir(), "plan.json")
	options := ProviderOptions{Operation: "plan", Plan: path, Context: "management", Namespace: "fleet"}
	check := func(plan providerPlan) error {
		data, err := json.Marshal(plan)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(path, data, 0600))
		return RunProvider(t.Context(), options, io.Discard)
	}
	require.NoError(t, check(p))
	for _, suffix := range []string{"/um", "/", "/%75m", "?", "#"} {
		copy := p
		copy.Issuer += suffix
		require.ErrorContains(t, check(copy), "https://host[:port]")
	}
}

func TestProviderTarget(t *testing.T) {
	p := validProviderPlan()
	require.NoError(t, p.validate("fleet"))
	for _, change := range []func(*providerPlan){
		func(p *providerPlan) { p.Fleet = p.Identity },
		func(p *providerPlan) { p.Managed = []managedTrust{{Issuer: p.Issuer, Kids: []string{"kid"}}} },
		func(p *providerPlan) { p.First = "Mixed@example.org" },
		func(p *providerPlan) { p.Callback = "http://example.org/" },
		func(p *providerPlan) { p.Callback = "https://fleet.example.org/other" },
		func(p *providerPlan) { p.Callback = "https://fleet.example.org/auth/callback/%62uiltin" },
		func(p *providerPlan) { p.Callback += "?" },
		func(p *providerPlan) { p.Callback += "#" },
		func(p *providerPlan) { p.Issuer = "http://example.org" },
		func(p *providerPlan) { p.ExternalIssuer = p.Issuer; p.ExternalClient = "another" },
		func(p *providerPlan) { p.Namespace = "other" },
	} {
		copy := p
		change(&copy)
		require.Error(t, copy.validate("fleet"))
	}
	inputs := providerTestInputs()
	um, fleet, err := p.connections(inputs)
	require.NoError(t, err)
	require.False(t, um.accepts("", true, false))
	require.False(t, um.accepts(fleet.marker, false, false))
	require.False(t, um.accepts(um.marker, true, false))
	require.True(t, um.accepts("pending:"+um.marker, true, false))
	require.True(t, um.accepts(um.marker, true, true))
	require.False(t, um.accepts("pending:"+um.marker, false, false))
	inputs["identity-runtime"] = inputs["fleet-owner"]
	_, _, err = p.connections(inputs)
	require.Error(t, err)
}

func TestProviderFinalizationRequiresIndependentAuthorization(t *testing.T) {
	p := validProviderPlan()
	k := fake.NewClientset(&v1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "kube-system", UID: "cluster"}}, &v1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "fleet-provider-operator", Namespace: "fleet"}, Data: map[string][]byte{"plan": []byte(p.digest())}})
	k.PrependReactor("create", "selfsubjectreviews", func(kt.Action) (bool, runtime.Object, error) {
		return true, &authentication.SelfSubjectReview{Status: authentication.SelfSubjectReviewStatus{UserInfo: authentication.UserInfo{Username: "admin"}}}, nil
	})
	_, _, err := providerAuthorization(t.Context(), k, p, "bootstrap")
	require.NoError(t, err)
	_, _, err = providerAuthorization(t.Context(), k, p, "finalize")
	require.Error(t, err)
	p.ClusterUID = "other"
	_, _, err = providerAuthorization(t.Context(), k, p, "bootstrap")
	require.Error(t, err)
}

func TestProviderPublishingLock(t *testing.T) {
	dir := t.TempDir()
	o := ProviderOptions{Operation: "bootstrap", Escrow: filepath.Join(dir, "root"), PassphraseFile: filepath.Join(dir, "pass")}
	require.NoError(t, os.WriteFile(o.PassphraseFile, []byte(rand.Text()), 0600))
	lock := o.Escrow + ".publishing"
	require.NoError(t, os.WriteFile(lock, nil, 0600))
	wait := escrowLockWait
	escrowLockWait = 0
	t.Cleanup(func() { escrowLockWait = wait })
	_, _, err := o.openProviderEscrow(t.Context(), providerSecrets{binding: "realm"})
	require.ErrorContains(t, err, ".publishing")
	require.FileExists(t, lock)
	require.NoFileExists(t, o.Escrow)
}

func TestProviderEscrow(t *testing.T) {
	dir := t.TempDir()
	path, pass := filepath.Join(dir, "realm.escrow"), filepath.Join(dir, "pass")
	require.NoError(t, os.WriteFile(pass, []byte(rand.Text()), 0600))
	_, _, err := providerEscrow(path, pass, "realm", false)
	require.Error(t, err)
	key, fp, err := providerEscrow(path, pass, "realm", true)
	require.NoError(t, err)
	recovered, restored, err := providerEscrow(path, pass, "realm", false)
	require.NoError(t, err)
	require.True(t, key != "" && key == recovered && fp != "" && fp == restored)
	_, _, err = providerEscrow(path, pass, "another", false)
	require.Error(t, err)
	require.NoError(t, os.WriteFile(pass, []byte(rand.Text()), 0600))
	_, _, err = providerEscrow(path, pass, "realm", false)
	require.Error(t, err)
}

func TestProviderSecretReplay(t *testing.T) {
	ctx := t.Context()
	p := validProviderPlan()
	um, fleet, err := p.connections(providerTestInputs())
	require.NoError(t, err)
	key := base64.StdEncoding.EncodeToString(providerEntropy())
	for stop := 1; stop <= 6; stop++ {
		k := fake.NewClientset()
		s := providerSecrets{api: k.CoreV1().Secrets("fleet"), binding: p.binding(), target: p.digest(), cluster: "cluster", request: "run"}
		require.NoError(t, k.Tracker().Add(&v1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "kube-system", UID: "cluster"}}))
		s.offline = &providerInstallFence{k: k, uid: "cluster"}
		require.NoError(t, s.offline.acquire(ctx, "management"))
		releaseOnCleanup(t, s.offline.claim)
		writes := 0
		prependFakeReactor(&k.Fake, "create", "secrets", func(a kt.Action) (bool, runtime.Object, error) {
			writes++
			if writes == stop {
				return true, nil, errors.New("interrupted")
			}
			return false, nil, nil
		})
		publish := func(key string) error {
			return s.publish(ctx, key, um, fleet, []byte("db-ca"), []byte("broker-ca"))
		}
		require.Error(t, publish(key))
		require.NoError(t, publish(key))
		get := func(name, k string) string {
			secret, err := s.api.Get(ctx, name, metav1.GetOptions{})
			require.NoError(t, err)
			return string(secret.Data[k])
		}
		cookie := get("fleet-browser", "cookie-key")
		require.True(t, cookie != "" && cookie != key)
		require.NoError(t, s.checkRoot(ctx, key))
		require.Error(t, s.checkRoot(ctx, rand.Text()))
		require.NoError(t, publish(key))
		require.True(t, cookie == get("fleet-browser", "cookie-key"))
		require.Error(t, publish(base64.StdEncoding.EncodeToString(providerEntropy())))
		s.cluster = "another"
		require.Error(t, publish(key))
	}
}

func TestProviderSessionRevocationWaitsForRollout(t *testing.T) {
	ctx := t.Context()
	m := pinTestManifest("v2.0.0", "user-management")
	stampPinTestManifest(t, m)
	p := validProviderPlan()
	pod := func(name, digest string) *v1.Pod {
		return &v1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: p.Namespace, Labels: map[string]string{"app.kubernetes.io/name": "devicechain-fleet-identity"}},
			Status: v1.PodStatus{
				Phase:      v1.PodRunning,
				Conditions: []v1.PodCondition{{Type: v1.PodReady, Status: v1.ConditionTrue}},
				ContainerStatuses: []v1.ContainerStatus{{
					Name: "user-management", ImageID: "repo@" + digest, State: v1.ContainerState{Running: &v1.ContainerStateRunning{}},
				}},
			},
		}
	}
	k := fake.NewClientset(&v1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "kube-system", UID: "cluster"}},
		&v1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "fleet-provider-operator", Namespace: p.Namespace}, Data: map[string][]byte{"plan": []byte(p.digest())}},
		pod("new", pinTestChild(m.Release, "user-management", "amd64")), pod("old", pinTestDigest("pre-tombstone")))
	k.PrependReactor("create", "selfsubjectreviews", func(kt.Action) (bool, runtime.Object, error) {
		return true, &authentication.SelfSubjectReview{Status: authentication.SelfSubjectReviewStatus{UserInfo: authentication.UserInfo{Username: "admin"}}}, nil
	})
	authorize := func() error {
		_, _, err := providerAuthorization(ctx, k, p, "revoke-session")
		return err
	}
	require.ErrorContains(t, authorize(), "rollout")
	require.ErrorContains(t, authorize(), "revoke-all")
	pods := k.CoreV1().Pods(p.Namespace)
	require.NoError(t, pods.Delete(ctx, "old", metav1.DeleteOptions{}))
	require.NoError(t, authorize())
	o := ProviderOptions{Operation: "revoke-session", Namespace: p.Namespace}
	require.NoError(t, o.commitProviderOperation(ctx, k, func() error { return nil }))
	committed := false
	err := o.commitProviderOperation(ctx, k, func() error {
		committed = true
		_, err := pods.Create(ctx, pod("returning", pinTestDigest("old")), metav1.CreateOptions{})
		return err
	})
	require.True(t, committed)
	require.ErrorContains(t, err, "revoke-all")
	require.ErrorContains(t, err, "committed")
	require.NoError(t, pods.Delete(ctx, "returning", metav1.DeleteOptions{}))
	require.NoError(t, pods.Delete(ctx, "new", metav1.DeleteOptions{}))
	require.Error(t, authorize())
}

func TestProviderRetryBeforeIntent(t *testing.T) {
	ctx := t.Context()
	p := validProviderPlan()
	um, fleet, err := p.connections(providerTestInputs())
	require.NoError(t, err)
	dir := t.TempDir()
	o := ProviderOptions{Operation: "bootstrap", Request: "first", Escrow: filepath.Join(dir, "root"), PassphraseFile: filepath.Join(dir, "pass")}
	require.NoError(t, os.WriteFile(o.PassphraseFile, []byte(rand.Text()), 0600))
	k := fake.NewClientset()
	s := providerSecrets{api: k.CoreV1().Secrets(p.Namespace), binding: p.binding(), target: p.digest(), cluster: p.ClusterUID, request: o.Request}
	require.NoError(t, k.Tracker().Add(&v1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "kube-system", UID: "cluster"}}))
	s.offline = &providerInstallFence{k: k, uid: "cluster"}
	require.NoError(t, s.offline.acquire(ctx, "management"))
	releaseOnCleanup(t, s.offline.claim)
	fail := true
	prependFakeReactor(&k.Fake, "create", "secrets", func(kt.Action) (bool, runtime.Object, error) {
		if fail {
			fail = false
			return true, nil, errors.New("interrupted before intent")
		}
		return false, nil, nil
	})
	_, _, err = o.openProviderEscrow(ctx, s)
	require.Error(t, err)
	key, fp, err := providerEscrow(o.Escrow, o.PassphraseFile, s.binding, false)
	require.NoError(t, err)
	o.Operation = "resume"
	_, _, err = o.openProviderEscrow(ctx, s)
	require.ErrorContains(t, err, "retry bootstrap")
	o.Operation = "bootstrap"
	for _, d := range []*providerConnection{um, fleet} {
		require.True(t, d.accepts("pending:"+d.marker, true, false))
		require.False(t, d.accepts(d.marker, true, false))
	}
	reused, got, err := o.openProviderEscrow(ctx, s)
	require.NoError(t, err)
	require.True(t, key == reused && fp == got)
	intent, err := s.api.Get(ctx, "fleet-provider-intent", metav1.GetOptions{})
	require.NoError(t, err)
	require.Equal(t, fp, string(intent.Data["fingerprint"]))
	require.Equal(t, p.digest(), string(intent.Data["target"]))
	o.Operation = "resume"
	moved := p
	moved.Identity.Host = "other.example.org"
	moved.Fleet.Port++
	require.Equal(t, p.binding(), moved.binding())
	mismatch := s
	mismatch.target = moved.digest()
	_, _, err = o.openProviderEscrow(ctx, mismatch)
	require.Error(t, err)
	o.Operation = "restore"
	_, got, err = o.openProviderEscrow(ctx, mismatch)
	require.NoError(t, err)
	require.Equal(t, fp, got)
	o.Operation = "resume"
	_, _, err = o.openProviderEscrow(ctx, s)
	require.NoError(t, err)
}
