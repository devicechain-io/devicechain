// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devicechain-io/dcctl/releasemanifest"
	"github.com/stretchr/testify/require"
	authorizationv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"
	kt "k8s.io/client-go/testing"
)

const providerTestPins = `{"DiscoveryURL":"https://external.example.org/discovery","JWKSURL":"https://external.example.org/jwks",
"AuthorizationURL":"https://external.example.org/authorize","TokenURL":"https://external.example.org/token","Callback":"https://fleet.example.org/auth/callback/external"}`

const providerDryRunCanary = "provider-dry-run-credential-canary"

func providerInstallTestPlan() providerPlan {
	p := validProviderPlan()
	p.Managed = []managedTrust{{
		Issuer: "https://managed.example.org",
		Kids:   []string{strings.Repeat("A", 43)},
	}}
	p.ExternalIssuer, p.ExternalClient = "https://external.example.org/realm", "external-client"
	return p
}

func providerInstallTestStamp(t *testing.T, missing string) string {
	t.Helper()
	var images []releasemanifest.Artifact
	for i, name := range []string{"operator", "fleet-provider", "user-management", "dc-nats-server", "frontend"} {
		if name != missing {
			images = append(images, releasemanifest.Artifact{
				Kind: releasemanifest.KindImage, Name: name, Repository: name, Digest: fmt.Sprintf("sha256:%064d", i+1),
			})
		}
	}
	return stampedManifest(t, "v2.0.0", images...)
}

func providerInstallTestOptions(t *testing.T, p providerPlan) ProviderInstallOptions {
	t.Helper()
	dir := t.TempDir()
	write := func(name string, body []byte) string {
		path := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(path, body, 0600))
		return path
	}
	data, err := json.Marshal(p)
	require.NoError(t, err)
	return ProviderInstallOptions{
		ProviderOptions: ProviderOptions{
			Context: "management", Namespace: p.Namespace, Request: "initial-1",
			Plan: write("plan.json", data), Escrow: filepath.Join(dir, "escrow"),
			PassphraseFile: write("pass", []byte(providerDryRunCanary)), TemporaryFile: write("temporary", []byte(providerDryRunCanary)),
		},
		DryRun: true, ConsoleCA: write("console.crt", []byte(providerDryRunCanary)), BuiltinCA: write("builtin.crt", []byte(providerDryRunCanary)),
		ExternalPins: write("external.json", []byte(providerTestPins)), ExternalCA: write("external.crt", []byte(providerDryRunCanary)),
	}
}

func providerInstallTestGateway() *unstructured.Unstructured {
	condition := func(kind string) map[string]interface{} {
		return map[string]interface{}{"type": kind, "status": "True", "observedGeneration": int64(1)}
	}
	return &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": gatewayGVR.GroupVersion().String(), "kind": "Gateway",
		"metadata": map[string]interface{}{"name": "fleet-login-gateway", "namespace": "fleet", "generation": int64(1)},
		"spec": map[string]interface{}{"listeners": []interface{}{map[string]interface{}{
			"name": "fleet-console", "hostname": "fleet.example.org", "protocol": "TLS", "port": int64(443),
			"tls": map[string]interface{}{"mode": "Passthrough"},
		}}},
		"status": map[string]interface{}{
			"conditions": []interface{}{condition("Programmed")},
			"listeners": []interface{}{map[string]interface{}{
				"name": "fleet-console", "conditions": []interface{}{condition("Accepted"), condition("ResolvedRefs"), condition("Programmed")},
				"supportedKinds": []interface{}{map[string]interface{}{"group": gatewayGVR.Group, "kind": "TLSRoute"}},
			}},
		},
	}}
}

func providerInstallTestCluster(t *testing.T, ready bool) providerInstallCluster {
	t.Helper()
	return providerInstallFixture(t, ready, true)
}

func providerInstallFixture(t *testing.T, ready, dry bool) providerInstallCluster {
	t.Helper()
	var objects, dynamicObjects []runtime.Object
	if ready {
		objects = append(objects,
			&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "kube-system", UID: "cluster"}},
			&corev1.Namespace{
				ObjectMeta: metav1.ObjectMeta{Name: "fleet", UID: "fleet-uid", Annotations: map[string]string{providerPolicyAttestation: "true"}},
				Status:     corev1.NamespaceStatus{Phase: corev1.NamespaceActive},
			},
			&storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{
				Name: "fast", Annotations: map[string]string{"storageclass.kubernetes.io/is-default-class": "true"},
			}, Provisioner: "example.org/csi"},
		)
		dynamicObjects = append(dynamicObjects, &unstructured.Unstructured{Object: map[string]interface{}{
			"apiVersion": fleetManagerGVR.GroupVersion().String(), "kind": "FleetManager",
			"metadata": map[string]interface{}{"name": "cluster", "annotations": map[string]interface{}{
				"meta.helm.sh/release-name": FleetManagerReleaseName, "meta.helm.sh/release-namespace": "fleet",
			}},
			"spec": map[string]interface{}{"namespace": "fleet"},
		}})
	}
	k := fake.NewClientset(objects...)
	dyn := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme(), dynamicObjects...)
	if ready {
		// The fake tracker guesses "gatewaies" when it adds Gateway objects by kind.
		require.NoError(t, dyn.Tracker().Create(gatewayGVR, providerInstallTestGateway(), "fleet"))
	}
	noWrites := func(action kt.Action) (bool, runtime.Object, error) {
		if action.GetVerb() != "get" && action.GetVerb() != "list" {
			t.Errorf("provider dry run attempted %s %s", action.GetVerb(), action.GetResource())
			return true, nil, errors.New(providerDryRunCanary)
		}
		if action.GetResource().Resource == "secrets" {
			t.Error("provider dry run read a Secret")
			return true, nil, errors.New(providerDryRunCanary)
		}
		return false, nil, nil
	}
	if dry {
		k.PrependReactor("*", "*", noWrites)
	}
	dyn.PrependReactor("*", "*", noWrites)
	return providerInstallCluster{k, dyn, k.Discovery(), nil}
}

func providerInstallReadyCluster(t *testing.T) providerInstallCluster {
	t.Helper()
	return providerInstallReady(t, true)
}

func providerInstallReady(t *testing.T, dry bool) providerInstallCluster {
	t.Helper()
	c := providerInstallFixture(t, true, dry)
	k := c.typed.(*fake.Clientset)
	if !dry {
		allowExecutorReviews(k, func(r *authorizationv1.SelfSubjectAccessReview) bool {
			a := r.Spec.ResourceAttributes
			return a != nil && a.Verb == "get" && a.Group == "" && a.Resource == "nodes" && a.Namespace == "" && a.Name == ""
		})
	}
	k.Resources = []*metav1.APIResourceList{
		{GroupVersion: "networking.k8s.io/v1", APIResources: []metav1.APIResource{{Name: "networkpolicies", Namespaced: true, Kind: "NetworkPolicy"}}},
		{GroupVersion: gatewayGVR.GroupVersion().String(), APIResources: []metav1.APIResource{{Name: "tlsroutes", Namespaced: true, Kind: "TLSRoute"}}},
	}
	return c
}

func TestProviderInstallMissingInputs(t *testing.T) {
	var out bytes.Buffer
	err := InstallProvider(t.Context(), ProviderInstallOptions{DryRun: true}, &out)
	require.Error(t, err)
	for _, name := range []string{"public plan:", "request:", "escrow:", "--passphrase-file:", "--temporary-file:", "--builtin-ca:", "namespace:", "management context:"} {
		require.ErrorContains(t, err, "\n"+name)
	}
	require.Contains(t, out.String(), "Still required before serving")
}

func TestProviderInstallLivePreflight(t *testing.T) {
	err := installProvider(t.Context(), ProviderInstallOptions{}, io.Discard, func(string) (providerInstallCluster, error) {
		t.Fatal("install attempted to contact the cluster")
		return providerInstallCluster{}, nil
	})
	require.ErrorContains(t, err, "provider install preflight refused")
}

func TestProviderInstallAggregatesRefusals(t *testing.T) {
	p := providerInstallTestPlan()
	p.ClusterUID, p.Namespace, p.Project, p.Client = "", "other", "!", "!"
	p.Issuer, p.Callback = "http://fleet.example.org", "https://fleet.example.org/wrong"
	p.Identity, p.Fleet = providerDatabase{Database: "same"}, providerDatabase{Database: "same"}
	p.Managed = nil
	p.ExternalClient = ""
	o := providerInstallTestOptions(t, p)
	o.Namespace, o.ExternalPins, o.ExternalCA = "fleet", "", ""
	setPinTestStamp(t, "v2.0.0", "")
	c := providerInstallTestCluster(t, false)
	var out bytes.Buffer
	err := installProvider(t.Context(), o, &out, func(string) (providerInstallCluster, error) { return c, nil })
	require.Error(t, err)
	for _, name := range []string{
		"cluster UID: set", "cluster UID: select", "namespace: set plan", "management namespace:", "realm:", "client:",
		"HTTPS origins:", "callback:", "identity database target:", "fleet database target:", "database targets conflict:",
		"managed-key inventory:", "external login:", "--external-pins:", "--external-ca:", "stamped release:",
		"image operator:", "image fleet-provider:", "image user-management:", "image dc-nats-server:", "image frontend:",
		"NetworkPolicy enforcement:", "broker storage:", "Gateway:", "observer ownership:",
	} {
		require.ErrorContains(t, err, name)
	}
	require.NotContains(t, out.String(), "Rendered phase")
}

func TestProviderInstallConflictingTargets(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*providerPlan)
	}{
		{"HTTPS origins", func(p *providerPlan) { p.Issuer = "https://fleet.example.org:8443" }},
		{"HTTPS origins", func(p *providerPlan) { p.Issuer += "/realm" }},
		{"console hostname", func(p *providerPlan) { p.Callback = "https://192.0.2.10/auth/callback/builtin" }},
		{"console hostname", func(p *providerPlan) { p.Callback = "https://fleet..example.org/auth/callback/builtin" }},
		{"callback", func(p *providerPlan) { p.Callback += "#" }},
		{"managed-key inventory", func(p *providerPlan) { p.Managed[0].Issuer = p.ExternalIssuer }},
		{"managed-key inventory", func(p *providerPlan) { p.Managed[0].Kids[0] = "kid" }},
		{"managed-key inventory", func(p *providerPlan) { p.Managed = append(p.Managed, p.Managed[0]) }},
	} {
		p := providerInstallTestPlan()
		tc.change(&p)
		_, problems := p.installProblems("fleet")
		require.ErrorContains(t, errors.Join(problems...), tc.name+":")
	}
}

func TestProviderInstallExternalCallback(t *testing.T) {
	p := providerInstallTestPlan()
	o := providerInstallTestOptions(t, p)
	console, problems := p.installProblems(p.Namespace)
	require.Empty(t, problems)
	require.Empty(t, o.inputProblems(p, true, console))
	require.NoError(t, os.WriteFile(o.ExternalPins, []byte(`{"Callback":"https://fleet.example.org/auth/callback/builtin","TokenURL":"`+providerDryRunCanary+`"}`), 0600))
	err := errors.Join(o.inputProblems(p, true, console)...)
	require.ErrorContains(t, err, "external callback:")
	require.NotContains(t, err.Error(), providerDryRunCanary)
	// The console refuses to start without these four. Userinfo is optional.
	for _, pin := range []string{"DiscoveryURL", "JWKSURL", "AuthorizationURL", "TokenURL"} {
		for _, replacement := range []string{"", "http://" + providerDryRunCanary} {
			var fields map[string]string
			require.NoError(t, json.Unmarshal([]byte(providerTestPins), &fields))
			fields[pin] = replacement
			raw, err := json.Marshal(fields)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(o.ExternalPins, raw, 0600))
			problems := o.inputProblems(p, true, console)
			require.Len(t, problems, 1, pin)
			require.ErrorContains(t, problems[0], "external pins:")
			require.NotContains(t, problems[0].Error(), providerDryRunCanary)
		}
	}
}

// A reattachment or restored install refuses the one-time enrollment
// password, so its dry run must not demand one.
func TestProviderInstallDryRunMatchesRetainedReattach(t *testing.T) {
	p := providerInstallTestPlan()
	console, problems := p.installProblems(p.Namespace)
	require.Empty(t, problems)
	receipt := func(kind, phase string) *corev1.ConfigMap {
		raw, err := json.Marshal(providerReceipt{Operation: providerOperation{Kind: kind, Request: "x", Phase: phase}})
		require.NoError(t, err)
		return &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: lifecycleName, Namespace: p.Namespace}, Data: map[string]string{lifecycleKey: string(raw)}}
	}
	for _, tc := range []struct {
		name     string
		cm       *corev1.ConfigMap
		retained bool
	}{
		{"no receipt", nil, false},
		{"installed", receipt("install", completedPhase), false},
		{"uninstalling", receipt("uninstall", "private"), false},
		{"uninstalled", receipt("uninstall", completedPhase), true},
		{"restored", receipt("restore", completedPhase), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k := fake.NewClientset()
			if tc.cm != nil {
				require.NoError(t, k.Tracker().Add(tc.cm))
			}
			require.Equal(t, tc.retained, providerRetained(t.Context(), k, p.Namespace))
			o := providerInstallTestOptions(t, p)
			o.retained = tc.retained
			withFile := errors.Join(o.inputProblems(p, true, console)...)
			o.TemporaryFile = ""
			without := errors.Join(o.inputProblems(p, true, console)...)
			if tc.retained {
				require.ErrorContains(t, withFile, "--temporary-file")
				require.NoError(t, without)
			} else {
				require.NoError(t, withFile)
				require.ErrorContains(t, without, "--temporary-file")
			}
		})
	}
}

func TestProviderInstallRequiresEachStampedImage(t *testing.T) {
	for _, name := range []string{"operator", "fleet-provider", "user-management", "dc-nats-server", "frontend"} {
		t.Run(name, func(t *testing.T) {
			m, err := releasemanifest.Decode(providerInstallTestStamp(t, name), "v2.0.0")
			require.NoError(t, err)
			_, problems := providerInstallImages(m, nil)
			require.Len(t, problems, 1)
			require.ErrorContains(t, problems[0], "image "+name+":")
		})
	}
}

func TestProviderInstallClusterConflicts(t *testing.T) {
	p := providerInstallTestPlan()
	console, problems := p.installProblems(p.Namespace)
	require.Empty(t, problems)
	c := providerInstallReadyCluster(t)
	require.Empty(t, c.problems(t.Context(), p, p.Namespace, true, console))

	p.ClusterUID = "wrong"
	gw := providerInstallTestGateway()
	gw.SetGeneration(2) // Every status is stale.
	c.dyn.(*dynamicfake.FakeDynamicClient).PrependReactor("get", "gateways", func(kt.Action) (bool, runtime.Object, error) {
		return true, gw, nil
	})
	c.dyn.(*dynamicfake.FakeDynamicClient).PrependReactor("get", "fleetmanagers", func(kt.Action) (bool, runtime.Object, error) {
		fm := &unstructured.Unstructured{Object: map[string]interface{}{"spec": map[string]interface{}{"namespace": "fleet"}}}
		fm.SetAnnotations(map[string]string{"meta.helm.sh/release-name": "foreign", "meta.helm.sh/release-namespace": "fleet"})
		return true, fm, nil
	})
	err := errors.Join(c.problems(t.Context(), p, p.Namespace, true, console)...)
	for _, name := range []string{"cluster UID:", "Gateway:", "observer ownership:"} {
		require.ErrorContains(t, err, name)
	}
}

// One condition at a time: they are refused for the same reason, so any one of them
// hides a check that is missing for another.
func TestProviderInstallGatewayConditions(t *testing.T) {
	p := providerInstallTestPlan()
	console, problems := p.installProblems(p.Namespace)
	require.Empty(t, problems)
	c := providerInstallReadyCluster(t)
	ns := &corev1.Namespace{}
	gw := providerInstallTestGateway()
	c.dyn.(*dynamicfake.FakeDynamicClient).PrependReactor("get", "gateways", func(kt.Action) (bool, runtime.Object, error) {
		return true, gw, nil
	})
	require.True(t, c.hasProviderGateway(t.Context(), p.Namespace, ns, console))
	for _, where := range []struct {
		listener bool
		types    []string
	}{{false, []string{"Programmed"}}, {true, []string{"Accepted", "ResolvedRefs", "Programmed"}}} {
		for _, kind := range where.types {
			for field, value := range map[string]interface{}{"status": "False", "observedGeneration": int64(0)} {
				gw = providerInstallTestGateway()
				status := gw.Object["status"].(map[string]interface{})
				if where.listener {
					status = status["listeners"].([]interface{})[0].(map[string]interface{})
				}
				changed := 0
				for _, item := range status["conditions"].([]interface{}) {
					if cond := item.(map[string]interface{}); cond["type"] == kind {
						cond[field] = value
						changed++
					}
				}
				require.Equal(t, 1, changed)
				require.False(t, c.hasProviderGateway(t.Context(), p.Namespace, ns, console), "listener=%t %s %s", where.listener, kind, field)
			}
		}
	}
}

// The guide's example has to satisfy the command the guide gives it to.
func TestProviderInstallAcceptsDocumentedPlan(t *testing.T) {
	guide, err := os.ReadFile("provider-identity.md")
	require.NoError(t, err)
	_, rest, found := strings.Cut(string(guide), "```json\n")
	require.True(t, found)
	example, _, found := strings.Cut(rest, "```")
	require.True(t, found)
	path := filepath.Join(t.TempDir(), "provider.json")
	require.NoError(t, os.WriteFile(path, []byte(example), 0600))
	p, err := readProviderPlan(path)
	require.NoError(t, err)
	_, problems := p.installProblems("dc-fleet")
	require.Empty(t, problems)
}

func TestProviderInstallDryRunWritesNothing(t *testing.T) {
	p := providerInstallTestPlan()
	o := providerInstallTestOptions(t, p)
	setPinTestStamp(t, "v2.0.0", providerInstallTestStamp(t, ""))
	c := providerInstallReadyCluster(t)
	dir := filepath.Dir(o.Plan)
	snapshot := func() map[string]string {
		entries, err := os.ReadDir(dir)
		require.NoError(t, err)
		contents := make(map[string]string, len(entries))
		for _, file := range entries {
			body, err := os.ReadFile(filepath.Join(dir, file.Name()))
			require.NoError(t, err)
			contents[file.Name()] = string(body)
		}
		return contents
	}
	before := snapshot()
	var out bytes.Buffer
	require.NoError(t, installProvider(t.Context(), o, &out, func(string) (providerInstallCluster, error) { return c, nil }))
	for _, name := range providerInstallPhases {
		require.Contains(t, out.String(), "Rendered phase "+name)
	}
	require.Contains(t, out.String(), "Still required before serving")
	require.Contains(t, out.String(), "helm status devicechain-fleet")
	require.Contains(t, out.String(), "Target "+p.digest()+"\nRealm "+p.binding())
	require.NotContains(t, out.String(), providerDryRunCanary)
	require.Equal(t, before, snapshot(), "dry run modified input directory")

	c.typed.(*fake.Clientset).PrependReactor("get", "namespaces", func(kt.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New(providerDryRunCanary)
	})
	err := installProvider(t.Context(), o, &out, func(string) (providerInstallCluster, error) { return c, nil })
	require.Error(t, err)
	require.NotContains(t, err.Error(), providerDryRunCanary)
	require.ErrorContains(t, err, "cluster UID:")
	require.NotContains(t, out.String(), providerDryRunCanary)
	require.Equal(t, 2, strings.Count(out.String(), "Rendered phase console publication"), "valid phases should also render with cluster blockers")
}

func TestProviderInstallPhaseSchemaAndPublication(t *testing.T) {
	p := providerInstallTestPlan()
	o := providerInstallTestOptions(t, p)
	m, err := releasemanifest.Decode(providerInstallTestStamp(t, ""), "v2.0.0")
	require.NoError(t, err)
	img, problems := providerInstallImages(m, nil)
	require.Empty(t, problems)
	ch := testFleetChart(t, img.operator.Tag)
	for i, name := range providerInstallPhases {
		t.Run(name, func(t *testing.T) {
			phase := providerInstallPhase(i)
			values := providerInstallValues(p, img, phase)
			data, err := json.Marshal(values)
			require.NoError(t, err)
			require.NotContains(t, string(data), providerDryRunCanary)
			require.NotContains(t, string(data), o.Escrow)
			require.NotContains(t, string(data), "managed.example.org")
			manifests, err := renderProviderInstallPhase(ch, p, img, phase)
			require.NoError(t, err)
			var docs []string
			for _, manifest := range manifests {
				docs = append(docs, manifest)
			}
			rendered := strings.Join(docs, "\n")
			require.NotContains(t, rendered, "kind: Secret\n")
			require.Contains(t, rendered, img.operator.ref())
			require.Equal(t, phase >= providerIdentityPhase, strings.Contains(rendered, "@"+img.identity))
			require.Equal(t, phase >= providerIdentityPhase, strings.Contains(rendered, "@"+img.broker))
			require.Equal(t, phase >= providerPrivatePhase, strings.Contains(rendered, "@"+img.provider))
			for _, secret := range []string{"fleet-observer-db", "fleet-readers"} {
				require.Equal(t, phase >= providerPrivatePhase, strings.Contains(rendered, secret))
			}
			require.Equal(t, phase >= providerPrivatePhase, strings.Contains(rendered, "@"+img.ui))
			require.Equal(t, phase >= providerPrivatePhase, strings.Contains(rendered, p.ExternalIssuer))
			require.Equal(t, phase == providerPublishPhase, strings.Contains(rendered, "kind: TLSRoute"))
		})
	}
}
