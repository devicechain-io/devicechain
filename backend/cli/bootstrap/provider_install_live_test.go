// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-fleet/provider"
	"github.com/devicechain-io/dcctl/operator"
	"github.com/stretchr/testify/require"
	apps "k8s.io/api/apps/v1"
	auth "k8s.io/api/authentication/v1"
	coord "k8s.io/api/coordination/v1"
	v1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	kt "k8s.io/client-go/testing"
	certutil "k8s.io/client-go/util/cert"
)

type installHarness struct {
	p      providerPlan
	o      ProviderInstallOptions
	c      providerInstallCluster
	k      *fake.Clientset
	steps  providerInstallSteps
	phases []string
	stop   string
	out    bytes.Buffer
}

func newInstallHarness(t *testing.T) *installHarness {
	t.Helper()
	p := providerInstallTestPlan()
	o := providerInstallTestOptions(t, p)
	o.DryRun = false
	setPinTestStamp(t, "v2.0.0", providerInstallTestStamp(t, ""))
	c := providerInstallReady(t, false)
	k := c.typed.(*fake.Clientset)
	h := &installHarness{p: p, o: o, c: c, k: k}
	k.PrependReactor("create", "selfsubjectreviews", func(kt.Action) (bool, runtime.Object, error) {
		return true, &auth.SelfSubjectReview{Status: auth.SelfSubjectReviewStatus{UserInfo: auth.UserInfo{Username: "operator"}}}, nil
	})
	crt, key, err := certutil.GenerateSelfSignedCertKey("login.example.org", nil, []string{"fleet.example.org", "devicechain-fleet-identity-nats"})
	require.NoError(t, err)
	for _, file := range []string{o.BuiltinCA, o.ExternalCA, o.ConsoleCA} {
		require.NoError(t, os.WriteFile(file, crt, 0600))
	}
	t.Setenv("PGSSLROOTCERT", o.BuiltinCA)
	pins, err := json.Marshal(externalProviderPins{
		DiscoveryURL: p.ExternalIssuer + "/discovery", JWKSURL: p.ExternalIssuer + "/keys", AuthorizationURL: p.ExternalIssuer + "/authorize",
		TokenURL: p.ExternalIssuer + "/token", Callback: "https://fleet.example.org/auth/callback/external"})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(o.ExternalPins, pins, 0600))
	put := func(name string, data map[string][]byte) {
		require.NoError(t, k.Tracker().Add(&v1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: p.Namespace}, Data: data}))
	}
	for _, name := range []string{"fleet-tls", "fleet-identity-tls", "fleet-identity-broker-tls"} {
		put(name, map[string][]byte{"tls.crt": crt, "tls.key": key})
	}
	inputs := providerTestInputs()
	inputs["plan"] = []byte(p.digest())
	inputs["broker-ca.crt"], inputs["db-ca.crt"] = crt, crt
	inputs["adoption-keys.json"] = []byte(fmt.Sprintf("{\"project\":\"%s\"}", strings.Repeat("a", 64)))
	put("fleet-provider-operator", inputs)
	report := func(phase string) provider.DatabaseReport {
		h.phases = append(h.phases, phase)
		if h.stop == phase {
			return provider.DatabaseReport{State: "enabled, proof pending", Problems: []string{providerDryRunCanary}}
		}
		return provider.DatabaseReport{State: "adoption verified"}
	}
	h.steps = providerInstallSteps{
		offlineOnly: true,
		connect:     func(*providerRun, context.Context) error { return nil },
		verify: func(ctx context.Context, r *providerRun, stage provider.MarkerStage) provider.DatabaseReport {
			switch stage {
			case provider.Pending:
				return report("pending")
			case provider.Resuming:
				return report("resuming")
			default:
				t.Fatal("invalid stage")
				return provider.DatabaseReport{}
			}
		},
		seed: func(r *providerRun, ctx context.Context, key, fp string, out io.Writer) error {
			require.NoError(t, r.s.install.check(ctx))
			require.NotEmpty(t, fp)
			if len(report(r.o.Operation).Problems) > 0 {
				return errProviderDB
			}
			return r.publish(ctx, key)
		},
		adoption: func(ctx context.Context, r *providerRun, verifyOnly bool) provider.DatabaseReport {
			require.NoError(t, r.s.install.check(ctx))
			if verifyOnly {
				return report("verify")
			}
			return report("activate")
		},
	}
	return h
}

func (h *installHarness) run(t *testing.T) error {
	t.Helper()
	h.k.ClearActions()
	h.phases = nil
	h.out.Reset()
	err := installProviderWithSteps(t.Context(), h.o, &h.out, func(string) (providerInstallCluster, error) { return h.c, nil }, h.steps)
	require.NotContains(t, h.out.String(), providerDryRunCanary)
	if err != nil {
		require.NotContains(t, err.Error(), providerDryRunCanary)
		require.Empty(t, h.out.String())
	}
	for _, action := range h.k.Actions() {
		switch action.GetVerb() {
		case "get", "list":
			continue
		case "create":
			require.Contains(t, []string{"selfsubjectreviews", "namespaces", "leases", "secrets"}, action.GetResource().Resource)
		case "delete", "update":
			if action.GetResource().Resource == "secrets" {
				require.True(t, h.o.ReplacePendingTrust)
				require.Equal(t, "delete", action.GetVerb())
				del := action.(kt.DeleteAction)
				require.Equal(t, consoleTrust, del.GetName())
				pre := del.GetDeleteOptions().Preconditions
				require.NotNil(t, pre)
				require.Equal(t, "original", string(*pre.UID))
				require.Equal(t, "10", *pre.ResourceVersion)
				continue
			}
			require.Equal(t, "leases", action.GetResource().Resource)
		default:
			t.Fatalf("unexpected mutation %s", action.GetVerb())
		}
	}
	return err
}

func (h *installHarness) noWrites(t *testing.T) {
	t.Helper()
	assertNoProviderWrites(t, h.k.Actions())
}

func assertNoProviderWrites(t *testing.T, actions []kt.Action) {
	t.Helper()
	for _, a := range actions {
		// SelfSubjectReview is a non-persisting authentication query.
		if a.GetResource().Resource != "selfsubjectreviews" {
			require.Contains(t, []string{"get", "list"}, a.GetVerb(), a.GetResource().Resource)
		}
	}
}

func (h *installHarness) secret(t *testing.T, name string) *v1.Secret {
	t.Helper()
	s, err := h.k.CoreV1().Secrets(h.p.Namespace).Get(t.Context(), name, metav1.GetOptions{})
	require.NoError(t, err)
	return s
}

func TestProviderInstallInterruptions(t *testing.T) {
	h := newInstallHarness(t)
	fail := consoleTrust
	h.k.PrependReactor("create", "secrets", func(a kt.Action) (bool, runtime.Object, error) {
		if a.(kt.CreateAction).GetObject().(*v1.Secret).Name == fail {
			return true, nil, errors.New(providerDryRunCanary)
		}
		return false, nil, nil
	})
	require.ErrorContains(t, h.run(t), fail)
	require.Equal(t, []string{"pending"}, h.phases)
	escrow, err := os.ReadFile(h.o.Escrow)
	require.NoError(t, err)
	h.o.Request = "different"
	require.ErrorContains(t, h.run(t), "fleet-provider-intent")
	h.noWrites(t)
	h.o.Request = "initial-1"
	fail = "fleet-browser"
	require.ErrorContains(t, h.run(t), fail)
	require.Equal(t, []string{"pending", "pending", "resume"}, h.phases)
	fail = ""
	h.stop = "activate"
	require.ErrorContains(t, h.run(t), "proof pending")
	require.Equal(t, []string{"resuming", "resume", "activate"}, h.phases)
	cookie := h.secret(t, "fleet-browser").Data["cookie-key"]
	h.stop = "verify"
	require.Error(t, h.run(t))
	require.Equal(t, []string{"resuming", "resume", "activate", "verify"}, h.phases)
	h.stop = ""
	require.NoError(t, h.run(t))
	require.Equal(t, []string{"resuming", "resume", "activate", "verify"}, h.phases)
	require.Contains(t, h.out.String(), "No provider workloads or public route deployed")
	require.Contains(t, h.out.String(), "Sign-in is unavailable")
	require.NotContains(t, h.out.String(), "https://")
	after, err := os.ReadFile(h.o.Escrow)
	require.NoError(t, err)
	require.True(t, bytes.Equal(escrow, after))
	require.True(t, bytes.Equal(cookie, h.secret(t, "fleet-browser").Data["cookie-key"]))
	require.Equal(t, []string{"builtin.crt", "external.crt", "external.json", "managed.json"}, slices.Sorted(maps.Keys(h.secret(t, consoleTrust).Data)))
	for _, name := range []string{consoleTrust, "fleet-provider-intent", "fleet-auth", providerRoot, "fleet-identity-db", "fleet-db", "fleet-identity-broker", "fleet-browser", "fleet-standing"} {
		obj := h.secret(t, name)
		require.True(t, obj.Immutable != nil && *obj.Immutable)
		require.Equal(t, "dcctl", obj.Labels["app.kubernetes.io/managed-by"])
		require.Equal(t, h.p.ClusterUID, obj.Labels["devicechain.io/cluster"])
		require.Equal(t, h.p.digest(), obj.Annotations["devicechain.io/target"])
		for _, val := range obj.Data {
			if len(val) > 15 {
				require.False(t, strings.Contains(h.out.String(), string(val)))
			}
		}
	}
}

func TestProviderInstallConflicts(t *testing.T) {
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	for _, tc := range []struct {
		name   string
		change func(*v1.Secret)
	}{
		{consoleTrust, func(s *v1.Secret) { delete(s.Labels, "app.kubernetes.io/managed-by") }},
		{consoleTrust, func(s *v1.Secret) { s.Labels["devicechain.io/cluster"] = "other" }},
		{consoleTrust, func(s *v1.Secret) { s.Data["builtin.crt"] = []byte(providerDryRunCanary) }},
		{"fleet-provider-intent", func(s *v1.Secret) { s.Data["fingerprint"] = []byte(providerDryRunCanary) }},
		{"fleet-provider-intent", func(s *v1.Secret) { s.Data["target"] = []byte(providerDryRunCanary) }},
		{"fleet-provider-intent", func(s *v1.Secret) { s.Annotations["devicechain.io/request"] = "other" }},
		{"fleet-provider-intent", func(s *v1.Secret) { s.Immutable = nil }},
		{"fleet-provider-intent", func(s *v1.Secret) { s.Data["extra"] = []byte(providerDryRunCanary) }},
		{providerRoot, func(s *v1.Secret) { s.Data["root-key"] = []byte(providerDryRunCanary) }},
		{"fleet-identity-db", func(s *v1.Secret) { s.Data["ca.crt"] = []byte(providerDryRunCanary) }},
		{"fleet-db", func(s *v1.Secret) { s.Data["dsn"] = []byte(providerDryRunCanary) }},
		{"fleet-browser", func(s *v1.Secret) {
			s.Data["cookie-key"] = []byte(base64.StdEncoding.EncodeToString(providerEntropy()))
		}},
	} {
		orig := h.secret(t, tc.name)
		changed := orig.DeepCopy()
		tc.change(changed)
		put := func(obj *v1.Secret) {
			require.NoError(t, h.k.Tracker().Update(v1.SchemeGroupVersion.WithResource("secrets"), obj, h.p.Namespace))
		}
		put(changed)
		require.ErrorContains(t, h.run(t), tc.name)
		h.noWrites(t)
		require.Empty(t, h.phases)
		put(orig)
	}
}

func TestProviderInstallRefusals(t *testing.T) {
	for _, what := range []string{"plan", "operator", "temporary", "adoption", "ca", "issuer", "pins", "lease", "deployment", "replicaset", "pod", "database"} {
		t.Run(what, func(t *testing.T) {
			h := newInstallHarness(t)
			m := metav1.ObjectMeta{Name: "devicechain-fleet-provider", Namespace: h.p.Namespace, Labels: map[string]string{"app.kubernetes.io/name": "devicechain-fleet-provider"}}
			add := func(obj runtime.Object) { require.NoError(t, h.k.Tracker().Add(obj)) }
			switch what {
			case "plan":
				h.o.Namespace = "other"
			case "operator", "adoption":
				s := h.secret(t, "fleet-provider-operator")
				if what == "operator" {
					s.Data["plan"] = nil
				} else {
					s.Data["adoption-keys.json"] = nil
				}
				require.NoError(t, h.k.Tracker().Update(v1.SchemeGroupVersion.WithResource("secrets"), s, h.p.Namespace))
			case "temporary":
				require.NoError(t, os.WriteFile(h.o.TemporaryFile, []byte("short"), 0600))
			case "ca":
				t.Setenv("PGSSLROOTCERT", h.o.TemporaryFile)
			case "issuer":
				h.o.BuiltinCA = h.o.ExternalCA
				other, _, err := certutil.GenerateSelfSignedCertKey("login.example.org", nil, nil)
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(h.o.BuiltinCA, other, 0600))
			case "pins":
				require.NoError(t, os.WriteFile(h.o.ExternalPins, []byte("{\"Callback\":\"https://fleet.example.org/auth/callback/external\"}"), 0600))
			case "lease":
				ns, err := operator.Namespace()
				require.NoError(t, err)
				add(&coord.Lease{ObjectMeta: metav1.ObjectMeta{Name: claimLeaseName, Namespace: ns}})
			case "deployment":
				add(&apps.Deployment{ObjectMeta: m})
			case "replicaset":
				add(&apps.ReplicaSet{ObjectMeta: m})
			case "pod":
				add(&v1.Pod{ObjectMeta: m})
			case "database":
				h.stop = "pending"
			}
			require.Error(t, h.run(t))
			h.noWrites(t)
			require.NoFileExists(t, h.o.Escrow)
		})
	}
}

func TestProviderInstallFence(t *testing.T) {
	for _, swap := range []bool{false, true} {
		h := newInstallHarness(t)
		lost := false
		h.k.PrependReactor("get", "secrets", func(a kt.Action) (bool, runtime.Object, error) {
			if a.(kt.GetAction).GetName() == "fleet-db" && slices.Equal(h.phases, []string{"pending", "bootstrap"}) {
				lost = true
			}
			return false, nil, nil
		})
		h.k.PrependReactor("get", "leases", func(a kt.Action) (bool, runtime.Object, error) {
			if lost && !swap {
				return true, &coord.Lease{}, nil
			}
			return false, nil, nil
		})
		h.k.PrependReactor("get", "namespaces", func(a kt.Action) (bool, runtime.Object, error) {
			if lost && swap && a.(kt.GetAction).GetName() == "kube-system" {
				return true, &v1.Namespace{ObjectMeta: metav1.ObjectMeta{UID: "replacement"}}, nil
			}
			return false, nil, nil
		})
		require.Error(t, h.run(t))
		require.True(t, lost)
		require.Equal(t, []string{"pending", "bootstrap"}, h.phases)
		for _, a := range h.k.Actions() {
			if a.GetVerb() == "create" && a.GetResource().Resource == "secrets" {
				require.NotEqual(t, "fleet-db", a.(kt.CreateAction).GetObject().(*v1.Secret).Name)
			}
			require.NotEqual(t, "delete", a.GetVerb())
		}
		lost = false
		ns, err := operator.Namespace()
		require.NoError(t, err)
		require.NoError(t, h.k.Tracker().Delete(coord.SchemeGroupVersion.WithResource("leases"), ns, claimLeaseName))
		require.NoError(t, h.run(t))
		require.Equal(t, []string{"resuming", "resume", "activate", "verify"}, h.phases)
	}
}

func TestProviderInstallEscrowFence(t *testing.T) {
	h := newInstallHarness(t)
	escrowBeforePublish = func() {
		ns, err := operator.Namespace()
		require.NoError(t, err)
		require.NoError(t, h.k.Tracker().Delete(coord.SchemeGroupVersion.WithResource("leases"), ns, claimLeaseName))
	}
	t.Cleanup(func() { escrowBeforePublish = nil })
	require.Error(t, h.run(t))
	require.NoFileExists(t, h.o.Escrow)
	require.Equal(t, []string{"pending"}, h.phases)
	escrowBeforePublish = nil
	h.stop = "bootstrap"
	require.Error(t, h.run(t))
	require.Equal(t, []string{"pending", "bootstrap"}, h.phases)
	h.stop = ""
	require.NoError(t, h.run(t))
	require.Equal(t, []string{"resuming", "resume", "activate", "verify"}, h.phases)
}

func TestInstallLeaseLossCancelsWork(t *testing.T) {
	for _, phase := range []string{"seed", "activate", "verify"} {
		t.Run(phase, func(t *testing.T) {
			h := newInstallHarness(t)
			lost := false
			lose := func(ctx context.Context, r *providerRun) {
				require.NoError(t, ctx.Err())
				r.s.install.claim.setLost(ErrClaimLost)
				require.ErrorIs(t, ctx.Err(), context.Canceled)
				lost = true
			}
			if phase == "seed" {
				h.steps.seed = func(r *providerRun, ctx context.Context, _, _ string, _ io.Writer) error {
					lose(ctx, r)
					return ctx.Err()
				}
			} else {
				h.steps.adoption = func(ctx context.Context, r *providerRun, verify bool) provider.DatabaseReport {
					if verify == (phase == "verify") {
						lose(ctx, r)
					}
					return provider.DatabaseReport{State: "adoption verified"}
				}
			}
			require.Error(t, h.run(t))
			require.True(t, lost)
		})
	}
}

func TestInstallEscrowReservation(t *testing.T) {
	h := newInstallHarness(t)
	// Stop at the first write after publication. The ticket must already
	// exist even if this process never starts the bootstrap.
	first := h.o.Escrow
	h.k.PrependReactor("create", "secrets", func(a kt.Action) (bool, runtime.Object, error) {
		switch a.(kt.CreateAction).GetObject().(*v1.Secret).Name {
		case "fleet-provider-intent":
			require.NoFileExists(t, first)
		case consoleTrust:
			require.FileExists(t, first)
			return true, nil, errors.New(providerDryRunCanary)
		}
		return false, nil, nil
	})
	require.ErrorContains(t, h.run(t), consoleTrust)
	h.o.Escrow = first + ".other"
	err := h.run(t)
	require.ErrorContains(t, err, "fleet-provider-intent")
	require.ErrorContains(t, err, "Restore the original --escrow")
	h.noWrites(t)
	require.NoFileExists(t, h.o.Escrow)
}

func TestInstallPendingTrust(t *testing.T) {
	h := newInstallHarness(t)
	// A failed escrow write cannot leave immutable trust behind.
	escrowBeforePublish = func() { require.NoError(t, os.Mkdir(h.o.Escrow, 0700)) }
	t.Cleanup(func() { escrowBeforePublish = nil })
	require.Error(t, h.run(t))
	_, err := h.k.CoreV1().Secrets(h.p.Namespace).Get(t.Context(), consoleTrust, metav1.GetOptions{})
	require.True(t, apierrors.IsNotFound(err))
}

// stampTrust gives the trust Secret the identity a real API server assigns. The
// replacement's delete preconditions name it.
func (h *installHarness) stampTrust() {
	h.k.PrependReactor("create", "secrets", func(a kt.Action) (bool, runtime.Object, error) {
		obj := a.(kt.CreateAction).GetObject().(*v1.Secret)
		if obj.Name == consoleTrust {
			obj.UID = "original"
			obj.ResourceVersion = "10"
		}
		return false, nil, nil
	})
}

func TestInstallTrustCorrection(t *testing.T) {
	h := newInstallHarness(t)
	h.stampTrust()
	h.stop = "bootstrap"
	require.Error(t, h.run(t))
	old := h.secret(t, consoleTrust)
	corrected := append(bytes.Clone(old.Data["external.crt"]), '\n')
	require.NoError(t, os.WriteFile(h.o.ExternalCA, corrected, 0600))
	require.ErrorContains(t, h.run(t), consoleTrust)
	h.noWrites(t)
	h.o.ReplacePendingTrust = true
	h.stop = ""
	require.NoError(t, h.run(t))
	require.True(t, bytes.Equal(corrected, h.secret(t, consoleTrust).Data["external.crt"]))
	require.NoError(t, os.WriteFile(h.o.ExternalCA, old.Data["external.crt"], 0600))
	// Model a consumed marker and ensure the correction never uses Resuming.
	h.stop = "pending"
	require.ErrorIs(t, h.run(t), errProviderDB)
	h.noWrites(t)
	require.True(t, bytes.Equal(corrected, h.secret(t, consoleTrust).Data["external.crt"]))
}

// The first look at the databases happens before the Lease. A second installer can
// complete in between, so only the look under the Lease may permit a replacement.
func TestInstallPendingTrustRecheckedUnderLease(t *testing.T) {
	for _, missing := range []bool{false, true} {
		h := newInstallHarness(t)
		h.stampTrust()
		h.stop = "bootstrap"
		require.Error(t, h.run(t))
		h.stop = ""
		original := h.secret(t, consoleTrust)
		if missing {
			// Lost trust goes through the same refusal as a replacement.
			require.NoError(t, h.k.Tracker().Delete(v1.SchemeGroupVersion.WithResource("secrets"), h.p.Namespace, consoleTrust))
		} else {
			h.o.ReplacePendingTrust = true
			require.NoError(t, os.WriteFile(h.o.ExternalCA, append(bytes.Clone(original.Data["external.crt"]), '\n'), 0600))
		}
		verify, looks := h.steps.verify, 0
		h.steps.verify = func(ctx context.Context, r *providerRun, stage provider.MarkerStage) provider.DatabaseReport {
			require.Equal(t, provider.Pending, stage)
			looks++
			held := r.s.install.claim != nil
			require.Equal(t, looks == 2, held)
			if held {
				require.NoError(t, r.s.install.check(ctx))
				return provider.DatabaseReport{Problems: []string{providerDryRunCanary}}
			}
			return verify(ctx, r, stage)
		}
		require.ErrorIs(t, h.run(t), errProviderDB)
		require.Equal(t, 2, looks)
		for _, a := range h.k.Actions() {
			if a.GetResource().Resource == "secrets" {
				require.Equal(t, "get", a.GetVerb())
			}
		}
		if !missing {
			require.Equal(t, original.Data, h.secret(t, consoleTrust).Data)
		}
	}
}

// Replacement corrects trust files. It never moves the install to another issuer,
// destination or request, and never adopts a Secret that dcctl did not write.
func TestInstallReplacementRefusesOtherRealm(t *testing.T) {
	for name, change := range map[string]func(*testing.T, *installHarness){
		"built-in issuer":  func(_ *testing.T, h *installHarness) { h.p.Issuer = "https://login.example.net" },
		"look-alike":       func(_ *testing.T, h *installHarness) { h.p.ExternalIssuer = "https://external.examp1e.org/realm" },
		"issuer path":      func(_ *testing.T, h *installHarness) { h.p.ExternalIssuer += "2" },
		"external client":  func(_ *testing.T, h *installHarness) { h.p.ExternalClient = "other" },
		"managed issuer":   func(_ *testing.T, h *installHarness) { h.p.Managed[0].Issuer = "https://managed.example.net" },
		"database address": func(_ *testing.T, h *installHarness) { h.p.Fleet.Host = "other.example.org" },
		"request":          func(_ *testing.T, h *installHarness) { h.o.Request = "other" },
		"foreign Secret": func(t *testing.T, h *installHarness) {
			s := h.secret(t, consoleTrust)
			s.Annotations, s.Labels = nil, nil
			require.NoError(t, h.k.Tracker().Update(v1.SchemeGroupVersion.WithResource("secrets"), s, h.p.Namespace))
		},
		"mutable Secret": func(t *testing.T, h *installHarness) {
			s := h.secret(t, consoleTrust)
			s.Immutable = nil
			require.NoError(t, h.k.Tracker().Update(v1.SchemeGroupVersion.WithResource("secrets"), s, h.p.Namespace))
		},
		"another escrow": func(t *testing.T, h *installHarness) {
			s := h.secret(t, "fleet-provider-intent")
			s.Data["fingerprint"] = []byte("another")
			require.NoError(t, h.k.Tracker().Update(v1.SchemeGroupVersion.WithResource("secrets"), s, h.p.Namespace))
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newInstallHarness(t)
			h.stampTrust()
			h.stop = "bootstrap"
			require.Error(t, h.run(t))
			h.stop = ""
			h.o.ReplacePendingTrust = true
			change(t, h)
			// The operator authorized the changed plan, so only custody can refuse it.
			raw, err := json.Marshal(h.p)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(h.o.Plan, raw, 0600))
			inputs := h.secret(t, "fleet-provider-operator")
			inputs.Data["plan"] = []byte(h.p.digest())
			require.NoError(t, h.k.Tracker().Update(v1.SchemeGroupVersion.WithResource("secrets"), inputs, h.p.Namespace))
			before := h.secret(t, consoleTrust)
			require.Error(t, h.run(t))
			h.noWrites(t)
			require.Empty(t, h.phases)
			require.Equal(t, before, h.secret(t, consoleTrust))
		})
	}
}

func TestInstallPublishLockRecovery(t *testing.T) {
	h := newInstallHarness(t)
	lock := h.o.Escrow + ".publishing"
	require.NoError(t, os.WriteFile(lock, nil, 0600))
	err := h.run(t)
	require.ErrorContains(t, err, fmt.Sprintf("%q", lock))
	require.ErrorContains(t, err, "no publisher")
	require.ErrorContains(t, err, "remove just the empty lock")
	require.FileExists(t, lock)
	h.noWrites(t)
}

func TestInstallRequiresPositiveAdoptionProof(t *testing.T) {
	h := newInstallHarness(t)
	h.steps.adoption = func(_ context.Context, _ *providerRun, verify bool) provider.DatabaseReport {
		if verify {
			return provider.DatabaseReport{State: "enabled, proof pending"}
		}
		return provider.DatabaseReport{State: "adoption verified"}
	}
	require.ErrorContains(t, h.run(t), "proof pending")
}

func TestInstallNamesUnsafeAdoptionLogging(t *testing.T) {
	h := newInstallHarness(t)
	h.steps.adoption = func(context.Context, *providerRun, bool) provider.DatabaseReport {
		return provider.DatabaseReport{
			State:                "enabled, proof pending",
			Problems:             []string{provider.ProblemParameterLogging, providerDryRunCanary},
			UnsafeLoggingSetting: "log_parameter_max_length_on_error",
		}
	}
	err := h.run(t)
	require.ErrorContains(t, err, "unsafe PostgreSQL setting log_parameter_max_length_on_error.")
	require.NotContains(t, err.Error(), providerDryRunCanary)
}

func TestInstallReleaseFailure(t *testing.T) {
	for _, stop := range []string{"", "bootstrap"} {
		h := newInstallHarness(t)
		h.stop = stop
		h.k.PrependReactor("delete", "leases", func(kt.Action) (bool, runtime.Object, error) {
			return true, nil, errors.New(providerDryRunCanary)
		})
		err := h.run(t)
		require.ErrorContains(t, err, "could not release dcctl cluster lease")
		if stop != "" {
			require.ErrorIs(t, err, errProviderDB)
		}
	}
}

func TestInstallLostIntentReply(t *testing.T) {
	h := newInstallHarness(t)
	h.k.PrependReactor("create", "secrets", func(a kt.Action) (bool, runtime.Object, error) {
		obj := a.(kt.CreateAction).GetObject().(*v1.Secret)
		if obj.Name == "fleet-provider-intent" {
			obj.Namespace = h.p.Namespace
			require.NoError(t, h.k.Tracker().Add(obj))
			return true, nil, errors.New(providerDryRunCanary)
		}
		return false, nil, nil
	})
	require.ErrorContains(t, h.run(t), "fleet-provider-intent")
	require.NoFileExists(t, h.o.Escrow)
	files, err := filepath.Glob(filepath.Join(filepath.Dir(h.o.Escrow), ".escrow-*.tmp"))
	require.NoError(t, err)
	require.Len(t, files, 1)
	require.ErrorContains(t, h.run(t), "Restore the original")
	h.noWrites(t)
	h.o.Escrow = files[0]
	require.NoError(t, h.run(t))
}

// The API server's reply to a Lease create is not dcctl's to print: it can
// echo anything the server or an intermediary put there. Name the problem in
// dcctl's own words, keeping only a held lock's coordinates.
func TestProviderLeaseErrorsAreDcctlsOwnWords(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"internal", apierrors.NewInternalError(errors.New(providerDryRunCanary)), "cannot acquire dcctl cluster lease. Check the management cluster and retry"},
		{"forbidden", apierrors.NewForbidden(schema.GroupResource{Group: "coordination.k8s.io", Resource: "leases"}, providerDryRunCanary, errors.New(providerDryRunCanary)), "cannot create Leases"},
		{"transport", errors.New(providerDryRunCanary), "cannot acquire dcctl cluster lease. Check the management cluster and retry"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newInstallHarness(t)
			ctx := t.Context()
			f := &providerInstallFence{k: h.k, uid: h.p.ClusterUID}
			require.NoError(t, f.inspect(ctx, h.p, h.o.Request, "install", "v2.0.0"))
			h.k.PrependReactor("create", "leases", func(kt.Action) (bool, runtime.Object, error) {
				return true, nil, tc.err
			})
			err := f.acquire(ctx, h.o.Context)
			require.Error(t, err)
			require.NotContains(t, err.Error(), providerDryRunCanary)
			require.ErrorContains(t, err, tc.want)
			require.Nil(t, f.claim)
		})
	}
}
