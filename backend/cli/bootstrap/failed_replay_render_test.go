// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/yaml"
)

func TestFailedReplayDeployments(t *testing.T) {
	for _, external := range []bool{false, true} {
		name := "inline"
		if external {
			name = "dcctl"
		}
		t.Run(name, func(t *testing.T) {
			st := composeStateForTest()
			values := authoringValues(st)
			messaging := map[string]interface{}{"failedEventReplay": true}
			mergeOverlay(values, map[string]interface{}{"instance": map[string]interface{}{
				"config": map[string]interface{}{"infrastructure": map[string]interface{}{"messaging": messaging}},
			}})
			doc, err := composeInstanceConfig(t.Context(), chartForTest(t), values)
			require.NoError(t, err)
			if external {
				values, err = installValuesFor(values, st.Instance, doc)
				require.NoError(t, err)
				require.NotContains(t, values["instance"], "config")
			}
			manifest, err := renderAny(t, values)
			require.NoError(t, err)
			seen := map[string]bool{}
			for _, raw := range splitManifests(manifest) {
				var deployment appsv1.Deployment
				require.NoError(t, yaml.Unmarshal([]byte(raw), &deployment))
				if deployment.Kind != "Deployment" || (deployment.Name != "device-management" && deployment.Name != "event-management") {
					continue
				}
				seen[deployment.Name] = true
				require.Equal(t, appsv1.RecreateDeploymentStrategyType, deployment.Spec.Strategy.Type, deployment.Name)
				env := map[string]corev1.EnvVar{}
				for _, entry := range deployment.Spec.Template.Spec.Containers[0].Env {
					env[entry.Name] = entry
				}
				for _, key := range []string{"DC_NATS_REPLAY_USER", "DC_NATS_REPLAY_PASSWORD", "DC_REPLAY_CAPABILITY_KEY"} {
					require.NotNil(t, env[key].ValueFrom, "%s must load %s from a Secret", deployment.Name, key)
					require.NotNil(t, env[key].ValueFrom.SecretKeyRef)
					require.NotEmpty(t, env[key].ValueFrom.SecretKeyRef.Name)
				}
				if deployment.Name == "event-management" {
					require.Equal(t, "Recreate", env["DC_REPLAY_WRITER_ROLLOUT"].Value)
				}
			}
			require.Len(t, seen, 2)
		})
	}
}

func TestFalseFailedReplayIsOmittedFromMountedConfig(t *testing.T) {
	for _, value := range []bool{false, true} {
		st := composeStateForTest()
		values := authoringValues(st)
		mergeOverlay(values, map[string]interface{}{"instance": map[string]interface{}{
			"config": map[string]interface{}{"infrastructure": map[string]interface{}{
				"messaging": map[string]interface{}{"failedEventReplay": value},
			}},
		}})
		doc, err := composeInstanceConfig(t.Context(), chartForTest(t), values)
		require.NoError(t, err)
		var config map[string]interface{}
		require.NoError(t, json.Unmarshal(doc, &config))
		got, present := lookupPath(config, splitPath("infrastructure.messaging.failedEventReplay"))
		require.Equal(t, value, present)
		if value {
			require.Equal(t, true, got)
		}
	}
}
