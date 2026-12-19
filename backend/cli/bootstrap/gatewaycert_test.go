// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	clienttesting "k8s.io/client-go/testing"
)

// ---------------------------------------------------------------------------
// The Gateway's certificate is a precondition of the steps that make the Gateway the only front end
// ---------------------------------------------------------------------------

func readyGatewayCert(ns string) []gatewayCertVerdict {
	return []gatewayCertVerdict{{Namespace: ns, Gateway: true, Expected: true, Ready: true}}
}

// stubGatewayCertificates swaps the cluster read for a fixed answer and records who was asked about.
func stubGatewayCertificates(t *testing.T, vs []gatewayCertVerdict, err error) *[]string {
	t.Helper()
	prev, prevClass, prevRoutes := readGatewayCertificates, readGatewayClass, deployedChartRouteNames
	t.Cleanup(func() {
		readGatewayCertificates, readGatewayClass, deployedChartRouteNames = prev, prevClass, prevRoutes
	})
	readGatewayClass = func(context.Context, string, string) (string, error) { return "", nil }
	deployedChartRouteNames = func(context.Context, string, string) ([]string, error) { return nil, nil }
	var asked []string
	readGatewayCertificates = func(_ context.Context, _, instance string, _ []string) ([]gatewayCertVerdict, error) {
		asked = append(asked, instance)
		return vs, err
	}
	return &asked
}

// The caller: settleFrontEnd, with --drop-legacy-ingress, against a cluster whose Gateway
// certificate is or is not Ready. Each refusal has its control: the same run with a Ready certificate.
func TestDropLegacyIngressIsRefusedUntilTheGatewayCertificateIsReady(t *testing.T) {
	prev := readFrontEndFacts
	t.Cleanup(func() { readFrontEndFacts = prev })
	readFrontEndFacts = func(context.Context, string, string) (frontEndFacts, error) {
		return frontEndFacts{clusterFrontEnd: clusterFrontEnd{GatewayClass: true, NginxClass: true},
			InstanceHasIngress: true, InstanceHasGateway: true, InstanceGatewaySecret: gatewayCutoverSecret}, nil
	}
	run := func(drop bool) (*State, error) {
		st := &State{Instance: "prod", DropLegacyIngress: drop}
		return st, settleFrontEnd(t.Context(), st)
	}
	ns := InstanceNamespace("prod")

	for name, vs := range map[string][]gatewayCertVerdict{
		"not Ready":           {{Namespace: ns, Gateway: true, Expected: true, Why: "Certificate gw is not Ready: waiting"}},
		"not the Gateway's":   {{Namespace: ns, Gateway: true, Expected: true, Why: "Certificate x is not controlled by the Gateway"}},
		"no Gateway to go to": {{Namespace: ns}},
	} {
		stubGatewayCertificates(t, vs, nil)
		st, err := run(true)
		if err == nil || !strings.Contains(err.Error(), "Nothing has been changed") {
			t.Errorf("%s: --drop-legacy-ingress was not refused: %v", name, err)
		}
		if st.IngressController != "" {
			t.Errorf("%s: the refusal still settled a front end (%q): something would have rendered", name, st.IngressController)
		}
	}

	// Controls: Ready lets it through, and the same cluster without the flag is refused as an
	// unfinished cutover without reading any certificate (the Ingress objects would be deleted).
	asked := stubGatewayCertificates(t, readyGatewayCert(ns), nil)
	if st, err := run(true); err != nil || st.IngressController != frontEndGateway {
		t.Fatalf("a Ready certificate was refused or mis-settled: %v", err)
	}
	if len(*asked) != 1 || (*asked)[0] != "prod" {
		t.Errorf("the drop read the certificate of %v, want exactly this instance", *asked)
	}
	asked = stubGatewayCertificates(t, []gatewayCertVerdict{{Namespace: ns, Gateway: true, Expected: true}}, nil)
	var unfinished *ErrCutoverUnfinished
	if _, err := run(false); !errors.As(err, &unfinished) || len(*asked) != 0 {
		t.Errorf("without the flag the upgrade read the certificate (%v) or was not refused as unfinished: %v", *asked, err)
	}
	// A Gateway whose Secret the operator supplies has no certificate to wait for.
	stubGatewayCertificates(t, []gatewayCertVerdict{{Namespace: ns, Gateway: true}}, nil)
	if _, err := run(true); err != nil {
		t.Errorf("a Gateway with no cert-manager issuer was refused: %v", err)
	}
	// An unreadable cluster stops a real run.
	stubGatewayCertificates(t, nil, errors.New("connection refused"))
	if _, err := run(true); err == nil {
		t.Error("a certificate that could not be read let the drop through")
	}
}

// The caller: the install's cluster variables, with --remove-legacy-ingress, re-check EVERY instance.
func TestRemoveLegacyIngressChecksEveryInstanceOnTheCluster(t *testing.T) {
	cls := nginxClass()
	run := func(remove bool) ([]string, error) {
		st := installState(ClusterBinding{KubeContext: "gke_p_z_c"}, "local", InstallOptions{RemoveLegacyIngress: remove})
		return installClusterVars(t.Context(), st, fakeTypedWith(&cls, ownNginx(t, st)))
	}
	waiting := []gatewayCertVerdict{
		{Namespace: "dci-a", Gateway: true, Expected: true, Ready: true},
		{Namespace: "dci-b", Gateway: true, Expected: true, Why: "no Certificate issues into Secret devicechain-tls-gateway"},
	}
	asked := stubGatewayCertificates(t, waiting, nil)
	_, err := run(true)
	if err == nil || !strings.Contains(err.Error(), "dci-b") || strings.Contains(err.Error(), "dci-a") || !strings.Contains(err.Error(), "does not change how they are served") {
		t.Fatalf("removal went ahead past an instance with no certificate, or named the wrong one: %v", err)
	}
	if len(*asked) != 1 || (*asked)[0] != "" {
		t.Errorf("the removal read %v, want every instance (the empty name)", *asked)
	}
	// Controls: the same cluster ready (an instance with no Gateway is not this check's), and no flag.
	stubGatewayCertificates(t, []gatewayCertVerdict{waiting[0], {Namespace: "dci-c"}}, nil)
	if vars, err := run(true); err != nil || !slices.Contains(vars, "allow_ingress_nginx_removal=true") {
		t.Errorf("a ready cluster was refused: %v %v", err, vars)
	}
	asked = stubGatewayCertificates(t, waiting, nil)
	if _, err := run(false); err != nil || len(*asked) != 0 {
		t.Errorf("without the flag the install read the certificates (%v) or failed: %v", *asked, err)
	}
}

// The caller: waitForGatewayCertificate fails the run when the Gateway's certificate does not come.
func TestTheCertificateGateFailsTheRun(t *testing.T) {
	prevT, prevP := gatewayCertTimeout, gatewayCertPoll
	gatewayCertTimeout, gatewayCertPoll = 50*time.Millisecond, 5*time.Millisecond
	t.Cleanup(func() { gatewayCertTimeout, gatewayCertPoll = prevT, prevP })

	st := compactState(false)
	st.Instance = "prod"
	st.IngressController, st.GatewayTLSSecret = frontEndGateway, "devicechain-tls-gateway"
	st.Install = &InstallRecord{Settings: InstallSettings{CertManager: true}}
	gw := gwObj("dci-prod", map[string]string{"cert-manager.io/issuer": "dc"}, "devicechain-tls-gateway")

	if err := waitForGatewayCertificate(t.Context(), newFakeCertDynamic(gw), st); err == nil {
		t.Fatal("a Gateway with no certificate passed the gate")
	}
	// A Certificate the Ingress owns is still named for what it is.
	foreign := cert("devicechain-tls", "devicechain-tls-gateway", false, "True")
	err := waitForGatewayCertificate(t.Context(), newFakeCertDynamic(gw, &foreign), st)
	if err == nil || !strings.Contains(err.Error(), "not controlled by the Gateway") {
		t.Errorf("a foreign Certificate: err=%v", err)
	}
}

// cert-manager's HTTP-01 solver Ingress is neither the instance's nor the cluster's.
func TestAnACMESolverIngressIsNotTheInstancesOrTheClusters(t *testing.T) {
	cls := nginxClass()
	own := InstanceNamespace("prod")
	className := cls.Name
	solver := networkingv1.Ingress{ObjectMeta: metav1.ObjectMeta{Namespace: own, Name: "cm-acme-http-solver-abcde",
		Labels: map[string]string{acmeSolverLabel: "true"}}, Spec: networkingv1.IngressSpec{IngressClassName: &className}}
	real := ownedByRelease(networkingv1.Ingress{ObjectMeta: metav1.ObjectMeta{Namespace: own, Name: "devicechain-web"},
		Spec: networkingv1.IngressSpec{IngressClassName: &className}}, "prod")
	classes := []networkingv1.IngressClass{cls}

	f := frontEndFactsFrom(classes, []networkingv1.Ingress{solver}, true, nil, "prod", true)
	if f.InstanceHasIngress || len(f.NginxIngresses) != 0 {
		t.Errorf("a solver Ingress counted: instance=%v cluster=%v", f.InstanceHasIngress, f.NginxIngresses)
	}
	if _, err := planClusterFrontEnd(f.clusterFrontEnd, false, true); err != nil {
		t.Errorf("a solver Ingress blocked the controller's removal: %v", err)
	}
	// Negative control: a real Ingress beside the solver is counted, and the solver still is not.
	f = frontEndFactsFrom(classes, []networkingv1.Ingress{solver, real}, true, nil, "prod", true)
	if !f.InstanceHasIngress || len(f.NginxIngresses) != 1 || !strings.HasSuffix(f.NginxIngresses[0], "/devicechain-web") {
		t.Errorf("a real Ingress beside a solver: instance=%v cluster=%v", f.InstanceHasIngress, f.NginxIngresses)
	}
	if _, err := planClusterFrontEnd(f.clusterFrontEnd, false, true); err == nil {
		t.Error("removal went ahead with a real Ingress left")
	}
}

// The ca.crt hint names the Secret that is actually serving.
func TestTheServingSecretFollowsTheFrontEnd(t *testing.T) {
	for name, tc := range map[string]struct {
		st   State
		want string
	}{
		"the Gateway alone":      {State{IngressController: frontEndGateway, GatewayTLSSecret: gatewayCutoverSecret}, gatewayCutoverSecret},
		"a new Gateway instance": {State{IngressController: frontEndGateway}, defaultTLSSecret},
	} {
		if got := servingTLSSecret(&tc.st); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

// gwObj is an instance's Gateway: annotated as given, https listener naming secret (none if empty).
func gwObj(ns string, annotations map[string]string, secret string) *unstructured.Unstructured {
	listeners := []interface{}{map[string]interface{}{"name": "http", "protocol": "HTTP", "port": int64(80)}}
	if secret != "" {
		listeners = append(listeners, map[string]interface{}{"name": "https", "protocol": "HTTPS", "port": int64(443),
			"tls": map[string]interface{}{"certificateRefs": []interface{}{map[string]interface{}{"name": secret}}}})
	}
	u := &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "gateway.networking.k8s.io/v1", "kind": "Gateway",
		"metadata": map[string]interface{}{"name": instanceGatewayName, "namespace": ns},
		"spec":     map[string]interface{}{"listeners": listeners},
	}}
	if annotations != nil {
		u.SetAnnotations(annotations)
	}
	return u
}

// certIn is cert() in another namespace.
func certIn(ns, name, secret string, owned bool, ready string) *unstructured.Unstructured {
	c := cert(name, secret, owned, ready)
	c.SetNamespace(ns)
	return &c
}

// T1: the REAL read, over a fake cluster. The verdict is what every caller above acts on, and the
// mutants `v.Expected = false` / dropping the ClusterIssuer arm each turn a row below red.
func TestTheGatewayCertificateReadSeesWhatTheClusterHolds(t *testing.T) {
	const secret = "devicechain-tls-gateway"
	read := func(t *testing.T, instance string, objs ...*unstructured.Unstructured) []gatewayCertVerdict {
		t.Helper()
		dyn := newFakeCertDynamic(objs...)
		vs, err := gatewayCertificatesFrom(t.Context(), dyn, instance, nil)
		if err != nil {
			t.Fatal(err)
		}
		return vs
	}
	one := func(t *testing.T, vs []gatewayCertVerdict) gatewayCertVerdict {
		t.Helper()
		if len(vs) != 1 {
			t.Fatalf("got %d verdicts, want 1: %+v", len(vs), vs)
		}
		return vs[0]
	}

	for name, ann := range map[string]map[string]string{
		"Issuer":        {"cert-manager.io/issuer": "dc"},
		"ClusterIssuer": {"cert-manager.io/cluster-issuer": "letsencrypt"},
		"tls-acme":      {"kubernetes.io/tls-acme": "true"},
	} {
		t.Run(name+" expects a Certificate, Ready when the Gateway controls one", func(t *testing.T) {
			v := one(t, read(t, "prod", gwObj("dci-prod", ann, secret), certIn("dci-prod", "gw", secret, true, "True")))
			if !v.Gateway || !v.Expected || !v.Ready {
				t.Errorf("verdict %+v, want Gateway, Expected, Ready", v)
			}
			// Control: the same Gateway, no Certificate yet, is expected and NOT ready.
			v = one(t, read(t, "prod", gwObj("dci-prod", ann, secret)))
			if !v.Expected || v.Ready || v.Why == "" {
				t.Errorf("no Certificate: verdict %+v, want Expected, not Ready, with a reason", v)
			}
		})
	}
	t.Run("a Certificate with no controlling owner is not the Gateway's", func(t *testing.T) {
		v := one(t, read(t, "prod", gwObj("dci-prod", map[string]string{"cert-manager.io/issuer": "dc"}, secret),
			certIn("dci-prod", "devicechain-tls", secret, false, "True")))
		if !v.Expected || v.Ready || !strings.Contains(v.Why, "not controlled by the Gateway") {
			t.Errorf("verdict %+v", v)
		}
	})
	t.Run("an operator's Secret (no issuer annotation) expects nothing", func(t *testing.T) {
		v := one(t, read(t, "prod", gwObj("dci-prod", map[string]string{"unrelated": "x", "kubernetes.io/tls-acme": "false"}, secret)))
		if !v.Gateway || v.Expected {
			t.Errorf("verdict %+v, want a Gateway that expects no Certificate", v)
		}
	})
	t.Run("an issuer with no https Secret expects nothing", func(t *testing.T) {
		if v := one(t, read(t, "prod", gwObj("dci-prod", map[string]string{"cert-manager.io/issuer": "dc"}, ""))); v.Expected {
			t.Errorf("verdict %+v", v)
		}
	})
	t.Run("no Gateway object is an instance with no Gateway", func(t *testing.T) {
		if v := one(t, read(t, "prod")); v.Gateway || v.Namespace != "dci-prod" {
			t.Errorf("verdict %+v", v)
		}
	})
	t.Run("across the cluster: every Gateway of the name, each its own namespace", func(t *testing.T) {
		vs := read(t, "",
			gwObj("dci-a", map[string]string{"cert-manager.io/issuer": "dc"}, secret), certIn("dci-a", "gw", secret, true, "True"),
			gwObj("dci-b", map[string]string{"cert-manager.io/issuer": "dc"}, secret),
			gwObj("dci-c", nil, secret))
		got := map[string]gatewayCertVerdict{}
		for _, v := range vs {
			got[v.Namespace] = v
		}
		if len(got) != 3 || !got["dci-a"].Ready || got["dci-b"].Ready || !got["dci-b"].Expected || got["dci-c"].Expected {
			t.Errorf("verdicts %+v", vs)
		}
	})
	t.Run("the Gateway API absent (NoMatch) is no Gateways, not an error", func(t *testing.T) {
		for name, absent := range map[string]error{
			"NoMatch":  &meta.NoResourceMatchError{PartialResource: gatewayGVR},
			"NotFound": apierrors.NewNotFound(gatewayGVR.GroupResource(), "devicechain"),
		} {
			dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
				map[schema.GroupVersionResource]string{certificateGVR: "CertificateList", gatewayGVR: "GatewayList", secretGVR: "SecretList"})
			dyn.PrependReactor("*", "gateways", func(clienttesting.Action) (bool, runtime.Object, error) { return true, nil, absent })
			_ = name
			for _, instance := range []string{"prod", ""} {
				vs, err := gatewayCertificatesFrom(t.Context(), dyn, instance, nil)
				if err != nil {
					t.Fatalf("instance %q: %v", instance, err)
				}
				if instance == "" && len(vs) != 0 {
					t.Errorf("cluster-wide: %+v, want none", vs)
				}
				if instance != "" && (len(vs) != 1 || vs[0].Gateway) {
					t.Errorf("instance: %+v, want one verdict with no Gateway", vs)
				}
			}
		}
	})
}

func tlsSecret(ns, name string, keys ...string) *unstructured.Unstructured {
	data := map[string]interface{}{}
	for _, k := range keys {
		data[k] = "eA==" // "x"
	}
	return &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "v1", "kind": "Secret",
		"metadata": map[string]interface{}{"name": name, "namespace": ns},
		"data":     data,
	}}
}

// A Gateway whose https Secret the operator supplies has no certificate to wait for, but the
// Secret still has to exist and be a certificate, or the Gateway serves nothing over https the
// moment the Ingress objects go.
func TestASuppliedHTTPSSecretIsValidatedBeforeTheDrop(t *testing.T) {
	const secret = "mine"
	read := func(objs ...*unstructured.Unstructured) gatewayCertVerdict {
		t.Helper()
		vs, err := gatewayCertificatesFrom(t.Context(), newFakeCertDynamic(objs...), "prod", nil)
		if err != nil || len(vs) != 1 {
			t.Fatalf("read: %v %+v", err, vs)
		}
		return vs[0]
	}
	if v := read(gwObj("dci-prod", nil, secret)); v.Expected || !v.SuppliedMissing || !strings.Contains(v.SuppliedWhy, secret) {
		t.Errorf("a Gateway naming a Secret that does not exist: %+v", v)
	}
	if v := read(gwObj("dci-prod", nil, secret), tlsSecret("dci-prod", secret, "tls.crt")); !v.SuppliedMissing {
		t.Errorf("a Secret without tls.key passed: %+v", v)
	}
	if v := read(gwObj("dci-prod", nil, secret), tlsSecret("dci-prod", secret, "tls.crt", "tls.key")); v.SuppliedMissing {
		t.Errorf("a complete Secret was refused: %+v", v)
	}
	if v := read(gwObj("dci-prod", nil, "")); v.SuppliedMissing {
		t.Errorf("a Gateway with no https listener has no Secret to miss: %+v", v)
	}

	// The caller: --drop-legacy-ingress refuses it, and a good Secret is the control.
	prev := readFrontEndFacts
	t.Cleanup(func() { readFrontEndFacts = prev })
	readFrontEndFacts = func(context.Context, string, string) (frontEndFacts, error) {
		return frontEndFacts{clusterFrontEnd: clusterFrontEnd{GatewayClass: true, NginxClass: true},
			InstanceHasIngress: true, InstanceHasGateway: true}, nil
	}
	ns := InstanceNamespace("prod")
	stubGatewayCertificates(t, []gatewayCertVerdict{{Namespace: ns, Gateway: true, SuppliedSecret: secret, SuppliedMissing: true,
		SuppliedWhy: "Secret mine does not exist"}}, nil)
	st := &State{Instance: "prod", DropLegacyIngress: true}
	if err := settleFrontEnd(t.Context(), st); err == nil || !strings.Contains(err.Error(), "Secret mine does not exist") ||
		!strings.Contains(err.Error(), "Nothing has been changed") {
		t.Errorf("the drop went ahead over a missing HTTPS Secret: %v", err)
	}
	stubGatewayCertificates(t, []gatewayCertVerdict{{Namespace: ns, Gateway: true, SuppliedSecret: secret}}, nil)
	if err := settleFrontEnd(t.Context(), &State{Instance: "prod", DropLegacyIngress: true}); err != nil {
		t.Errorf("a present Secret was refused: %v", err)
	}
}

func fixedLookup(m map[string][]string) func(context.Context, string) ([]string, error) {
	return func(_ context.Context, h string) ([]string, error) {
		if r, ok := m[h]; ok {
			return r, nil
		}
		return nil, errors.New("no such host")
	}
}

// The drop deletes the routes that serve the host. If DNS still points at the old controller, or
// cannot be read, the operator is told before it happens; it is a warning, not a refusal.
func TestTheDropWarnsWhenDNSStillReachesTheOldController(t *testing.T) {
	f := frontEndFacts{InstanceIngressAddresses: []string{"10.0.0.1"}, InstanceGatewayAddresses: []string{"10.0.0.2"}}
	for _, tc := range []struct {
		name  string
		dns   map[string][]string
		facts frontEndFacts
		warn  string
	}{
		{"DNS on Traefik is quiet", map[string][]string{"iot.example.com": {"10.0.0.2"}}, f, ""},
		{"DNS still on ingress-nginx", map[string][]string{"iot.example.com": {"10.0.0.1"}}, f, "still resolves to"},
		{"DNS on both", map[string][]string{"iot.example.com": {"10.0.0.1", "10.0.0.2"}}, f, "still resolves to"},
		{"DNS on neither", map[string][]string{"iot.example.com": {"10.9.9.9"}}, f, "cannot confirm"},
		{"DNS unreadable", map[string][]string{}, f, "cannot be checked"},
		{"a hostname address is resolved", map[string][]string{"iot.example.com": {"10.0.0.2"}, "lb.example.net": {"10.0.0.2"}},
			frontEndFacts{InstanceIngressAddresses: []string{"10.0.0.1"}, InstanceGatewayAddresses: []string{"lb.example.net"}}, ""},
		{"no addresses to compare", map[string][]string{"iot.example.com": {"10.0.0.2"}}, frontEndFacts{}, "cannot confirm"},
		// DNS already at the Gateway proves nothing about the old controller when its Ingress objects
		// report no address: the warning says that, in its own words.
		{"the Ingress objects report no address", map[string][]string{"iot.example.com": {"10.0.0.2"}},
			frontEndFacts{InstanceGatewayAddresses: []string{"10.0.0.2"}}, "Ingress objects report no address"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := dnsHandoffWarning(t.Context(), "iot.example.com", tc.facts, fixedLookup(tc.dns))
			if tc.warn == "" && got != "" || tc.warn != "" && !strings.Contains(got, tc.warn) {
				t.Errorf("warning = %q, want it to contain %q", got, tc.warn)
			}
		})
	}

	// The caller: settleFrontEnd prints it before the drop goes on, and still goes on.
	prevF, prevR := readFrontEndFacts, resolveHost
	t.Cleanup(func() { readFrontEndFacts, resolveHost = prevF, prevR })
	facts := f
	facts.clusterFrontEnd = clusterFrontEnd{GatewayClass: true, NginxClass: true}
	facts.InstanceHasIngress, facts.InstanceHasGateway = true, true
	readFrontEndFacts = func(context.Context, string, string) (frontEndFacts, error) { return facts, nil }
	resolveHost = fixedLookup(map[string][]string{"iot.example.com": {"10.0.0.1"}})
	stubGatewayCertificates(t, readyGatewayCert(InstanceNamespace("prod")), nil)
	st := &State{Instance: "prod", DropLegacyIngress: true, Values: map[string]string{"ingressHost": "iot.example.com"}}
	var err error
	output := captureOutput(t, func() { err = settleFrontEnd(t.Context(), st) })
	if err != nil {
		t.Fatalf("a DNS warning must not refuse the drop: %v", err)
	}
	if !strings.Contains(output, "still resolves to") {
		t.Errorf("the drop did not warn about DNS:\n%s", output)
	}
}

// programmed is a Gateway the controller reports Programmed, and acceptedRoute an HTTPRoute of the
// instance a controller reports Accepted by it (or not).
func programmed(g *unstructured.Unstructured) *unstructured.Unstructured {
	_ = unstructured.SetNestedSlice(g.Object, []interface{}{map[string]interface{}{"type": "Programmed", "status": "True"}}, "status", "conditions")
	return g
}

func routeObj(ns, name string, accepted bool) *unstructured.Unstructured {
	status := "False"
	if accepted {
		status = "True"
	}
	return &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "gateway.networking.k8s.io/v1", "kind": "HTTPRoute",
		"metadata": map[string]interface{}{"name": name, "namespace": ns},
		"status": map[string]interface{}{"parents": []interface{}{map[string]interface{}{
			"parentRef":  map[string]interface{}{"name": instanceGatewayName},
			"conditions": []interface{}{map[string]interface{}{"type": "Accepted", "status": status}},
		}}},
	}}
}

// A Ready certificate says nothing about whether the Gateway serves. The drop deletes the routes
// that do, so the Gateway must be Programmed and every route of the instance Accepted by it.
func TestTheDropNeedsAProgrammedGatewayWithAcceptedRoutes(t *testing.T) {
	const ns = "dci-prod"
	read := func(objs ...*unstructured.Unstructured) gatewayCertVerdict {
		t.Helper()
		vs, err := gatewayCertificatesFrom(t.Context(), newFakeCertDynamic(objs...), "prod", []string{"devicechain", "devicechain-api"})
		if err != nil || len(vs) != 1 {
			t.Fatalf("read: %v %+v", err, vs)
		}
		return vs[0]
	}
	gw := func() *unstructured.Unstructured { return gwObj(ns, nil, "") }
	if v := read(programmed(gw()), routeObj(ns, "devicechain", true)); v.NotServing != "" {
		t.Errorf("a Programmed Gateway with an Accepted route was judged not serving: %q", v.NotServing)
	}
	if v := read(gw(), routeObj(ns, "devicechain", true)); !strings.Contains(v.NotServing, "Programmed") {
		t.Errorf("a Gateway that is not Programmed passed: %q", v.NotServing)
	}
	if v := read(programmed(gw()), routeObj(ns, "devicechain", true), routeObj(ns, "devicechain-api", false)); !strings.Contains(v.NotServing, "devicechain-api") {
		t.Errorf("a route no controller accepted passed: %q", v.NotServing)
	}
	if v := read(programmed(gw())); !strings.Contains(v.NotServing, "no HTTPRoute") {
		t.Errorf("a Gateway with no routes passed: %q", v.NotServing)
	}

	// The caller: the drop refuses on it, and on a target class that does not exist, judged on
	// the values the upgrade will apply (an overlay may name another class than the live Gateway's).
	prev := readFrontEndFacts
	t.Cleanup(func() { readFrontEndFacts = prev })
	readFrontEndFacts = func(context.Context, string, string) (frontEndFacts, error) {
		return frontEndFacts{clusterFrontEnd: clusterFrontEnd{GatewayClass: true, NginxClass: true},
			InstanceHasIngress: true, InstanceHasGateway: true}, nil
	}
	stubGatewayCertificates(t, []gatewayCertVerdict{{Namespace: ns, Gateway: true, NotServing: "the Gateway is not Programmed"}}, nil)
	if err := settleFrontEnd(t.Context(), &State{Instance: "prod", DropLegacyIngress: true}); err == nil ||
		!strings.Contains(err.Error(), "not Programmed") || !strings.Contains(err.Error(), "Nothing has been changed") {
		t.Errorf("the drop went ahead over a Gateway that does not serve: %v", err)
	}
	stubGatewayCertificates(t, []gatewayCertVerdict{{Namespace: ns, Gateway: true}}, nil)
	var asked []string
	readGatewayClass = func(_ context.Context, _, class string) (string, error) {
		asked = append(asked, class)
		if class == "gone" {
			return "GatewayClass gone does not exist", nil
		}
		return "", nil
	}
	overlay := map[string]interface{}{"ingress": map[string]interface{}{"gateway": map[string]interface{}{"className": "gone"}}}
	if err := settleFrontEnd(t.Context(), &State{Instance: "prod", DropLegacyIngress: true, ValuesOverlay: overlay}); err == nil ||
		!strings.Contains(err.Error(), "GatewayClass gone") {
		t.Errorf("the drop went ahead onto a class that does not exist: %v", err)
	}
	asked = nil
	if err := settleFrontEnd(t.Context(), &State{Instance: "prod", DropLegacyIngress: true}); err != nil || !slices.Equal(asked, []string{"traefik"}) {
		t.Errorf("the default class was refused or not the one asked about (%v): %v", asked, err)
	}
}

func TestTheDropRehearsalCanJudgeTheGatewayWithoutTheRelease(t *testing.T) {
	stubGatewayCertificates(t, nil, nil)
	dyn := newFakeCertDynamic(programmed(gwObj("dci-prod", nil, "")))
	readGatewayCertificates = func(ctx context.Context, _, instance string, routes []string) ([]gatewayCertVerdict, error) {
		return gatewayCertificatesFrom(ctx, dyn, instance, routes)
	}
	unavailable := errors.New("cannot read the Helm release")
	deployedChartRouteNames = func(context.Context, string, string) ([]string, error) {
		return nil, unavailable
	}
	st := &State{Instance: "prod", DryRun: true, NoTLS: true}
	if err := refuseDropWithoutGatewayCertificate(t.Context(), st); err != nil {
		t.Fatalf("the rehearsal refused over an unreadable release: %v", err)
	}
	st.DryRun = false
	if err := refuseDropWithoutGatewayCertificate(t.Context(), st); !errors.Is(err, unavailable) {
		t.Fatalf("the real drop did not refuse over an unreadable release: %v", err)
	}
	deployedChartRouteNames = func(context.Context, string, string) ([]string, error) {
		return []string{}, nil
	}
	if err := refuseDropWithoutGatewayCertificate(t.Context(), st); err == nil || !strings.Contains(err.Error(), "no HTTPRoute") {
		t.Fatalf("the drop went ahead without a chart HTTPRoute: %v", err)
	}
}

// One short deadline bounds every lookup, and anything unresolved or unmatched is a warning: a
// hostname that will not resolve, or an answer set that is not entirely the Gateway's.
func TestTheDNSCheckIsBoundedAndWarnsOnAnythingUnmatched(t *testing.T) {
	hang := func(ctx context.Context, _ string) ([]string, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	prev := dnsDeadline
	dnsDeadline = 50 * time.Millisecond
	t.Cleanup(func() { dnsDeadline = prev })
	f := frontEndFacts{InstanceIngressAddresses: []string{"10.0.0.1"}, InstanceGatewayAddresses: []string{"10.0.0.2"}}
	got := dnsHandoffWarning(t.Context(), "iot.example.com", f, hang)
	if !strings.Contains(got, "cannot be checked") {
		t.Errorf("a hanging resolver was not cut off with a warning: %q", got)
	}
	dnsDeadline = time.Second
	for name, tc := range map[string]struct {
		dns   map[string][]string
		facts frontEndFacts
		warn  string
	}{
		"one Gateway address and one stranger": {map[string][]string{"iot.example.com": {"10.0.0.2", "10.9.9.9"}}, f, "cannot confirm"},
		"nginx hostname does not resolve": {map[string][]string{"iot.example.com": {"10.0.0.2"}},
			frontEndFacts{InstanceIngressAddresses: []string{"old-lb.example.net"}, InstanceGatewayAddresses: []string{"10.0.0.2"}}, "old-lb.example.net"},
		"gateway hostname does not resolve": {map[string][]string{"iot.example.com": {"10.0.0.2"}},
			frontEndFacts{InstanceIngressAddresses: []string{"10.0.0.1"}, InstanceGatewayAddresses: []string{"10.0.0.2", "new-lb.example.net"}}, "new-lb.example.net"},
		"every answer is the Gateway's": {map[string][]string{"iot.example.com": {"10.0.0.2"}}, f, ""},
	} {
		if got := dnsHandoffWarning(t.Context(), "iot.example.com", tc.facts, fixedLookup(tc.dns)); (tc.warn == "") != (got == "") ||
			!strings.Contains(got, tc.warn) {
			t.Errorf("%s: warning = %q, want %q", name, got, tc.warn)
		}
	}
}

// "Local" is decided by where the API server is, not by what the context is called: a remote
// cluster that happens to have kind in its name is neither skipped by the DNS check nor handed
// a local-only port-forward.
func TestLocalIsDecidedByTheClustersRealExposure(t *testing.T) {
	prev := kubeServerOf
	t.Cleanup(func() { kubeServerOf = prev })
	for name, tc := range map[string]struct {
		ctx, server string
		want        bool
	}{
		"kind on loopback":            {"kind-dev", "https://127.0.0.1:41234", true},
		"docker desktop on localhost": {"docker-desktop", "https://localhost:6443", true},
		"remote cluster named kind":   {"prod-kind-east", "https://10.1.2.3:6443", false},
		"remote cluster, public name": {"kind-prod", "https://api.example.com", false},
		"not local by name":           {"gke_p_z_c", "https://127.0.0.1:1", false},
	} {
		kubeServerOf = func(string) string { return tc.server }
		if got := clusterIsLocal(tc.ctx); got != tc.want {
			t.Errorf("%s: clusterIsLocal(%q on %s) = %v, want %v", name, tc.ctx, tc.server, got, tc.want)
		}
	}
}
