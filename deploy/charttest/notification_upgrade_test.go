// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package charttest

import (
	"io"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	"k8s.io/apimachinery/pkg/util/yaml"
)

// Notification pods migrate on startup. A surge of even one new replica can
// invalidate a v1.16 worker's prepared SELECT * between delivery and recording.
func TestNotificationUpgradeDrainsBeforeMigration(t *testing.T) {
	const base = "instance:\n  config:\n    infrastructure:\n      secrets:\n        rootKey: " + rootKeyFixture + "\n"
	const area = "functionalAreas:\n  notification-management:\n    replicas: 3\n"
	for _, override := range []string{"", "    strategy: RollingUpdate\n"} {
		files, err := renderWithRootKeyLookup(t, base+area+override, nil)
		if err != nil {
			t.Fatal(err)
		}
		decoder := yaml.NewYAMLOrJSONDecoder(strings.NewReader(files["devicechain/templates/deployment.yaml"]), 4096)
		var notifications, commands bool
		for {
			var d appsv1.Deployment
			if err := decoder.Decode(&d); err == io.EOF {
				break
			} else if err != nil {
				t.Fatal(err)
			}
			switch d.Spec.Template.Labels["devicechain.io/functional-area"] {
			case "notification-management":
				notifications = true
				if d.Spec.Strategy.Type != appsv1.RecreateDeploymentStrategyType || d.Spec.Strategy.RollingUpdate != nil {
					t.Errorf("notification rollout can overlap old workers: %+v", d.Spec.Strategy)
				}
				if d.Spec.Replicas == nil || *d.Spec.Replicas != 3 {
					t.Error("lost the configured replica count")
				}
				var markers []string
				for _, env := range d.Spec.Template.Spec.Containers[0].Env {
					if env.Name == "DC_NOTIFICATION_ROLLOUT" {
						markers = append(markers, env.Value)
					}
				}
				if len(markers) != 1 || markers[0] != string(d.Spec.Strategy.Type) {
					t.Errorf("notification rollout markers = %v, want just the rendered strategy", markers)
				}
			case "command-delivery":
				commands = true
				if d.Spec.Strategy.Type != appsv1.RollingUpdateDeploymentStrategyType {
					t.Error("changed command-delivery rollout")
				}
			}
		}
		if !notifications || !commands {
			t.Fatal("missing notification or command Deployment")
		}
	}
	_, err := renderWithRootKeyLookup(t, base+area+"    extraEnv: [{name: DC_NOTIFICATION_ROLLOUT, value: Recreate}]\n", nil)
	if err == nil || !strings.Contains(err.Error(), "extraEnv sets DC_NOTIFICATION_ROLLOUT") {
		t.Fatalf("rollout marker override: %v", err)
	}
}
