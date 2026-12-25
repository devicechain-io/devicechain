// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package claimreadiness

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/stretchr/testify/require"
)

func TestRouteProofRequiresUniqueOwnerEvidence(t *testing.T) {
	for _, r := range excludedRoutes {
		t.Run(r.route, func(t *testing.T) {
			check := func(owner, tenant string, routes ...cj.RouteEvidence) string {
				c, _, _, _ := routeCensusFixture(t)
				c.Evidence = map[string]cj.ReadinessEvidence{owner: {Tenant: tenant, Routes: routes}}
				if r.route == "HTTP_PULL" { // the other owner's half stands throughout
					c.Evidence[cj.CommandDelivery] = pullParts("CLOSED", "CLAIMS_CLOSED", "RESPONSES_CLEAR")
				}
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
			if r.owner == cj.UpdateManagement {
				// The optional area's silence is no lost exclusion; the manifest part still stops an activation.
				require.Empty(t, check("unrelated", "acme", proof))
			} else {
				require.Equal(t, r.setting, check("unrelated", "acme", proof))
			}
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

// Evidence this build does not recognize names a way to send that nothing here has judged.
func TestUnrecognizedRouteEvidenceBlocks(t *testing.T) {
	clear := func() Census {
		c, _, _, _ := routeCensusFixture(t)
		c.Evidence = map[string]cj.ReadinessEvidence{cj.CommandDelivery: pullParts("CLOSED", "CLAIMS_CLOSED", "RESPONSES_CLEAR")}
		for _, r := range excludedRoutes {
			e := c.Evidence[r.owner]
			e.Tenant = "acme"
			e.Routes = append(e.Routes, cj.RouteEvidence{Route: r.route, Excluded: true})
			c.Evidence[r.owner] = e
		}
		return c
	}
	require.Empty(t, clear().RouteBlockers("acme"))
	for name, tc := range map[string]struct{ owner, route string }{
		"unknown":         {cj.DeviceManagement, "CARRIER_PIGEON"},
		"empty":           {cj.CommandDelivery, ""},
		"wrong owner":     {cj.CommandDelivery, "MQTT5"},
		"unexpected area": {"outbound-connectors", "OTA"},
	} {
		for _, excluded := range []bool{true, false} {
			t.Run(name, func(t *testing.T) {
				c := clear()
				e := c.Evidence[tc.owner]
				e.Tenant = "acme"
				e.Routes = append(e.Routes, cj.RouteEvidence{Route: tc.route, Excluded: excluded})
				c.Evidence[tc.owner] = e
				require.Equal(t, []cj.ReadinessBlocker{{Area: tc.owner, Code: "ROUTE_UNRECOGNIZED", Subject: tc.route}}, c.RouteBlockers("acme"))
			})
		}
	}
}

func TestAdapterCountsDescribeButCannotClearBlockers(t *testing.T) {
	for _, route := range []string{"LORAWAN", "LWM2M", "SPARKPLUG"} {
		t.Run(route, func(t *testing.T) {
			dm := cj.ReadinessEvidence{Tenant: "acme", Routes: []cj.RouteEvidence{{Route: route, Subject: "definitions: 1"}}}
			c := Census{Evidence: map[string]cj.ReadinessEvidence{cj.DeviceManagement: dm, cj.UpdateManagement: {Tenant: "acme"}}}
			want := cj.ReadinessBlocker{Area: cj.CommandDelivery, Code: route + "_EXCLUSION_UNPROVEN", Subject: "definitions: 1"}
			// A previous command owner has no entry for this route.
			require.Len(t, c.RouteBlockers("acme"), 9)
			require.Contains(t, c.RouteBlockers("acme"), want)
			cd := cj.ReadinessEvidence{Tenant: "acme", Routes: []cj.RouteEvidence{{Route: route}}}
			c.Evidence[cj.CommandDelivery] = cd
			require.Contains(t, c.RouteBlockers("acme"), want)
			cd.Routes[0].Excluded = true
			require.Len(t, c.RouteBlockers("acme"), 8)
			require.NotContains(t, c.RouteBlockers("acme"), want)
			delete(c.Evidence, cj.CommandDelivery)
			dm.Routes[0] = cj.RouteEvidence{Route: route, Excluded: true}
			require.Len(t, c.RouteBlockers("acme"), 10)
			require.Contains(t, c.RouteBlockers("acme"), cj.ReadinessBlocker{Area: cj.DeviceManagement, Code: "ROUTE_UNRECOGNIZED", Subject: route})
		})
	}
}

// A part counts only once, and only when the owner read this very tenant's store.
func TestRouteComponentsBelongToOneTenant(t *testing.T) {
	c, _, _, _ := routeCensusFixture(t)
	need := cj.RouteRequirement{Route: "HTTP_PULL", Part: "TYPES_CLOSED", Owner: cj.DeviceManagement}
	part := cj.RouteComponentEvidence{Route: need.Route, Part: need.Part, Generation: 1, Digest: bytes.Repeat([]byte{1}, 32), AdmissionGeneration: 1}
	c.Evidence = map[string]cj.ReadinessEvidence{cj.DeviceManagement: {Tenant: "acme", RouteComponents: []cj.RouteComponentEvidence{part}}}
	_, ok := c.routeComponent("acme", need)
	require.True(t, ok)
	_, ok = c.routeComponent("peer", need)
	require.False(t, ok)
	c.Evidence[cj.DeviceManagement] = cj.ReadinessEvidence{Tenant: "acme", RouteComponents: []cj.RouteComponentEvidence{part, part}}
	_, ok = c.routeComponent("acme", need)
	require.False(t, ok, "two answers for one part")
	c.Evidence[cj.DeviceManagement] = cj.ReadinessEvidence{Tenant: "acme", RouteComponents: []cj.RouteComponentEvidence{part}}
	c.Writers[cj.DeviceManagement][0].ContainerID = ""
	_, ok = c.routeComponent("acme", need)
	require.False(t, ok, "a roster this census did not qualify")
}

// Command-delivery describes its claim fence in words. That neither clears the route nor counts as
// a route nobody judged.
func TestCommandOwnerHTTPPullStateIsADiagnostic(t *testing.T) {
	c := Census{Evidence: map[string]cj.ReadinessEvidence{cj.CommandDelivery: {Tenant: "acme",
		Routes: []cj.RouteEvidence{{Route: "HTTP_PULL", Subject: "CLOSED"}}}}}
	require.Empty(t, c.unrecognizedRoutes())
	require.Contains(t, c.RouteBlockers("acme"), cj.ReadinessBlocker{Area: cj.CommandDelivery, Code: "HTTP_PULL_EXCLUSION_UNPROVEN",
		Subject: "device type commandChannel HTTP_PULL and pullCommands claims"})
	c.Evidence[cj.CommandDelivery].Routes[0].Excluded = true
	require.Len(t, c.unrecognizedRoutes(), 1, "it cannot vouch for the whole route")
}

// An owner renews a release on its own list of routes. It must be this table's list.
func TestOwnersRenewOnTheRoutesThisTableRequires(t *testing.T) {
	for _, owner := range []string{cj.DeviceManagement, cj.CommandDelivery} {
		var full cj.ReadinessEvidence
		for _, r := range excludedRoutes {
			if r.owner == owner {
				full.Routes = append(full.Routes, cj.RouteEvidence{Route: r.route, Excluded: true})
			}
		}
		require.NotEmpty(t, full.Routes)
		require.Empty(t, full.OpenRoutes(owner), "the owner requires a route this table does not")
		for i, r := range full.Routes {
			missing := cj.ReadinessEvidence{Routes: slices.Delete(slices.Clone(full.Routes), i, i+1)}
			require.Equal(t, []string{r.Route}, missing.OpenRoutes(owner), "the owner does not require %s", r.Route)
		}
	}
}

// pullParts is what command-delivery says about its half of HTTP_PULL: a state in words, never
// Excluded, and the parts its store proves.
func pullParts(state string, parts ...string) cj.ReadinessEvidence {
	e := cj.ReadinessEvidence{Tenant: "acme", Routes: []cj.RouteEvidence{{Route: "HTTP_PULL", Subject: state}}}
	for _, part := range parts {
		e.RouteComponents = append(e.RouteComponents, cj.RouteComponentEvidence{Route: "HTTP_PULL", Part: part,
			Generation: 1, Digest: bytes.Repeat([]byte{1}, 32), AdmissionGeneration: 1})
	}
	return e
}

// Both owners close HTTP pull, and neither answer stands in for the other's.
func TestHTTPPullNeedsBothOwners(t *testing.T) {
	c, _, _, _ := routeCensusFixture(t)
	types := cj.ReadinessEvidence{Tenant: "acme", Routes: []cj.RouteEvidence{{Route: "HTTP_PULL", Excluded: true}}}
	complete := pullParts("CLOSED", "CLAIMS_CLOSED", "RESPONSES_CLEAR")
	pull := func(dm, cd cj.ReadinessEvidence) (subject string) {
		c.Evidence = map[string]cj.ReadinessEvidence{cj.DeviceManagement: dm, cj.CommandDelivery: cd}
		for _, b := range c.RouteBlockers("acme") {
			require.NotEqual(t, "ROUTE_UNRECOGNIZED", b.Code)
			if b.Code == "HTTP_PULL_EXCLUSION_UNPROVEN" {
				subject = b.Subject
			}
		}
		return subject
	}
	require.Empty(t, pull(types, complete))
	for name, cd := range map[string]cj.ReadinessEvidence{
		"open": pullParts("OPEN"), "closing": pullParts("CLOSING (2 outstanding attempts)"), "unknown": pullParts("UNKNOWN"),
		"silent": {Tenant: "acme"}, "responses only": pullParts("CLOSED", "RESPONSES_CLEAR"),
	} {
		require.Equal(t, "CLAIMS_CLOSED evidence from command-delivery", pull(types, cd), name)
	}
	require.Equal(t, "RESPONSES_CLEAR evidence from command-delivery", pull(types, pullParts("CLOSED", "CLAIMS_CLOSED")))
	peer := pullParts("CLOSED", "CLAIMS_CLOSED", "RESPONSES_CLEAR")
	peer.Tenant = "peer"
	require.NotEmpty(t, pull(types, peer), "another tenant's parts")
	require.NotEmpty(t, pull(cj.ReadinessEvidence{Tenant: "acme"}, complete), "device-management said nothing")
	types.Routes[0] = cj.RouteEvidence{Route: "HTTP_PULL", Subject: "device types: 1"}
	require.Equal(t, "device types: 1", pull(types, complete))
}

// A second pod that is starting has no container yet. The store still says the
// route is closed, so nothing was lost, but an activation must not open.
func TestStartingPodDoesNotReopenHTTPPull(t *testing.T) {
	c, _, _, _ := routeCensusFixture(t)
	c.Evidence = map[string]cj.ReadinessEvidence{
		cj.DeviceManagement: {Tenant: "acme", Routes: []cj.RouteEvidence{{Route: "HTTP_PULL", Excluded: true}}},
		cj.CommandDelivery:  pullParts("CLOSED", "CLAIMS_CLOSED", "RESPONSES_CLEAR"),
	}
	pull := func(blockers []cj.ReadinessBlocker) bool {
		return slices.ContainsFunc(blockers, func(b cj.ReadinessBlocker) bool { return b.Code == "HTTP_PULL_EXCLUSION_UNPROVEN" })
	}
	c.Writers[cj.CommandDelivery] = append(c.Writers[cj.CommandDelivery], Writer{Name: "starting", UID: "starting"})
	require.False(t, pull(c.RouteBlockers("acme")))
	require.True(t, pull(c.ReadinessBlockers("acme")))
}
