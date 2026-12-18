// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/hashicorp/terraform-exec/tfexec"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	"sigs.k8s.io/yaml"
)

func fakeTypedWith(objs ...runtime.Object) kubernetes.Interface {
	return fake.NewSimpleClientset(objs...)
}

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

func TestTheChartDefaultsToTheGatewayFrontEnd(t *testing.T) {
	t.Parallel()
	ch := chartForTest(t)
	ing, _ := ch.Values["ingress"].(map[string]interface{})
	if ing["controller"] != frontEndGateway {
		t.Fatalf("the chart's ingress.controller default is %v, want %q", ing["controller"], frontEndGateway)
	}
	st := compactState(false)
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

func TestAnInstallWithNoControllerLeftIsRefused(t *testing.T) {
	meta := func(v string) tfexec.OutputMeta { return tfexec.OutputMeta{Value: json.RawMessage(v)} }

	err := refuseAClusterLeftWithNoController(map[string]tfexec.OutputMeta{
		"gateway_class":      meta(`null`),
		"gateway_api_notice": meta(`"the cluster's Gateway API CRDs are v1.2.0, below the v1.5.1 floor"`),
	})
	if err == nil || !strings.Contains(err.Error(), "below the v1.5.1 floor") || !strings.Contains(err.Error(), "no ingress controller") {
		t.Fatalf("a cluster with no controller was accepted, or refused without the reason: %v", err)
	}
	// Controls, one per way it could be wrongly refused.
	if err := refuseAClusterLeftWithNoController(map[string]tfexec.OutputMeta{"gateway_class": meta(`"traefik"`)}); err != nil {
		t.Errorf("a cluster with Traefik was refused: %v", err)
	}

}

type routingKinds struct {
	ingresses, gateways, routes int
	ingressSecrets              []string
	gatewaySecrets              []string
	hosts                       map[string]bool
}

func TestRemovedIngressControllerIsRefused(t *testing.T) {
	require.ErrorContains(t, ValidateFrontEnd("nginx"), "--ingress-controller gateway")
	for _, value := range []string{"", "gateway", "auto"} {
		require.NoError(t, ValidateFrontEnd(value))
	}
}

func TestRecordedIngressControllerRequiresV118Cutover(t *testing.T) {
	inst := &dcv1beta1.Instance{}
	inst.Annotations = map[string]string{AnnotationIngressController: "nginx"}
	st := &State{Instance: "prod"}
	opts := UpgradeOptions{Options: Options{IngressController: "gateway"}}
	require.ErrorContains(t, applyIngressControllerChoice(st, inst, opts), "Use v1.18 dcctl")
	inst.Annotations[AnnotationIngressController] = "gateway"
	require.NoError(t, applyIngressControllerChoice(st, inst, opts))
}

func TestLegacyIngressObjectsRequireV118Cutover(t *testing.T) {
	old := readFrontEndFacts
	t.Cleanup(func() { readFrontEndFacts = old })
	st := &State{Instance: "prod"}
	facts := frontEndFacts{GatewayClass: true, InstanceHasIngress: true, InstanceGatewaySecret: "devicechain-tls-gateway"}
	readFrontEndFacts = func(context.Context, string, string) (frontEndFacts, error) { return facts, nil }
	require.ErrorContains(t, settleFrontEnd(t.Context(), st), "Use v1.18 dcctl")
	facts.InstanceHasIngress = false
	require.NoError(t, settleFrontEnd(t.Context(), st))
	ingress := ingressValues(st)
	require.Equal(t, "gateway", ingress["controller"])
	require.Equal(t, map[string]interface{}{"tlsSecretName": "devicechain-tls-gateway"}, ingress["gateway"])
	facts.GatewayClass = false
	require.ErrorContains(t, settleFrontEnd(t.Context(), st), "Run dcctl install to install Traefik")
}

func TestChartRejectsRemovedIngressValues(t *testing.T) {
	ch := chartForTest(t)
	for _, tc := range []struct {
		key   string
		value interface{}
		want  string
	}{
		{"controller", "nginx", "gateway"},
		{"className", "custom", "className"},
		{"legacy", map[string]interface{}{"enabled": true}, "legacy"},
		{"annotations", map[string]interface{}{"custom": "value"}, "annotations"},
		{"uploadMaxBodySize", "1g", "uploadMaxBodySize"},
	} {
		t.Run(tc.key, func(t *testing.T) {
			vals := profileValues(t, ch, renderProfiles[0], profileInstance(0))
			vals["ingress"].(map[string]interface{})[tc.key] = tc.value
			_, err := renderChartClientSide(t.Context(), ch, vals)
			require.ErrorContains(t, err, tc.want)
		})
	}
}

func TestRemovedOverlaySettingsAreRefusedAndRecordedValuesRetired(t *testing.T) {
	st := &State{ValuesOverlay: map[string]interface{}{"ingress": map[string]interface{}{
		"className": "custom", "gateway": map[string]interface{}{"className": "traefik"},
	}}}
	require.ErrorContains(t, checkNginxOnlyOverlay(out(t.Context()), st), "ingress.className")
	encoded, err := encodeValuesOverlay(st.ValuesOverlay)
	require.NoError(t, err)
	inst := &dcv1beta1.Instance{}
	inst.Annotations = map[string]string{AnnotationValuesOverlay: encoded}
	require.NoError(t, applyUpgradeValuesOverlay(st, inst, UpgradeOptions{}))
	require.NoError(t, checkNginxOnlyOverlay(out(t.Context()), st))
	require.Equal(t, map[string]interface{}{"ingress": map[string]interface{}{
		"gateway": map[string]interface{}{"className": "traefik"},
	}}, effectiveOverlay(st))
}
