// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"encoding/json"
	"strings"
	"testing"

	"helm.sh/helm/v3/pkg/chart"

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
func TestNoProfileRendersABoundServiceCaller(t *testing.T) {
	st := mintState(t)
	st.ImageRegistry, st.ImageVersion = DefaultImageRegistry, "v0.0.0-test"
	st.Values["ingressHost"] = "localhost"
	st.Values["secretsRootKey"] = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
	for _, p := range everyProfile {
		t.Run(string(p), func(t *testing.T) {
			st.Profile = string(p)
			docs := renderChartDocs(t, shippedChart(t), helmValues(st))
			if len(docs) == 0 {
				t.Fatal("the control failed: the profile rendered nothing")
			}
			if found := boundServiceObjects(docs); len(found) != 0 {
				t.Fatalf("profile %s renders a bound service caller: %v", p, found)
			}
		})
	}
}

// The negative control: a template that mounts the fleet manager's credential, planted in the
// shipped chart, is seen. Without it the test above would pass on a detector that sees nothing.
func TestABoundServiceTemplatePlantedInTheChartIsSeen(t *testing.T) {
	st := mintState(t)
	st.ImageRegistry, st.ImageVersion = DefaultImageRegistry, "v0.0.0-test"
	st.Values["ingressHost"] = "localhost"
	st.Values["secretsRootKey"] = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
	ch := shippedChart(t)
	ch.Templates = append(ch.Templates, &chart.File{Name: "templates/planted.yaml", Data: []byte(`apiVersion: v1
kind: ConfigMap
metadata:
  name: planted
data:
  mount: ` + auth.AreaMintCredentialDir + `/` + auth.FleetManagerCaller + `
`)})
	if found := boundServiceObjects(renderChartDocs(t, ch, helmValues(st))); len(found) != 1 {
		t.Fatalf("the planted template was seen as %v, want exactly the ConfigMap", found)
	}
}
