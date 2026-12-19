// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// condAt is a condition the controller wrote while the object was at generation gen.
func condAt(typ, status string, gen int64) map[string]interface{} {
	return map[string]interface{}{"type": typ, "status": status, "observedGeneration": gen}
}

func withGeneration(u *unstructured.Unstructured, gen int64) *unstructured.Unstructured {
	u.SetGeneration(gen)
	return u
}

func setConds(u *unstructured.Unstructured, conds ...interface{}) *unstructured.Unstructured {
	_ = unstructured.SetNestedSlice(u.Object, conds, "status", "conditions")
	return u
}

func routeWithParent(ns, name string, parent map[string]interface{}, gen int64, conds ...interface{}) *unstructured.Unstructured {
	r := &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "gateway.networking.k8s.io/v1", "kind": "HTTPRoute",
		"metadata": map[string]interface{}{"name": name, "namespace": ns},
		"status":   map[string]interface{}{"parents": []interface{}{map[string]interface{}{"parentRef": parent, "conditions": conds}}},
	}}
	r.SetGeneration(gen)
	return r
}

// 🔴 A CONDITION IS ONLY EVIDENCE FOR THE GENERATION IT WAS WRITTEN AT, and an HTTPRoute is accepted by
// the Gateway it names exactly (group, kind, namespace and name), not by any parent of that name.
func TestTheDropJudgesCurrentGenerationConditionsOnTheExactParent(t *testing.T) {
	const ns = "dci-prod"
	read := func(objs ...*unstructured.Unstructured) string {
		t.Helper()
		vs, err := gatewayCertificatesFrom(t.Context(), newFakeCertDynamic(objs...), "prod")
		if err != nil || len(vs) != 1 {
			t.Fatalf("read: %v %+v", err, vs)
		}
		return vs[0].NotServing
	}
	exact := map[string]interface{}{"group": "gateway.networking.k8s.io", "kind": "Gateway", "namespace": ns, "name": instanceGatewayName}
	gw := func(gen, observed int64) *unstructured.Unstructured {
		return setConds(withGeneration(gwObj(ns, nil, ""), gen), condAt("Programmed", "True", observed))
	}
	if got := read(gw(3, 3), routeWithParent(ns, "r", exact, 2, condAt("Accepted", "True", 2))); got != "" {
		t.Fatalf("a current Programmed Gateway with a current Accepted route was refused: %q", got)
	}
	if got := read(gw(3, 2), routeWithParent(ns, "r", exact, 2, condAt("Accepted", "True", 2))); !strings.Contains(got, "Programmed") {
		t.Errorf("a Programmed condition from an older generation passed: %q", got)
	}
	if got := read(gw(3, 3), routeWithParent(ns, "r", exact, 2, condAt("Accepted", "True", 1))); !strings.Contains(got, "Accepted") {
		t.Errorf("an Accepted condition from an older route generation passed: %q", got)
	}
	for name, parent := range map[string]map[string]interface{}{
		"another namespace": {"group": "gateway.networking.k8s.io", "kind": "Gateway", "namespace": "other", "name": instanceGatewayName},
		"another group":     {"group": "example.com", "kind": "Gateway", "namespace": ns, "name": instanceGatewayName},
		"another kind":      {"group": "gateway.networking.k8s.io", "kind": "Service", "namespace": ns, "name": instanceGatewayName},
	} {
		if got := read(gw(3, 3), routeWithParent(ns, "r", parent, 2, condAt("Accepted", "True", 2))); !strings.Contains(got, "Accepted") {
			t.Errorf("a route accepted by a parent in %s, not this Gateway, passed: %q", name, got)
		}
	}
}

// The class the upgrade will apply must be ACCEPTED, not merely not rejected: no condition at all is
// a controller that has not looked at it.
func TestTheTargetGatewayClassMustBeAccepted(t *testing.T) {
	class := func(gen int64, conds ...interface{}) *unstructured.Unstructured {
		u := &unstructured.Unstructured{Object: map[string]interface{}{"apiVersion": "gateway.networking.k8s.io/v1", "kind": "GatewayClass",
			"metadata": map[string]interface{}{"name": "traefik"}}}
		u.SetGeneration(gen)
		return setConds(u, conds...)
	}
	if got := gatewayClassNotAccepted(class(2, condAt("Accepted", "True", 2)), "traefik"); got != "" {
		t.Errorf("an accepted class was refused: %q", got)
	}
	for name, u := range map[string]*unstructured.Unstructured{
		"no conditions":              class(2),
		"Accepted Unknown":           class(2, condAt("Accepted", "Unknown", 2)),
		"Accepted False":             class(2, condAt("Accepted", "False", 2)),
		"Accepted, older generation": class(2, condAt("Accepted", "True", 1)),
	} {
		if got := gatewayClassNotAccepted(u, "traefik"); got == "" {
			t.Errorf("%s: the class passed", name)
		}
	}
}

// 🔴 THE DROP IS NOT A CHANGE OF GATEWAY. The Gateway whose readiness is read is the one the Ingress
// objects hand over to; an upgrade that also changes its class, or the host it serves, would be judged
// on the old configuration. Two steps, and the message says so.
func TestTheDropRefusesToChangeTheServingGatewayInTheSameUpgrade(t *testing.T) {
	const ns = "dci-prod"
	live := func(class, httpHost, mqttHost string) gatewayCertVerdict {
		t.Helper()
		gw := setConds(withGeneration(gwObj(ns, nil, ""), 1), condAt("Programmed", "True", 1))
		if err := unstructured.SetNestedField(gw.Object, class, "spec", "gatewayClassName"); err != nil {
			t.Fatal(err)
		}
		if err := unstructured.SetNestedSlice(gw.Object, []interface{}{
			map[string]interface{}{"name": "http", "hostname": httpHost},
			map[string]interface{}{"name": "https", "hostname": httpHost},
			map[string]interface{}{"name": "mqtt-tls", "hostname": mqttHost},
		}, "spec", "listeners"); err != nil {
			t.Fatal(err)
		}
		parent := map[string]interface{}{"name": instanceGatewayName}
		api := routeWithParent(ns, "devicechain-api", parent, 1, condAt("Accepted", "True", 1))
		console := routeWithParent(ns, "devicechain-console", parent, 1, condAt("Accepted", "True", 1))
		mqtt := routeWithParent(ns, "devicechain-mqtt", parent, 1, condAt("Accepted", "True", 1))
		mqtt.SetKind("TLSRoute")
		for _, r := range []*unstructured.Unstructured{api, console, mqtt} {
			host := httpHost
			if r == mqtt {
				host = mqttHost
			}
			if err := unstructured.SetNestedStringSlice(r.Object, []string{host}, "spec", "hostnames"); err != nil {
				t.Fatal(err)
			}
		}
		verdicts, err := gatewayCertificatesFrom(t.Context(), newFakeCertDynamic(gw, api, console, mqtt), "prod")
		if err != nil || len(verdicts) != 1 || verdicts[0].NotServing != "" {
			t.Fatalf("reading live Gateway and routes: %+v, %v", verdicts, err)
		}
		return verdicts[0]
	}
	run := func(v gatewayCertVerdict, overlay map[string]interface{}) error {
		stubGatewayCertificates(t, []gatewayCertVerdict{v}, nil)
		deployedChartRouteNames = func(context.Context, string, string) ([]string, error) {
			return []string{"devicechain-api", "devicechain-console"}, nil
		}
		return settleFrontEnd(t.Context(), &State{Instance: "prod", DropLegacyIngress: true, ValuesOverlay: overlay,
			Values: map[string]string{"ingressHost": "iot.example.com"}, MQTTExposure: MQTTExposureGateway, MQTTHost: "mqtt.example.com"})
	}
	prevFacts, prevRoutes := readFrontEndFacts, deployedChartRouteNames
	t.Cleanup(func() { readFrontEndFacts, deployedChartRouteNames = prevFacts, prevRoutes })
	readFrontEndFacts = func(context.Context, string, string) (frontEndFacts, error) {
		return frontEndFacts{clusterFrontEnd: clusterFrontEnd{GatewayClass: true, NginxClass: true}, InstanceHasGateway: true, InstanceHasIngress: true}, nil
	}
	// The chart's own routes are those the deployed release names; anything else in the namespace is not its.
	prevResolve := resolveHost
	t.Cleanup(func() { resolveHost = prevResolve })
	dnsReads := 0
	resolveHost = func(context.Context, string) ([]string, error) {
		dnsReads++
		return nil, errors.New("unresolved")
	}
	ok := live("traefik", "iot.example.com", "mqtt.example.com")
	if err := run(ok, nil); err != nil {
		t.Fatalf("an unchanged Gateway with a separate MQTT host was refused: %v", err)
	}
	if dnsReads == 0 {
		t.Error("no DNS lookup for empty front-end address lists")
	}
	// A custom HTTPRoute of the operator's (here with no hostnames at all) is not the chart's: it never blocks.
	custom := live("traefik", "iot.example.com", "mqtt.example.com")
	custom.HTTPRouteHosts["team-dashboard"] = nil
	if err := run(custom, nil); err != nil {
		t.Errorf("a custom HTTPRoute blocked the drop: %v", err)
	}
	// A chart route that is not on the cluster blocks, even though another route is accepted.
	missing := live("traefik", "iot.example.com", "mqtt.example.com")
	delete(missing.HTTPRouteHosts, "devicechain-console")
	if err := run(missing, nil); err == nil || !strings.Contains(err.Error(), "devicechain-console") || !strings.Contains(err.Error(), "missing") {
		t.Errorf("a missing chart route did not block: %v", err)
	}
	other := map[string]interface{}{"ingress": map[string]interface{}{"gateway": map[string]interface{}{"className": "istio"}}}
	badRoute := live("traefik", "iot.example.com", "mqtt.example.com")
	badRoute.HTTPRouteHosts["devicechain-console"] = []string{"old.example.com"}
	badMQTTRoute := live("traefik", "iot.example.com", "mqtt.example.com")
	badMQTTRoute.MQTTRouteHosts = []string{"old-mqtt.example.com"}
	swapped := live("traefik", "iot.example.com", "mqtt.example.com")
	swapped.ListenerHosts["http"], swapped.ListenerHosts["mqtt-tls"] = swapped.ListenerHosts["mqtt-tls"], swapped.ListenerHosts["http"]
	for name, c := range map[string]struct {
		v       gatewayCertVerdict
		overlay map[string]interface{}
	}{
		"class":                  {ok, other},
		"HTTP host":              {live("traefik", "old.example.com", "mqtt.example.com"), nil},
		"MQTT host":              {live("traefik", "iot.example.com", "old-mqtt.example.com"), nil},
		"HTTP route host":        {badRoute, nil},
		"MQTT route host":        {badMQTTRoute, nil},
		"swapped listener hosts": {swapped, nil},
	} {
		err := run(c.v, c.overlay)
		if err == nil || !strings.Contains(err.Error(), "v1.18") || !strings.Contains(err.Error(), "Nothing has been changed") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// 🔴 THE DNS CHECK IS SKIPPED ONLY FOR EXPOSURE THAT IS CERTAINLY LOCAL. A context named like a local
// cluster whose API server is a loopback proxy can front a remote cluster; its Gateway then reports an
// address that is not loopback, and the host's DNS is worth a warning. The check only warns, so a doubt
// resolves to running it.
func TestTheDNSCheckRunsUnlessTheExposureIsCertainlyLocal(t *testing.T) {
	prev := kubeServerOf
	t.Cleanup(func() { kubeServerOf = prev })
	kubeServerOf = func(string) string { return "https://127.0.0.1:40000" }
	for name, tc := range map[string]struct {
		context string
		facts   frontEndFacts
		want    bool
	}{
		"a kind cluster with no external address":      {"kind-dev", frontEndFacts{}, false},
		"a kind cluster whose Gateway is loopback":     {"kind-dev", frontEndFacts{InstanceGatewayAddresses: []string{"127.0.0.1"}}, true},
		"a kind-named cluster with a public address":   {"kind-dev", frontEndFacts{InstanceGatewayAddresses: []string{"203.0.113.9"}}, false},
		"a kind-named cluster with an Ingress address": {"kind-dev", frontEndFacts{InstanceIngressAddresses: []string{"lb.example.net"}}, false},
		"a cloud context": {"gke_p_z_c", frontEndFacts{}, false},
	} {
		if got := exposureCertainlyLocal(tc.context, tc.facts); got != tc.want {
			t.Errorf("%s: certainly local = %v, want %v", name, got, tc.want)
		}
	}
}
