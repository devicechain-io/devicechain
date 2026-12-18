// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/chart"
	"sigs.k8s.io/yaml"
)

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
	// servicePorts maps "<service>/<port name>" to the Service's port number, which is how
	// an Ingress's named backend port is compared with an HTTPRoute's numeric one.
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

// answer is what a front end does with one request: the backend that gets it and the path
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
					// Does not change where the request goes; TestGatewayTLS pins it.
				default:
					return "", fmt.Errorf("HTTPRoute/%s has a %s filter on a backend rule, which this model does not read", rt.Metadata.Name, f.Type)
				}
			}
			for _, m := range rule.Matches {
				if m.Path.Type != "PathPrefix" {
					return "", fmt.Errorf("HTTPRoute/%s matches with %q, which this model does not read", rt.Metadata.Name, m.Path.Type)
				}
				if !prefixMatches(m.Path.Value, path) {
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

func TestGatewayRoutes(t *testing.T) {
	t.Parallel()
	for i, p := range renderProfiles {
		t.Run(p.name, func(t *testing.T) {
			t.Parallel()
			instance := profileInstance(i)
			gw, manifest := renderRoutingVariant(t, p, instance, "gateway", true, "")
			require.Len(t, gw.gateways, 1)
			require.NotEmpty(t, gw.routes)
			require.NotContains(t, manifest, "\nkind: Ingress\n")
			var spec gatewaySpec
			require.NoError(t, yaml.Unmarshal(gw.gateways[0].Spec, &spec))
			host := spec.Listeners[0].Hostname
			for path, want := range map[string]answer{
				"/api/device-management/provisioning/acme/register": "device-management:8080 /provisioning/acme/register",
				"/api/integrations/acme/cs":                         "event-sources:8081 /integrations/acme/cs",
				"/api/integrations/acme/cs/up":                      "event-sources:8081 /integrations/acme/cs/up",
				"/api/integrations/acme/cs/join-acpt":               "event-sources:8081 /integrations/acme/cs/join-acpt",
			} {
				got, err := gw.resolveGateway(host, path)
				require.NoError(t, err)
				require.Equal(t, want, got, "%s", path)
			}
			for _, path := range []string{"/events", "/" + instance + "/acme/events",
				"/api/event-sources/events", "/api/event-sources/integrations/acme/cs", "/api/integrationsX/acme/cs"} {
				got, err := gw.resolveGateway(host, path)
				require.NoError(t, err)
				require.False(t, strings.HasPrefix(string(got), "event-sources:8081 "), "%s reached the ingest listener", path)
			}
		})
	}
}

func TestGatewayTLS(t *testing.T) {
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

			var gspec gatewaySpec
			if err := yaml.Unmarshal(gw.gateways[0].Spec, &gspec); err != nil {
				t.Fatal(err)
			}
			host := gspec.Listeners[0].Hostname
			if c.wantIssuerKey != "" && gw.gateways[0].Metadata.Annotations[c.wantIssuerKey] != c.wantIssuer {
				t.Errorf("Gateway %s = %q, want %q", c.wantIssuerKey, gw.gateways[0].Metadata.Annotations[c.wantIssuerKey], c.wantIssuer)
			}

			// Listeners: http always; https exactly when the Ingress has a tls section.
			var https, httpL = -1, -1
			for i, l := range gspec.Listeners {
				if l.Hostname != host {
					t.Errorf("listener %s serves %q, the Gateway serves %q", l.Name, l.Hostname, host)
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
				t.Fatalf("TLS enabled=%v, Gateway has an https listener=%v", c.tlsOn, https >= 0)
			}
			if https >= 0 {
				l := gspec.Listeners[https]
				if l.Port != 443 || l.Protocol != "HTTPS" || l.TLS == nil || l.TLS.Mode != "Terminate" ||
					len(l.TLS.CertificateRefs) != 1 || l.TLS.CertificateRefs[0].Name != defaultTLSSecret ||
					l.TLS.CertificateRefs[0].Kind != "Secret" {
					t.Errorf("https listener %+v does not terminate with the expected secret %q", l, defaultTLSSecret)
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
					// Every backend rule on the HTTPS listener sets HSTS.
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
// segment the public integrations route uses. The chart refuses that name to keep the
// device-ingest path off the public Gateway.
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
