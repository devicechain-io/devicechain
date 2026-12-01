// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package functionalarea

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chart/loader"
	"helm.sh/helm/v3/pkg/releaseutil"
	appsv1 "k8s.io/api/apps/v1"
	"sigs.k8s.io/yaml"
)

var updateServingTemplate = flag.Bool("update-serving-template", false,
	"rewrite the chart's generated single-serving area table from the catalog")

// The chart is read from outside this module (repoRoot), which Go's test cache does not
// track: run with -count=1 (CI does) or an edit to the chart can be answered by a cached PASS.

// Every area states its serving topology, and states it consistently: a reason exactly
// where one is required. This is the "no default" rule — an area added without a
// classification fails here, rather than inheriting one.
func TestEveryAreaClassifiesItsServing(t *testing.T) {
	for _, area := range sortedCatalogAreas() {
		m := catalog[area]
		switch m.Serving {
		case ServingScaleOut:
			if m.ServingReason != "" {
				t.Errorf("%s is ServingScaleOut but carries a ServingReason", area)
			}
		case ServingSingle:
			// The reason is printed to the operator who set THIS area's replicas, so it
			// names the area it is about, and it is served prose: no internal references.
			if !strings.HasPrefix(m.ServingReason, string(area)+" ") {
				t.Errorf("%s's ServingReason must open by naming the area, got %q", area, m.ServingReason)
			}
			if strings.Contains(m.ServingReason, "ADR") {
				t.Errorf("%s's ServingReason cites an ADR; helm prints it to operators who cannot follow one", area)
			}
		default:
			t.Errorf("%s does not classify its serving topology (Serving %d)", area, m.Serving)
		}
	}
	if _, err := SingleServingAreas(); err != nil {
		t.Fatal(err)
	}
}

// The established restrictions, exactly: the two stateful ingest adapters and mcp. A
// change to this set is a product decision about what an operator may scale, so it is
// made here deliberately rather than falling out of a catalog edit. event-processing is
// pinned the other way: it holds a lease, and it warm-standbys correctly.
func TestTheSingleServingAreasAreTheEstablishedThree(t *testing.T) {
	single, err := SingleServingAreas()
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(single))
	for area := range single {
		got = append(got, string(area))
	}
	sort.Strings(got)
	if want := []string{"lwm2m-ingest", "mcp", "sparkplug-ingest"}; strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("single-serving areas are %v, want %v", got, want)
	}
	if catalog[EventProcessing].Serving != ServingScaleOut {
		t.Error("event-processing must stay ServingScaleOut: its partition lease makes its extra replicas correct warm standbys")
	}
}

// 🔴 The classification fails closed. Each of these is a manifest a later edit could
// leave behind, and each must stop the generator rather than produce a table.
func TestSingleServingAreasRefusesAHalfClassifiedCatalog(t *testing.T) {
	cases := map[string]Manifest{
		"unclassified":         {Area: AiInference},
		"single without cause": {Area: AiInference, Serving: ServingSingle},
		"scale-out with cause": {Area: AiInference, Serving: ServingScaleOut, ServingReason: "ai-inference is special."},
		"unknown value":        {Area: AiInference, Serving: Serving(99)},
	}
	for name, m := range cases {
		t.Run(name, func(t *testing.T) {
			saved := catalog[AiInference]
			catalog[AiInference] = m
			defer func() { catalog[AiInference] = saved }()
			if _, err := SingleServingAreas(); err == nil || !strings.Contains(err.Error(), string(AiInference)) {
				t.Fatalf("SingleServingAreas() = %v, want an error naming %s", err, AiInference)
			}
			if _, err := ServingTemplate(); err == nil {
				t.Fatal("ServingTemplate() generated a table from a half-classified catalog")
			}
		})
	}
}

// The chart's table is the catalog's, byte for byte. Edit the catalog and regenerate with
// -update-serving-template; never edit the generated file.
func TestSingleServingTemplateIsGenerated(t *testing.T) {
	want, err := ServingTemplate()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(repoRoot, filepath.FromSlash(SingleServingTemplatePath))
	if *updateServingTemplate {
		if err := os.WriteFile(path, want, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading the generated chart table: %v", err)
	}
	if string(got) != string(want) {
		t.Errorf("%s has drifted from the functional-area catalog. Regenerate it:\n"+
			"  cd backend/k8s && go test ./functionalarea -run TestSingleServingTemplateIsGenerated -update-serving-template\n"+
			"--- generated ---\n%s\n--- committed ---\n%s", SingleServingTemplatePath, want, got)
	}
}

// 🔴 What the operator meets is the RENDER, so this renders the real chart for every area
// at one, two and three replicas and judges each by what came back: a single-serving area
// above 1 is refused with ITS reason and nobody else's, and every other combination renders
// a Deployment carrying the replicas asked for. The expectation is the catalog's, so an
// area whose guard went missing from the chart (or which the chart restricts and the
// catalog does not) fails by name.
//
// strategy is set to RollingUpdate in every case so the separate Recreate guard (a
// rollout question, not a serving one) cannot answer for this one.
func TestTheChartRefusesReplicasExactlyForSingleServingAreas(t *testing.T) {
	single, err := SingleServingAreas()
	if err != nil {
		t.Fatal(err)
	}
	ch := loadChart(t)
	for _, area := range sortedCatalogAreas() {
		for _, replicas := range []int{1, 2, 3} {
			t.Run(fmt.Sprintf("%s/replicas=%d", area, replicas), func(t *testing.T) {
				vals := fullProfileValues(map[string]interface{}{
					string(area): map[string]interface{}{"replicas": replicas, "strategy": "RollingUpdate"},
				})
				manifest, err := renderChart(t, ch, vals)
				reason, isSingle := single[area]
				if isSingle && replicas > 1 {
					if err == nil {
						t.Fatalf("%s rendered with replicas %d; it can only run one serving pod", area, replicas)
					}
					msg := err.Error()
					head := fmt.Sprintf("functionalAreas.%s: this area can only run ONE serving pod, so replicas must be 1 (got %d)", area, replicas)
					if !strings.Contains(msg, head) {
						t.Fatalf("%s was refused, but not by the single-serving guard:\n%s", area, msg)
					}
					if !strings.Contains(msg, reason) {
						t.Errorf("%s's refusal does not carry its own reason %q:\n%s", area, reason, msg)
					}
					for other, otherReason := range single {
						if other != area && strings.Contains(msg, otherReason) {
							t.Errorf("%s's refusal carries %s's reason:\n%s", area, other, msg)
						}
					}
					return
				}
				if err != nil {
					t.Fatalf("%s with replicas %d was refused:\n%v", area, replicas, err)
				}
				if got := deploymentReplicas(t, manifest, string(area)); got != int32(replicas) {
					t.Errorf("%s rendered with %d replicas, want %d", area, got, replicas)
				}
			})
		}
	}
}

// The global replicas is the chart's documented zero-downtime recipe, so raising it must
// not abort the release on the areas that cannot take it: each single-serving area pins
// its own replicas to 1 in values.yaml, and this holds the catalog's set to those pins.
func TestGlobalReplicasLeavesSingleServingAreasAtOne(t *testing.T) {
	single, err := SingleServingAreas()
	if err != nil {
		t.Fatal(err)
	}
	vals := fullProfileValues(nil)
	vals["replicas"] = 2
	manifest, err := renderChart(t, loadChart(t), vals)
	if err != nil {
		t.Fatalf("the full profile with replicas: 2 was refused:\n%v", err)
	}
	for area := range single {
		if got := deploymentReplicas(t, manifest, string(area)); got != 1 {
			t.Errorf("%s rendered with %d replicas under the global replicas: 2; values.yaml must pin it to 1", area, got)
		}
	}
}

func loadChart(t *testing.T) *chart.Chart {
	t.Helper()
	ch, err := loader.Load(filepath.Join(repoRoot, "deploy", "helm", "devicechain"))
	if err != nil {
		t.Fatalf("loading the chart: %v", err)
	}
	return ch
}

// fullProfileValues are the values for a full-profile render with a throwaway root key
// (the chart requires one in every profile), an ingress host (mcp derives its resource URL
// from it) and the given per-area overrides.
func fullProfileValues(areas map[string]interface{}) map[string]interface{} {
	if areas == nil {
		areas = map[string]interface{}{}
	}
	return map[string]interface{}{
		"profile":         string(ProfileFull),
		"functionalAreas": areas,
		"ingress":         map[string]interface{}{"enabled": true, "host": "iot.example.com"},
		"instance": map[string]interface{}{
			// automation signs in to the relational store as a login of its own, which
			// dcctl creates and names here.
			"areaDatabaseSecrets": map[string]interface{}{"automation": "dc-automation-db"},
			"config": map[string]interface{}{
				"infrastructure": map[string]interface{}{
					// An area-bound area (automation) refuses an instance whose broker takes
					// unauthenticated connections.
					"nats": map[string]interface{}{"auth": map[string]interface{}{"user": "dc", "password": "throwaway"}},
					"secrets": map[string]interface{}{
						"rootKey": "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=",
					},
				},
			},
		},
	}
}

func renderChart(t *testing.T, ch *chart.Chart, vals map[string]interface{}) (string, error) {
	t.Helper()
	inst := action.NewInstall(&action.Configuration{})
	inst.ReleaseName = "dc-serving"
	inst.Namespace = "default"
	inst.DryRun = true
	inst.ClientOnly = true
	rel, err := inst.RunWithContext(t.Context(), ch, vals)
	if err != nil {
		return "", err
	}
	return rel.Manifest, nil
}

func deploymentReplicas(t *testing.T, manifest, name string) int32 {
	t.Helper()
	for _, doc := range releaseutil.SplitManifests(manifest) {
		d := &appsv1.Deployment{}
		if err := yaml.Unmarshal([]byte(doc), d); err != nil || d.Kind != "Deployment" || d.Name != name {
			continue
		}
		if d.Spec.Replicas == nil {
			t.Fatalf("Deployment %s has no replicas", name)
		}
		return *d.Spec.Replicas
	}
	t.Fatalf("the render has no Deployment %s", name)
	return 0
}
