// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package claimreadiness

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/stretchr/testify/require"
)

func TestRouteProofRequiresUniqueOwnerEvidence(t *testing.T) {
	for _, r := range excludedRoutes {
		t.Run(r.route, func(t *testing.T) {
			check := func(owner, tenant string, routes ...cj.RouteEvidence) string {
				c := Census{Evidence: map[string]cj.ReadinessEvidence{
					owner: {Tenant: tenant, Routes: routes},
				}}
				for _, b := range c.RouteBlockers("acme") {
					if b.Code == r.route+"_EXCLUSION_UNPROVEN" {
						require.Equal(t, r.area, b.Area)
						require.NotEmpty(t, b.Subject)
						return b.Subject
					}
				}
				return ""
			}
			proof := cj.RouteEvidence{Route: r.route, Excluded: true}
			require.Empty(t, check(r.owner, "acme", proof))
			require.Equal(t, r.setting, check(r.owner, "acme"))
			require.Equal(t, r.setting, check(r.owner, "peer", proof))
			require.Equal(t, r.setting, check("unrelated", "acme", proof))
			require.Equal(t, r.setting, check(r.owner, "acme", proof, proof))
			require.Equal(t, r.setting, check(r.owner, "acme", cj.RouteEvidence{Route: r.route}))
			proof.Subject = "device meter"
			require.Equal(t, proof.Subject, check(r.owner, "acme", proof))
			require.Equal(t, r.setting, check(r.owner, "peer", proof))
		})
	}
}

func TestOnlyFullReadRequestsRoutes(t *testing.T) {
	client := queryFunc(func(_ context.Context, _, _, query string, vars map[string]any, out any) error {
		probe := vars["probe"].(bool)
		require.Equal(t, !probe, strings.Contains(query, "routes { route subject excluded }"))
		if probe {
			return json.Unmarshal([]byte(`{"controlAdmissionReadinessEvidence":{"tenant":"acme"}}`), out)
		}
		return json.Unmarshal([]byte(`{"controlAdmissionReadinessEvidence":{"tenant":"acme","routes":[{"route":"HTTP_PULL","subject":"meter","excluded":false}]}}`), out)
	})
	for _, probe := range []bool{true, false} {
		e, err := readEvidence(t.Context(), client, "endpoint", "acme", "token", probe)
		require.NoError(t, err)
		if probe {
			require.Empty(t, e.Routes)
		} else {
			require.Equal(t, []cj.RouteEvidence{{Route: "HTTP_PULL", Subject: "meter"}}, e.Routes)
		}
	}
}
