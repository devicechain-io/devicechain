// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"encoding/json"
	"strings"
	"testing"

	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/chart"
	"sigs.k8s.io/yaml"

	"github.com/devicechain-io/dc-microservice/auth"
)

// boundServiceObjects names every rendered object that carries a bound service caller (the fleet
// manager): its name, or the directory its mint credential is mounted at.
func boundServiceObjects(docs []map[string]interface{}) []string {
	var found []string
	for _, d := range docs {
		b, _ := json.Marshal(d)
		for _, caller := range auth.BoundServiceCallerNames() {
			if containsAny(string(b), caller, auth.AreaMintCredentialFile(auth.AreaMintCredentialDir, caller)) {
				name, _ := d["metadata"].(map[string]interface{})["name"].(string)
				found = append(found, d["kind"].(string)+"/"+name+" ("+caller+")")
			}
		}
	}
	return found
}

// renderChartDocsAndHooks renders ch as a dry-run install and returns every manifest AND every hook
// (a pre-install or pre-upgrade Job or Secret lives in the hooks, not in the release manifest).
func renderChartDocsAndHooks(t *testing.T, ch *chart.Chart, vals map[string]interface{}) []map[string]interface{} {
	t.Helper()
	inst := action.NewInstall(&action.Configuration{})
	inst.ReleaseName, inst.Namespace = "dc-acme", "default"
	inst.DryRun, inst.ClientOnly = true, true
	inst.APIVersions = []string{"monitoring.coreos.com/v1"}
	rel, err := inst.RunWithContext(t.Context(), ch, vals)
	if err != nil {
		t.Fatalf("rendering chart: %v", err)
	}
	var docs []string
	for _, doc := range splitManifests(rel.Manifest) {
		docs = append(docs, doc)
	}
	for _, h := range rel.Hooks {
		docs = append(docs, h.Manifest)
	}
	var out []map[string]interface{}
	for _, doc := range docs {
		m := map[string]interface{}{}
		if err := yaml.Unmarshal([]byte(doc), &m); err != nil || len(m) == 0 {
			continue
		}
		out = append(out, m)
	}
	return out
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if sub != "" && strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// 🔴 THE DATA-PLANE CHART RENDERS NOTHING FOR A BOUND SERVICE CALLER. The fleet manager mints through
// the same endpoint as an area-bound area, but it is not part of an instance: no profile, full
// included, may mount its credential, create its Secret or name it at all. Only the fleet manager's
// own deployment does.
//
// The two callers an area of the instance hosts (hostedCallers) are mounted only with the stamp dcctl
// gives their credential, which these values do not carry; tests of their own render that.
func TestNoProfileRendersABoundServiceCaller(t *testing.T) {
	st := mintState(t)
	st.ImageRegistry, st.ImageVersion = DefaultImageRegistry, "v0.0.0-test"
	st.Values["ingressHost"] = "localhost"
	st.Values["secretsRootKey"] = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
	for _, p := range everyProfile {
		t.Run(string(p), func(t *testing.T) {
			st.Profile = string(p)
			docs := renderChartDocsAndHooks(t, shippedChart(t), helmValues(st))
			if len(docs) == 0 {
				t.Fatal("the control failed: the profile rendered nothing")
			}
			if found := boundServiceObjects(docs); len(found) != 0 {
				t.Fatalf("profile %s renders a bound service caller: %v", p, found)
			}
		})
	}
}

// The negative control: a template that mounts the fleet manager's credential and a hook that
// creates its Secret, planted in the shipped chart, are both seen.
// Without it the test above would pass on a detector that sees nothing.
func TestABoundServiceTemplatePlantedInTheChartIsSeen(t *testing.T) {
	st := mintState(t)
	st.ImageRegistry, st.ImageVersion = DefaultImageRegistry, "v0.0.0-test"
	st.Values["ingressHost"] = "localhost"
	st.Values["secretsRootKey"] = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
	ch := shippedChart(t)
	ch.Templates = append(ch.Templates,
		&chart.File{Name: "templates/planted.yaml", Data: []byte(`apiVersion: v1
kind: ConfigMap
metadata:
  name: planted
data:
  mount: ` + auth.AreaMintCredentialDir + `/` + auth.FleetManagerCaller + `
`)},
		// A hook is rendered apart from the release manifest; the detector must see it too.
		&chart.File{Name: "templates/planted-hook.yaml", Data: []byte(`apiVersion: v1
kind: Secret
metadata:
  name: planted-hook-` + auth.FleetManagerCaller + `
  annotations:
    helm.sh/hook: pre-install,pre-upgrade
stringData:
  credential: x
`)})
	found := boundServiceObjects(renderChartDocsAndHooks(t, ch, helmValues(st)))
	if len(found) != 2 {
		t.Fatalf("the planted templates were seen as %v, want the ConfigMap and the hook Secret", found)
	}
}
