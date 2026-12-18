// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"strconv"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

// Signed bulk-change evidence is served on device-management's own HTTP surface, and dcctl
// reaches it through the instance's public front end: the tenant download at
// /api/device-management/bulk-change-evidence?token=..., and the operator's trust and issuer
// at /api/device-management/admin/graphql. No route of its own is rendered for either; this
// pins that the area's /api prefix forwards both, in the Gateway, to the service's
// graphql port with the prefix stripped, and that the Gateway preserves the query that
// names the change.
func TestTheGatewayForwardTheEvidenceRoutesWithTheirQuery(t *testing.T) {
	t.Parallel()
	p := renderProfiles[0]
	gw, _ := renderRoutingVariant(t, p, profileInstance(0), "gateway", true, "")
	var spec gatewaySpec
	if err := yaml.Unmarshal(gw.gateways[0].Spec, &spec); err != nil {
		t.Fatal(err)
	}
	host := spec.Listeners[0].Hostname
	port := gw.servicePorts["device-management/graphql"]
	if port == 0 {
		t.Fatal("device-management renders no graphql port")
	}
	for request, upstream := range map[string]string{
		"/api/device-management/bulk-change-evidence": "/bulk-change-evidence",
		"/api/device-management/admin/graphql":        "/admin/graphql",
	} {
		want := answer("device-management:" + strconv.Itoa(port) + " " + upstream)
		got, err := gw.resolveGateway(host, request)
		if err != nil || got != want {
			t.Errorf("gateway: %s -> %q, %v; want %q", request, got, err, want)
		}
	}

	for _, rt := range gw.routes {
		var spec httpRouteSpec
		if err := yaml.Unmarshal(rt.Spec, &spec); err != nil {
			t.Fatal(err)
		}
		for _, rule := range spec.Rules {
			for _, m := range rule.Matches {
				if !strings.HasPrefix("/api/device-management/bulk-change-evidence", m.Path.Value) || m.Path.Value == "/" {
					continue
				}
				for _, f := range rule.Filters {
					if f.Type != "URLRewrite" && f.Type != "ResponseHeaderModifier" {
						t.Errorf("HTTPRoute/%s routes the evidence download through a %s filter", rt.Metadata.Name, f.Type)
					}
				}
			}
		}
	}
}
