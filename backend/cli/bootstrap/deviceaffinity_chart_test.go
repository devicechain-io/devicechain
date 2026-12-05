// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"testing"

	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chartutil"
	"helm.sh/helm/v3/pkg/engine"
	"helm.sh/helm/v3/pkg/releaseutil"
	corev1 "k8s.io/api/core/v1"
)

func TestDeviceAffinityChartPassesUpgradeContext(t *testing.T) {
	st := automationChartState(t, "default")
	st.ValuesOverlay = deviceAffinityOverlay(map[string]interface{}{
		"projection": map[string]interface{}{"deviceAffinity": "on"},
	})
	ch := shippedChart(t)
	for _, tc := range []struct {
		name    string
		upgrade bool
		want    string
	}{
		{"install", false, "false"},
		{"upgrade", true, "true"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			values, err := chartutil.ToRenderValues(ch, authoringValues(st), chartutil.ReleaseOptions{
				Name: "dc-acme", Namespace: "default", IsInstall: !tc.upgrade, IsUpgrade: tc.upgrade,
			}, chartutil.DefaultCapabilities)
			if err != nil {
				t.Fatal(err)
			}
			manifests, err := engine.Render(ch, values)
			if err != nil {
				t.Fatal(err)
			}
			job := manifests[ch.Name()+"/templates/device-state-affinity-job.yaml"]
			if !strings.Contains(job, "- name: DC_DEVICE_AFFINITY_UPGRADE\n              value: \""+tc.want+"\"") {
				t.Fatalf("bootstrap Job did not receive DC_DEVICE_AFFINITY_UPGRADE=%s", tc.want)
			}
		})
	}
}

func TestDeviceAffinityChartUsesSeparateLogins(t *testing.T) {
	st := automationChartState(t, "default")
	st.Instance = strings.Repeat("a", 44) // Largest ID whose owner role fits in PostgreSQL.
	st.ValuesOverlay = deviceAffinityOverlay(map[string]interface{}{
		"Projection": map[string]interface{}{"DEVICEAFFINITY": "off"},
		"projection": map[string]interface{}{"deviceAffinity": "on"},
	})
	vals := authoringValues(st)
	inst := vals["instance"].(map[string]interface{})
	names := inst["areaDatabaseSecrets"].(map[string]interface{})
	names["device-state"] = "custom-state-runtime"
	names["device-state-owner"] = "custom-state-owner"

	ch := shippedChart(t)
	rel := renderReleaseOf(t, ch, vals)
	jobName := st.Instance + "-device-state-affin"
	job, events := migrateHookJob(t, rel, jobName)
	if job == nil || !slices.Equal(events, []string{"pre-install", "pre-upgrade"}) {
		t.Fatalf("expected %s on pre-install and pre-upgrade, got events %v", jobName, events)
	}
	jobs := releaseHookJobs(st)
	if len(jobs) != 2 || jobs[1].name != job.Name {
		t.Fatalf("dcctl reports %v for the chart's %s Job", jobs, job.Name)
	}
	jobPod := job.Spec.Template.Spec.Containers[0]
	if !slices.Equal(jobPod.Args, []string{"bootstrap"}) || job.Annotations["helm.sh/hook-weight"] != "-2" ||
		job.Annotations["helm.sh/hook-delete-policy"] != "before-hook-creation,hook-succeeded" {
		t.Fatalf("affinity Job args = %v, annotations = %v", jobPod.Args, job.Annotations)
	}
	assertDeviceAffinityEnv(t, jobPod.Env, "custom-state-owner")
	dep := renderedDeploymentOf(t, rel, "device-state")
	if dep == nil {
		t.Fatal("device-state Deployment missing")
	}
	pod := dep.Spec.Template.Spec.Containers[0]
	if len(pod.Args) != 0 || pod.Image != jobPod.Image {
		t.Fatalf("serving pod args = %v, pod image = %s, Job image = %s", pod.Args, pod.Image, jobPod.Image)
	}
	assertDeviceAffinityEnv(t, pod.Env, "custom-state-runtime")
	if strings.Contains(rel.Manifest, "custom-state-owner") {
		t.Fatal("owner Secret appears in the serving manifest")
	}
	for _, area := range []string{"device-state", "device-state-owner"} {
		if job, _ := migrateHookJob(t, rel, areaMigrateJobName(st.Instance, area)); job != nil {
			t.Errorf("unexpected per-area migration Job for %s", area)
		}
	}
	for _, area := range []string{"device-state", "device-state-owner"} {
		t.Run("missing "+area, func(t *testing.T) {
			name := names[area]
			delete(names, area)
			defer func() { names[area] = name }()
			if err := renderReleaseErr(t, ch, vals); err == nil || !strings.Contains(err.Error(), "instance.areaDatabaseSecrets."+area+" names no Secret") {
				t.Fatalf("expected render to refuse missing %s Secret, got %v", area, err)
			}
		})
	}
}

func assertDeviceAffinityEnv(t *testing.T, env []corev1.EnvVar, secret string) {
	t.Helper()
	for name, key := range map[string]string{"DC_RDB_USER": "username", "DC_RDB_PASSWORD": "password"} {
		count := 0
		for _, e := range env {
			if e.Name != name {
				continue
			}
			count++
			if e.Value != "" || e.ValueFrom == nil || e.ValueFrom.SecretKeyRef == nil ||
				e.ValueFrom.SecretKeyRef.Name != secret || e.ValueFrom.SecretKeyRef.Key != key ||
				(e.ValueFrom.SecretKeyRef.Optional != nil && *e.ValueFrom.SecretKeyRef.Optional) {
				t.Errorf("%s = %+v, want required reference to %s/%s", name, e, secret, key)
			}
		}
		if count != 1 {
			t.Errorf("found %d entries for %s, want 1", count, name)
		}
	}
}

// This golden comes from the unmodified origin/main chart at the branch point,
// be116ca312a361f739062e5d9fe857eefa3e1410. Render it with the values below,
// split into resources (including hooks), remove Helm's generated Source
// comments, trim each resource, sort, then hash the NUL-delimited bytes.
const (
	preAffinityDefaultDigest = "846e342251a731f46047753e67388e02c0f22680a88e37995202fb6dbe424b32"
	preAffinityOffDigest     = "699d8a09d3adebb2a936c8edac1f55fa94c9d81edbeaafe8a4114b978c6eea02"
)

func TestDeviceAffinityOffPreservesChartBytes(t *testing.T) {
	ch := shippedChart(t)
	for _, tc := range []struct{ mode, digest string }{
		{"default", preAffinityDefaultDigest},
		{"off", preAffinityOffDigest},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			if got := affinityParityRenderDigest(t, ch, tc.mode); got != tc.digest {
				t.Errorf("render hash = %s, origin/main chart hash = %s", got, tc.digest)
			}
		})
	}
}

func TestDeviceAffinityDefaultParityCatchesUnconditionalPurgeFlag(t *testing.T) {
	ch := mutatedChart(t, shippedChart(t), func(src string) string {
		return strings.Replace(src, `if and (eq $area "user-management") (include "devicechain.deviceAffinityOn" $root)`,
			`if eq $area "user-management"`, 1)
	})
	if affinityParityRenderDigest(t, ch, "default") == preAffinityDefaultDigest {
		t.Fatal("default-render parity accepted the affinity purge flag on every user-management pod")
	}
}

func affinityParityRenderDigest(t *testing.T, ch *chart.Chart, mode string) string {
	t.Helper()
	values := map[string]interface{}{
		"instance": map[string]interface{}{
			"id": "parity",
			"config": map[string]interface{}{
				"infrastructure": map[string]interface{}{
					"secrets": map[string]interface{}{
						"rootKey": "YWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWE=",
					},
				},
			},
		},
	}
	if mode == "off" {
		values["functionalAreas"] = deviceAffinityOverlay(map[string]interface{}{
			"projection": map[string]interface{}{"deviceAffinity": "off"},
		})["functionalAreas"]
	}
	caps := chartutil.DefaultCapabilities.Copy()
	caps.APIVersions = append(slices.Clone(caps.APIVersions), "monitoring.coreos.com/v1")
	renderValues, err := chartutil.ToRenderValues(ch, values, chartutil.ReleaseOptions{
		Name: "dc-affinity-parity", Namespace: "default", IsInstall: true, Revision: 1,
	}, caps)
	if err != nil {
		t.Fatal(err)
	}
	manifests, err := engine.Render(ch, renderValues)
	if err != nil {
		t.Fatal(err)
	}
	var resources []string
	for name, manifest := range manifests {
		if strings.HasSuffix(name, "/NOTES.txt") {
			continue
		}
		for _, resource := range releaseutil.SplitManifests(manifest) {
			resources = append(resources, strings.TrimSpace(resource))
		}
	}
	slices.Sort(resources)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(resources, "\x00"))))
}
