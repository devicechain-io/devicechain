// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"maps"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	"sigs.k8s.io/yaml"
)

// typedSwitches are the settings that reach exactly one service as an environment variable.
var typedSwitches = []struct {
	key, overlay, off, env, area, want string
}{
	{"intentExecutionPreview.enabled", "intentExecutionPreview: {enabled: true}\n", "intentExecutionPreview: {enabled: false}\n",
		"DC_INTENT_EXECUTION_PREVIEW_ENABLED", "device-management", "true"},
	{"fleetMembershipPreview.enabled", "fleetMembershipPreview: {enabled: true}\n", "fleetMembershipPreview: {enabled: false}\n",
		"DC_FLEET_MEMBERSHIP_PREVIEW_ENABLED", "device-management", "true"},
	{"delegatedAlarmAckPreview.enabled", "delegatedAlarmAckPreview: {enabled: true}\n", "delegatedAlarmAckPreview: {enabled: false}\n",
		"DC_DELEGATED_ALARM_ACK_ENABLED", "user-management", "true"},
	{"functionalAreas.dashboard-management.shareLinks.epoch",
		"functionalAreas: {dashboard-management: {shareLinks: {epoch: \"2\"}}}\n", "functionalAreas: {dashboard-management: {shareLinks: {epoch: \"\"}}}\n",
		"DC_DASHBOARD_SHARE_LINK_EPOCH", "dashboard-management", "2"},
	{"functionalAreas.user-management.samlPreview", "functionalAreas: {user-management: {samlPreview: true}}\n", "functionalAreas: {user-management: {samlPreview: false}}\n",
		"DC_SAML_PREVIEW", "user-management", "true"},
	{"functionalAreas.user-management.scimPreview", "functionalAreas: {user-management: {scimPreview: true}}\n", "functionalAreas: {user-management: {scimPreview: false}}\n",
		"DC_SCIM_PREVIEW", "user-management", "true"},
}

// switchEnv maps each Deployment that sets name to the values it sets, duplicates included.
func switchEnv(t *testing.T, manifest, name string) map[string]string {
	t.Helper()
	got := map[string]string{}
	for _, doc := range splitManifests(manifest) {
		if !strings.Contains(doc, "kind: Deployment") {
			continue
		}
		var d appsv1.Deployment
		if err := yaml.Unmarshal([]byte(doc), &d); err != nil {
			t.Fatal(err)
		}
		for _, c := range d.Spec.Template.Spec.Containers {
			for _, env := range c.Env {
				if env.Name == name {
					got[c.Name] += env.Value + ";"
				}
			}
		}
	}
	return got
}

// Each key is accepted by `dcctl upgrade --values`, reaches its one service, and is carried by the
// recorded overlay. Off renders what unset renders.
func TestTypedSwitchesReachOneServiceThroughTheOverlay(t *testing.T) {
	t.Parallel()
	render := func(t *testing.T, body string) string {
		t.Helper()
		overlay := map[string]interface{}{}
		if body != "" {
			var err error
			if overlay, err = LoadValuesOverlay([]string{writeOverlayFile(t, "switch.yaml", body)}); err != nil {
				t.Fatal(err)
			}
		}
		st := persistenceState(false, false, "full")
		st.Evolving = true
		st.TrustedProxies = []string{"10.244.0.0/16"}
		if err := applyUpgradeValuesOverlay(st, declarationWithOverlay(t, overlay), UpgradeOptions{}); err != nil {
			t.Fatal(err)
		}
		vals, _, err := releaseValues(t.Context(), chartForTest(t), st, nil)
		if err != nil {
			t.Fatal(err)
		}
		manifest, err := renderChartClientSide(t.Context(), chartForTest(t), vals)
		if err != nil {
			t.Fatal(err)
		}
		return manifest
	}
	unset := render(t, "")
	for _, sw := range typedSwitches {
		t.Run(sw.key, func(t *testing.T) {
			if got := switchEnv(t, unset, sw.env); len(got) != 0 {
				t.Errorf("unset renders %s on %v", sw.env, got)
			}
			if render(t, sw.off) != unset {
				t.Error("off does not render what unset renders")
			}
			want := map[string]string{sw.area: sw.want + ";"}
			if got := switchEnv(t, render(t, sw.overlay), sw.env); !maps.Equal(got, want) {
				t.Errorf("%s = %v, want %v", sw.env, got, want)
			}
		})
	}
}

// A release made with Helm may already set the variable in extraEnv. That entry wins, once.
func TestTypedSwitchesYieldToExtraEnv(t *testing.T) {
	t.Parallel()
	for _, sw := range typedSwitches {
		t.Run(sw.key, func(t *testing.T) {
			t.Parallel()
			values := map[string]interface{}{}
			if err := yaml.Unmarshal([]byte(sw.overlay), &values); err != nil {
				t.Fatal(err)
			}
			areas, _ := values["functionalAreas"].(map[string]interface{})
			if areas == nil {
				areas = map[string]interface{}{}
				values["functionalAreas"] = areas
			}
			area, _ := areas[sw.area].(map[string]interface{})
			if area == nil {
				area = map[string]interface{}{}
				areas[sw.area] = area
			}
			area["extraEnv"] = []interface{}{map[string]interface{}{"name": sw.env, "value": "legacy"}}
			manifest, err := renderChart(t, values)
			if err != nil {
				t.Fatal(err)
			}
			if got, want := switchEnv(t, manifest, sw.env), map[string]string{sw.area: "legacy;"}; !maps.Equal(got, want) {
				t.Errorf("%s = %v, want %v", sw.env, got, want)
			}
		})
	}
}
