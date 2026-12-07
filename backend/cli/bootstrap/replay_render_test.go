// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"fmt"
	"sort"
	"strings"
	"testing"

	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chartutil"
	"helm.sh/helm/v3/pkg/engine"
	"helm.sh/helm/v3/pkg/releaseutil"
	appsv1 "k8s.io/api/apps/v1"
	"sigs.k8s.io/yaml"
)

// Failed-event replay is locked off in this release: the chart refuses any request for it
// (devicechain.lockFailedEventReplay). These tests pin what the chart renders for the two
// replay writer areas while the lock is in place AND what it will render once a later
// release lifts it, so the activation slice inherits a chart whose replay output is already
// deterministic. "Lifted" below is the shipped chart with exactly that one refusal removed,
// nothing else.

const replayLockFail = `{{- fail "Failed-event replay is not available in this release; it is planned for a later release." -}}`

// replayChart is the shipped chart, or the shipped chart with the release lock lifted.
func replayChart(t *testing.T, lifted bool) *chart.Chart {
	t.Helper()
	ch := chartForTest(t)
	if lifted {
		tamperChart(t, ch, "templates/_helpers.tpl", replayLockFail, "")
	}
	return ch
}

// tamperChart replaces old with new in one template, and fails unless old occurs exactly
// once: a tamper that silently matched nothing would make its negative control vacuous.
func tamperChart(t *testing.T, ch *chart.Chart, file, old, new string) {
	t.Helper()
	for _, f := range ch.Templates {
		if f.Name != file {
			continue
		}
		if n := strings.Count(string(f.Data), old); n != 1 {
			t.Fatalf("tamper of %s: %q occurs %d times, want exactly 1", file, old, n)
		}
		f.Data = []byte(strings.Replace(string(f.Data), old, new, 1))
		return
	}
	t.Fatalf("tamper: chart has no %s", file)
}

// replayValues is an instance on the inline-config or the existing-Secret path, with the
// writer areas' strategy as given ("" leaves the chart's default) and replay intent on or off.
func replayValues(external, intent bool, strategies map[string]string) map[string]interface{} {
	var vals map[string]interface{}
	if external {
		vals = externalValues(digest("replay"))
	} else {
		vals = withBrokerAuth(inlineValues())
	}
	if intent {
		vals["failedEventReplayEnabled"] = true
	}
	areas := map[string]interface{}{}
	for area, strategy := range strategies {
		cfg := map[string]interface{}{"replicas": 1}
		if strategy != "" {
			cfg["strategy"] = strategy
		}
		areas[area] = cfg
	}
	if len(areas) > 0 {
		vals["functionalAreas"] = areas
	}
	return vals
}

type renderContext struct {
	name    string
	release chartutil.ReleaseOptions
	caps    *chartutil.Capabilities
}

// Two render contexts that differ in everything a template could branch on without reading
// the cluster: install vs upgrade, the revision, the API server's version and its API groups.
func replayRenderContexts() []renderContext {
	upgradeCaps := chartutil.DefaultCapabilities.Copy()
	upgradeCaps.KubeVersion = chartutil.KubeVersion{Version: "v1.99.0", Major: "1", Minor: "99"}
	upgradeCaps.APIVersions = append(chartutil.VersionSet{"monitoring.coreos.com/v1", "example.com/v1"}, upgradeCaps.APIVersions...)
	return []renderContext{
		{"install", chartutil.ReleaseOptions{Name: "dc-acme", Namespace: "default", IsInstall: true, Revision: 1}, chartutil.DefaultCapabilities},
		{"upgrade", chartutil.ReleaseOptions{Name: "dc-acme", Namespace: "default", IsUpgrade: true, Revision: 7}, upgradeCaps},
	}
}

// renderInContext renders the chart under one release context and returns every manifest
// document keyed "Kind/name", raw as rendered.
func renderInContext(ch *chart.Chart, vals map[string]interface{}, rc renderContext) (map[string]string, error) {
	values, err := chartutil.ToRenderValues(ch, vals, rc.release, rc.caps)
	if err != nil {
		return nil, err
	}
	files, err := engine.Render(ch, values)
	if err != nil {
		return nil, err
	}
	docs := map[string]string{}
	for name, body := range files {
		if !strings.HasSuffix(name, ".yaml") {
			continue
		}
		for _, doc := range releaseutil.SplitManifests(body) {
			var head struct {
				Kind     string `json:"kind"`
				Metadata struct {
					Name string `json:"name"`
				} `json:"metadata"`
			}
			if err := yaml.Unmarshal([]byte(doc), &head); err != nil || head.Kind == "" {
				continue
			}
			docs[head.Kind+"/"+head.Metadata.Name] = doc
		}
	}
	return docs, nil
}

// replayObjects are the rendered objects whose replay-related content must not depend on
// the render context: both writer Deployments and the instance config Secret.
func replayObjects(instance string) []string {
	return []string{"Deployment/event-management", "Deployment/device-management", "Secret/dci-" + instance + "-config"}
}

// checkReplayContextInvariant renders under every context and refuses any difference in
// the replay objects. A Secret is compared only when the chart renders it (inline config).
func checkReplayContextInvariant(ch *chart.Chart, vals map[string]interface{}) error {
	var first map[string]string
	var firstName string
	for _, rc := range replayRenderContexts() {
		docs, err := renderInContext(ch, vals, rc)
		if err != nil {
			return fmt.Errorf("render (%s): %w", rc.name, err)
		}
		if first == nil {
			first, firstName = docs, rc.name
			continue
		}
		for _, key := range replayObjects("dctest") {
			if first[key] != docs[key] {
				return fmt.Errorf("%s renders differently under %s and %s", key, firstName, rc.name)
			}
		}
	}
	for _, key := range replayObjects("dctest")[:2] {
		if first[key] == "" {
			return fmt.Errorf("%s is not rendered at all", key)
		}
	}
	return nil
}

func deploymentStrategy(doc string) (string, error) {
	var d struct {
		Spec struct {
			Strategy struct {
				Type string `json:"type"`
			} `json:"strategy"`
		} `json:"spec"`
	}
	if err := yaml.Unmarshal([]byte(doc), &d); err != nil {
		return "", err
	}
	return d.Spec.Strategy.Type, nil
}

// The writer areas render the strategy the operator (or dcctl) supplied, whatever the
// replay intent. The decision to recreate the event writers belongs to dcctl, which can see
// whether the identity watermark is already sealed; the chart cannot, and a chart that
// derived Recreate from the intent would recreate both areas on every rollout forever.
func TestReplayWritersRenderTheSuppliedStrategy(t *testing.T) {
	t.Parallel()
	for _, external := range []bool{false, true} {
		for _, intent := range []bool{false, true} {
			for _, area := range replayWriterAreas {
				for _, strategy := range []string{"RollingUpdate", "Recreate"} {
					name := fmt.Sprintf("external=%v/intent=%v/%s/%s", external, intent, area, strategy)
					t.Run(name, func(t *testing.T) {
						t.Parallel()
						got, err := renderedStrategy(replayChart(t, intent), replayValues(external, intent, map[string]string{area: strategy}), area)
						if err != nil {
							t.Fatal(err)
						}
						if got != strategy {
							t.Fatalf("Deployment %s: supplied strategy %s, rendered %s", area, strategy, got)
						}
					})
				}
			}
		}
	}
}

func renderedStrategy(ch *chart.Chart, vals map[string]interface{}, area string) (string, error) {
	docs, err := renderInContext(ch, vals, replayRenderContexts()[0])
	if err != nil {
		return "", err
	}
	doc, ok := docs["Deployment/"+area]
	if !ok {
		return "", fmt.Errorf("no Deployment %s rendered", area)
	}
	return deploymentStrategy(doc)
}

func TestReplayIntentAllowsAnExplicitMultiReplicaRecreate(t *testing.T) {
	t.Parallel()
	const area = "event-management"
	values := func(intent bool) map[string]interface{} {
		vals := replayValues(false, intent, nil)
		vals["functionalAreas"] = map[string]interface{}{
			area: map[string]interface{}{"replicas": 2, "strategy": "Recreate"},
		}
		return vals
	}
	rc := replayRenderContexts()[0]
	docs, err := renderInContext(replayChart(t, true), values(true), rc)
	if err != nil {
		t.Fatalf("render with replay intent and two Recreate replicas: %v", err)
	}
	var deployment appsv1.Deployment
	if err := yaml.Unmarshal([]byte(docs["Deployment/"+area]), &deployment); err != nil {
		t.Fatal(err)
	}
	if deployment.Spec.Replicas == nil || *deployment.Spec.Replicas != 2 || deployment.Spec.Strategy.Type != appsv1.RecreateDeploymentStrategyType {
		t.Fatalf("want the requested two Recreate replicas, rendered:\n%s", docs["Deployment/"+area])
	}

	_, err = renderInContext(replayChart(t, true), values(false), rc)
	if err == nil || !strings.Contains(err.Error(), "functionalAreas."+area+": strategy Recreate stops every pod") ||
		!strings.Contains(err.Error(), "got replicas:2") {
		t.Fatalf("render without replay intent = %v, want the Recreate replica guard", err)
	}
}

func TestReplayWriterRolloutMarkerMatchesDeploymentStrategy(t *testing.T) {
	t.Parallel()
	const area = "event-management"
	for _, strategy := range []appsv1.DeploymentStrategyType{appsv1.RollingUpdateDeploymentStrategyType, appsv1.RecreateDeploymentStrategyType} {
		t.Run(string(strategy), func(t *testing.T) {
			ch := replayChart(t, true)
			vals := replayValues(false, true, map[string]string{area: string(strategy)})
			docs, err := renderInContext(ch, vals, replayRenderContexts()[0])
			if err != nil {
				t.Fatal(err)
			}
			var deployment appsv1.Deployment
			if err := yaml.Unmarshal([]byte(docs["Deployment/"+area]), &deployment); err != nil {
				t.Fatal(err)
			}
			if got := deployment.Spec.Strategy.Type; got != strategy {
				t.Fatalf("Deployment strategy = %q, want %q", got, strategy)
			}
			var markers []string
			for _, container := range deployment.Spec.Template.Spec.Containers {
				if container.Name != area {
					continue
				}
				for _, env := range container.Env {
					if env.Name == "DC_REPLAY_WRITER_ROLLOUT" {
						markers = append(markers, env.Value)
					}
				}
			}
			if len(markers) != 1 || markers[0] != string(deployment.Spec.Strategy.Type) {
				t.Fatalf("DC_REPLAY_WRITER_ROLLOUT = %q, want one value matching Deployment strategy %q", markers, deployment.Spec.Strategy.Type)
			}
		})
	}
}

// While the lock is in place, any request for replay refuses the render, on both paths.
func TestReplayIntentIsRefusedWhileLocked(t *testing.T) {
	t.Parallel()
	for _, external := range []bool{false, true} {
		_, err := renderInContext(replayChart(t, false), replayValues(external, true, nil), replayRenderContexts()[0])
		if err == nil || !strings.Contains(err.Error(), "Failed-event replay is not available in this release") {
			t.Fatalf("external=%v: replay intent rendered while locked: %v", external, err)
		}
	}
}

// event-sources stays on RollingUpdate whatever the replay intent: Recreate drops telemetry.
func TestReplayIntentDoesNotLetEventSourcesRecreate(t *testing.T) {
	t.Parallel()
	for _, intent := range []bool{false, true} {
		_, err := renderInContext(replayChart(t, true), replayValues(false, intent, map[string]string{"event-sources": "Recreate"}), replayRenderContexts()[0])
		if err == nil || !strings.Contains(err.Error(), "functionalAreas.event-sources: strategy Recreate") {
			t.Fatalf("intent=%v: event-sources rendered with Recreate: %v", intent, err)
		}
	}
}

// The writer Deployments and the instance config Secret render identically under install
// and upgrade, whatever revision and whatever the API server advertises. dcctl and GitOps
// render the same chart offline; anything that branched on the context would make one of
// them disagree with what is applied. (A `lookup` returns nothing in both contexts here, so
// it cannot be seen this way; hack/check-egress-ranges.sh refuses it in any template.)
func TestReplayOutputIsInvariantAcrossRenderContexts(t *testing.T) {
	t.Parallel()
	for _, external := range []bool{false, true} {
		for _, intent := range []bool{false, true} {
			t.Run(fmt.Sprintf("external=%v/intent=%v", external, intent), func(t *testing.T) {
				t.Parallel()
				vals := replayValues(external, intent, map[string]string{"event-management": "Recreate", "device-management": "RollingUpdate"})
				if err := checkReplayContextInvariant(replayChart(t, intent), vals); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

// Negative controls for the invariance check: each plants a context branch in the replay
// path of the Deployment template, where the offline render still looks correct, and the
// check must refuse it.
func TestReplayContextInvarianceCatchesPlantedBranches(t *testing.T) {
	t.Parallel()
	anchor := `{{- $replayArea := and $root.Values.failedEventReplayEnabled (has $area (list "event-management" "device-management")) }}`
	for name, plant := range map[string]string{
		"IsUpgrade":   `{{- if $root.Release.IsUpgrade }}{{- $replayArea = false }}{{- end }}`,
		"IsInstall":   `{{- if $root.Release.IsInstall }}{{- $replayArea = false }}{{- end }}`,
		"Revision":    `{{- if gt (int $root.Release.Revision) 1 }}{{- $replayArea = false }}{{- end }}`,
		"KubeVersion": `{{- if semverCompare ">=1.50" $root.Capabilities.KubeVersion.Version }}{{- $replayArea = false }}{{- end }}`,
		"APIVersions": `{{- if $root.Capabilities.APIVersions.Has "example.com/v1" }}{{- $replayArea = false }}{{- end }}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ch := replayChart(t, true)
			tamperChart(t, ch, "templates/deployment.yaml", anchor, anchor+"\n  "+plant)
			err := checkReplayContextInvariant(ch, replayValues(false, true, map[string]string{"event-management": "Recreate"}))
			if err == nil || !strings.Contains(err.Error(), "Deployment/") {
				t.Fatalf("planted %s branch was not detected: %v", name, err)
			}
		})
	}
}

// The mounts the two writer areas read their instance config through. device-management uses
// the root key and keeps the full `instance` document (a restarting v1.11-era pod still reads
// its key there); event-management reads `instance-runtime`.
var replayWriterConfigKey = map[string]string{
	"device-management": "instance",
	"event-management":  "instance-runtime",
}

// checkReplayProjection requires both writer Deployments, each mounting the instance config
// Secret through the expected entry, and, where the chart writes that Secret, both entries
// present, non-empty and free of any replay key in any spelling.
func checkReplayProjection(docs map[string]string, instance string, external bool) error {
	secretName := "dci-" + instance + "-config"
	areas := make([]string, 0, len(replayWriterConfigKey))
	for area := range replayWriterConfigKey {
		areas = append(areas, area)
	}
	sort.Strings(areas)
	for _, area := range areas {
		doc, ok := docs["Deployment/"+area]
		if !ok {
			return fmt.Errorf("Deployment %s is missing", area)
		}
		var d struct {
			Spec struct {
				Template struct {
					Spec struct {
						Volumes []struct {
							Name   string `json:"name"`
							Secret *struct {
								SecretName string `json:"secretName"`
								Items      []struct {
									Key  string `json:"key"`
									Path string `json:"path"`
								} `json:"items"`
							} `json:"secret"`
						} `json:"volumes"`
					} `json:"spec"`
				} `json:"template"`
			} `json:"spec"`
		}
		if err := yaml.Unmarshal([]byte(doc), &d); err != nil {
			return fmt.Errorf("Deployment %s: %w", area, err)
		}
		found := false
		for _, v := range d.Spec.Template.Spec.Volumes {
			if v.Name != "instance-config" {
				continue
			}
			found = true
			if v.Secret == nil || v.Secret.SecretName != secretName {
				return fmt.Errorf("Deployment %s: volume instance-config does not mount Secret %s", area, secretName)
			}
			want := replayWriterConfigKey[area]
			if len(v.Secret.Items) != 1 || v.Secret.Items[0].Key != want || v.Secret.Items[0].Path != "instance" {
				return fmt.Errorf("Deployment %s: volume instance-config projects %+v, want entry %s at path instance", area, v.Secret.Items, want)
			}
		}
		if !found {
			return fmt.Errorf("Deployment %s has no instance-config volume", area)
		}
	}
	secret, ok := docs["Secret/"+secretName]
	if external {
		if ok {
			return fmt.Errorf("Secret %s is rendered although instance.existingSecret supplies it", secretName)
		}
		return nil
	}
	if !ok {
		return fmt.Errorf("Secret %s is missing", secretName)
	}
	var s struct {
		StringData map[string]string `json:"stringData"`
	}
	if err := yaml.Unmarshal([]byte(secret), &s); err != nil {
		return fmt.Errorf("Secret %s: %w", secretName, err)
	}
	for _, key := range []string{"instance", "instance-runtime"} {
		body := s.StringData[key]
		if strings.TrimSpace(body) == "" {
			return fmt.Errorf("Secret %s entry %s is missing or empty", secretName, key)
		}
		if strings.Contains(strings.ToLower(body), "failedeventreplay") {
			return fmt.Errorf("Secret %s entry %s carries a failedEventReplay key", secretName, key)
		}
	}
	return nil
}

// An explicit `false` in any spelling is the input most likely to reach a document: the
// chart must still strip it from both entries.
func replayFalseValues(external bool) map[string]interface{} {
	vals := replayValues(external, false, nil)
	if !external {
		cfg := vals["instance"].(map[string]interface{})["config"].(map[string]interface{})
		cfg["INFRASTRUCTURE"] = map[string]interface{}{"Messaging": map[string]interface{}{"FailedEventREPLAY": false}}
		cfg["infrastructure"].(map[string]interface{})["messaging"] = map[string]interface{}{"failedEventReplay": false}
	}
	return vals
}

func TestReplayWritersMountTheExpectedConfigEntries(t *testing.T) {
	t.Parallel()
	for _, external := range []bool{false, true} {
		for _, lifted := range []bool{false, true} {
			t.Run(fmt.Sprintf("external=%v/lifted=%v", external, lifted), func(t *testing.T) {
				t.Parallel()
				docs, err := renderInContext(replayChart(t, lifted), replayFalseValues(external), replayRenderContexts()[0])
				if err != nil {
					t.Fatal(err)
				}
				if err := checkReplayProjection(docs, "dctest", external); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

// Negative controls for the projection check: every planted defect must be refused, and the
// refusal must name the object that is wrong.
func TestReplayProjectionCatchesPlantedDefects(t *testing.T) {
	t.Parallel()
	type plant struct {
		file, old, new string
		drop           string // a rendered object to delete instead of tampering
		external       bool
		want           string
	}
	itemKey := `- key: {{ if $mountRootKey }}instance{{ else }}instance-runtime{{ end }}`
	for name, p := range map[string]plant{
		"no event-management":     {drop: "Deployment/event-management", want: "Deployment event-management is missing"},
		"no device-management":    {drop: "Deployment/device-management", want: "Deployment device-management is missing"},
		"no secret":               {drop: "Secret/dci-dctest-config", want: "Secret dci-dctest-config is missing"},
		"no instance entry":       {file: "templates/instance-config.yaml", old: `  instance: {{ include "devicechain.instanceConfig" . | quote }}`, new: "", want: "entry instance is missing"},
		"no runtime entry":        {file: "templates/instance-config.yaml", old: `  instance-runtime: {{ include "devicechain.runtimeInstanceConfig" . | quote }}`, new: "", want: "entry instance-runtime is missing"},
		"swapped projections":     {file: "templates/deployment.yaml", old: itemKey, new: `- key: {{ if $mountRootKey }}instance-runtime{{ else }}instance{{ end }}`, want: "Deployment device-management: volume instance-config projects"},
		"external swapped":        {file: "templates/deployment.yaml", old: itemKey, new: `- key: {{ if $mountRootKey }}instance-runtime{{ else }}instance{{ end }}`, external: true, want: "Deployment device-management: volume instance-config projects"},
		"replay key not stripped": {file: "templates/_helpers.tpl", old: `{{- if $.strip -}}{{- $_ := unset $messaging $key -}}{{- end -}}`, new: "", want: "carries a failedEventReplay key"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ch := replayChart(t, false)
			if p.file != "" {
				tamperChart(t, ch, p.file, p.old, p.new)
			}
			docs, err := renderInContext(ch, replayFalseValues(p.external), replayRenderContexts()[0])
			if err != nil {
				t.Fatal(err)
			}
			if p.drop != "" {
				if _, ok := docs[p.drop]; !ok {
					t.Fatalf("control is vacuous: %s was not rendered", p.drop)
				}
				delete(docs, p.drop)
			}
			err = checkReplayProjection(docs, "dctest", p.external)
			if err == nil || !strings.Contains(err.Error(), p.want) {
				t.Fatalf("planted %q: got %v, want an error containing %q", name, err, p.want)
			}
		})
	}
}
