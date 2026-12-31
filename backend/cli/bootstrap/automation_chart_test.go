// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"encoding/json"
	"strings"
	"testing"
)

func automationChartState(t *testing.T, profile string) *State {
	t.Helper()
	st := mintState(t)
	st.Profile = profile
	st.ImageRegistry, st.ImageVersion = DefaultImageRegistry, "v0.0.0-test"
	st.Values["ingressHost"] = "localhost"
	st.Values["secretsRootKey"] = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
	return st
}

func containerEnv(d map[string]interface{}) map[string]interface{} {
	out := map[string]interface{}{}
	spec := d["spec"].(map[string]interface{})["template"].(map[string]interface{})["spec"].(map[string]interface{})
	for _, c := range spec["containers"].([]interface{}) {
		envs, _ := c.(map[string]interface{})["env"].([]interface{})
		for _, e := range envs {
			em := e.(map[string]interface{})
			if v, ok := em["value"]; ok {
				out[em["name"].(string)] = v
			} else {
				out[em["name"].(string)] = em["valueFrom"]
			}
		}
	}
	return out
}

// On full the automation Deployment runs as EXACTLY the functional area "automation" (its token
// subject is fixed to that literal, and buildPeers refuses any other), and mounts no broker login:
// it never opens a broker connection. The control is device-management in the same render, which
// does get its login.
func TestTheChartRunsAutomationAsItselfWithNoBrokerLogin(t *testing.T) {
	seen := map[string]bool{}
	for _, d := range renderChartDocs(t, shippedChart(t), helmValues(automationChartState(t, "full"))) {
		if d["kind"] != "Deployment" {
			continue
		}
		name, _ := d["metadata"].(map[string]interface{})["name"].(string)
		if name != "automation" && name != "device-management" {
			continue
		}
		seen[name] = true
		env := containerEnv(d)
		_, hasLogin := env["DC_NATS_USER"]
		switch name {
		case "automation":
			if env["DC_MS_FUNCTIONAL_AREA"] != "automation" {
				t.Errorf("automation runs as functional area %v", env["DC_MS_FUNCTIONAL_AREA"])
			}
			if hasLogin {
				t.Error("automation mounts a broker login it never uses")
			}
		case "device-management":
			if !hasLogin {
				t.Error("control: device-management mounts no broker login")
			}
		}
	}
	if !seen["automation"] || !seen["device-management"] {
		t.Fatalf("full deployed %v", seen)
	}
}

// An instance that does not run the area carries nothing of it: no Deployment, Service, route,
// config key or mint volume names it. The control is full, which does.
func TestAnInstanceWithoutAutomationRendersNothingOfIt(t *testing.T) {
	mentions := func(profile string) []string {
		var out []string
		for _, d := range renderChartDocs(t, shippedChart(t), helmValues(automationChartState(t, profile))) {
			if d["kind"] == "PrometheusRule" {
				continue // the area-mint alert's text names the Secret pattern for every area-bound area
			}
			b, _ := json.Marshal(d)
			s := string(b)
			if strings.Contains(s, `"automation"`) || strings.Contains(s, "/api/automation") ||
				strings.Contains(s, "mint-automation") || strings.Contains(s, `\"automation\"`) {
				name, _ := d["metadata"].(map[string]interface{})["name"].(string)
				out = append(out, d["kind"].(string)+"/"+name)
			}
		}
		return out
	}
	if got := mentions("default"); len(got) != 0 {
		t.Fatalf("default renders objects naming automation: %v", got)
	}
	if got := mentions("full"); len(got) == 0 {
		t.Fatal("control: full renders nothing naming automation")
	}
}

func TestOutcomePreviewBothDeployments(t *testing.T) {
	const key = "DC_OUTCOME_INTENTS_PREVIEW"
	st := automationChartState(t, "full")
	check := func(want bool) {
		t.Helper()
		seen := map[string]bool{}
		for _, d := range renderChartDocs(t, shippedChart(t), authoringValues(st)) {
			if d["kind"] != "Deployment" {
				continue
			}
			name := d["metadata"].(map[string]interface{})["name"].(string)
			value, set := containerEnv(d)[key]
			if set {
				seen[name] = true
			}
			if set && (!want || value != "true" || (name != "automation" && name != "device-management")) {
				t.Errorf("%s has %s=%v", name, key, value)
			}
		}
		if want && (!seen["automation"] || !seen["device-management"]) {
			t.Errorf("Preview reached %v", seen)
		}
	}
	check(false)
	st.ValuesOverlay = map[string]interface{}{
		"outcomeIntentsPreview":  map[string]interface{}{"enabled": true},
		"intentExecutionPreview": map[string]interface{}{"enabled": true},
	}
	check(true)
	st.ValuesOverlay = map[string]interface{}{
		"outcomeIntentsPreview": map[string]interface{}{"enabled": true},
		"functionalAreas":       actingExtraEnv("true"),
	}
	check(true)
}

// actingExtraEnv sets acting intents the older way, which wins over the named value.
func actingExtraEnv(value string) map[string]interface{} {
	return map[string]interface{}{"device-management": map[string]interface{}{"extraEnv": []interface{}{
		map[string]interface{}{"name": "DC_INTENT_EXECUTION_PREVIEW_ENABLED", "value": value},
	}}}
}

func TestOutcomePreviewRequiresActing(t *testing.T) {
	for name, overlay := range map[string]map[string]interface{}{
		"unset": {},
		"off":   {"intentExecutionPreview": map[string]interface{}{"enabled": false}},
		"extraEnv wins": {
			"intentExecutionPreview": map[string]interface{}{"enabled": true},
			"functionalAreas":        actingExtraEnv("false"),
		},
	} {
		t.Run(name, func(t *testing.T) {
			st := automationChartState(t, "full")
			overlay["outcomeIntentsPreview"] = map[string]interface{}{"enabled": true}
			st.ValuesOverlay = overlay
			_, err := memoizedClientSideRender(t.Context(), shippedChart(t), authoringValues(st))
			if err == nil || !strings.Contains(err.Error(), "requires intentExecutionPreview.enabled") {
				t.Fatalf("missing prerequisite: %v", err)
			}
		})
	}
}

func TestOutcomePreviewValues(t *testing.T) {
	for _, value := range []string{"true", "false", "'yes'"} {
		_, err := LoadValuesOverlay([]string{writeOverlayFile(t, "preview.yaml", "outcomeIntentsPreview:\n  enabled: "+value+"\n")})
		if (err != nil) != (value == "'yes'") {
			t.Errorf("enabled=%s: %v", value, err)
		}
	}
}
