// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/hashicorp/terraform-exec/tfexec"
	tfjson "github.com/hashicorp/terraform-json"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"
)

// ---------------------------------------------------------------------------
// The caller wiring: a flag that never reaches the State renders green and does nothing
// ---------------------------------------------------------------------------

// hydrateUpgrade drives the REAL hydrateUpgradeState with the options given, over a declaration
// carrying the annotations given and a cluster that serves the instance's host from ingress-nginx
// with Traefik installed beside it.
func hydrateUpgrade(t *testing.T, opts UpgradeOptions, annotations map[string]string, facts frontEndFacts) *State {
	t.Helper()
	st, err := hydrateUpgradeErr(t, opts, annotations, facts)
	if err != nil {
		t.Fatalf("hydrating: %v", err)
	}
	return st
}

// hydrateUpgradeErr is hydrateUpgrade that hands back the refusal.
func hydrateUpgradeErr(t *testing.T, opts UpgradeOptions, annotations map[string]string, facts frontEndFacts, baseline ...string) (*State, error) {
	t.Helper()
	provider, err := Get("local")
	if err != nil {
		t.Fatal(err)
	}
	creds, err := existingCredentials()
	if err != nil {
		t.Fatal(err)
	}
	deployed := &config.InstanceConfiguration{}
	deployed.Infrastructure.Nats.Tls.Enabled = true
	deployed.Infrastructure.Nats.Tls.Ca = "-----RUNNING CA-----"
	deployed.Infrastructure.Nats.Auth.CalloutIssuerSeed = creds.IssuerSeed
	deployed.Infrastructure.Nats.Auth.Password = creds.ServicePassword
	deployed.Infrastructure.Nats.Auth.SysPassword = creds.SysPassword

	prevDecl, prevDeployed, prevFacts := readInstanceDeclaration, lookupDeployedInstance, readFrontEndFacts
	t.Cleanup(func() {
		readInstanceDeclaration, lookupDeployedInstance, readFrontEndFacts = prevDecl, prevDeployed, prevFacts
	})
	readInstanceDeclaration = func(context.Context, string, string) (*dcv1beta1.Instance, error) {
		version := "v0.17.0"
		if len(baseline) != 0 {
			version = baseline[0]
		}
		inst := atVersion(t, "ghcr.io/devicechain-io", version)
		inst.Annotations = annotations
		return inst, nil
	}
	lookupDeployedInstance = func(context.Context, string, string) (*config.InstanceConfiguration, error) {
		return deployed, nil
	}
	readFrontEndFacts = func(context.Context, string, string) (frontEndFacts, error) { return facts, nil }
	stubOperatorCheck(t, nil)

	written := aWritableState()
	written.Instance = "prod"
	c := fake.NewSimpleClientset(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name: "kube-system", UID: types.UID(testClusterUID)}})
	writeInstallThenBootstrapSecrets(t, c, written)
	settleStringDataLikeAnAPIServer(t, c)
	if err := writeInstalled(context.Background(), c, aCompleteInstall(), installClock); err != nil {
		t.Fatal(err)
	}
	opts.Instance = "prod"
	return hydrateUpgradeState(context.Background(), c, provider,
		ClusterBinding{KubeContext: "gke_p_z_c", Cluster: "devicechain"}, opts)
}

var bothControllers = frontEndFacts{
	clusterFrontEnd:    clusterFrontEnd{GatewayClass: true, NginxClass: true},
	InstanceHasIngress: true,
}

func TestPlainInstallAndUpgradeFromV118KeepServingTheGateway(t *testing.T) {
	for _, tc := range []struct {
		name         string
		nginx, owned bool
	}{
		{name: "DeviceChain nginx", nginx: true, owned: true},
		{name: "Traefik only"},
		{name: "foreign nginx", nginx: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := installState(ClusterBinding{KubeContext: "gke_p_z_c"}, "local", InstallOptions{})
			st.ClusterUID = testClusterUID
			inHome(t)
			var objs []runtime.Object
			if tc.nginx {
				objs = append(objs, &networkingv1.IngressClass{
					ObjectMeta: metav1.ObjectMeta{Name: nginxIngressClass},
					Spec:       networkingv1.IngressClassSpec{Controller: nginxIngressController},
				}, helmRecord(t, "ingress-nginx", ingressNginxNamespace, "deployed"))
			}
			if tc.owned {
				writeClusterState(t, st.ClusterUID, nginxStateJSON(true, "ingress-nginx", ingressNginxNamespace))
			}
			vars, err := installClusterVars(t.Context(), st, fakeTypedWith(objs...))
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Contains(vars, fmt.Sprintf("enable_ingress_nginx=%t", tc.owned)) ||
				slices.Contains(vars, "allow_ingress_nginx_removal=true") {
				t.Fatalf("unexpected plain install variables: %v", vars)
			}
			addresses := []string{traefikAddress}
			if tc.owned {
				addresses = append(addresses, ingressNginxAddress)
			}
			if err := checkEffectiveIngressNginxState(t.Context(), &fakeState{addresses: addresses}, st, vars); err != nil {
				t.Fatalf("effective state refused a plain install: %v", err)
			}

			up, err := hydrateUpgradeErr(t, UpgradeOptions{}, nil, frontEndFacts{
				clusterFrontEnd:    clusterFrontEnd{GatewayClass: true, NginxClass: tc.nginx},
				InstanceHasGateway: true, InstanceGatewaySecret: gatewayCutoverSecret,
			}, "v1.18.0")
			if err != nil {
				t.Fatalf("plain upgrade from v1.18.0: %v", err)
			}
			if up.IngressController != frontEndGateway || up.GatewayTLSSecret != gatewayCutoverSecret || up.LegacyRoutesChecked {
				t.Fatalf("plain upgrade did not keep the serving Gateway and its certificate: %s, %s, checked drop=%v",
					up.IngressController, up.GatewayTLSSecret, up.LegacyRoutesChecked)
			}
		})
	}
}

// The flags reach the State the upgrade acts on, through the real hydration, and change what is
// settled. Each assertion is one the corresponding assignment in hydrateUpgradeState (and in
// applyIngressControllerChoice) has to satisfy: removing either line fails here.
func TestHydrationCarriesTheFrontEndFlagsOntoTheState(t *testing.T) {
	t.Run("no flag: a new instance is served by the Gateway", func(t *testing.T) {
		st := hydrateUpgrade(t, UpgradeOptions{}, nil, frontEndFacts{clusterFrontEnd: bothControllers.clusterFrontEnd, InstanceHasGateway: true})
		if st.IngressController != frontEndGateway {
			t.Errorf("settled %s", st.IngressController)
		}
	})
	t.Run("--ingress-controller nginx is refused by the flag check, naming the replacement", func(t *testing.T) {
		err := ValidateFrontEnd(frontEndNginx)
		if err == nil || !strings.Contains(err.Error(), "--ingress-controller gateway") {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("--drop-legacy-ingress drops the Ingress objects of an instance whose Gateway is serving", func(t *testing.T) {
		stubGatewayCertificates(t, readyGatewayCert(InstanceNamespace("prod")), nil)
		facts := bothControllers
		facts.InstanceHasIngress, facts.InstanceHasGateway = false, true
		st := hydrateUpgrade(t, UpgradeOptions{Options: Options{DropLegacyIngress: true}}, nil, facts)
		if st.IngressController != frontEndGateway || !st.DropLegacyIngress {
			t.Errorf("settled %s drop=%v", st.IngressController, st.DropLegacyIngress)
		}
	})
	t.Run("a recorded nginx does not decide: the live Ingress objects do, and they refuse with the steps", func(t *testing.T) {
		rec := map[string]string{AnnotationIngressController: frontEndNginx}
		_, err := hydrateUpgradeErr(t, UpgradeOptions{}, rec, bothControllers)
		var unfinished *ErrCutoverUnfinished
		if !errors.As(err, &unfinished) || !strings.Contains(err.Error(), "v1.18 dcctl") {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("a recorded nginx that no Ingress backs is stale: the upgrade goes ahead and clears it", func(t *testing.T) {
		rec := map[string]string{AnnotationIngressController: frontEndNginx}
		facts := bothControllers
		facts.InstanceHasIngress, facts.InstanceHasGateway = false, true
		st := hydrateUpgrade(t, UpgradeOptions{}, rec, facts)
		if st.IngressController != frontEndGateway || !st.IngressControllerChange || st.IngressControllerOverride != "" {
			t.Errorf("stale nginx: %s change=%v override=%q", st.IngressController, st.IngressControllerChange, st.IngressControllerOverride)
		}
	})
	t.Run("--ingress-controller gateway replaces the record, and auto clears it", func(t *testing.T) {
		rec := map[string]string{AnnotationIngressController: frontEndNginx}
		facts := bothControllers
		facts.InstanceHasIngress, facts.InstanceHasGateway = false, true
		st := hydrateUpgrade(t, UpgradeOptions{Options: Options{IngressController: frontEndGateway}}, rec, facts)
		if st.IngressController != frontEndGateway || !st.IngressControllerChange || st.IngressControllerOverride != frontEndGateway {
			t.Errorf("gateway over a recorded nginx: %s change=%v override=%q", st.IngressController, st.IngressControllerChange, st.IngressControllerOverride)
		}
		st = hydrateUpgrade(t, UpgradeOptions{Options: Options{IngressController: frontEndAuto}}, rec, facts)
		if st.IngressControllerOverride != "" || !st.IngressControllerChange || st.IngressController != frontEndGateway {
			t.Errorf("auto over a recorded nginx: %s change=%v override=%q", st.IngressController, st.IngressControllerChange, st.IngressControllerOverride)
		}
	})
	t.Run("a record this release does not know is refused without a flag, naming the way out", func(t *testing.T) {
		inst := atVersion(t, "ghcr.io/devicechain-io", "v0.17.0")
		inst.Annotations = map[string]string{AnnotationIngressController: "haproxy"}
		err := applyIngressControllerChoice(&State{Instance: "prod"}, inst, UpgradeOptions{})
		if err == nil || !strings.Contains(err.Error(), "--ingress-controller gateway|auto") {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("a valid --ingress-controller repairs a record this release does not know", func(t *testing.T) {
		rec := map[string]string{AnnotationIngressController: "haproxy"}
		facts := bothControllers
		facts.InstanceHasIngress, facts.InstanceHasGateway = false, true
		for _, flag := range []string{frontEndGateway, frontEndAuto} {
			st := hydrateUpgrade(t, UpgradeOptions{Options: Options{IngressController: flag}}, rec, facts)
			if st.IngressController != frontEndGateway || !st.IngressControllerChange {
				t.Errorf("--ingress-controller %s over haproxy: %s change=%v", flag, st.IngressController, st.IngressControllerChange)
			}
		}
	})
}

// The caller of the install: the State the install runs from carries the flag, and the cluster
// variables it applies carry the consequence.
func TestInstallStateCarriesRemoveLegacyIngressToTheClusterVariables(t *testing.T) {
	cls := nginxClass()
	for _, remove := range []bool{false, true} {
		t.Run(fmt.Sprintf("remove=%v", remove), func(t *testing.T) {
			stubGatewayCertificates(t, readyGatewayCert("dci-prod"), nil)
			st := installState(ClusterBinding{KubeContext: "gke_p_z_c"}, "local", InstallOptions{RemoveLegacyIngress: remove})
			if st.RemoveLegacyIngress != remove {
				t.Fatalf("installState dropped RemoveLegacyIngress: %v", st.RemoveLegacyIngress)
			}
			vars, err := installClusterVars(t.Context(), st, fakeTypedWith(&cls, ownNginx(t, st)))
			if err != nil {
				t.Fatal(err)
			}
			if got := slices.Contains(vars, "allow_ingress_nginx_removal=true"); got != remove {
				t.Errorf("remove=%v but the cluster variables say removal=%v: %v", remove, got, vars)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// The Gateway's certificate
// ---------------------------------------------------------------------------

func TestGatewaySecretFor(t *testing.T) {
	for _, c := range []struct {
		name string
		f    frontEndFacts
		want string
	}{
		{"a new instance takes the chart's own name", frontEndFacts{}, ""},
		{"an instance moving off its Ingress objects takes the new one", frontEndFacts{InstanceHasIngress: true}, gatewayCutoverSecret},
		{"and keeps it once they are gone", frontEndFacts{InstanceHasGateway: true, InstanceGatewaySecret: gatewayCutoverSecret}, gatewayCutoverSecret},
		{"and through the drop", frontEndFacts{InstanceHasGateway: true, InstanceHasIngress: true, InstanceGatewaySecret: gatewayCutoverSecret}, gatewayCutoverSecret},
		{"a Gateway alone on the chart's name keeps it", frontEndFacts{InstanceHasGateway: true, InstanceGatewaySecret: defaultTLSSecret}, ""},
		{"a Gateway on a name of the operator's keeps that", frontEndFacts{InstanceHasGateway: true, InstanceGatewaySecret: "mine"}, "mine"},
	} {
		if got := gatewaySecretFor(c.f); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func cert(name, secret string, ownedByGateway bool, ready string) unstructured.Unstructured {
	u := unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "cert-manager.io/v1", "kind": "Certificate",
		"metadata": map[string]interface{}{"name": name, "namespace": "dci-prod"},
		"spec":     map[string]interface{}{"secretName": secret},
	}}
	if ownedByGateway {
		yes := true
		u.SetOwnerReferences([]metav1.OwnerReference{{APIVersion: "gateway.networking.k8s.io/v1", Kind: "Gateway",
			Name: instanceGatewayName, Controller: &yes}})
	}
	if ready != "" {
		_ = unstructured.SetNestedSlice(u.Object, []interface{}{map[string]interface{}{"type": "Ready", "status": ready, "message": "waiting"}}, "status", "conditions")
	}
	return u
}

// 🔴 A CERTIFICATE UNDER THE RIGHT NAME IS NOT THE GATEWAY'S. One controlled by the Ingress (or by
// nothing) and Ready is what cert-manager's Gateway support refuses to adopt, and it never comes
// back to it.
func TestGatewayCertificateState(t *testing.T) {
	const secret = "devicechain-tls-gateway"
	ok, why := gatewayCertificateState([]unstructured.Unstructured{cert("gw", secret, true, "True")}, secret)
	if !ok {
		t.Fatalf("a Ready Certificate controlled by the Gateway was refused: %s", why)
	}
	for name, certs := range map[string][]unstructured.Unstructured{
		"none at all":               nil,
		"another Secret's":          {cert("other", "something-else", true, "True")},
		"not controlled by it":      {cert("devicechain-tls", secret, false, "True")},
		"controlled but not Ready":  {cert("gw", secret, true, "False")},
		"controlled, no status yet": {cert("gw", secret, true, "")},
	} {
		if ok, why := gatewayCertificateState(certs, secret); ok || why == "" {
			t.Errorf("%s: accepted, or refused without a reason (ok=%v why=%q)", name, ok, why)
		}
	}
	if _, why := gatewayCertificateState([]unstructured.Unstructured{cert("devicechain-tls", secret, false, "True")}, secret); !strings.Contains(why, "delete certificate") {
		t.Errorf("a foreign Certificate's refusal does not say how to clear it: %s", why)
	}
}

func TestWaitForGatewayCertificate(t *testing.T) {
	prevT, prevP := gatewayCertTimeout, gatewayCertPoll
	gatewayCertTimeout, gatewayCertPoll = 50*time.Millisecond, 5*time.Millisecond
	t.Cleanup(func() { gatewayCertTimeout, gatewayCertPoll = prevT, prevP })

	st := compactState(false)
	st.Instance = "prod"
	st.IngressController, st.GatewayTLSSecret = frontEndGateway, "devicechain-tls-gateway"
	issued := map[string]string{"cert-manager.io/cluster-issuer": "letsencrypt"}
	gw := gwObj("dci-prod", issued, "devicechain-tls-gateway")

	good := cert("gw", "devicechain-tls-gateway", true, "True")
	if err := waitForGatewayCertificate(t.Context(), newFakeCertDynamic(gw, &good), st); err != nil {
		t.Fatalf("a Ready Gateway Certificate was waited on in vain: %v", err)
	}
	// Negative control: the same cluster, with the Certificate the Ingress owns instead.
	foreign := cert("devicechain-tls", "devicechain-tls-gateway", false, "True")
	err := waitForGatewayCertificate(t.Context(), newFakeCertDynamic(gw, &foreign), st)
	if err == nil || !strings.Contains(err.Error(), "not controlled by the Gateway") {
		t.Fatalf("a Certificate the Gateway does not control passed the gate: %v", err)
	}
	// Nothing expected: the Gateway asks cert-manager for nothing, names no Secret, is not
	// there, or is not the front end.
	for name, tc := range map[string]struct {
		objs   []*unstructured.Unstructured
		mutate func(*State)
	}{
		"an operator-supplied Secret": {objs: []*unstructured.Unstructured{gwObj("dci-prod", nil, "devicechain-tls-gateway")}},
		"no https Secret":             {objs: []*unstructured.Unstructured{gwObj("dci-prod", issued, "")}},
		"no Gateway":                  {},
		"nginx":                       {objs: []*unstructured.Unstructured{gw}, mutate: func(s *State) { s.IngressController = frontEndNginx }},
	} {
		c := *st
		if tc.mutate != nil {
			tc.mutate(&c)
		}
		if err := waitForGatewayCertificate(t.Context(), newFakeCertDynamic(tc.objs...), &c); err != nil {
			t.Errorf("%s: waited for a certificate nothing was to issue: %v", name, err)
		}
	}
}

// ---------------------------------------------------------------------------
// A re-apply that would drop Traefik is refused before it is applied
// ---------------------------------------------------------------------------

type fakeClusterPlanner struct {
	state *tfjson.State
	plan  *tfjson.Plan
	plans int
}

func (f *fakeClusterPlanner) Show(context.Context, ...tfexec.ShowOption) (*tfjson.State, error) {
	return f.state, nil
}

func (f *fakeClusterPlanner) Plan(_ context.Context, opts ...tfexec.PlanOption) (bool, error) {
	f.plans++
	return true, nil
}

func (f *fakeClusterPlanner) ShowPlanFile(context.Context, string, ...tfexec.ShowOption) (*tfjson.Plan, error) {
	return f.plan, nil
}

// newFakeCertDynamic is a dynamic client holding the Certificates, Gateways and Secrets given.
// Every Certificate with no Secret of its own among them gets one holding a leaf signed by a CA
// and that CA's ca.crt, which is what an instance whose issuer worked has.
func newFakeCertDynamic(objs ...*unstructured.Unstructured) dynamic.Interface {
	dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
		map[schema.GroupVersionResource]string{
			certificateGVR: "CertificateList", gatewayGVR: "GatewayList", secretGVR: "SecretList", httpRouteGVR: "HTTPRouteList", tlsRouteGVR: "TLSRouteList"})
	gvrOf := map[string]schema.GroupVersionResource{"Gateway": gatewayGVR, "Secret": secretGVR, "HTTPRoute": httpRouteGVR, "TLSRoute": tlsRouteGVR}
	have := map[string]bool{}
	// Created by hand: the tracker would guess "gatewaies" for a Gateway.
	for _, o := range objs {
		gvr, ok := gvrOf[o.GetKind()]
		if !ok {
			gvr = certificateGVR
		}
		if o.GetKind() == "Secret" {
			have[o.GetNamespace()+"/"+o.GetName()] = true
		}
		if _, err := dyn.Resource(gvr).Namespace(o.GetNamespace()).Create(context.Background(), o, metav1.CreateOptions{}); err != nil {
			panic(err)
		}
	}
	for _, o := range objs {
		if o.GetKind() != "Certificate" {
			continue
		}
		name, _, _ := unstructured.NestedString(o.Object, "spec", "secretName")
		if name == "" || have[o.GetNamespace()+"/"+name] {
			continue
		}
		have[o.GetNamespace()+"/"+name] = true
		if _, err := dyn.Resource(secretGVR).Namespace(o.GetNamespace()).Create(context.Background(),
			issuedSecret(o.GetNamespace(), name, goodIssuedMaterial()), metav1.CreateOptions{}); err != nil {
			panic(err)
		}
	}
	return dyn
}

func stateWithTraefik() *tfjson.State {
	return &tfjson.State{Values: &tfjson.StateValues{RootModule: &tfjson.StateModule{
		ChildModules: []*tfjson.StateModule{{Resources: []*tfjson.StateResource{{Address: traefikAddress}}}},
	}}}
}

func planDeleting(addresses ...string) *tfjson.Plan {
	p := &tfjson.Plan{}
	for _, a := range addresses {
		p.ResourceChanges = append(p.ResourceChanges, &tfjson.ResourceChange{Address: a,
			Change: &tfjson.Change{Actions: tfjson.Actions{tfjson.ActionDelete}}})
	}
	return p
}

func TestTraefikDeletions(t *testing.T) {
	got := traefikDeletions(planDeleting("module.traefik[0].helm_release.traefik", "module.cnpg[0].helm_release.cnpg", "module.gateway_api_crds[0].x"))
	if !slices.Equal(got, []string{"module.traefik[0].helm_release.traefik", "module.gateway_api_crds[0].x"}) {
		t.Errorf("deletions = %v", got)
	}
	update := &tfjson.Plan{ResourceChanges: []*tfjson.ResourceChange{{Address: "module.traefik[0].helm_release.traefik",
		Change: &tfjson.Change{Actions: tfjson.Actions{tfjson.ActionUpdate}}}}}
	if got := traefikDeletions(update); len(got) != 0 {
		t.Errorf("an update of Traefik was counted as dropping it: %v", got)
	}
	replace := &tfjson.Plan{ResourceChanges: []*tfjson.ResourceChange{{Address: "module.traefik[0].helm_release.traefik",
		Change: &tfjson.Change{Actions: tfjson.Actions{tfjson.ActionDelete, tfjson.ActionCreate}}}}}
	if got := traefikDeletions(replace); len(got) != 1 {
		t.Errorf("a replacement of Traefik (a window with no controller) was not counted: %v", got)
	}
}

func TestADropOfTraefikIsRefusedBeforeTheApply(t *testing.T) {
	// A root whose state does not hold Traefik is never planned for the check: the fresh install pays nothing.
	f := &fakeClusterPlanner{state: &tfjson.State{}}
	if err := refuseAnApplyThatDropsTraefik(t.Context(), f, t.TempDir(), []string{"enable_ingress_nginx=false"}); err != nil {
		t.Fatal(err)
	}
	if f.plans != 0 {
		t.Errorf("a fresh cluster was planned %d time(s) for a check that cannot fire", f.plans)
	}
	// A plain install that keeps ingress-nginx is not checked either.
	f = &fakeClusterPlanner{state: stateWithTraefik()}
	if err := refuseAnApplyThatDropsTraefik(t.Context(), f, t.TempDir(), []string{"enable_traefik=true"}); err != nil || f.plans != 0 {
		t.Errorf("err=%v plans=%d", err, f.plans)
	}
	// Traefik in the state, and a plan that removes it: refused, naming what goes, before any apply.
	f = &fakeClusterPlanner{state: stateWithTraefik(), plan: planDeleting("module.traefik[0].helm_release.traefik")}
	err := refuseAnApplyThatDropsTraefik(t.Context(), f, t.TempDir(), []string{"enable_ingress_nginx=false"})
	if err == nil || !strings.Contains(err.Error(), "module.traefik[0].helm_release.traefik") || f.plans != 1 {
		t.Fatalf("a plan dropping the only controller was not refused (plans=%d): %v", f.plans, err)
	}
	// Control: the same state and a plan that leaves it alone passes.
	f = &fakeClusterPlanner{state: stateWithTraefik(), plan: planDeleting("module.nats[0].x")}
	if err := refuseAnApplyThatDropsTraefik(t.Context(), f, t.TempDir(), []string{"enable_ingress_nginx=false"}); err != nil {
		t.Errorf("a plan that keeps Traefik was refused: %v", err)
	}
}

// The chart refuses to delete the Ingress objects of an earlier release unless told it may, and
// only the checked drop tells it: a plain run never carries the value.
func TestOnlyTheCheckedDropAllowsTheChartToDeleteIngresses(t *testing.T) {
	facts := bothControllers
	facts.InstanceHasGateway = true
	stubGatewayCertificates(t, readyGatewayCert(InstanceNamespace("prod")), nil)
	st := hydrateUpgrade(t, UpgradeOptions{Options: Options{DropLegacyIngress: true}}, nil, facts)
	if v := ingressValues(st)["removeLegacyRoutes"]; v != true {
		t.Errorf("the checked drop did not allow the chart to remove the routes: %v", ingressValues(st))
	}
	plain := &State{Instance: "prod", IngressController: frontEndGateway, DropLegacyIngress: true}
	if _, has := ingressValues(plain)["removeLegacyRoutes"]; has {
		t.Error("a run that did not pass the drop's checks carried removeLegacyRoutes")
	}
	if _, has := ingressValues(&State{Instance: "prod"})["removeLegacyRoutes"]; has {
		t.Error("a plain run carried removeLegacyRoutes")
	}
}
