// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package assets

import (
	"encoding/base64"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"testing"

	"helm.sh/helm/v3/pkg/chart/loader"
	"helm.sh/helm/v3/pkg/chartutil"
	"helm.sh/helm/v3/pkg/engine"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/yaml"
)

const (
	rootKeyFixture = "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8="
	rootKeySecret  = "dci-devicechain-root-key"
	configSecret   = "dci-devicechain-config"
)

func TestRootKeyMounts(t *testing.T) {
	raw, err := renderRootKeyChart(t, `
profile: full
brokerAdmin: {enabled: true}
ingress:
  enabled: true
  host: localhost
  tls: {enabled: false}
instance:
  areaDatabaseSecrets: {automation: dci-devicechain-rdb-automation}
  config:
    infrastructure:
      nats:
        auth: {areaLogins: true}
      secrets: {rootKey: `+rootKeyFixture+`}
`)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{
		"user-management": true, "notification-management": true, "outbound-connectors": true,
		"ai-inference": true, "update-management": true, "device-management": true, "event-sources": true,
		"event-management": false, "device-state": false, "dashboard-management": false,
		"command-delivery": false, "event-processing": false, "mcp": false, "sparkplug-ingest": false,
		"lwm2m-ingest": false, "automation": false, "frontend": false,
	}
	pods := map[string]corev1.PodSpec{}
	var legacy, runtime, key string
	decoder := yaml.NewYAMLOrJSONDecoder(strings.NewReader(raw), 4096)
	for {
		var obj struct {
			Kind     string
			Metadata struct {
				Name   string
				Labels map[string]string
			}
			Data       map[string]string
			StringData map[string]string
			Spec       struct{ Template corev1.PodTemplateSpec }
		}
		if err := decoder.Decode(&obj); err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		if obj.Kind == "Secret" {
			if obj.Metadata.Name == rootKeySecret {
				key = obj.Data["rootKey"]
			}
			for entry, data := range obj.StringData {
				switch {
				case obj.Metadata.Name == configSecret && entry == "instance":
					legacy = data
				case obj.Metadata.Name == configSecret && entry == "instance-runtime":
					runtime = data
				default:
					if strings.Contains(data, rootKeyFixture) {
						t.Errorf("Secret %s entry %s contains the root key", obj.Metadata.Name, entry)
					}
				}
			}
		}
		if obj.Kind != "Deployment" && obj.Kind != "Job" {
			continue
		}
		pod := obj.Spec.Template.Spec
		workload := obj.Metadata.Name
		wantsKey := false
		if area := obj.Metadata.Labels["devicechain.io/functional-area"]; obj.Kind == "Deployment" && area != "" {
			var known bool
			workload = area
			wantsKey, known = want[area]
			if !known {
				t.Errorf("unexpected area %s in full profile", area)
			}
			if area != "frontend" && !hasRuntimeConfig(pod, area) {
				t.Errorf("%s does not project its key-free runtime configuration", area)
			}
		}
		if obj.Kind == "Job" {
			workload = obj.Metadata.Labels["devicechain.io/component"]
		}
		pods[workload] = pod
		if err := checkRootKeyPod(pod, wantsKey); err != nil {
			t.Errorf("%s %s: %v", obj.Kind, obj.Metadata.Name, err)
		}
	}
	for area := range want {
		if _, ok := pods[area]; !ok {
			t.Errorf("full profile did not render Deployment %s", area)
		}
	}
	for _, job := range []string{"broker-admin", "area-migrate"} {
		if _, ok := pods[job]; !ok {
			t.Fatalf("full profile did not render Job %s", job)
		}
	}
	if key != base64.StdEncoding.EncodeToString([]byte(rootKeyFixture)) || !strings.Contains(legacy, rootKeyFixture) || runtime == "" || strings.Contains(runtime, rootKeyFixture) {
		t.Error("expected the same key in the dedicated Secret and the legacy document only")
	}

	for _, control := range []struct {
		name, workload, message string
		plant                   func(*corev1.PodSpec)
	}{
		{"extraEnv", "device-state", "env PLANTED", func(p *corev1.PodSpec) {
			p.Containers[0].Env = append(p.Containers[0].Env, corev1.EnvVar{
				Name: "PLANTED",
				ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: rootKeySecret},
					Key:                  "rootKey",
				}},
			})
		}},
		{"envFrom", "device-state", "envFrom", func(p *corev1.PodSpec) {
			p.Containers[0].EnvFrom = append(p.Containers[0].EnvFrom, corev1.EnvFromSource{
				SecretRef: &corev1.SecretEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: configSecret}},
			})
		}},
		{"init mount", "user-management", "init container", func(p *corev1.PodSpec) {
			p.InitContainers = append(p.InitContainers, corev1.Container{
				Name:         "planted",
				VolumeMounts: []corev1.VolumeMount{{Name: "root-key", MountPath: "/etc/dci-root-key", ReadOnly: true}},
			})
		}},
		{"Job projection", "broker-admin", "projected volume", func(p *corev1.PodSpec) {
			p.Volumes = append(p.Volumes, corev1.Volume{
				Name: "planted",
				VolumeSource: corev1.VolumeSource{Projected: &corev1.ProjectedVolumeSource{
					Sources: []corev1.VolumeProjection{{Secret: &corev1.SecretProjection{
						LocalObjectReference: corev1.LocalObjectReference{Name: configSecret},
						Items:                []corev1.KeyToPath{{Key: "instance", Path: "planted"}},
					}}},
				}},
			})
		}},
	} {
		t.Run(control.name, func(t *testing.T) {
			pod := pods[control.workload]
			planted := pod.DeepCopy()
			control.plant(planted)
			if err := checkRootKeyPod(*planted, want[control.workload]); err == nil || !strings.Contains(err.Error(), control.message) {
				t.Fatalf("expected refusal for %s, got %v", control.message, err)
			}
		})
	}
}

func hasRuntimeConfig(pod corev1.PodSpec, area string) bool {
	for _, volume := range pod.Volumes {
		if volume.Name != "instance-config" || volume.Secret == nil {
			continue
		}
		if area == "automation" {
			return volume.Secret.SecretName == configSecret+"-automation"
		}
		items := volume.Secret.Items
		return volume.Secret.SecretName == configSecret && len(items) == 1 &&
			items[0].Key == "instance-runtime" && items[0].Path == "instance"
	}
	return false
}

func rootKeyReference(secret, entry string) bool {
	return secret == rootKeySecret || secret == configSecret && (entry == "" || entry == "instance")
}

func rootKeyProjection(secret string, items []corev1.KeyToPath) bool {
	if len(items) == 0 {
		return rootKeyReference(secret, "")
	}
	for _, item := range items {
		if rootKeyReference(secret, item.Key) {
			return true
		}
	}
	return false
}

func checkRootKeyPod(pod corev1.PodSpec, wantsKey bool) error {
	var rootVolume string
	for _, volume := range pod.Volumes {
		if src := volume.Secret; src != nil && rootKeyProjection(src.SecretName, src.Items) {
			if !wantsKey || rootVolume != "" || src.SecretName != rootKeySecret ||
				len(src.Items) != 1 || src.Items[0].Key != "rootKey" || src.Items[0].Path != "rootKey" {
				return fmt.Errorf("volume %s exposes a root-key entry outside its dedicated mount", volume.Name)
			}
			rootVolume = volume.Name
		}
		if src := volume.Projected; src != nil {
			for _, source := range src.Sources {
				if ref := source.Secret; ref != nil && rootKeyProjection(ref.Name, ref.Items) {
					return fmt.Errorf("projected volume %s exposes a root-key entry", volume.Name)
				}
			}
		}
	}
	mounted := false
	for _, container := range pod.Containers {
		if err := checkRootKeyEnv(container); err != nil {
			return err
		}
		for _, mount := range container.VolumeMounts {
			if mount.Name == rootVolume {
				if mounted || mount.MountPath != "/etc/dci-root-key" || !mount.ReadOnly {
					return fmt.Errorf("container %s has an unexpected root-key mount", container.Name)
				}
				mounted = true
			}
		}
	}
	for _, container := range pod.InitContainers {
		if err := checkRootKeyEnv(container); err != nil {
			return err
		}
		for _, mount := range container.VolumeMounts {
			if mount.Name == rootVolume {
				return fmt.Errorf("init container %s mounts the root key", container.Name)
			}
		}
	}
	if (rootVolume != "") != wantsKey || mounted != wantsKey {
		return fmt.Errorf("root-key volume=%t mount=%t, want both %t", rootVolume != "", mounted, wantsKey)
	}
	return nil
}

func checkRootKeyEnv(container corev1.Container) error {
	for _, env := range container.Env {
		if env.ValueFrom != nil {
			if ref := env.ValueFrom.SecretKeyRef; ref != nil && rootKeyReference(ref.Name, ref.Key) {
				return fmt.Errorf("container %s env %s exposes a root-key entry", container.Name, env.Name)
			}
		}
	}
	for _, env := range container.EnvFrom {
		if ref := env.SecretRef; ref != nil && rootKeyReference(ref.Name, "") {
			return fmt.Errorf("container %s envFrom exposes a root-key entry", container.Name)
		}
	}
	return nil
}

func TestExternalConfigRequiresRootKeySecret(t *testing.T) {
	const values = `
instance:
  existingSecret: dci-devicechain-config
  existingSecretChecksum: aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
metrics:
  natsBrokerHost: dc-nats
`
	_, err := renderRootKeyChart(t, values)
	if err == nil || !strings.Contains(err.Error(), "Create Secret dci-devicechain-root-key") {
		t.Fatalf("missing dedicated Secret reference produced the wrong result: %v", err)
	}
	if strings.Contains(err.Error(), "ADR-") {
		t.Fatal("root-key refusal includes an internal decision reference")
	}
	external := strings.Replace(values, "instance:\n", "instance:\n  existingRootKeySecret: dci-devicechain-root-key\n", 1)
	if _, err := renderRootKeyChart(t, external); err != nil {
		t.Fatalf("named external root-key Secret was refused: %v", err)
	}
}

func renderRootKeyChart(t *testing.T, input string) (string, error) {
	t.Helper()
	ch, err := loader.LoadDir("helm/devicechain")
	if err != nil {
		t.Fatal(err)
	}
	vals, err := chartutil.ReadValues([]byte(input))
	if err != nil {
		t.Fatal(err)
	}
	data, err := chartutil.ToRenderValues(ch, vals, chartutil.ReleaseOptions{Name: "test", IsInstall: true}, nil)
	if err != nil {
		return "", err
	}
	files, err := engine.Render(ch, data)
	if err != nil {
		return "", err
	}
	var manifests []string
	for _, name := range slices.Sorted(maps.Keys(files)) {
		if strings.HasSuffix(name, ".yaml") && strings.TrimSpace(files[name]) != "" {
			manifests = append(manifests, files[name])
		}
	}
	return strings.Join(manifests, "\n---\n"), nil
}
