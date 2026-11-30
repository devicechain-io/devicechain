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
