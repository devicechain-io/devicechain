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
				// An offline render cannot see the cluster, so it renders the enabling rollout:
				// Recreate for event-management alone. device-management always rolls.
				want := appsv1.RollingUpdateDeploymentStrategyType
				if deployment.Name == "event-management" {
					want = appsv1.RecreateDeploymentStrategyType
				}
				require.Equal(t, want, deployment.Spec.Strategy.Type, deployment.Name)
				env := map[string]corev1.EnvVar{}
				for _, entry := range deployment.Spec.Template.Spec.Containers[0].Env {
					env[entry.Name] = entry
				}
				require.Equal(t, "true", env["DC_FAILED_EVENT_REPLAY"].Value, deployment.Name)
				for _, key := range []string{"DC_NATS_REPLAY_USER", "DC_NATS_REPLAY_PASSWORD", "DC_REPLAY_CAPABILITY_KEY"} {
					require.NotNil(t, env[key].ValueFrom, "%s must load %s from a Secret", deployment.Name, key)
					require.NotNil(t, env[key].ValueFrom.SecretKeyRef)
					require.NotEmpty(t, env[key].ValueFrom.SecretKeyRef.Name)
					require.NotNil(t, env[key].ValueFrom.SecretKeyRef.Optional, "a missing %s must not hold %s's pods", key, deployment.Name)
					require.True(t, *env[key].ValueFrom.SecretKeyRef.Optional)
				}
				if deployment.Name == "event-management" {
					require.Equal(t, "Recreate", env["DC_REPLAY_WRITER_ROLLOUT"].Value)
					require.Equal(t, "on", deployment.Annotations["devicechain.io/failed-event-replay"])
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

// With replay off, both areas still carry the chart's statement, so a document switched on by
// hand is caught by the pod and kept off; the rollout is an ordinary one, and nothing replay
// needs is mounted.
func TestFailedReplayOffStatesItAndRollsNormally(t *testing.T) {
	st := composeStateForTest()
	manifest, err := renderAny(t, authoringValues(st))
	require.NoError(t, err)
	for _, raw := range splitManifests(manifest) {
		var deployment appsv1.Deployment
		require.NoError(t, yaml.Unmarshal([]byte(raw), &deployment))
		if deployment.Kind != "Deployment" || (deployment.Name != "device-management" && deployment.Name != "event-management") {
			continue
		}
		require.Equal(t, appsv1.RollingUpdateDeploymentStrategyType, deployment.Spec.Strategy.Type, deployment.Name)
		require.Empty(t, deployment.Annotations["devicechain.io/failed-event-replay"])
		env := map[string]corev1.EnvVar{}
		for _, entry := range deployment.Spec.Template.Spec.Containers[0].Env {
			env[entry.Name] = entry
		}
		require.Equal(t, "false", env["DC_FAILED_EVENT_REPLAY"].Value, deployment.Name)
		require.NotContains(t, env, "DC_REPLAY_CAPABILITY_KEY")
	}
}

// The services decode the document case-insensitively, so the chart reads and strips the switch
// the same way: a false switch under any spelling is left out (a v1.11 pod refuses the key), a
// true one under any spelling is on, and two spellings at once are refused.
func TestFailedReplaySwitchIsReadUnderEverySpelling(t *testing.T) {
	render := func(messaging map[string]interface{}) (string, error) {
		st := composeStateForTest()
		values := authoringValues(st)
		mergeOverlay(values, map[string]interface{}{"instance": map[string]interface{}{
			"config": map[string]interface{}{"infrastructure": map[string]interface{}{"messaging": messaging}},
		}})
		return renderAny(t, values)
	}
	replayEnv := func(manifest string) string {
		for _, raw := range splitManifests(manifest) {
			var deployment appsv1.Deployment
			require.NoError(t, yaml.Unmarshal([]byte(raw), &deployment))
			if deployment.Kind == "Deployment" && deployment.Name == "event-management" {
				for _, entry := range deployment.Spec.Template.Spec.Containers[0].Env {
					if entry.Name == "DC_FAILED_EVENT_REPLAY" {
						return entry.Value
					}
				}
			}
		}
		return ""
	}
	for _, key := range []string{"FailedEventReplay", "failedeventreplay", "FAILEDEVENTREPLAY"} {
		for _, value := range []bool{false, true} {
			st := composeStateForTest()
			values := authoringValues(st)
			mergeOverlay(values, map[string]interface{}{"instance": map[string]interface{}{
				"config": map[string]interface{}{"infrastructure": map[string]interface{}{
					"messaging": map[string]interface{}{key: value},
				}},
			}})
			doc, err := composeInstanceConfig(t.Context(), chartForTest(t), values)
			require.NoError(t, err)
			var config map[string]interface{}
			require.NoError(t, json.Unmarshal(doc, &config))
			_, present := lookupPath(config, splitPath("infrastructure.messaging."+key))
			require.Equal(t, value, present, "%s=%v", key, value)

			manifest, err := render(map[string]interface{}{key: value})
			require.NoError(t, err)
			require.Equal(t, map[bool]string{true: "true", false: "false"}[value], replayEnv(manifest), "%s=%v", key, value)
		}
	}
	_, err := render(map[string]interface{}{"failedEventReplay": false, "FailedEventReplay": true})
	require.ErrorContains(t, err, "more than once")
}
