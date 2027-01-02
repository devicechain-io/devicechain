// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"helm.sh/helm/v3/pkg/chart"
	"sigs.k8s.io/yaml"
)

// The chart renders its routing as a Gateway with HTTPRoutes. This file reads those objects
// back: for every profile dcctl installs it resolves request paths through the HTTPRoutes' own
// matching rules (PathPrefix is case-sensitive and matches whole path elements, the longest
// prefix wins, and URLRewrite ReplacePrefixMatch swaps the matched prefix) and holds the
// answers (backend Service and port, and the path the Service is then asked for) to a table
// written out below. The request paths are DERIVED from the rendered objects: every path a
// route declares is instantiated into a concrete request, plus its neighbours, so a route
// added to the chart is probed without being listed here.

type routingObject struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Metadata   struct {
		Name        string            `json:"name"`
		Namespace   string            `json:"namespace"`
		Annotations map[string]string `json:"annotations"`
	} `json:"metadata"`
	Spec json.RawMessage `json:"spec"`
}

// To keep the decoders honest each kind has its own spec type.

type gatewaySpec struct {
	GatewayClassName string `json:"gatewayClassName"`
	Listeners        []struct {
		Name     string `json:"name"`
		Protocol string `json:"protocol"`
		Port     int    `json:"port"`
		Hostname string `json:"hostname"`
		TLS      *struct {
			Mode            string `json:"mode"`
			CertificateRefs []struct {
				Kind string `json:"kind"`
				Name string `json:"name"`
			} `json:"certificateRefs"`
		} `json:"tls"`
		AllowedRoutes struct {
			Namespaces struct {
				From string `json:"from"`
			} `json:"namespaces"`
		} `json:"allowedRoutes"`
	} `json:"listeners"`
}

type httpRouteSpec struct {
	ParentRefs []struct {
		Name        string `json:"name"`
		SectionName string `json:"sectionName"`
	} `json:"parentRefs"`
	Hostnames []string `json:"hostnames"`
	Rules     []struct {
		Matches []struct {
			Path struct {
				Type  string `json:"type"`
				Value string `json:"value"`
			} `json:"path"`
		} `json:"matches"`
		Filters []struct {
			Type       string `json:"type"`
			URLRewrite *struct {
				Path struct {
					Type               string `json:"type"`
					ReplacePrefixMatch string `json:"replacePrefixMatch"`
				} `json:"path"`
			} `json:"urlRewrite"`
			ResponseHeaderModifier *struct {
				Set []struct {
					Name  string `json:"name"`
					Value string `json:"value"`
				} `json:"set"`
			} `json:"responseHeaderModifier"`
			RequestRedirect *struct {
				Scheme     string `json:"scheme"`
				StatusCode int    `json:"statusCode"`
			} `json:"requestRedirect"`
		} `json:"filters"`
		BackendRefs []struct {
			Name string `json:"name"`
			Port int    `json:"port"`
		} `json:"backendRefs"`
	} `json:"rules"`
}

// renderedRouting is every routing-relevant object of one render.
type renderedRouting struct {
	gateways []routingObject
	routes   []routingObject
	// servicePorts maps "<service>/<port name>" to the Service's port number.
	servicePorts map[string]int
}

func collectRouting(t *testing.T, manifest string) renderedRouting {
	t.Helper()
	r := renderedRouting{servicePorts: map[string]int{}}
	for _, doc := range splitManifests(manifest) {
		var o routingObject
		if err := yaml.Unmarshal([]byte(doc), &o); err != nil {
			t.Fatalf("decoding a rendered document: %v\n%s", err, doc)
		}
		switch o.Kind {
		case "Gateway":
			r.gateways = append(r.gateways, o)
		case "HTTPRoute":
			r.routes = append(r.routes, o)
		case "Service":
			var s struct {
				Spec struct {
					Ports []struct {
						Name string `json:"name"`
						Port int    `json:"port"`
					} `json:"ports"`
				} `json:"spec"`
			}
			if err := yaml.Unmarshal([]byte(doc), &s); err != nil {
				t.Fatalf("decoding a Service: %v", err)
			}
			for _, p := range s.Spec.Ports {
				r.servicePorts[o.Metadata.Name+"/"+p.Name] = p.Port
			}
		}
	}
	return r
}

// answer is what the Gateway does with one request: the backend that gets it and the path
// that backend is asked for. "" means no route matches (the controller's own 404).
type answer string

const noRoute answer = ""

func prefixMatches(prefix, path string) bool {
	if prefix == "/" {
		return true
	}
	p := strings.TrimSuffix(prefix, "/")
	return path == p || strings.HasPrefix(path, p+"/")
}

// resolveGateway answers host+path through the HTTPRoutes attached to the Gateway.
func (r renderedRouting) resolveGateway(host, path string) (answer, error) {
	type cand struct {
		prefix, replace, backend string
		rewrites                 bool
	}
	var best *cand
	for _, rt := range r.routes {
		var spec httpRouteSpec
		if err := yaml.Unmarshal(rt.Spec, &spec); err != nil {
			return "", fmt.Errorf("decoding HTTPRoute/%s: %w", rt.Metadata.Name, err)
		}
		if !slices.Contains(spec.Hostnames, host) {
			continue
		}
		for _, rule := range spec.Rules {
			if len(rule.BackendRefs) == 0 {
				continue // a redirect: it answers with no backend
			}
			if len(rule.BackendRefs) != 1 {
				return "", fmt.Errorf("HTTPRoute/%s has a rule with %d backends; the model reads one", rt.Metadata.Name, len(rule.BackendRefs))
			}
			c := cand{backend: fmt.Sprintf("%s:%d", rule.BackendRefs[0].Name, rule.BackendRefs[0].Port)}
			for _, f := range rule.Filters {
				switch f.Type {
				case "URLRewrite":
					if f.URLRewrite == nil || f.URLRewrite.Path.Type != "ReplacePrefixMatch" {
						return "", fmt.Errorf("HTTPRoute/%s has a URLRewrite this model does not read", rt.Metadata.Name)
					}
					c.rewrites, c.replace = true, f.URLRewrite.Path.ReplacePrefixMatch
				case "ResponseHeaderModifier":
					// Does not change where the request goes; TestGatewayCarriesTheIngressTLS pins it.
				default:
					return "", fmt.Errorf("HTTPRoute/%s has a %s filter on a backend rule, which this model does not read", rt.Metadata.Name, f.Type)
				}
			}
			for _, m := range rule.Matches {
				if m.Path.Type != "PathPrefix" && m.Path.Type != "Exact" {
					return "", fmt.Errorf("HTTPRoute/%s matches with %q, which this model does not read", rt.Metadata.Name, m.Path.Type)
				}
				if m.Path.Type == "Exact" && m.Path.Value != path || !prefixMatches(m.Path.Value, path) {
					continue
				}
				if best != nil && len(strings.TrimSuffix(best.prefix, "/")) == len(strings.TrimSuffix(m.Path.Value, "/")) && best.backend != c.backend {
					return "", fmt.Errorf("two routes match %q with the same prefix %q and different backends", path, m.Path.Value)
				}
				if best == nil || len(strings.TrimSuffix(m.Path.Value, "/")) > len(strings.TrimSuffix(best.prefix, "/")) {
					cc := c
					cc.prefix = m.Path.Value
					best = &cc
				}
			}
		}
	}
	if best == nil {
		return noRoute, nil
	}
	upstream := path
	if best.rewrites {
		rest := strings.TrimPrefix(path, strings.TrimSuffix(best.prefix, "/"))
		upstream = strings.TrimSuffix(best.replace, "/") + "/" + strings.TrimPrefix(rest, "/")
	}
	return answer(best.backend + " " + upstream), nil
}

var (
	reTokenClass = regexp.MustCompile(`\[\^/\]\+`)
	reRegexTail  = regexp.MustCompile(`\(/\|\$\)|\(/\)|\(\.\*\)`)
)

// probesFor turns one declared path (a literal prefix, or an nginx regex) into concrete
// requests: the path itself instantiated, and its neighbours.
func probesFor(declared string) []string {
	inst := reTokenClass.ReplaceAllString(declared, "tok")
	inst = reRegexTail.ReplaceAllStringFunc(inst, func(m string) string {
		if m == "(.*)" {
			return "x"
		}
		return "/"
	})
	inst = strings.NewReplacer("(", "", ")", "", "$", "").Replace(inst)
	base := declared
	if i := strings.Index(base, "("); i >= 0 {
		base = base[:i]
	}
	base = strings.TrimSuffix(base, "/")
	// base+"X" ends the prefix mid-element, and the upper-cased forms change only the case; a
	// Gateway API path match is sensitive to both.
	out := []string{inst, inst + "/more", base, base + "/", base + "/sub/path", base + "X", base + "/graphql",
		strings.ToUpper(inst), strings.ToUpper(base) + "/X"}
	return out
}

// routingProbes is every request the two front ends are asked, derived from the objects.
func routingProbes(r renderedRouting) ([]string, error) {
	set := map[string]bool{"/": true, "/nope": true, "/api": true, "/api/": true, "/api/nope/x": true, "/.well-known/": true}
	add := func(p string) {
		if p != "" {
			set[p] = true
		}
	}
	for _, rt := range r.routes {
		var spec httpRouteSpec
		if err := yaml.Unmarshal(rt.Spec, &spec); err != nil {
			return nil, err
		}
		for _, rule := range spec.Rules {
			for _, m := range rule.Matches {
				for _, pr := range probesFor(m.Path.Value) {
					add(pr)
				}
			}
		}
	}
	out := make([]string, 0, len(set))
	for p := range set {
		out = append(out, p)
	}
	sort.Strings(out)
	return out, nil
}

// routeHosts returns every host an HTTPRoute serves.
func (r renderedRouting) routeHosts() []string {
	seen := map[string]bool{}
	for _, rt := range r.routes {
		var spec httpRouteSpec
		_ = yaml.Unmarshal(rt.Spec, &spec)
		for _, h := range spec.Hostnames {
			seen[h] = true
		}
	}
	out := make([]string, 0, len(seen))
	for h := range seen {
		out = append(out, h)
	}
	sort.Strings(out)
	return out
}

// expectedGatewayAnswers is what the Gateway of an install of every profile must answer, written
// out by hand: the request, and the backend and upstream path (see answer). Routes that exist only
// in some profiles are in gatewayProfileAnswers.
var expectedGatewayAnswers = map[string]answer{
	"/":                               "frontend:80 /",
	"/api/device-management/graphql":  "device-management:8080 /graphql",
	"/api/device-management":          "device-management:8080 /",
	"/api/device-managementX/graphql": "frontend:80 /api/device-managementX/graphql",
	"/API/device-management/graphql":  "frontend:80 /API/device-management/graphql",
	"/api/nope/x":                     "frontend:80 /api/nope/x",
	"/api/device-management/provisioning/acme/register": "device-management:8080 /provisioning/acme/register",
	"/api/integrations/acme/cs":                         "event-sources:8081 /integrations/acme/cs",
	"/api/integrations/acme/cs/up":                      "event-sources:8081 /integrations/acme/cs/up",
	"/api/integrations/acme/events":                     "event-sources:8081 /integrations/acme/events",
}

// gatewayDifferences asks the Gateway every request of want, and returns one line per answer that
// is not the one written down.
func gatewayDifferences(gw renderedRouting, want map[string]answer) ([]string, error) {
	hosts := gw.routeHosts()
	if len(hosts) != 1 {
		return nil, fmt.Errorf("the Gateway serves %d hosts, want exactly 1", len(hosts))
	}
	var diffs []string
	for pth, w := range want {
		got, err := gw.resolveGateway(hosts[0], pth)
		if err != nil {
			return nil, err
		}
		if got != w {
			diffs = append(diffs, fmt.Sprintf("%s%s: Gateway -> %q, want %q", hosts[0], pth, string(got), string(w)))
		}
	}
	sort.Strings(diffs)
	return diffs, nil
}

// routingVariantValues is the install values of profile p with the given front end and TLS shape.
func routingVariantValues(ctx context.Context, ch *chart.Chart, p renderProfile, instance, controller string, tlsOn bool, clusterIssuer string) (map[string]interface{}, error) {
	vals, err := profileValuesE(ctx, ch, p, instance)
	if err != nil {
		return nil, err
	}
	ing, _ := vals["ingress"].(map[string]interface{})
	if ing == nil {
		return nil, fmt.Errorf("%s: the install values carry no ingress block: %v", p.name, vals)
	}
	ing["controller"] = controller
	tls, _ := ing["tls"].(map[string]interface{})
	if tls == nil {
		tls = map[string]interface{}{}
		ing["tls"] = tls
	}
	tls["enabled"] = tlsOn
	if clusterIssuer != "" {
		tls["selfSigned"] = false
		tls["clusterIssuer"] = clusterIssuer
	}
	return vals, nil
}

// gatewayVariant renders vals with the given controller and the TLS shape of tlsOn.
func renderRoutingVariant(t *testing.T, p renderProfile, instance, controller string, tlsOn bool, clusterIssuer string) (renderedRouting, string) {
	t.Helper()
	ch, err := loadEmbeddedChart()
	if err != nil {
		t.Fatalf("loading the embedded chart: %v", err)
	}
	vals, err := routingVariantValues(t.Context(), ch, p, instance, controller, tlsOn, clusterIssuer)
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := renderChartClientSide(t.Context(), ch, vals)
	if err != nil {
		t.Fatalf("%s (%s): rendering: %v", p.name, controller, err)
	}
	return collectRouting(t, manifest), manifest
}

// TestGatewayRoutesServeTheAPI renders every profile dcctl installs and holds the Gateway's
// routes to the table above, then probes everything the routes declare for what must never be
// reachable.
func TestGatewayRoutesServeTheAPI(t *testing.T) {
	t.Parallel()
	for i, p := range renderProfiles {
		for _, tlsOn := range []bool{true, false} {
			name := fmt.Sprintf("%s/tls=%v", p.name, tlsOn)
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				instance := profileInstance(i)
				gw, _ := renderRoutingVariant(t, p, instance, "gateway", tlsOn, "")
				if len(gw.routes) == 0 || len(gw.gateways) != 1 {
					t.Fatalf("the front end rendered nothing: %d HTTPRoutes, %d Gateways", len(gw.routes), len(gw.gateways))
				}
				diffs, err := gatewayDifferences(gw, expectedGatewayAnswers)
				if err != nil {
					t.Fatal(err)
				}
				// A profile without an area has no route for it; the table names only routes every
				// profile serves, so a difference here is a route lost or rewritten.
				var real []string
				for _, d := range diffs {
					if !strings.Contains(d, "/api/integrations/") || strings.Contains(p.name, "--profile full") || strings.Contains(p.name, "--ha") {
						real = append(real, d)
					}
				}
				if len(real) != 0 {
					t.Fatalf("the Gateway routes do not serve what is written down:\n  %s", strings.Join(real, "\n  "))
				}

				// NEGATIVE CONTROL. Of everything the routes are asked, the only requests that
				// reach the ingest listener are /api/integrations/..., and they arrive at
				// /integrations/...: never at /events, and never at an instance-qualified path.
				const ingest = "event-sources:8081"
				host := gw.routeHosts()[0]
				probes, err := routingProbes(gw)
				if err != nil {
					t.Fatal(err)
				}
				probes = append(probes, "/events", "/acme/events", instance+"/acme/events", "/"+instance+"/acme/events",
					"/api/integrations/acme/events", "/api/integrationsX/acme/cs",
					"/api/event-sources/events", "/api/event-sources/integrations/acme/cs", "/integrations/acme/cs",
					"/api/integrations", "/api/integrations/")
				for _, pth := range probes {
					got, err := gw.resolveGateway(host, pth)
					if err != nil {
						t.Fatal(err)
					}
					backend, upstream, _ := strings.Cut(string(got), " ")
					if backend != ingest {
						continue
					}
					if !(pth == "/api/integrations" || strings.HasPrefix(pth, "/api/integrations/")) || !strings.HasPrefix(upstream, "/integrations/") {
						t.Fatalf("%s reaches the ingest listener at %q; only /api/integrations/... may, and only at /integrations/...", pth, upstream)
					}
				}
				// The listener's general device-ingest route is not published.
				for _, pth := range []string{"/" + instance + "/acme/events", "/events"} {
					got, _ := gw.resolveGateway(host, pth)
					if strings.HasPrefix(string(got), ingest) {
						t.Fatalf("%s reaches the device-ingest route: %q", pth, got)
					}
				}
			})
		}
	}
}

func TestMQTTWebSocketExactRoute(t *testing.T) {
	ch, err := loadEmbeddedChart()
	if err != nil {
		t.Fatal(err)
	}
	vals, err := routingVariantValues(t.Context(), ch, renderProfiles[0], profileInstance(0), "gateway", true, "")
	if err != nil {
		t.Fatal(err)
	}
	vals["ingress"].(map[string]any)["host"] = "app.example.org"
	vals["mqttWebSocket"] = map[string]any{"enabled": true}
	manifest, err := renderChartClientSide(t.Context(), ch, vals)
	if err != nil {
		t.Fatal(err)
	}
	gw := collectRouting(t, manifest)
	for _, path := range []string{"/mqtt", "/mqtt/", "/mqtt/x"} {
		got, err := gw.resolveGateway("app.example.org", path)
		if err != nil || (got == "dc-nats-mqtt-ws:8083 /mqtt") != (path == "/mqtt") ||
			(path != "/mqtt" && strings.Contains(string(got), "mqtt-ws")) {
			t.Fatalf("%s reached %s: %v", path, got, err)
		}
	}
}

// TestGatewayCarriesTheTLS pins what is not a path: the host, the certificate secret, the issuer
// annotation, the plain-HTTP redirect and the HSTS header.
func TestGatewayCarriesTheTLS(t *testing.T) {
	t.Parallel()
	p := renderProfiles[0]
	cases := []struct {
		name          string
		tlsOn         bool
		clusterIssuer string
		wantIssuerKey string
		wantIssuer    string
	}{
		{"self-signed", true, "", "cert-manager.io/issuer", "devicechain-selfsigned-signer"},
		{"cluster issuer", true, "letsencrypt", "cert-manager.io/cluster-issuer", "letsencrypt"},
		{"no TLS", false, "", "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			gw, _ := renderRoutingVariant(t, p, profileInstance(0), "gateway", c.tlsOn, c.clusterIssuer)
			if len(gw.gateways) != 1 || len(gw.routes) == 0 {
				t.Fatalf("rendered %d Gateways and %d HTTPRoutes", len(gw.gateways), len(gw.routes))
			}
			var gspec gatewaySpec
			if err := yaml.Unmarshal(gw.gateways[0].Spec, &gspec); err != nil {
				t.Fatal(err)
			}
			hosts := gw.routeHosts()
			if len(hosts) != 1 {
				t.Fatalf("the routes serve %v, want one host", hosts)
			}
			host := hosts[0]

			// The issuer annotation, key and value.
			if c.wantIssuerKey != "" && gw.gateways[0].Metadata.Annotations[c.wantIssuerKey] != c.wantIssuer {
				t.Errorf("Gateway %s = %q, want %q", c.wantIssuerKey, gw.gateways[0].Metadata.Annotations[c.wantIssuerKey], c.wantIssuer)
			}
			if c.wantIssuerKey == "" {
				for _, k := range []string{"cert-manager.io/issuer", "cert-manager.io/cluster-issuer"} {
					if v := gw.gateways[0].Metadata.Annotations[k]; v != "" {
						t.Errorf("a Gateway with no TLS carries %s=%q", k, v)
					}
				}
			}

			// Listeners: http always; https exactly when TLS is on.
			var https, httpL = -1, -1
			for i, l := range gspec.Listeners {
				if l.Hostname != host {
					t.Errorf("listener %s serves %q, the routes serve %q", l.Name, l.Hostname, host)
				}
				if l.AllowedRoutes.Namespaces.From != "Same" {
					t.Errorf("listener %s admits routes from %q, want Same", l.Name, l.AllowedRoutes.Namespaces.From)
				}
				switch l.Name {
				case "http":
					httpL = i
				case "https":
					https = i
				}
			}
			if httpL < 0 {
				t.Error("no http listener")
			}
			if c.tlsOn != (https >= 0) {
				t.Fatalf("TLS=%v, https listener=%v", c.tlsOn, https >= 0)
			}
			if https >= 0 {
				l := gspec.Listeners[https]
				if l.Port != 443 || l.Protocol != "HTTPS" || l.TLS == nil || l.TLS.Mode != "Terminate" ||
					len(l.TLS.CertificateRefs) != 1 || l.TLS.CertificateRefs[0].Name != "devicechain-tls" ||
					l.TLS.CertificateRefs[0].Kind != "Secret" {
					t.Errorf("https listener %+v does not terminate with the instance's Secret", l)
				}
			}

			// Redirect route iff TLS; every backend route attaches to the right listener.
			sawRedirect := false
			for _, rt := range gw.routes {
				var spec httpRouteSpec
				if err := yaml.Unmarshal(rt.Spec, &spec); err != nil {
					t.Fatal(err)
				}
				if !slices.Equal(spec.Hostnames, []string{host}) {
					t.Errorf("HTTPRoute/%s hostnames %v, want [%s]", rt.Metadata.Name, spec.Hostnames, host)
				}
				if len(spec.ParentRefs) != 1 || spec.ParentRefs[0].Name != "devicechain" {
					t.Errorf("HTTPRoute/%s parentRefs %+v", rt.Metadata.Name, spec.ParentRefs)
					continue
				}
				section := spec.ParentRefs[0].SectionName
				redirect := len(spec.Rules) == 1 && len(spec.Rules[0].BackendRefs) == 0
				if !redirect {
					// Nothing else in the release sends HSTS, so every backend rule on the https
					// listener must set it.
					const hsts = "max-age=31536000; includeSubDomains"
					for i, rule := range spec.Rules {
						got := ""
						for _, f := range rule.Filters {
							if f.ResponseHeaderModifier != nil {
								for _, h := range f.ResponseHeaderModifier.Set {
									if h.Name == "Strict-Transport-Security" {
										got = h.Value
									}
								}
							}
						}
						want := ""
						if https >= 0 {
							want = hsts
						}
						if got != want {
							t.Errorf("HTTPRoute/%s rule %d sets Strict-Transport-Security %q, want %q", rt.Metadata.Name, i, got, want)
						}
					}
				}
				switch {
				case redirect:
					sawRedirect = true
					f := spec.Rules[0].Filters
					if section != "http" || len(f) != 1 || f[0].RequestRedirect == nil ||
						f[0].RequestRedirect.Scheme != "https" || f[0].RequestRedirect.StatusCode != 308 {
						t.Errorf("redirect route %s is not a 308 to https on the http listener: %+v", rt.Metadata.Name, spec)
					}
				case https >= 0 && section != "https":
					t.Errorf("HTTPRoute/%s serves a backend on listener %q although TLS is on", rt.Metadata.Name, section)
				case https < 0 && section != "http":
					t.Errorf("HTTPRoute/%s attaches to listener %q", rt.Metadata.Name, section)
				}
			}
			if sawRedirect != (https >= 0) {
				t.Errorf("redirect route present=%v with TLS=%v", sawRedirect, https >= 0)
			}
		})
	}
}

// TestGatewayRouteCheckFailsWhenARouteIsMissing is the negative control: the table is only worth
// something if dropping a route makes it fail. Each case removes one thing from the Gateway render
// of a profile that serves every route kind, and the check must name it.
func TestGatewayRouteCheckFailsWhenARouteIsMissing(t *testing.T) {
	t.Parallel()
	var full renderProfile
	var fullInstance string
	for i, p := range renderProfiles {
		if p.name == "--profile full" {
			full, fullInstance = p, profileInstance(i)
		}
	}
	if full.name == "" {
		t.Fatal("no --profile full row in renderProfiles")
	}
	gw, _ := renderRoutingVariant(t, full, fullInstance, "gateway", true, "")
	want := map[string]answer{}
	for k, v := range expectedGatewayAnswers {
		want[k] = v
	}
	want["/api/update-management/updates/artifacts/tok/content"] = "update-management:8080 /updates/artifacts/tok/content"
	want["/api/device-state/graphql"] = "device-state:8080 /graphql"

	if diffs, err := gatewayDifferences(gw, want); err != nil || len(diffs) != 0 {
		t.Fatalf("the unmodified render must agree with the table before the control means anything: %v %v", diffs, err)
	}

	dropRoute := func(name string) renderedRouting {
		out := gw
		out.routes = nil
		for _, rt := range gw.routes {
			if rt.Metadata.Name != name {
				out.routes = append(out.routes, rt)
			}
		}
		if len(out.routes) != len(gw.routes)-1 {
			t.Fatalf("control: no HTTPRoute %q to drop", name)
		}
		return out
	}
	// dropRule removes the rule whose first match is `prefix` from every route.
	dropRule := func(prefix string) renderedRouting {
		out := gw
		out.routes = nil
		dropped := false
		for _, rt := range gw.routes {
			var spec map[string]interface{}
			if err := yaml.Unmarshal(rt.Spec, &spec); err != nil {
				t.Fatal(err)
			}
			var keep []interface{}
			rules, _ := spec["rules"].([]interface{})
			for _, r := range rules {
				m := r.(map[string]interface{})["matches"].([]interface{})[0].(map[string]interface{})["path"].(map[string]interface{})["value"]
				if m == prefix {
					dropped = true
					continue
				}
				keep = append(keep, r)
			}
			spec["rules"] = keep
			raw, _ := yaml.Marshal(spec)
			rt.Spec = raw
			out.routes = append(out.routes, rt)
		}
		if !dropped {
			t.Fatalf("control: no rule matching %q to drop", prefix)
		}
		return out
	}
	// breakRewrite points a rule at the wrong upstream path: the prefix is no longer stripped.
	breakRewrite := func() renderedRouting {
		out := gw
		out.routes = nil
		for _, rt := range gw.routes {
			rt.Spec = []byte(strings.ReplaceAll(string(rt.Spec), `"replacePrefixMatch":"/"`, `"replacePrefixMatch":"/x/"`))
			out.routes = append(out.routes, rt)
		}
		return out
	}

	cases := []struct {
		name   string
		mutant renderedRouting
		want   string
	}{
		{"the console route is dropped", dropRoute("devicechain-web"), "frontend:80"},
		{"the update-management rule is dropped (upload and download go with it)", dropRule("/api/update-management"), "/updates/artifacts/tok/content"},
		{"one area's rule is dropped", dropRule("/api/device-state"), "device-state:8080"},
		{"the prefix rewrite is wrong", breakRewrite(), "/x/"},
	}
	for _, c := range cases {
		diffs, err := gatewayDifferences(c.mutant, want)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if len(diffs) == 0 {
			t.Errorf("%s: the check found no difference, so it cannot be trusted to find one", c.name)
			continue
		}
		if !strings.Contains(strings.Join(diffs, "\n"), c.want) {
			t.Errorf("%s: the differences do not name %q:\n  %s", c.name, c.want, strings.Join(diffs, "\n  "))
		}
	}
}

// TestAnOverfullAPIRouteFailsTheRender is the negative control for the 16-rule guard in
// gateway.yaml. No real area set reaches 16 public areas, so the guard's threshold is
// lowered in an in-memory copy of the chart: the render must then refuse, naming the limit,
// rather than emit an HTTPRoute a cluster would reject.
func TestAnOverfullAPIRouteFailsTheRender(t *testing.T) {
	t.Parallel()
	ch, err := loadEmbeddedChart()
	if err != nil {
		t.Fatal(err)
	}
	p := renderProfiles[0]
	vals := profileValues(t, ch, p, profileInstance(0))
	vals["ingress"].(map[string]interface{})["controller"] = "gateway"

	// Unmodified, the default profile renders.
	if _, err := renderChartClientSide(t.Context(), ch, vals); err != nil {
		t.Fatalf("the unmodified chart must render before the control means anything: %v", err)
	}

	patched := false
	for _, f := range ch.Templates {
		if strings.HasSuffix(f.Name, "templates/gateway.yaml") {
			const guard = "{{- if gt $rules 16 }}"
			if !strings.Contains(string(f.Data), guard) {
				t.Fatalf("gateway.yaml no longer carries the rule-count guard %q: update this control", guard)
			}
			f.Data = []byte(strings.Replace(string(f.Data), guard, "{{- if gt $rules 2 }}", 1))
			patched = true
		}
	}
	if !patched {
		t.Fatal("no gateway.yaml template to patch")
	}
	_, err = renderChartClientSide(t.Context(), ch, vals)
	if err == nil || !strings.Contains(err.Error(), "at most 16") {
		t.Fatalf("a route over the rule limit rendered (err = %v), want a refusal naming the limit of 16", err)
	}
}

// An instance named "integrations" would make the ingest listener's own first path segment the
// segment the public integrations route is published under, so the chart refuses it
// rather than render a route that could reach the device-ingest path.
func TestAnInstanceNamedIntegrationsIsRefused(t *testing.T) {
	t.Parallel()
	ch, err := loadEmbeddedChart()
	if err != nil {
		t.Fatalf("loading the embedded chart: %v", err)
	}
	for _, controller := range []string{"gateway"} {
		for _, name := range []string{"integrations", "integrations-x"} {
			// Composing the install values renders the chart, so the refusal can surface from either step.
			vals, err := routingVariantValues(t.Context(), ch, renderProfiles[0], name, controller, true, "")
			if err == nil {
				_, err = renderChartClientSide(t.Context(), ch, vals)
			}
			if name == "integrations" {
				if err == nil || !strings.Contains(err.Error(), "reserved") {
					t.Fatalf("%s: instance %q rendered (err %v), want a refusal naming the reservation", controller, name, err)
				}
			} else if err != nil {
				// The paired positive: a neighbouring name is fine, so the refusal is the name's.
				t.Fatalf("%s: instance %q was refused: %v", controller, name, err)
			}
		}
	}
	for _, name := range []string{"integrations", "Integrations"} {
		if err := ValidateInstanceName(name); err == nil {
			t.Errorf("dcctl accepts the instance name %q", name)
		}
	}
	if err := ValidateInstanceName("integrations-x"); err != nil {
		t.Errorf("dcctl refuses the neighbouring name: %v", err)
	}
}

// publicAreasOf are the areas of a render that must be reachable at /api/<area>, read off the
// Services the render holds and not off the Gateway's own rules, so a rule the chart loses is
// a difference and not a silent shrink of the expectation. Every area that serves a GraphQL
// schema renders a Service with a "graphql" port; the two ingest areas that serve none are
// the ones the chart deliberately keeps off the public router.
func publicAreasOf(gw renderedRouting) map[string]int {
	areas := map[string]int{}
	for key, port := range gw.servicePorts {
		name, portName, _ := strings.Cut(key, "/")
		if portName == "graphql" && name != "frontend" {
			areas[name] = port
		}
	}
	return areas
}

// TestEveryEnabledAreaIsRoutedByTheGateway derives the expected public routes from each profile's
// enabled areas, and holds the Gateway to them: a deleted rule, or one that stops rewriting the
// prefix away, turns it red.
func TestEveryEnabledAreaIsRoutedByTheGateway(t *testing.T) {
	t.Parallel()
	for i, p := range renderProfiles {
		t.Run(p.name, func(t *testing.T) {
			t.Parallel()
			gw, _ := renderRoutingVariant(t, p, profileInstance(i), "gateway", true, "")
			areas := publicAreasOf(gw)
			if len(areas) == 0 {
				t.Fatalf("no area Services found in the render: servicePorts=%v", gw.servicePorts)
			}
			want := map[string]answer{}
			// The two ingest areas serve no schema, and a route for them would expose their
			// Prometheus endpoint: they are named here, not read from the chart, so dropping them
			// from the chart's own list turns this red.
			keepOff := map[string]bool{"sparkplug-ingest": true, "lwm2m-ingest": true}
			for area, port := range areas {
				if keepOff[area] {
					want["/api/"+area+"/graphql"] = answer("frontend:80 /api/" + area + "/graphql")
					want["/api/"+area] = answer("frontend:80 /api/" + area)
					continue
				}
				want["/api/"+area+"/graphql"] = answer(fmt.Sprintf("%s:%d /graphql", area, port))
				want["/api/"+area] = answer(fmt.Sprintf("%s:%d /", area, port))
			}
			// The OAuth metadata documents reach the services that own them, at the same path.
			if port, ok := areas["mcp"]; ok {
				want["/.well-known/oauth-protected-resource"] = answer(fmt.Sprintf("mcp:%d /.well-known/oauth-protected-resource", port))
			}
			diffs, err := gatewayDifferences(gw, want)
			if err != nil {
				t.Fatal(err)
			}
			if len(diffs) != 0 {
				t.Fatalf("an enabled area is not served as it should be (%d areas):\n  %s", len(areas), strings.Join(diffs, "\n  "))
			}
		})
	}
}
