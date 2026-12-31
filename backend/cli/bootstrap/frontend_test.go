// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	corev1 "k8s.io/api/core/v1"
	clienttesting "k8s.io/client-go/testing"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-exec/tfexec"
	"helm.sh/helm/v3/pkg/chart"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
	"sigs.k8s.io/yaml"
)

func fakeTypedWith(objs ...runtime.Object) kubernetes.Interface {
	return fake.NewSimpleClientset(objs...)
}

func nginxClass() networkingv1.IngressClass {
	return networkingv1.IngressClass{
		ObjectMeta: metav1.ObjectMeta{Name: nginxIngressClass},
		Spec:       networkingv1.IngressClassSpec{Controller: nginxIngressController},
	}
}

func classedIngress(ns, name, class string) networkingv1.Ingress {
	return networkingv1.Ingress{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name},
		Spec:       networkingv1.IngressSpec{IngressClassName: &class},
	}
}

func TestInstallRefusesWhileAnNginxIngressCarriesASnippet(t *testing.T) {
	for _, c := range []struct {
		name, key       string
		grafana, solver bool
	}{
		{name: "server", key: "nginx.ingress.kubernetes.io/server-snippet"},
		{name: "configuration", key: "nginx.ingress.kubernetes.io/configuration-snippet"},
		{name: "auth", key: "nginx.ingress.kubernetes.io/auth-snippet"},
		{name: "stream", key: "nginx.ingress.kubernetes.io/stream-snippet"},
		{name: "modsecurity", key: "nginx.ingress.kubernetes.io/modsecurity-snippet"},
		{name: "any prefix", key: "example.com/custom-snippet"},
		{name: "cluster owned Grafana", key: "nginx.ingress.kubernetes.io/server-snippet", grafana: true},
		{name: "ACME solver", key: "nginx.ingress.kubernetes.io/server-snippet", solver: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			ing := classedIngress("ns", "name", nginxIngressClass)
			ing.Annotations = map[string]string{c.key: "#"}
			if c.grafana {
				ing.Namespace = monitoringNamespace
				ing.Labels = map[string]string{"app.kubernetes.io/name": "grafana", "app.kubernetes.io/instance": monitoringReleaseName}
			}
			if c.solver {
				ing.Labels = map[string]string{acmeSolverLabel: "true"}
			}
			f := frontEndFactsFrom([]networkingv1.IngressClass{nginxClass()}, []networkingv1.Ingress{ing}, false, nil, "", true)
			_, err := planClusterFrontEnd(f.clusterFrontEnd, false, false)
			var snippets *ErrIngressSnippetsInUse
			if !errors.As(err, &snippets) {
				t.Fatalf("err = %v, want *ErrIngressSnippetsInUse", err)
			}
			if want := []string{ing.Namespace + "/" + ing.Name + " (" + c.key + ")"}; !slices.Equal(snippets.Ingresses, want) {
				t.Errorf("Ingresses = %v, want %v", snippets.Ingresses, want)
			}
			if err == nil || !strings.Contains(err.Error(), ing.Namespace+"/"+ing.Name) || !strings.Contains(err.Error(), c.key) {
				t.Fatalf("err = %v, want refusal naming the Ingress and annotation", err)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// Which front end an instance renders
// ---------------------------------------------------------------------------

// The whole decision table, one row per rule. The cluster facts are the inputs; nothing is
// recorded anywhere else except the override, which is the recorded choice or the flag.
func TestChooseFrontEnd(t *testing.T) {
	traefik := clusterFrontEnd{GatewayClass: true}
	both := clusterFrontEnd{GatewayClass: true, NginxClass: true}
	nginxOnly := clusterFrontEnd{NginxClass: true}

	cases := []struct {
		name     string
		facts    frontEndFacts
		local    bool
		override string
		drop     bool
		wantErr  string
		// unfinished says the refusal is the typed ErrCutoverUnfinished.
		unfinished bool
	}{
		{name: "a cluster with no controller at all is refused, not defaulted", facts: frontEndFacts{},
			wantErr: "no ingress controller"},
		{name: "Traefik alone: the Gateway", facts: frontEndFacts{clusterFrontEnd: traefik}},
		{name: "Traefik alone, local: the Gateway", facts: frontEndFacts{clusterFrontEnd: traefik}, local: true},
		{name: "both, a NEW instance on a cloud: the Gateway", facts: frontEndFacts{clusterFrontEnd: both}},
		{name: "both, a NEW instance on a local cluster: the Gateway, on Traefik's NodePort",
			facts: frontEndFacts{clusterFrontEnd: both}, local: true},
		{name: "both, an instance already on the Gateway with no Ingress left: the Gateway alone",
			facts: frontEndFacts{clusterFrontEnd: both, InstanceHasGateway: true}},
		{name: "both, --drop-legacy-ingress with the Gateway in place: the Gateway alone",
			facts: frontEndFacts{clusterFrontEnd: both, InstanceHasIngress: true, InstanceHasGateway: true}, drop: true},
		{name: "both, mid-cutover without --drop-legacy-ingress: refused, the chart would delete the Ingress objects",
			facts:      frontEndFacts{clusterFrontEnd: both, InstanceHasIngress: true, InstanceHasGateway: true},
			wantErr:    "--drop-legacy-ingress",
			unfinished: true},
		{name: "both, an instance with Ingress objects and no Gateway: refused even with --drop-legacy-ingress",
			facts: frontEndFacts{clusterFrontEnd: both, InstanceHasIngress: true}, drop: true,
			wantErr: "no Gateway yet", unfinished: true},
		{name: "an instance with Ingress objects on a cluster with no Traefik: refused",
			facts:   frontEndFacts{clusterFrontEnd: nginxOnly, InstanceHasIngress: true},
			wantErr: "no Gateway API controller yet", unfinished: true},
		{name: "--ingress-controller nginx (or a recorded nginx) is refused, naming the steps that finish the cutover",
			facts: frontEndFacts{clusterFrontEnd: both, InstanceHasGateway: true}, override: frontEndNginx,
			wantErr: "v1.18 dcctl", unfinished: true},
		{name: "a recorded nginx is refused with Traefik alone too: nothing renders it",
			facts: frontEndFacts{clusterFrontEnd: traefik, InstanceHasGateway: true}, override: frontEndNginx,
			wantErr: "upgrade to v2.0", unfinished: true},
		{name: "an instance on a Gateway is not quietly moved when Traefik is gone",
			facts: frontEndFacts{clusterFrontEnd: nginxOnly, InstanceHasGateway: true}, wantErr: "no GatewayClass"},
		{name: "a new instance on a cluster with only ingress-nginx is refused: run dcctl install",
			facts: frontEndFacts{clusterFrontEnd: nginxOnly}, wantErr: "`dcctl install` first"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := chooseFrontEnd(c.facts, c.local, c.override, c.drop, "prod")
			if c.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), c.wantErr) {
					t.Fatalf("err = %v, want one naming %q", err, c.wantErr)
				}
				var unfinished *ErrCutoverUnfinished
				if errors.As(err, &unfinished) != c.unfinished {
					t.Fatalf("err = %v: ErrCutoverUnfinished = %v, want %v", err, !c.unfinished, c.unfinished)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.Controller != frontEndGateway {
				t.Errorf("got %s (%s), want the Gateway: it is the only front end", got.Controller, got.Why)
			}
			if got.Why == "" {
				t.Error("a choice that does not say why is one the operator cannot check")
			}
		})
	}
}

// An nginx instance that FINISHED its cutover on v1.18 (its Gateway serves, its Ingress objects are
// gone) while the controller is still on the cluster: it is accepted by this release, and the
// removal of the old controller is still planned and allowed afterwards.
func TestAFinishedNginxCutoverUpgradesAndThenRemovesTheController(t *testing.T) {
	facts := frontEndFacts{clusterFrontEnd: clusterFrontEnd{GatewayClass: true, NginxClass: true}, InstanceHasGateway: true}
	choice, err := chooseFrontEnd(facts, false, "", false, "prod")
	if err != nil || choice.Controller != frontEndGateway {
		t.Fatalf("a finished cutover is refused: %v %+v", choice, err)
	}
	plan, err := planClusterFrontEnd(facts.clusterFrontEnd, false, true)
	if err != nil {
		t.Fatalf("the removal of the old controller is refused after the cutover: %v", err)
	}
	if !slices.Contains(plan.Vars, "enable_ingress_nginx=false") || !slices.Contains(plan.Vars, "allow_ingress_nginx_removal=true") {
		t.Errorf("the plan does not remove ingress-nginx: %v", plan.Vars)
	}
	// Without the flag the controller is kept, as on every earlier release.
	keep, err := planClusterFrontEnd(facts.clusterFrontEnd, false, false)
	if err != nil || !slices.Contains(keep.Vars, "enable_ingress_nginx=true") {
		t.Errorf("a plain install of a cluster that has ingress-nginx must keep it: %v %v", keep.Vars, err)
	}
}

// A cluster that never had ingress-nginx can never have the module enabled by an install.
func TestANewInstallNeverEnablesIngressNginx(t *testing.T) {
	for _, local := range []bool{false, true} {
		for _, remove := range []bool{false, true} {
			plan, err := planClusterFrontEnd(clusterFrontEnd{GatewayClass: true}, local, remove)
			if err != nil {
				t.Fatal(err)
			}
			if slices.Contains(plan.Vars, "enable_ingress_nginx=true") {
				t.Errorf("local=%v remove=%v enabled ingress-nginx: %v", local, remove, plan.Vars)
			}
		}
	}
}

func TestValidateFrontEnd(t *testing.T) {
	for _, ok := range []string{"", "gateway", "auto"} {
		if err := ValidateFrontEnd(ok); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
	// The refusal names the replacement and the steps; a refusal that said only "unknown"
	// would leave an operator with a script that stopped working and no way forward.
	err := ValidateFrontEnd("nginx")
	if err == nil || !strings.Contains(err.Error(), "--ingress-controller gateway") ||
		!strings.Contains(err.Error(), "v1.18 dcctl") || !strings.Contains(err.Error(), "--drop-legacy-ingress") {
		t.Errorf("nginx refusal = %v", err)
	}
	if err := ValidateFrontEnd("traefik"); err == nil {
		t.Error("an unknown front end was accepted")
	}
}

// The facts are read from objects, and the three ways an Ingress can name its class all count.
func TestFrontEndFactsFromTheObjects(t *testing.T) {
	annotated := networkingv1.Ingress{ObjectMeta: metav1.ObjectMeta{Namespace: "legacy", Name: "a",
		Annotations: map[string]string{legacyIngressClassAnnotation: nginxIngressClass}}}
	byDefault := networkingv1.Ingress{ObjectMeta: metav1.ObjectMeta{Namespace: "defaulted", Name: "b"}}
	other := classedIngress("elsewhere", "c", "traefik")
	own := ownedByRelease(classedIngress(InstanceNamespace("alpha"), "devicechain-api", nginxIngressClass), "alpha")
	grafana := classedIngress(monitoringNamespace, "grafana", nginxIngressClass)
	grafana.Labels = map[string]string{"app.kubernetes.io/name": "grafana", "app.kubernetes.io/instance": monitoringReleaseName}

	t.Run("an Ingress with no class is nginx's only while nginx is the default class", func(t *testing.T) {
		notDefault := frontEndFactsFrom([]networkingv1.IngressClass{nginxClass()},
			[]networkingv1.Ingress{byDefault}, true, nil, "alpha", true)
		if len(notDefault.NginxIngresses) != 0 {
			t.Errorf("an Ingress naming no class was counted while nginx is not the default: %v", notDefault.NginxIngresses)
		}
		def := nginxClass()
		def.Annotations = map[string]string{defaultIngressClassAnnotation: "true"}
		isDefault := frontEndFactsFrom([]networkingv1.IngressClass{def}, []networkingv1.Ingress{byDefault}, true, nil, "alpha", true)
		if !slices.Equal(isDefault.NginxIngresses, []string{"defaulted/b"}) {
			t.Errorf("with nginx the default class, an Ingress naming none is nginx's: %v", isDefault.NginxIngresses)
		}
	})

	f := frontEndFactsFrom([]networkingv1.IngressClass{nginxClass()},
		[]networkingv1.Ingress{annotated, other, own, grafana}, true, &instanceGatewayFact{}, "alpha", true)
	if !f.NginxClass || !f.GatewayClass || !f.InstanceHasGateway {
		t.Errorf("facts = %+v", f)
	}
	if !f.InstanceHasIngress {
		t.Error("the instance's own nginx Ingress was not seen")
	}
	// The legacy annotation counts; another class does not; Grafana's own Ingress, which the
	// cluster root moves in the same apply as the removal, does not block it.
	if want := []string{"dci-alpha/devicechain-api", "legacy/a"}; !slices.Equal(f.NginxIngresses, want) {
		t.Errorf("NginxIngresses = %v, want %v", f.NginxIngresses, want)
	}
	// An IngressClass served by another controller is not nginx.
	foreign := nginxClass()
	foreign.Spec.Controller = "example.com/other"
	if frontEndFactsFrom([]networkingv1.IngressClass{foreign}, nil, true, nil, "", true).NginxClass {
		t.Error("an IngressClass of another controller was taken for ingress-nginx")
	}
}

// settleFrontEnd records the choice on the State and what the chart is then handed.
func TestSettleFrontEndFeedsTheChartValues(t *testing.T) {
	stub := func(f frontEndFacts) {
		prev := readFrontEndFacts
		t.Cleanup(func() { readFrontEndFacts = prev })
		readFrontEndFacts = func(context.Context, string, string) (frontEndFacts, error) { return f, nil }
	}
	both := clusterFrontEnd{GatewayClass: true, NginxClass: true}

	t.Run("a finished cutover renders the Gateway alone", func(t *testing.T) {
		stub(frontEndFacts{clusterFrontEnd: both, InstanceHasGateway: true, InstanceGatewaySecret: gatewayCutoverSecret})
		st := compactState(false)
		st.Values["ingressHost"] = "iot.example.com"
		if err := settleFrontEnd(t.Context(), st); err != nil {
			t.Fatal(err)
		}
		ing := ingressValues(st)
		if _, ok := ing["legacy"]; ok || ing["controller"] != frontEndGateway {
			t.Errorf("ingress values = %v", ing)
		}
	})
	t.Run("an unfinished cutover is refused before anything is rendered", func(t *testing.T) {
		stub(frontEndFacts{clusterFrontEnd: both, InstanceHasIngress: true, InstanceHasGateway: true})
		st := compactState(false)
		err := settleFrontEnd(t.Context(), st)
		var unfinished *ErrCutoverUnfinished
		if !errors.As(err, &unfinished) {
			t.Fatalf("err = %v, want ErrCutoverUnfinished", err)
		}
		if !strings.Contains(err.Error(), "Nothing has been changed") || !strings.Contains(err.Error(), "v1.18 dcctl") {
			t.Errorf("the refusal does not name the steps: %v", err)
		}
	})
	t.Run("an unsettled State renders the Gateway, the default", func(t *testing.T) {
		ing := ingressValues(&State{Values: map[string]string{"ingressHost": "h"}})
		if ing["controller"] != frontEndGateway {
			t.Errorf("ingress values = %v", ing)
		}
		if _, ok := ing["legacy"]; ok {
			t.Error("an unsettled State asked for the cutover window")
		}
	})
	t.Run("a recorded nginx is refused, not rendered", func(t *testing.T) {
		stub(frontEndFacts{clusterFrontEnd: both, InstanceHasGateway: true})
		st := compactState(false)
		st.IngressControllerOverride = frontEndNginx
		if err := settleFrontEnd(t.Context(), st); err == nil {
			t.Fatal("a recorded nginx front end was rendered")
		}
	})
	t.Run("a refused choice stops the run", func(t *testing.T) {
		stub(frontEndFacts{clusterFrontEnd: clusterFrontEnd{NginxClass: true}})
		st := compactState(false)
		st.IngressControllerOverride = frontEndGateway
		if err := settleFrontEnd(t.Context(), st); err == nil {
			t.Fatal("--ingress-controller gateway was accepted on a cluster with no Gateway API controller")
		}
	})
	t.Run("an unreadable cluster stops a run and not a rehearsal", func(t *testing.T) {
		prev := readFrontEndFacts
		t.Cleanup(func() { readFrontEndFacts = prev })
		readFrontEndFacts = func(context.Context, string, string) (frontEndFacts, error) {
			return frontEndFacts{}, errors.New("no route to host")
		}
		if err := settleFrontEnd(t.Context(), compactState(false)); err == nil {
			t.Error("a run went on without knowing what the cluster serves")
		}
		dry := compactState(false)
		dry.DryRun = true
		if err := settleFrontEnd(t.Context(), dry); err != nil {
			t.Errorf("a rehearsal against a cluster that is not there was refused: %v", err)
		}
		if dry.IngressController != frontEndGateway {
			t.Errorf("a rehearsal assumed %q, want the new-install default", dry.IngressController)
		}
	})
}

// ---------------------------------------------------------------------------
// The overlay: nginx-only keys are retired when there is no Ingress to apply them to
// ---------------------------------------------------------------------------

func TestNginxOnlyOverlayKeysAreRetiredUnderTheGateway(t *testing.T) {
	overlay := func() map[string]interface{} {
		return map[string]interface{}{
			"replicas": 2,
			"ingress": map[string]interface{}{
				"uploadMaxBodySize": "2g",
				"className":         "nginx",
				"annotations":       map[string]interface{}{"nginx.ingress.kubernetes.io/proxy-read-timeout": "120"},
			},
		}
	}
	t.Run("an overlay the instance already recorded is dropped from the render, kept in the record", func(t *testing.T) {
		st := compactState(false)
		st.IngressController = frontEndGateway
		st.ValuesOverlay, st.ValuesOverlayRecorded = overlay(), overlay()
		if err := checkNginxOnlyOverlay(stdConsole, st); err != nil {
			t.Fatalf("a recorded overlay was refused: %v", err)
		}
		vals := authoringValues(st)
		ing := vals["ingress"].(map[string]interface{})
		for _, k := range []string{"uploadMaxBodySize", "className", "annotations"} {
			if _, ok := ing[k]; ok {
				t.Errorf("ingress.%s still reaches the chart under the Gateway", k)
			}
		}
		if vals["replicas"] != 2 {
			t.Errorf("an ordinary overlay key was dropped with them: replicas = %v", vals["replicas"])
		}
		if _, ok := st.ValuesOverlay["ingress"].(map[string]interface{})["uploadMaxBodySize"]; !ok {
			t.Error("the overlay in the State, which is what is recorded, lost the key")
		}
	})
	t.Run("a value typed on this run is refused, not silently dropped", func(t *testing.T) {
		st := compactState(false)
		st.IngressController = frontEndGateway
		st.ValuesOverlay = overlay() // nothing recorded: every key is new
		err := checkNginxOnlyOverlay(stdConsole, st)
		if err == nil || !strings.Contains(err.Error(), "ingress.uploadMaxBodySize") {
			t.Fatalf("a new uploadMaxBodySize under the Gateway was not refused: %v", err)
		}
	})
	t.Run("a changed value is a new value", func(t *testing.T) {
		st := compactState(false)
		st.IngressController = frontEndGateway
		st.ValuesOverlay, st.ValuesOverlayRecorded = overlay(), overlay()
		st.ValuesOverlay["ingress"].(map[string]interface{})["uploadMaxBodySize"] = "4g"
		if err := checkNginxOnlyOverlay(stdConsole, st); err == nil {
			t.Error("an uploadMaxBodySize that CHANGED under the Gateway was accepted")
		}
	})
}

// The overlay allowlist for the new keys: the Gateway's own are tunable, the front-end selector and the
// cutover window are dcctl's.
func TestOverlayAllowlistForTheGatewayKeys(t *testing.T) {
	if why := refuseOverlayKey([]string{"ingress", "gateway", "className"}); why != "" {
		t.Errorf("ingress.gateway.className refused: %s", why)
	}
	for _, path := range [][]string{
		{"ingress", "controller"},
		{"ingress", "legacy", "enabled"},
		{"ingress", "gateway", "tlsSecretName"},
		{"ingress", "gateway", "annotations", "cert-manager.io/issuer"},
		{"ingress", "gateway", "annotations", "Cert-Manager.io/cluster-issuer"},
	} {
		if refuseOverlayKey(path) == "" {
			t.Errorf("%s was accepted in an overlay; dcctl owns it", strings.Join(path, "."))
		}
	}
	if why := refuseOverlayKey([]string{"ingress", "gateway", "annotations", "example.com/x"}); why != "" {
		t.Errorf("an ordinary Gateway annotation was refused: %s", why)
	}
}

// ---------------------------------------------------------------------------
// The cluster root: which controllers it runs, and the removal preflight
// ---------------------------------------------------------------------------

func TestPlanClusterFrontEnd(t *testing.T) {
	has := func(p clusterFrontEndPlan, v string) bool { return slices.Contains(p.Vars, v) }
	none := clusterFrontEnd{}
	nginx := clusterFrontEnd{NginxClass: true}

	t.Run("a fresh cloud cluster gets Traefik and never the retired controller", func(t *testing.T) {
		p, err := planClusterFrontEnd(none, false, false)
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range []string{"enable_traefik=true", "enable_gateway_api_crds=true", "enable_ingress_nginx=false"} {
			if !has(p, v) {
				t.Errorf("missing %s: %v", v, p.Vars)
			}
		}
		if has(p, "traefik_use_host_port=true") || has(p, "ingress_use_host_port=true") {
			t.Errorf("a cloud cluster was given host ports: %v", p.Vars)
		}
	})
	t.Run("a fresh local cluster gives Traefik the host ports", func(t *testing.T) {
		p, _ := planClusterFrontEnd(none, true, false)
		if !has(p, "traefik_use_host_port=true") || has(p, "ingress_use_host_port=true") || !has(p, "enable_ingress_nginx=false") {
			t.Errorf("vars = %v", p.Vars)
		}
	})
	t.Run("a cluster with ingress-nginx keeps it and gains Traefik beside it", func(t *testing.T) {
		p, err := planClusterFrontEnd(nginx, false, false)
		if err != nil {
			t.Fatal(err)
		}
		if has(p, "enable_ingress_nginx=false") || has(p, "allow_ingress_nginx_removal=true") {
			t.Errorf("a plain install planned to remove the controller that is serving: %v", p.Vars)
		}
		// The cluster root's default is OFF (a new cluster never gets the retired controller), so a
		// cluster that has it keeps it only by being told to. Absent, the plan would be a removal.
		if !has(p, "enable_ingress_nginx=true") {
			t.Errorf("a plain install over ingress-nginx did not say to keep it, and the root's default is off: %v", p.Vars)
		}
		if !has(p, "enable_traefik=true") {
			t.Errorf("Traefik was not installed beside it: %v", p.Vars)
		}
	})
	t.Run("on a local cluster ingress-nginx keeps the host ports until it is removed", func(t *testing.T) {
		p, _ := planClusterFrontEnd(nginx, true, false)
		if !has(p, "ingress_use_host_port=true") || has(p, "traefik_use_host_port=true") {
			t.Errorf("vars = %v: exactly one controller may hold the node's 80/443", p.Vars)
		}
	})
	t.Run("removal with no Ingress left removes it, and a local Traefik takes the ports in the same apply", func(t *testing.T) {
		p, err := planClusterFrontEnd(nginx, true, true)
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range []string{"enable_ingress_nginx=false", "allow_ingress_nginx_removal=true", "traefik_use_host_port=true"} {
			if !has(p, v) {
				t.Errorf("missing %s: %v", v, p.Vars)
			}
		}
		if has(p, "ingress_use_host_port=true") {
			t.Errorf("both controllers asked for the host ports: %v", p.Vars)
		}
		cloud, _ := planClusterFrontEnd(nginx, false, true)
		if has(cloud, "traefik_use_host_port=true") || !has(cloud, "allow_ingress_nginx_removal=true") {
			t.Errorf("cloud removal vars = %v", cloud.Vars)
		}
	})
	t.Run("asking to remove what is not there is a note, not a failure", func(t *testing.T) {
		p, err := planClusterFrontEnd(none, false, true)
		if err != nil || len(p.Notes) == 0 {
			t.Errorf("err = %v, notes = %v", err, p.Notes)
		}
	})
}

// 🔴 THE PREFLIGHT, WITH ITS NEGATIVE CONTROL. The same cluster is planned twice, the second
// time with one Ingress of nginx's class on it: the first is allowed and the second is
// refused, naming the Ingress. Without the pair, "refused" could be any refusal.
func TestRemovalIsRefusedWhileAnIngressOfTheNginxClassRemains(t *testing.T) {
	classes := []networkingv1.IngressClass{nginxClass()}
	clean := frontEndFactsFrom(classes, []networkingv1.Ingress{
		classedIngress("dci-a", "devicechain-api", "traefik"), // another controller's: not a blocker
	}, true, nil, "", true)
	if _, err := planClusterFrontEnd(clean.clusterFrontEnd, false, true); err != nil {
		t.Fatalf("the control (no Ingress of nginx's class) was refused: %v", err)
	}

	dirty := frontEndFactsFrom(classes, []networkingv1.Ingress{
		classedIngress("dci-a", "devicechain-api", "traefik"),
		classedIngress("dci-b", "devicechain-api", nginxIngressClass),
	}, true, nil, "", true)
	_, err := planClusterFrontEnd(dirty.clusterFrontEnd, false, true)
	var inUse *ErrLegacyIngressInUse
	if !errors.As(err, &inUse) {
		t.Fatalf("removal with an nginx Ingress on the cluster returned %v, want ErrLegacyIngressInUse", err)
	}
	if !slices.Equal(inUse.Ingresses, []string{"dci-b/devicechain-api"}) {
		t.Errorf("the refusal names %v, want exactly the Ingress that blocks it", inUse.Ingresses)
	}
	for _, want := range []string{"dci-b/devicechain-api", "--drop-legacy-ingress", "Nothing has been changed"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	// And the refusal is about REMOVAL: the same dirty cluster takes a plain install.
	if _, err := planClusterFrontEnd(dirty.clusterFrontEnd, false, false); err != nil {
		t.Errorf("a plain install over a cluster that still serves Ingresses was refused: %v", err)
	}
	// A long list is cut, with the count kept.
	var many []networkingv1.Ingress
	for i := 0; i < 20; i++ {
		many = append(many, classedIngress(fmt.Sprintf("dci-%02d", i), "devicechain-api", nginxIngressClass))
	}
	big := frontEndFactsFrom(classes, many, true, nil, "", true)
	_, err = planClusterFrontEnd(big.clusterFrontEnd, false, true)
	if err == nil || !strings.Contains(err.Error(), "20 Ingress") || !strings.Contains(err.Error(), "and 8 more") {
		t.Errorf("a long refusal does not keep its count: %v", err)
	}
}

// The install builds the plan from the cluster it is handed, through the one producer of the
// cluster variables.
func TestInstallClusterVarsCarryTheFrontEndPlan(t *testing.T) {
	st := &State{KubeContext: "gke_p_z_c", RemoveLegacyIngress: true}
	// A cluster with an nginx Ingress on it, as a fake API server.
	cls, blocker := nginxClass(), classedIngress("dci-b", "devicechain-api", nginxIngressClass)
	typed := fakeTypedWith(&cls, &blocker, ownNginx(t, st))
	if _, err := installClusterVars(t.Context(), st, typed); err == nil {
		t.Fatal("--remove-legacy-ingress over a cluster serving an nginx Ingress was not refused")
	}
	st = &State{KubeContext: "gke_p_z_c", ClusterUID: st.ClusterUID}
	vars, err := installClusterVars(t.Context(), st, typed)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(vars, "enable_traefik=true") || slices.Contains(vars, "enable_ingress_nginx=false") {
		t.Errorf("a plain install over nginx planned %v", vars)
	}
	fresh, err := installClusterVars(t.Context(), &State{KubeContext: "gke_p_z_c"}, fakeTypedWith())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(fresh, "enable_ingress_nginx=false") {
		t.Errorf("a fresh cluster planned %v", fresh)
	}
	// With no client there is nothing to read, and nothing is decided.
	none, err := installClusterVars(t.Context(), &State{KubeContext: "gke_p_z_c"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range none {
		if strings.HasPrefix(v, "enable_ingress_nginx=") || strings.HasPrefix(v, "enable_traefik=") {
			t.Errorf("%q: the controllers were planned from nothing", v)
		}
	}
}

// ---------------------------------------------------------------------------
// The chart, rendered, for every profile and every front end
// ---------------------------------------------------------------------------

type frontEndVariant struct {
	name       string
	controller string
}

// The Gateway is the only front end the chart has.
var frontEndVariants = []frontEndVariant{
	{"gateway", frontEndGateway},
}

// kinds counts the routing objects of a manifest and returns each one's certificate Secret.
type routingKinds struct {
	ingresses, gateways, routes int
	ingressSecrets              []string
	gatewaySecrets              []string
	hosts                       map[string]bool
}

func routingKindsOf(t *testing.T, manifest string) routingKinds {
	t.Helper()
	out := routingKinds{hosts: map[string]bool{}}
	for _, doc := range strings.Split(manifest, "\n---") {
		var obj struct {
			Kind string `json:"kind"`
			Spec struct {
				TLS []struct {
					Hosts      []string `json:"hosts"`
					SecretName string   `json:"secretName"`
				} `json:"tls"`
				Rules     []struct{ Host string }
				Hostnames []string `json:"hostnames"`
				Listeners []struct {
					Hostname string `json:"hostname"`
					TLS      struct {
						CertificateRefs []struct{ Name string } `json:"certificateRefs"`
					} `json:"tls"`
				} `json:"listeners"`
			} `json:"spec"`
		}
		if err := yaml.Unmarshal([]byte(doc), &obj); err != nil {
			continue
		}
		switch obj.Kind {
		case "Ingress":
			out.ingresses++
			for _, tl := range obj.Spec.TLS {
				out.ingressSecrets = append(out.ingressSecrets, tl.SecretName)
			}
			for _, r := range obj.Spec.Rules {
				out.hosts[r.Host] = true
			}
		case "Gateway":
			out.gateways++
			for _, l := range obj.Spec.Listeners {
				out.hosts[l.Hostname] = true
				for _, ref := range l.TLS.CertificateRefs {
					out.gatewaySecrets = append(out.gatewaySecrets, ref.Name)
				}
			}
		case "HTTPRoute":
			out.routes++
		}
	}
	return out
}

// Every install profile × every front end, rendered through the production path (helmValues,
// composed into the instance configuration, with the chart's schema), and held to what each
// front end promises.
func TestEveryProfileRendersEveryFrontEnd(t *testing.T) {
	t.Parallel()
	ch := chartForTest(t)
	for i, p := range renderProfiles {
		for _, v := range frontEndVariants {
			t.Run(p.name+"/"+v.name, func(t *testing.T) {
				t.Parallel()
				vals, err := frontEndVariantValues(t.Context(), ch, p, i, v)
				if err != nil {
					t.Fatal(err)
				}
				manifest, err := renderChartClientSide(t.Context(), ch, vals)
				if err != nil {
					t.Fatalf("rendering: %v", err)
				}
				k := routingKindsOf(t, manifest)
				if k.ingresses != 0 || k.gateways != 1 || k.routes == 0 {
					t.Errorf("the Gateway rendered %+v, want the Gateway and its routes alone", k)
				}
			})
		}
	}
}

// frontEndVariantValues is the install values of renderProfiles row i under front end variant v.
func frontEndVariantValues(ctx context.Context, ch *chart.Chart, p renderProfile, i int, v frontEndVariant) (map[string]interface{}, error) {
	st := p.st(profileInstance(i))
	st.IngressController = v.controller
	vals, _, err := releaseValues(ctx, ch, st, nil)
	if err != nil {
		return nil, fmt.Errorf("composing the release values: %w", err)
	}
	if p.overrides != nil {
		ov := p.overrides()
		// A row that names its own front end is a row about that front end.
		if ing, ok := ov["ingress"].(map[string]interface{}); ok {
			delete(ing, "controller")
		}
		vals = mergeFrontEndOverride(ov, vals)
	}
	return vals, nil
}

// mergeFrontEndOverride merges overrides over base the way profileValues does.
func mergeFrontEndOverride(override, base map[string]interface{}) map[string]interface{} {
	out := copyValues(base)
	var walk func(dst, src map[string]interface{})
	walk = func(dst, src map[string]interface{}) {
		for k, v := range src {
			if sm, ok := v.(map[string]interface{}); ok {
				if dm, ok := dst[k].(map[string]interface{}); ok {
					walk(dm, sm)
					continue
				}
			}
			dst[k] = copyValue(v)
		}
	}
	walk(out, override)
	return out
}

// The chart's schema rejects the values that selected the removed Ingress objects, so a direct
// Helm install over old values fails loudly instead of rendering a host that answers nowhere.
func TestTheChartRejectsTheRemovedIngressValues(t *testing.T) {
	t.Parallel()
	ch := chartForTest(t)
	render := func(mutate func(ing map[string]interface{})) error {
		st := compactState(false)
		st.IngressController = frontEndGateway
		vals, _, err := releaseValues(t.Context(), ch, st, nil)
		if err != nil {
			t.Fatal(err)
		}
		mutate(vals["ingress"].(map[string]interface{}))
		_, err = renderChartClientSide(t.Context(), ch, vals)
		return err
	}
	if err := render(func(map[string]interface{}) {}); err != nil {
		t.Fatalf("the control (the Gateway) did not render: %v", err)
	}
	for name, mutate := range map[string]func(map[string]interface{}){
		"controller nginx":  func(ing map[string]interface{}) { ing["controller"] = "nginx" },
		"legacy":            func(ing map[string]interface{}) { ing["legacy"] = map[string]interface{}{"enabled": true} },
		"className":         func(ing map[string]interface{}) { ing["className"] = "nginx" },
		"annotations":       func(ing map[string]interface{}) { ing["annotations"] = map[string]interface{}{"a": "b"} },
		"uploadMaxBodySize": func(ing map[string]interface{}) { ing["uploadMaxBodySize"] = "2g" },
	} {
		if err := render(mutate); err == nil {
			t.Errorf("ingress.%s was accepted by the chart", name)
		}
	}
}

// ---------------------------------------------------------------------------
// The upgrade path: an nginx-front instance becomes a Gateway-front one
// ---------------------------------------------------------------------------

// An instance that was served by ingress-nginx and is upgraded to this release. The chart
// renders no Ingress objects, so a cutover that is not finished is REFUSED before anything is
// rendered; one that is (the Ingress objects dropped, the Gateway serving on its own Secret) renders
// the Gateway alone, keeps the Gateway's Secret, and no other instance is told its host is taken.
func TestAnNginxInstanceUpgradeIsRefusedUntilItsCutoverIsFinished(t *testing.T) {
	const host = "iot.example.com"
	instance := "alpha"

	previously := func() *State {
		st := profileState(false, false, "full")(instance)
		st.IngressHost = host
		st.Values["ingressHost"] = host
		st.ValuesOverlay = map[string]interface{}{
			"replicas": 2,
			"ingress":  map[string]interface{}{"uploadMaxBodySize": "2g"},
		}
		st.ValuesOverlayRecorded = copyValues(st.ValuesOverlay)
		return st
	}
	both := clusterFrontEnd{GatewayClass: true, NginxClass: true}
	prev := readFrontEndFacts
	t.Cleanup(func() { readFrontEndFacts = prev })
	facts := func(f frontEndFacts) {
		readFrontEndFacts = func(context.Context, string, string) (frontEndFacts, error) { return f, nil }
	}

	// Mid-cutover: the Gateway serves beside the instance's Ingress objects. Refused, whether or
	// not the Gateway exists yet.
	for name, f := range map[string]frontEndFacts{
		"both serving":   {clusterFrontEnd: both, InstanceHasIngress: true, InstanceHasGateway: true},
		"no Gateway yet": {clusterFrontEnd: both, InstanceHasIngress: true},
		"no Traefik yet": {clusterFrontEnd: clusterFrontEnd{NginxClass: true}, InstanceHasIngress: true},
	} {
		facts(f)
		st := previously()
		err := settleFrontEnd(t.Context(), st)
		var unfinished *ErrCutoverUnfinished
		if !errors.As(err, &unfinished) {
			t.Fatalf("%s: err = %v, want ErrCutoverUnfinished", name, err)
		}
		if st.IngressController != "" {
			t.Errorf("%s: a refused run settled %q", name, st.IngressController)
		}
	}

	// No host collision: the instance is not told its own host is taken, another instance is.
	claims := []gatewayHostClaim{{Namespace: InstanceNamespace(instance), Host: host}}
	if own := singletonsFrom(nil, nil, claims, instance, host); own.HostHolder != "" {
		t.Errorf("the instance's own Gateway was reported as a collision with held by %q", own.HostHolder)
	}
	if other := singletonsFrom(nil, nil, claims, "beta", host); other.HostHolder != InstanceNamespace(instance) {
		t.Errorf("a second instance on the same host was not refused: holder %q", other.HostHolder)
	}

	// --drop-legacy-ingress with a Ready certificate finishes it: the Gateway alone.
	facts(frontEndFacts{clusterFrontEnd: both, InstanceHasIngress: true, InstanceHasGateway: true, InstanceGatewaySecret: gatewayCutoverSecret})
	stubGatewayCertificates(t, readyGatewayCert(InstanceNamespace(instance)), nil)
	after := previously()
	after.DropLegacyIngress = true
	if err := settleFrontEnd(t.Context(), after); err != nil {
		t.Fatalf("dropping the Ingress objects refused the recorded overlay: %v", err)
	}
	if after.IngressController != frontEndGateway {
		t.Fatalf("settled %s, want the Gateway", after.IngressController)
	}
	afterManifest := renderFor(t, after)
	if k := routingKindsOf(t, afterManifest); k.ingresses != 0 || k.gateways != 1 || k.routes == 0 {
		t.Errorf("after the drop the instance renders %+v", k)
	}
	if strings.Contains(afterManifest, "proxy-body-size") {
		t.Error("an nginx body limit survived into the render")
	}
	// 🔴 THE GATEWAY KEEPS ITS OWN SECRET once the Ingress objects are gone: the old name belongs to
	// the Certificate issued for the Ingress, and handing it back would put two owners on one.
	if k := routingKindsOf(t, afterManifest); !slices.Equal(k.gatewaySecrets, []string{gatewayCutoverSecret}) {
		t.Errorf("after the drop the Gateway names %v, want it to keep %s", k.gatewaySecrets, gatewayCutoverSecret)
	}
	// A later plain upgrade, with the Ingress objects gone, keeps it too, and an overlay from the
	// nginx days neither fails the render nor is applied.
	facts(frontEndFacts{clusterFrontEnd: both, InstanceHasGateway: true, InstanceGatewaySecret: gatewayCutoverSecret})
	plain := previously()
	if err := settleFrontEnd(t.Context(), plain); err != nil {
		t.Fatal(err)
	}
	if plain.GatewayTLSSecret != gatewayCutoverSecret {
		t.Errorf("a plain upgrade after the drop settled secret=%q", plain.GatewayTLSSecret)
	}
	if plain.ValuesOverlay["replicas"] != 2 {
		t.Error("the overlay did not carry")
	}
	renderFor(t, plain)
}

func renderFor(t *testing.T, st *State) string {
	t.Helper()
	vals, _, err := releaseValues(t.Context(), chartForTest(t), st, nil)
	if err != nil {
		t.Fatalf("composing the release values: %v", err)
	}
	manifest, err := renderChartClientSide(t.Context(), chartForTest(t), vals)
	if err != nil {
		t.Fatalf("rendering: %v", err)
	}
	return manifest
}

// Gateways and HTTPRoutes claim a host as an Ingress does.
func TestAHostAGatewayOrRouteClaimsIsTaken(t *testing.T) {
	const host = "iot.example.com"
	for name, claims := range map[string][]gatewayHostClaim{
		"a Gateway listener": {{Namespace: "dci-alpha", Host: host}},
		"an HTTPRoute":       {{Namespace: "dci-alpha", Host: "IOT.example.com"}}, // host names are not case sensitive
	} {
		got := singletonsFrom(nil, nil, claims, "beta", host)
		if got.HostHolder != "dci-alpha" {
			t.Errorf("%s: holder = %q, want dci-alpha", name, got.HostHolder)
		}
	}
	// Negative control: another host, and the instance's own namespace, are not collisions.
	if got := singletonsFrom(nil, nil, []gatewayHostClaim{{Namespace: "dci-alpha", Host: "other.example.com"}}, "beta", host); got.HostHolder != "" {
		t.Errorf("a different host collided: %q", got.HostHolder)
	}
	if got := singletonsFrom(nil, nil, []gatewayHostClaim{{Namespace: InstanceNamespace("beta"), Host: host}}, "beta", host); got.HostHolder != "" {
		t.Errorf("an instance collided with itself: %q", got.HostHolder)
	}
}

// An install that turned ingress-nginx off must not be recorded over a skipped Traefik.
func TestAnInstallWithNoControllerLeftIsRefused(t *testing.T) {
	meta := func(v string) tfexec.OutputMeta { return tfexec.OutputMeta{Value: json.RawMessage(v)} }
	off := []string{"enable_traefik=true", "enable_ingress_nginx=false"}

	err := refuseAClusterLeftWithNoController(off, map[string]tfexec.OutputMeta{
		"gateway_class":      meta(`null`),
		"gateway_api_notice": meta(`"the cluster's Gateway API CRDs are v1.2.0, below the v1.5.1 floor"`),
	})
	if err == nil || !strings.Contains(err.Error(), "below the v1.5.1 floor") || !strings.Contains(err.Error(), "no ingress controller") {
		t.Fatalf("a cluster with no controller was accepted, or refused without the reason: %v", err)
	}
	// Controls, one per way it could be wrongly refused.
	if err := refuseAClusterLeftWithNoController(off, map[string]tfexec.OutputMeta{"gateway_class": meta(`"traefik"`)}); err != nil {
		t.Errorf("a cluster with Traefik was refused: %v", err)
	}
	keep := []string{"enable_traefik=true"} // ingress-nginx kept: a skipped Traefik is a warning there
	if err := refuseAClusterLeftWithNoController(keep, map[string]tfexec.OutputMeta{"gateway_class": meta(`null`)}); err != nil {
		t.Errorf("a cluster that kept ingress-nginx was refused: %v", err)
	}
}

// An Ingress is nginx's if EITHER field names an nginx class, whatever the other says; the root's
// guard reads it the same way.
func TestAnIngressIsNginxsIfEitherFieldSaysSo(t *testing.T) {
	classes := map[string]bool{nginxIngressClass: true}
	other := "traefik"
	for name, c := range map[string]struct {
		ing  networkingv1.Ingress
		want bool
	}{
		"spec only": {networkingv1.Ingress{Spec: networkingv1.IngressSpec{IngressClassName: ptrTo(nginxIngressClass)}}, true},
		"annotation only": {networkingv1.Ingress{ObjectMeta: metav1.ObjectMeta{
			Annotations: map[string]string{legacyIngressClassAnnotation: nginxIngressClass}}}, true},
		"spec says another class, annotation says nginx": {networkingv1.Ingress{
			ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{legacyIngressClassAnnotation: nginxIngressClass}},
			Spec:       networkingv1.IngressSpec{IngressClassName: &other}}, true},
		"spec says nginx, annotation says another class": {networkingv1.Ingress{
			ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{legacyIngressClassAnnotation: other}},
			Spec:       networkingv1.IngressSpec{IngressClassName: ptrTo(nginxIngressClass)}}, true},
		"both say another class": {networkingv1.Ingress{
			ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{legacyIngressClassAnnotation: other}},
			Spec:       networkingv1.IngressSpec{IngressClassName: &other}}, false},
		"names another class while nginx is the default": {networkingv1.Ingress{
			Spec: networkingv1.IngressSpec{IngressClassName: &other}}, false},
	} {
		if got := ingressServedByNginx(c.ing, classes, true); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

func ptrTo(s string) *string { return &s }

// Grafana's own Ingress is exempt only while this root manages monitoring, and only the release's.
func TestGrafanasIngressIsExemptOnlyWhenThisRootOwnsIt(t *testing.T) {
	g := classedIngress(monitoringNamespace, "grafana", nginxIngressClass)
	g.Labels = map[string]string{"app.kubernetes.io/name": "grafana", "app.kubernetes.io/instance": monitoringReleaseName}
	classes := []networkingv1.IngressClass{nginxClass()}
	count := func(ing networkingv1.Ingress, managed bool) int {
		return len(frontEndFactsFrom(classes, []networkingv1.Ingress{ing}, true, nil, "", managed).NginxIngresses)
	}
	if count(g, true) != 0 {
		t.Error("the release's own Grafana Ingress blocked the removal")
	}
	if count(g, false) != 1 {
		t.Error("with --no-monitoring the root owns no Grafana, and its Ingress must block")
	}
	foreign := g.DeepCopy()
	foreign.Labels["app.kubernetes.io/instance"] = "somebody-elses"
	if count(*foreign, true) != 1 {
		t.Error("another release's Grafana Ingress was exempted")
	}
}

// ---------------------------------------------------------------------------
// ingress-nginx is deprecated: the chart default, the notice, and what an upgrade keeps
// ---------------------------------------------------------------------------

// The chart's own default is the Gateway. dcctl always names the front end, so this is what an
// install that does not come through dcctl (helm directly) gets, and what a State that settled
// nothing would get if ingressValues ever stopped naming it.
func TestTheChartDefaultsToTheGatewayFrontEnd(t *testing.T) {
	t.Parallel()
	ch := chartForTest(t)
	ing, _ := ch.Values["ingress"].(map[string]interface{})
	if ing["controller"] != frontEndGateway {
		t.Fatalf("the chart's ingress.controller default is %v, want %q", ing["controller"], frontEndGateway)
	}
	st := compactState(false)
	st.IngressController = frontEndGateway
	vals, _, err := releaseValues(t.Context(), ch, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Leave the front end out, as a plain `helm install --set ingress.enabled=true` does.
	delete(vals["ingress"].(map[string]interface{}), "controller")
	manifest, err := renderChartClientSide(t.Context(), ch, vals)
	if err != nil {
		t.Fatal(err)
	}
	k := routingKindsOf(t, manifest)
	if k.ingresses != 0 || k.gateways != 1 || k.routes == 0 {
		t.Errorf("a chart given no front end rendered %+v, want the Gateway alone", k)
	}
}

func TestInstallSnippetPreflightNegativeControls(t *testing.T) {
	snippet := "nginx.ingress.kubernetes.io/server-snippet"
	for _, c := range []struct {
		name, class                            string
		snippet, noNginx, remove, clusterOwned bool
		wantVar                                string
		wantRemovalError                       bool
	}{
		{name: "without annotation keeps nginx", class: nginxIngressClass, wantVar: "enable_ingress_nginx=true"},
		{name: "another class is unaffected", class: "traefik", snippet: true, wantVar: "enable_ingress_nginx=true"},
		{name: "no nginx class is unaffected", class: nginxIngressClass, snippet: true, noNginx: true, wantVar: "enable_ingress_nginx=false"},
		{name: "removal still refuses a served Ingress", class: nginxIngressClass, snippet: true, remove: true, wantRemovalError: true},
		{name: "removal still excludes cluster owned Ingress", class: nginxIngressClass, snippet: true, remove: true, clusterOwned: true, wantVar: "allow_ingress_nginx_removal=true"},
	} {
		t.Run(c.name, func(t *testing.T) {
			ing := classedIngress("ns", "name", c.class)
			if c.snippet {
				ing.Annotations = map[string]string{snippet: "#"}
			}
			if c.clusterOwned {
				ing.Namespace = monitoringNamespace
				ing.Labels = map[string]string{"app.kubernetes.io/name": "grafana", "app.kubernetes.io/instance": monitoringReleaseName}
			}
			classes := []networkingv1.IngressClass{nginxClass()}
			if c.noNginx {
				classes = nil
			}
			f := frontEndFactsFrom(classes, []networkingv1.Ingress{ing}, false, nil, "", true)
			plan, err := planClusterFrontEnd(f.clusterFrontEnd, false, c.remove)
			if c.wantRemovalError {
				var legacy *ErrLegacyIngressInUse
				if !errors.As(err, &legacy) {
					t.Fatalf("err = %v, want *ErrLegacyIngressInUse", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Contains(plan.Vars, c.wantVar) {
				t.Errorf("Vars = %v, want %s", plan.Vars, c.wantVar)
			}
		})
	}
}

func TestNginxSnippetFactsAreSortedAndIncludeEveryAnnotation(t *testing.T) {
	first := classedIngress("a", "first", nginxIngressClass)
	first.Annotations = map[string]string{"example.com/z-snippet": "", "example.com/a-snippet": "#", "example.com/snippet-other": "#"}
	last := classedIngress("z", "last", nginxIngressClass)
	last.Annotations = map[string]string{"example.com/server-snippet": "#"}
	f := frontEndFactsFrom([]networkingv1.IngressClass{nginxClass()}, []networkingv1.Ingress{last, first}, false, nil, "", true)
	want := []string{"a/first (example.com/a-snippet)", "a/first (example.com/z-snippet)", "z/last (example.com/server-snippet)"}
	if !slices.Equal(f.NginxSnippetIngresses, want) {
		t.Fatalf("snippets = %v, want %v", f.NginxSnippetIngresses, want)
	}
	_, err := planClusterFrontEnd(f.clusterFrontEnd, false, false)
	if err == nil {
		t.Fatal("snippet annotations were accepted")
	}
	for _, entry := range want {
		if !strings.Contains(err.Error(), entry) {
			t.Errorf("refusal does not name %s: %v", entry, err)
		}
	}
	for _, remedy := range []string{"dcctl upgrade", "remove the annotation", "re-run `dcctl install`"} {
		if !strings.Contains(err.Error(), remedy) {
			t.Errorf("refusal does not give remedy %q: %v", remedy, err)
		}
	}
}

func TestSettleClusterFrontEndRefusesSnippetsBeforeSettingVars(t *testing.T) {
	class := nginxClass()
	ing := classedIngress("ns", "name", nginxIngressClass)
	ing.Annotations = map[string]string{"nginx.ingress.kubernetes.io/server-snippet": "#"}
	st := &State{}
	typed := fake.NewSimpleClientset(&class, &ing, ownNginx(t, st))
	err := settleClusterFrontEnd(t.Context(), st, typed)
	var snippets *ErrIngressSnippetsInUse
	if !errors.As(err, &snippets) {
		t.Fatalf("err = %v, want *ErrIngressSnippetsInUse", err)
	}
	if st.ClusterFrontEndVars != nil {
		t.Fatalf("refusal set cluster vars: %v", st.ClusterFrontEndVars)
	}
	for _, action := range typed.Actions() {
		if action.GetVerb() != "list" {
			t.Errorf("unexpected action before refusal: %v", action)
		}
	}
}

func TestSettleClusterFrontEndFailsWhenIngressListFails(t *testing.T) {
	class := nginxClass()
	typed := fake.NewSimpleClientset(&class)
	denied := errors.New("Ingress list denied")
	typed.PrependReactor("list", "ingresses", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, denied
	})
	st := &State{}
	if err := settleClusterFrontEnd(t.Context(), st, typed); !errors.Is(err, denied) {
		t.Fatalf("err = %v, want list error", err)
	}
	if st.ClusterFrontEndVars != nil {
		t.Fatalf("failed list set cluster vars: %v", st.ClusterFrontEndVars)
	}
}

// ownedByRelease is an Ingress as Helm leaves it: stamped with the release that created it.
func ownedByRelease(ing networkingv1.Ingress, instance string) networkingv1.Ingress {
	if ing.Annotations == nil {
		ing.Annotations = map[string]string{}
	}
	ing.Annotations["meta.helm.sh/release-name"] = helmReleaseNameFor(instance)
	ing.Annotations["meta.helm.sh/release-namespace"] = helmReleaseNamespace
	return ing
}

// What Helm will prune on the upgrade is what the instance's own release created, not what a
// class or a namespace suggests. The first case is the one the class test misses: a controller
// started with a custom class string leaves no IngressClass this code takes for ingress-nginx.
// The second is the one it over-counts: an unrelated Ingress that happens to be nginx's, in the
// instance's namespace, would block a release that has nothing left to lose.
func TestAnInstancesIngressesAreThoseItsReleaseOwns(t *testing.T) {
	ns := InstanceNamespace("alpha")
	customClass := ownedByRelease(classedIngress(ns, "devicechain-api", "custom-nginx"), "alpha")
	stranger := classedIngress(ns, "somebody-elses", nginxIngressClass)
	otherRelease := ownedByRelease(classedIngress(ns, "beta-api", nginxIngressClass), "beta")
	elsewhere := ownedByRelease(classedIngress("another", "devicechain-api", nginxIngressClass), "alpha")
	has := func(ings ...networkingv1.Ingress) frontEndFacts {
		return frontEndFactsFrom([]networkingv1.IngressClass{nginxClass()}, ings, true, &instanceGatewayFact{}, "alpha", true)
	}
	if !has(customClass).InstanceHasIngress {
		t.Error("an Ingress the release owns was missed because its class is not nginx's")
	}
	if has(stranger).InstanceHasIngress {
		t.Error("an unrelated nginx Ingress in the namespace was taken for the instance's own")
	}
	if has(otherRelease).InstanceHasIngress {
		t.Error("another instance's release was taken for this one's")
	}
	if has(elsewhere).InstanceHasIngress {
		t.Error("an Ingress outside the instance namespace was taken for the instance's own")
	}
	// The controller's removal still reasons by class, and still counts the stranger.
	if got := has(stranger).NginxIngresses; len(got) != 1 {
		t.Errorf("class-based discovery lost the nginx Ingress: %v", got)
	}
}

// An instance that finished its cutover may still carry an Ingress-only tuning from its nginx
// days. The release note says it is dropped with a warning; it must not fail schema validation
// before it gets there, and a fresh value for it is still refused.
func TestACarriedIngressOnlyOverlayValueIsDroppedWithAWarning(t *testing.T) {
	raw, err := encodeValuesOverlay(map[string]interface{}{"ingress": map[string]interface{}{"uploadMaxBodySize": "2g"}})
	if err != nil {
		t.Fatal(err)
	}
	inst := atVersion(t, "ghcr.io/devicechain-io", "v1.18.0")
	inst.Annotations = map[string]string{AnnotationValuesOverlay: raw}
	st := &State{Instance: "prod", Values: map[string]string{}}
	if err := applyUpgradeValuesOverlay(st, inst, UpgradeOptions{}); err != nil {
		t.Fatalf("a carried Ingress-only value stopped the upgrade before the warning: %v", err)
	}
	var out string
	var cerr error
	out = captureOutput(t, func() { cerr = checkNginxOnlyOverlay(stdConsole, st) })
	if cerr != nil || !strings.Contains(out, "ingress.uploadMaxBodySize") {
		t.Errorf("no warning for the carried value (err=%v):\n%s", cerr, out)
	}
	if _, has := lookupPath(effectiveOverlay(st), []string{"ingress", "uploadMaxBodySize"}); has {
		t.Error("the carried value still reaches the render")
	}
	// A fresh value for it is refused, not dropped.
	fresh := map[string]interface{}{"ingress": map[string]interface{}{"uploadMaxBodySize": "2g"}}
	typed := &State{Instance: "prod", Values: map[string]string{}}
	if err := applyUpgradeValuesOverlay(typed, inst, UpgradeOptions{ValuesOverlay: fresh}); err != nil {
		t.Fatal(err)
	}
	typed.ValuesOverlayRecorded = nil
	if err := checkNginxOnlyOverlay(stdConsole, typed); err == nil {
		t.Error("a freshly typed Ingress-only value was accepted")
	}
}

// The same keys can sit only in the Helm revision, set by hand, where no overlay records them.
// dcctl does not carry them either, and says so.
func TestRemovedIngressValuesFoundOnlyInTheHelmRevisionAreNamed(t *testing.T) {
	previous := map[string]interface{}{"ingress": map[string]interface{}{
		"className": "nginx", "uploadMaxBodySize": "2g", "legacy": true, "host": "x"}}
	got := removedIngressValuesNotice(previous)
	for _, k := range []string{"ingress.className", "ingress.uploadMaxBodySize", "ingress.legacy"} {
		if !strings.Contains(got, k) {
			t.Errorf("notice does not name %s: %q", k, got)
		}
	}
	if strings.Contains(got, "ingress.host") {
		t.Errorf("notice names a value that still exists: %q", got)
	}
	if removedIngressValuesNotice(map[string]interface{}{"ingress": map[string]interface{}{"host": "x"}}) != "" {
		t.Error("a release with none of them was warned")
	}
}

// A new local instance beside both controllers is served by the Gateway on Traefik's NodePort,
// which a kind cluster does not publish: ingress-nginx still holds the ports the printed URLs
// name. The report must not hand out an address that answers from the wrong controller.
func TestANewKindInstanceBesideBothControllersIsNotGivenAnUnusableURL(t *testing.T) {
	prev := readFrontEndFacts
	t.Cleanup(func() { readFrontEndFacts = prev })
	readFrontEndFacts = func(context.Context, string, string) (frontEndFacts, error) {
		return frontEndFacts{clusterFrontEnd: clusterFrontEnd{GatewayClass: true, NginxClass: true}}, nil
	}
	prevServer := kubeServerOf
	t.Cleanup(func() { kubeServerOf = prevServer })
	kubeServerOf = func(string) string { return "https://127.0.0.1:40000" }
	st := &State{Instance: "dev", KubeContext: "kind-devicechain", Values: map[string]string{"ingressHost": "dev.local", "scheme": "https"}}
	if err := settleFrontEnd(t.Context(), st); err != nil {
		t.Fatal(err)
	}
	if !st.GatewayNodePortOnly {
		t.Fatal("the run did not record that the Gateway is not on the published ports")
	}
	lines, consoleURL := addressReportLines(st)
	got := strings.Join(lines, "\n")
	if consoleURL != "" || strings.Contains(got, "https://dev.local/") || !strings.Contains(got, "port-forward") || !strings.Contains(got, "-n traefik") ||
		!strings.Contains(got, "--context kind-devicechain") {
		t.Errorf("report lines = %q", got)
	}
	// Control: once Traefik holds the ports the URLs are printed.
	st.GatewayNodePortOnly = false
	lines, consoleURL = addressReportLines(st)
	if got := strings.Join(lines, "\n"); consoleURL != "https://dev.local/" || !strings.Contains(got, consoleURL) || strings.Contains(got, "port-forward") {
		t.Errorf("report lines on a reachable instance = %q", got)
	}
	// And the case does not arise where nginx is absent.
	readFrontEndFacts = func(context.Context, string, string) (frontEndFacts, error) {
		return frontEndFacts{clusterFrontEnd: clusterFrontEnd{GatewayClass: true}}, nil
	}
	st2 := &State{Instance: "dev", KubeContext: "kind-devicechain"}
	if err := settleFrontEnd(t.Context(), st2); err != nil || st2.GatewayNodePortOnly {
		t.Errorf("Traefik alone: err=%v nodePortOnly=%v", err, st2.GatewayNodePortOnly)
	}
}

// The deployed Helm manifest names the Ingress objects Helm will delete on the next upgrade. An
// object it names is the instance's whatever its annotations say, so an edited or missing ownership
// annotation cannot hide a route.
func TestAnIngressNamedInTheDeployedManifestCountsWithoutItsAnnotations(t *testing.T) {
	manifest := "---\n# Source: devicechain/templates/ingress.yaml\napiVersion: networking.k8s.io/v1\nkind: Ingress\n" +
		"metadata:\n  name: devicechain\n  namespace: dci-alpha\n---\napiVersion: v1\nkind: Service\nmetadata:\n  name: x\n  namespace: dci-alpha\n" +
		"---\napiVersion: networking.k8s.io/v1\nkind: Ingress\nmetadata:\n  name: devicechain-upload\n"
	got := ingressNamesInManifest(manifest, "dci-alpha")
	if !slices.Equal(got, []string{"dci-alpha/devicechain", "dci-alpha/devicechain-upload"}) {
		t.Fatalf("names = %v", got)
	}
	bare := classedIngress(InstanceNamespace("alpha"), "devicechain", "custom-class") // no Helm annotations at all
	f := frontEndFactsFrom([]networkingv1.IngressClass{nginxClass()}, []networkingv1.Ingress{bare}, true, &instanceGatewayFact{}, "alpha", true)
	if f.InstanceHasIngress {
		t.Fatal("precondition: an unannotated Ingress is not the release's by annotation")
	}
	markManifestIngresses(&f, []networkingv1.Ingress{bare}, got)
	if !f.InstanceHasIngress {
		t.Error("an Ingress the deployed manifest names was missed because its annotations are gone")
	}
	other := classedIngress(InstanceNamespace("alpha"), "somebody-elses", nginxIngressClass)
	g := frontEndFactsFrom(nil, nil, true, &instanceGatewayFact{}, "alpha", true)
	markManifestIngresses(&g, []networkingv1.Ingress{other}, got)
	if g.InstanceHasIngress {
		t.Error("an Ingress the manifest does not name was counted")
	}
}

// ownNginx makes the cluster st installs onto one whose root state tracks an ingress-nginx, and returns
// the live release record that corroborates it.
func ownNginx(t *testing.T, st *State) *corev1.Secret {
	t.Helper()
	inHome(t)
	st.ClusterUID = "uid-own"
	writeClusterState(t, st.ClusterUID, nginxStateJSON(true, "ingress-nginx", "ingress-nginx"))
	return helmRecord(t, "ingress-nginx", ingressNginxNamespace, "deployed")
}

// An ingress-nginx DeviceChain did not install is a valid cluster: the instance simply gets the
// Gateway, and the foreign controller is left exactly as it is. enable_ingress_nginx is true only
// where the cluster root's own state tracks the release, never because a class, a controller or a
// release of the same name exists.
func TestEnableIngressNginxFollowsDcctlsOwnReleaseNotAForeignController(t *testing.T) {
	cls := nginxClass()
	// settle runs the install's cluster variables over a cluster with an nginx class. own says the
	// cluster root's state tracks the release; a release record of the upstream quick start's name and
	// namespace is on the cluster either way.
	settle := func(t *testing.T, remove, local, own bool, objs ...runtime.Object) ([]string, error) {
		t.Helper()
		ctxName := "gke_p_z_c"
		if local {
			ctxName = "kind-dev"
		}
		st := installState(ClusterBinding{KubeContext: ctxName}, "local", InstallOptions{RemoveLegacyIngress: remove})
		rec := helmRecord(t, "ingress-nginx", ingressNginxNamespace, "deployed")
		if own {
			rec = ownNginx(t, st)
		} else {
			inHome(t)
			st.ClusterUID = "uid-foreign"
		}
		return installClusterVars(t.Context(), st, fakeTypedWith(append([]runtime.Object{&cls, rec}, objs...)...))
	}
	foreignSnippet := classedIngress("apps", "theirs", nginxIngressClass)
	foreignSnippet.Annotations = map[string]string{"nginx.ingress.kubernetes.io/configuration-snippet": "x"}

	t.Run("a) foreign class, controller and same-named release: false, not refused, left alone", func(t *testing.T) {
		for _, remove := range []bool{false, true} {
			vars, err := settle(t, remove, false, false, &foreignSnippet)
			if err != nil {
				t.Fatalf("remove=%v: a foreign controller refused the install: %v", remove, err)
			}
			if !slices.Contains(vars, "enable_ingress_nginx=false") || slices.Contains(vars, "enable_ingress_nginx=true") ||
				slices.Contains(vars, "allow_ingress_nginx_removal=true") {
				t.Errorf("remove=%v: the foreign controller was planned for: %v", remove, vars)
			}
			// The cluster root's guards must not read the foreign release as its own.
			if !slices.Contains(vars, "ingress_nginx_is_foreign=true") {
				t.Errorf("remove=%v: the root was not told the controller is not its own: %v", remove, vars)
			}
		}
		// On a local cluster the foreign controller keeps the host ports; Traefik must not ask for them.
		vars, err := settle(t, false, true, false)
		if err != nil || slices.Contains(vars, "traefik_use_host_port=true") || slices.Contains(vars, "ingress_use_host_port=true") {
			t.Errorf("a foreign controller's host ports were contested (err=%v): %v", err, vars)
		}
	})
	t.Run("b) the root's own release: still true, and removal works as before", func(t *testing.T) {
		vars, err := settle(t, false, false, true)
		if err != nil || !slices.Contains(vars, "enable_ingress_nginx=true") || slices.Contains(vars, "ingress_nginx_is_foreign=true") {
			t.Fatalf("own release not kept (err=%v): %v", err, vars)
		}
		stubGatewayCertificates(t, nil, nil)
		vars, err = settle(t, true, false, true)
		if err != nil || !slices.Contains(vars, "allow_ingress_nginx_removal=true") || !slices.Contains(vars, "enable_ingress_nginx=false") {
			t.Errorf("removal of the own release changed (err=%v): %v", err, vars)
		}
	})
	t.Run("c) a probe that cannot answer refuses and does not guess", func(t *testing.T) {
		st := installState(ClusterBinding{KubeContext: "gke_p_z_c"}, "local", InstallOptions{})
		own := ownNginx(t, st)
		c := fake.NewSimpleClientset(&cls, own)
		c.PrependReactor("list", "secrets", func(clienttesting.Action) (bool, runtime.Object, error) {
			return true, nil, errors.New("forbidden")
		})
		_, err := installClusterVars(t.Context(), st, c)
		if err == nil || !strings.Contains(err.Error(), "cannot be read") || !strings.Contains(err.Error(), "Nothing has been applied") {
			t.Errorf("an unanswerable probe was guessed past: %v", err)
		}
	})
}
