// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"github.com/devicechain-io/dc-microservice/config"
	"slices"
	"strings"
	"testing"

	batchv1 "k8s.io/api/batch/v1"
	"sigs.k8s.io/yaml"
)

// The chart's replacement preflight runs device-management's migration chain on upgrade, before
// any serving pod rolls, so dcctl must find it by the name it reports a failure under, and it must
// read device-management's reduced migrate document, the Secret prepareInstanceConfigSecrets
// writes from the configuration being installed: the database alone, never the instance document
// with its other shared credentials.
func TestTheReplacementPreflightIsTheHookDcctlReports(t *testing.T) {
	rel := renderRelease(t, acmeValues(t, "default"))
	var job *batchv1.Job
	for _, h := range rel.Hooks {
		if !strings.Contains(h.Manifest, "devicechain.io/component: replacement-preflight") || h.Kind != "Job" {
			continue
		}
		if job != nil {
			t.Fatalf("the chart renders more than one replacement preflight hook")
		}
		job = &batchv1.Job{}
		if err := yaml.Unmarshal([]byte(h.Manifest), job); err != nil {
			t.Fatal(err)
		}
		if len(h.Events) != 1 || string(h.Events[0]) != "pre-upgrade" {
			t.Errorf("the preflight runs on %v, want pre-upgrade only: a fresh install has no previous writer", h.Events)
		}
	}
	if job == nil {
		t.Fatal("the chart rendered no replacement preflight")
	}
	if want := replacementPreflightHookJob("acme").name; job.Name != want {
		t.Errorf("the chart names the preflight %q; dcctl reports a failure of %q", job.Name, want)
	}
	pod := job.Spec.Template.Spec
	if len(pod.Containers) != 1 || !strings.Contains(pod.Containers[0].Image, "/device-management:") ||
		!slices.Equal(pod.Containers[0].Args, []string{"replacement-preflight"}) {
		t.Fatalf("the preflight runs %v", pod.Containers)
	}
	want := areaConfigSecretName("acme", "device-management", config.PurposeMigrate)
	if len(pod.Volumes) != 1 || pod.Volumes[0].Secret == nil || pod.Volumes[0].Secret.SecretName != want ||
		len(pod.Volumes[0].Secret.Items) != 0 {
		t.Errorf("the preflight mounts %+v; want the whole of %q", pod.Volumes, want)
	}
}
