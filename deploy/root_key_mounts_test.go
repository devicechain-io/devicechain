// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package assets

import (
	"io"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
	"helm.sh/helm/v3/pkg/chart/loader"
	"helm.sh/helm/v3/pkg/chartutil"
	"helm.sh/helm/v3/pkg/engine"
)

const rootKeyFixture = "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8="

func TestRootKeyMounts(t *testing.T) {
	raw, err := renderRootKeyChart(t, `
profile: full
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
		"lwm2m-ingest": false, "automation": false,
	}
	seen := map[string]bool{}
	var legacy, runtime, key string
	decoder := yaml.NewDecoder(strings.NewReader(raw))
	for {
		var obj struct {
			Kind     string
			Metadata struct {
				Name   string
				Labels map[string]string
			}
			StringData map[string]string `yaml:"stringData"`
			Spec       struct {
				Template struct {
					Spec struct {
						Volumes []struct {
							Name   string
							Secret struct {
								Name  string `yaml:"secretName"`
								Items []struct{ Key, Path string }
							}
						}
						Containers []struct {
							VolumeMounts []struct {
								Name     string
								Path     string `yaml:"mountPath"`
								ReadOnly bool   `yaml:"readOnly"`
							} `yaml:"volumeMounts"`
						}
					}
				}
			}
		}
		if err := decoder.Decode(&obj); err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		if obj.Kind == "Secret" {
			switch obj.Metadata.Name {
			case "dci-devicechain-config":
				legacy, runtime = obj.StringData["instance"], obj.StringData["instance-runtime"]
			case "dci-devicechain-root-key":
				key = obj.StringData["rootKey"]
			}
		}
		area := obj.Metadata.Labels["devicechain.io/functional-area"]
		if obj.Kind != "Deployment" || area == "" {
			continue
		}
		seen[area] = true
		wantsKey, known := want[area]
		if !known {
			t.Errorf("unexpected area %s in full profile", area)
		}
		var rootVolume string
		var configMounted bool
		for _, v := range obj.Spec.Template.Spec.Volumes {
			if v.Secret.Name == "dci-devicechain-root-key" {
				rootVolume = v.Name
				if len(v.Secret.Items) != 1 || v.Secret.Items[0].Key != "rootKey" || v.Secret.Items[0].Path != "rootKey" {
					t.Errorf("%s must project the rootKey entry at /etc/dci-root-key/rootKey", area)
				}
			}
			if v.Name == "instance-config" {
				if area == "automation" {
					configMounted = v.Secret.Name == "dci-devicechain-config-automation"
				} else {
					configMounted = v.Secret.Name == "dci-devicechain-config" && len(v.Secret.Items) == 1 &&
						v.Secret.Items[0].Key == "instance-runtime" && v.Secret.Items[0].Path == "instance"
				}
			}
		}
		if !configMounted {
			t.Errorf("%s does not project its key-free runtime configuration", area)
		}
		mounted := false
		for _, container := range obj.Spec.Template.Spec.Containers {
			for _, m := range container.VolumeMounts {
				if m.Name == rootVolume && m.Path == "/etc/dci-root-key" && m.ReadOnly {
					mounted = true
				}
			}
		}
		if (rootVolume != "") != wantsKey || mounted != wantsKey {
			t.Errorf("%s root-key volume=%t mount=%t, want both %t", area, rootVolume != "", mounted, wantsKey)
		}
	}
	for area := range want {
		if !seen[area] {
			t.Errorf("full profile did not render %s", area)
		}
	}
	if key != rootKeyFixture || !strings.Contains(legacy, rootKeyFixture) || runtime == "" || strings.Contains(runtime, rootKeyFixture) {
		t.Error("expected the same key in the dedicated Secret and the legacy document only")
	}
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
	return strings.Join([]string{
		files["devicechain/templates/instance-config.yaml"],
		files["devicechain/templates/root-key.yaml"],
		files["devicechain/templates/deployment.yaml"],
	}, "\n---\n"), nil
}
