// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/eventtime"
	"github.com/rs/zerolog"
)

// 🔴 END TO END: the bytes automation's serving pod is actually handed load, through the service's
// own startup load, and nothing else does. Core's loader tests hold the loader to hand-written
// documents and the chart tests hold the mount to the reducer; neither notices the two drifting
// apart, or a service that loads the instance document because it was still mounted. This test
// takes the Secret the rendered automation Deployment mounts at /etc/dci-config, finds its bytes
// where an instance gets them (the chart's inline Secret, or the Secret dcctl writes under
// existingSecret), and starts the load on them as the pod would.
//
// The controls are the documents automation must never load: the instance document (every shared
// credential), and the area's own migrate document (the database owner's). Each is shown to carry
// a credential first, so a refusal cannot be a refusal of an empty or broken document.

// automationMountedSecret is the name of the Secret the rendered automation Deployment mounts at the
// instance configuration path.
func automationMountedSecret(t *testing.T, docs []map[string]interface{}) string {
	t.Helper()
	for _, d := range docs {
		if d["kind"] != "Deployment" || d["metadata"].(map[string]interface{})["name"] != "automation" {
			continue
		}
		spec := d["spec"].(map[string]interface{})["template"].(map[string]interface{})["spec"].(map[string]interface{})
		volume := ""
		for _, c := range spec["containers"].([]interface{}) {
			mounts, _ := c.(map[string]interface{})["volumeMounts"].([]interface{})
			for _, m := range mounts {
				mm := m.(map[string]interface{})
				if mm["mountPath"] == strings.TrimSuffix(core.InstanceConfigPath, "/instance") {
					volume = mm["name"].(string)
				}
			}
		}
		if volume == "" {
			t.Fatalf("automation mounts nothing at %s", core.InstanceConfigPath)
		}
		vols, _ := spec["volumes"].([]interface{})
		for _, v := range vols {
			vv := v.(map[string]interface{})
			if vv["name"] != volume {
				continue
			}
			s, ok := vv["secret"].(map[string]interface{})
			if !ok {
				t.Fatalf("automation's %s volume is not a Secret: %v", volume, vv)
			}
			return s["secretName"].(string)
		}
		t.Fatalf("automation mounts volume %s, which the pod does not declare", volume)
	}
	t.Fatal("the control failed: automation did not render")
	return ""
}

// startAutomation runs automation's serving-pod load on doc, in the environment the chart gives the
// pod (its area, its instance, its own database login), restoring the process-wide state a load sets.
func startAutomation(t *testing.T, doc string) (*core.Microservice, error) {
	t.Helper()
	level := zerolog.GlobalLevel()
	t.Cleanup(func() {
		zerolog.SetGlobalLevel(level)
		_ = eventtime.SetProducerWireFormat(eventtime.DefaultWireFormat)
	})
	t.Setenv(core.ENV_MS_FUNCTIONAL_AREA, "automation")
	t.Setenv(core.ENV_INSTANCE_ID, "acme")
	t.Setenv(config.EnvRdbUser, "acme_automation")
	t.Setenv(config.EnvRdbPassword, "automations-own-password")
	path := filepath.Join(t.TempDir(), "instance")
	if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	ms := &core.Microservice{InstanceId: "acme", FunctionalArea: "automation"}
	return ms, ms.LoadInstanceConfigurationFrom(path)
}

func TestAutomationLoadsTheDocumentItIsMountedAndNoOther(t *testing.T) {
	st := boundState(t)
	instanceSecrets := []string{"service-auth-secret-value", st.Values["secretsRootKey"], "rdb-instance-pw", "nats-service-password-value"}

	for name, source := range map[string]func(t *testing.T) (docs []map[string]interface{}, data map[string]string){
		// Inline: the chart renders every Secret itself.
		"inline": func(t *testing.T) ([]map[string]interface{}, map[string]string) {
			docs := renderChartDocs(t, shippedChart(t), helmValues(boundState(t)))
			data := map[string]string{}
			for _, d := range docs {
				if d["kind"] == "Secret" {
					sd, _ := d["stringData"].(map[string]interface{})
					doc, _ := sd["instance"].(string)
					data[d["metadata"].(map[string]interface{})["name"].(string)] = doc
				}
			}
			// The chart renders the migrate document only on the hook-scoped copy; reduce it here so
			// the control below runs on this path too.
			migrate, err := config.AreaDocument([]byte(data["dci-acme-config"]), "automation", config.PurposeMigrate)
			if err != nil {
				t.Fatal(err)
			}
			data["dci-acme-config-automation-migrate"] = string(migrate)
			return docs, data
		},
		// existingSecret: dcctl writes the Secrets, the chart only names them.
		"existingSecret (dcctl)": func(t *testing.T) ([]map[string]interface{}, map[string]string) {
			st := boundState(t)
			vals, doc, err := releaseValues(t.Context(), shippedChart(t), st, nil)
			if err != nil {
				t.Fatal(err)
			}
			set, err := prepareInstanceConfigSecrets(st, doc)
			if err != nil {
				t.Fatal(err)
			}
			data := map[string]string{}
			for _, s := range set.Secrets {
				data[s.Name] = s.Data["instance"]
			}
			return renderChartDocs(t, shippedChart(t), vals), data
		},
	} {
		t.Run(name, func(t *testing.T) {
			docs, data := source(t)
			mounted := automationMountedSecret(t, docs)
			if mounted != "dci-acme-config-automation" {
				t.Fatalf("automation mounts %q, want its own runtime document dci-acme-config-automation", mounted)
			}
			doc, ok := data[mounted]
			if !ok || doc == "" {
				t.Fatalf("no bytes for the mounted Secret %s (have %v)", mounted, keys(data))
			}

			ms, err := startAutomation(t, doc)
			if err != nil {
				t.Fatalf("automation refuses the document it is mounted: %v", err)
			}
			rdb := ms.InstanceConfiguration.Persistence.Rdb.Configuration
			if rdb["username"] != "acme_automation" || rdb["password"] != "automations-own-password" {
				t.Errorf("automation signs in as %v, want its own login", rdb["username"])
			}
			loaded, err := json.Marshal(ms.InstanceConfiguration)
			if err != nil {
				t.Fatal(err)
			}
			for _, secret := range instanceSecrets {
				if strings.Contains(string(loaded), secret) {
					t.Errorf("automation's loaded configuration carries the instance's %q", secret)
				}
			}

			for _, other := range []string{"dci-acme-config", "dci-acme-config-automation-migrate"} {
				t.Run("refuses "+other, func(t *testing.T) {
					doc := data[other]
					if !strings.Contains(doc, "rdb-instance-pw") {
						t.Fatalf("the control failed: %s carries no owner credential", other)
					}
					ms, err := startAutomation(t, doc)
					if err == nil {
						t.Fatalf("automation loaded %s", other)
					}
					if !strings.Contains(err.Error(), "must not be given") {
						t.Errorf("%s was refused, but not by the area-bound loader: %v", other, err)
					}
					for _, secret := range instanceSecrets {
						if strings.Contains(err.Error(), secret) {
							t.Errorf("the refusal carries %q", secret)
						}
					}
					if ms.InstanceConfiguration.Persistence.Rdb.Configuration != nil {
						t.Error("a refused load left a configuration to connect with")
					}
				})
			}
		})
	}
}

func keys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
