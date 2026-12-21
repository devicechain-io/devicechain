// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package assets

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"path"
	"reflect"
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

const rootKeyMountValues = `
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
      secrets: {rootKey: ` + rootKeyFixture + `}
`

// Like oldpods, use the new pod's volume and mount with a reader that only
// knows /etc/dci-config/instance. The rig runs the actual baseline binaries.
func TestOldPodsReadProjectedInstanceConfig(t *testing.T) {
	objects := rootKeyChartObjects(t)
	secrets := map[string]map[string]string{}
	pods := map[string]corev1.PodSpec{}
	for _, obj := range objects {
		switch obj.Kind {
		case "Secret":
			secrets[obj.Metadata.Name] = obj.StringData
		case "Deployment":
			pods[obj.Metadata.Labels["devicechain.io/functional-area"]] = obj.Spec.Template.Spec
		}
	}
	var legacyWithoutKey map[string]any
	if err := json.Unmarshal([]byte(secrets[configSecret]["instance"]), &legacyWithoutKey); err != nil {
		t.Fatal("cannot decode the chart's full instance document")
	}
	infra, _ := legacyWithoutKey["infrastructure"].(map[string]any)
	secretConfig, _ := infra["secrets"].(map[string]any)
	delete(secretConfig, "rootKey")

	for area, wantsKey := range rootKeyAreaExpectations {
		if area == "frontend" {
			continue
		}
		t.Run(area, func(t *testing.T) {
			doc := oldPodInstanceFile(t, pods[area], secrets)
			var cfg struct {
				Infrastructure struct {
					Secrets struct {
						RootKey json.RawMessage
					}
				}
			}
			if err := json.Unmarshal([]byte(doc), &cfg); err != nil {
				t.Fatal("cannot decode the document projected to /etc/dci-config/instance")
			}
			key := cfg.Infrastructure.Secrets.RootKey
			if wantsKey {
				var encoded string
				if err := json.Unmarshal(key, &encoded); err != nil || encoded != rootKeyFixture {
					t.Fatal("the v1.11 reader cannot get the original root key from /etc/dci-config/instance")
				}
				return
			}
			if key != nil {
				t.Fatal("a key-free reader received infrastructure.secrets.rootKey")
			}
			// Automation already uses its area-bound document in v1.11.
			if area == "automation" {
				return
			}
			var runtime map[string]any
			if err := json.Unmarshal([]byte(doc), &runtime); err != nil || !reflect.DeepEqual(runtime, legacyWithoutKey) {
				t.Fatal("the shared runtime document changed fields other than infrastructure.secrets.rootKey")
			}
		})
	}
}

func oldPodInstanceFile(t *testing.T, pod corev1.PodSpec, secrets map[string]map[string]string) string {
	t.Helper()
	if len(pod.Containers) == 0 {
		t.Fatal("the chart did not render an application container")
	}
	for _, mount := range pod.Containers[0].VolumeMounts {
		if mount.MountPath != "/etc/dci-config" || mount.SubPath != "" || mount.SubPathExpr != "" {
			continue
		}
		for _, volume := range pod.Volumes {
			if volume.Name != mount.Name || volume.Secret == nil {
				continue
			}
			src := volume.Secret
			if len(src.Items) == 0 {
				return secrets[src.SecretName]["instance"]
			}
			for _, item := range src.Items {
				if path.Join(mount.MountPath, item.Path) == "/etc/dci-config/instance" {
					return secrets[src.SecretName][item.Key]
				}
			}
		}
	}
	t.Fatal("the pod does not mount a Secret entry at /etc/dci-config/instance")
	return ""
}

type rootKeyChartObject struct {
	Kind     string
	Metadata struct {
		Name   string
		Labels map[string]string
	}
	Data       map[string]string
	StringData map[string]string
	Spec       struct{ Template corev1.PodTemplateSpec }
}

func rootKeyChartObjects(t *testing.T) []rootKeyChartObject {
	t.Helper()
	raw, err := renderRootKeyChart(t, rootKeyMountValues)
	if err != nil {
		t.Fatal(err)
	}
	decoder := yaml.NewYAMLOrJSONDecoder(strings.NewReader(raw), 4096)
	var objects []rootKeyChartObject
	for {
		var obj rootKeyChartObject
		if err := decoder.Decode(&obj); err == io.EOF {
			return objects
		} else if err != nil {
			t.Fatal(err)
		}
		objects = append(objects, obj)
	}
}

var rootKeyAreaExpectations = map[string]bool{
	"user-management": true, "notification-management": true, "outbound-connectors": true,
	"ai-inference": true, "update-management": true, "device-management": true, "event-sources": true,
	"dashboard-management": true, "event-management": false, "device-state": false,
	"command-delivery": false, "event-processing": false, "mcp": false, "sparkplug-ingest": false,
	"lwm2m-ingest": false, "automation": false, "frontend": false,
}

func TestRootKeyMounts(t *testing.T) {
	want := rootKeyAreaExpectations
	pods := map[string]corev1.PodSpec{}
	var legacy, runtime, key string
	for _, obj := range rootKeyChartObjects(t) {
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
			if area != "frontend" && !hasInstanceConfig(pod, area, wantsKey) {
				t.Errorf("%s does not project its expected instance configuration", area)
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
		t.Error("expected the same key in the dedicated Secret and the full instance document, with a key-free runtime document")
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
		{"full config in a key-free area", "device-state", "instance-config exposes a root-key entry", func(p *corev1.PodSpec) {
			for _, volume := range p.Volumes {
				if volume.Name == "instance-config" {
					volume.Secret.Items[0].Key = "instance"
				}
			}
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

func hasInstanceConfig(pod corev1.PodSpec, area string, wantsKey bool) bool {
	for _, volume := range pod.Volumes {
		if volume.Name != "instance-config" || volume.Secret == nil {
			continue
		}
		if area == "automation" {
			return volume.Secret.SecretName == configSecret+"-automation"
		}
		entry := "instance-runtime"
		if wantsKey {
			entry = "instance"
		}
		return projectsInstanceConfig(volume.Secret, entry)
	}
	return false
}

func projectsInstanceConfig(src *corev1.SecretVolumeSource, entry string) bool {
	return src.SecretName == configSecret && len(src.Items) == 1 &&
		src.Items[0].Key == entry && src.Items[0].Path == "instance"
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
	keyMounts := map[string]string{}
	for _, volume := range pod.Volumes {
		if src := volume.Secret; src != nil && rootKeyProjection(src.SecretName, src.Items) {
			switch {
			case wantsKey && volume.Name == "instance-config" && projectsInstanceConfig(src, "instance"):
				keyMounts[volume.Name] = "/etc/dci-config"
			case wantsKey && volume.Name == "root-key" && src.SecretName == rootKeySecret &&
				len(src.Items) == 1 && src.Items[0].Key == "rootKey" && src.Items[0].Path == "rootKey":
				keyMounts[volume.Name] = "/etc/dci-root-key"
			default:
				return fmt.Errorf("volume %s exposes a root-key entry outside the expected mounts", volume.Name)
			}
		}
		if src := volume.Projected; src != nil {
			for _, source := range src.Sources {
				if ref := source.Secret; ref != nil && rootKeyProjection(ref.Name, ref.Items) {
					return fmt.Errorf("projected volume %s exposes a root-key entry", volume.Name)
				}
			}
		}
	}
	mounted := map[string]bool{}
	for _, container := range pod.Containers {
		if err := checkRootKeyEnv(container); err != nil {
			return err
		}
		for _, mount := range container.VolumeMounts {
			if mountPath, ok := keyMounts[mount.Name]; ok {
				if mounted[mount.Name] || mount.MountPath != mountPath || !mount.ReadOnly || mount.SubPath != "" || mount.SubPathExpr != "" {
					return fmt.Errorf("container %s has an unexpected mount for %s", container.Name, mount.Name)
				}
				mounted[mount.Name] = true
			}
		}
	}
	for _, container := range pod.InitContainers {
		if err := checkRootKeyEnv(container); err != nil {
			return err
		}
		for _, mount := range container.VolumeMounts {
			if _, ok := keyMounts[mount.Name]; ok {
				return fmt.Errorf("init container %s mounts the root key", container.Name)
			}
		}
	}
	if wantsKey && (!mounted["instance-config"] || !mounted["root-key"]) {
		return fmt.Errorf("expected the full instance document and dedicated root-key Secret to both be mounted")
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
  areaMigrateConfigChecksums: {device-management: aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa}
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

func TestExternalRootKeyWithChartConfigRequiresInlineCopy(t *testing.T) {
	_, err := renderRootKeyChart(t, `
instance:
  existingRootKeySecret: dci-devicechain-root-key
`)
	if err == nil || !strings.Contains(err.Error(), "instance.config.infrastructure.secrets.rootKey") {
		t.Fatalf("expected a refusal for a chart-managed instance document without the inline key, got %v", err)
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
