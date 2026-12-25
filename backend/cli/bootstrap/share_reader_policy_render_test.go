// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"fmt"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/yaml"
)

// shareReaderPolicyValues renders profile full with the network policy on, an extra port on
// device-management, and the area logins the profile needs.
func shareReaderPolicyValues(networkPolicy bool) map[string]interface{} {
	return map[string]interface{}{
		"profile":       "full",
		"ingress":       map[string]interface{}{"enabled": true, "controller": "gateway"},
		"networkPolicy": map[string]interface{}{"enabled": networkPolicy},
		"functionalAreas": map[string]interface{}{"device-management": map[string]interface{}{
			"extraPorts": []interface{}{map[string]interface{}{"name": "lns-uplink", "port": 8090}},
		}},
		"instance": map[string]interface{}{"areaDatabaseSecrets": namedAreaLoginSecrets("dctest"),
			"config": map[string]interface{}{"infrastructure": map[string]interface{}{
				"nats": map[string]interface{}{"auth": map[string]interface{}{"areaLogins": true}},
			}},
		},
	}
}

// renderedPolicies returns the NetworkPolicy objects of a render, by name.
func renderedPolicies(t *testing.T, vals map[string]interface{}) map[string]map[string]interface{} {
	t.Helper()
	manifest, err := renderChart(t, vals)
	require.NoError(t, err)
	out := map[string]map[string]interface{}{}
	for _, raw := range splitManifests(manifest) {
		var obj map[string]interface{}
		require.NoError(t, yaml.Unmarshal([]byte(raw), &obj))
		if obj["kind"] == "NetworkPolicy" {
			out[fmt.Sprint(obj["metadata"].(map[string]interface{})["name"])] = obj
		}
	}
	return out
}

// The share-link readers' port admits only pods of the instance namespace, like
// user-management's internal listener; every other port of the area stays open to every
// source, because selecting the pods for Ingress denies whatever the policy does not list.
func TestShareReaderPortAdmitsOnlyTheInstanceNamespace(t *testing.T) {
	policies := renderedPolicies(t, shareReaderPolicyValues(true))
	for _, area := range []string{"device-management", "event-management"} {
		var policy map[string]interface{}
		for name, p := range policies {
			if strings.HasSuffix(name, "-"+area+"-internal-share") {
				policy = p
			}
		}
		require.NotNil(t, policy, "%s: no policy for the share-reader port", area)
		spec := policy["spec"].(map[string]interface{})
		require.Equal(t, []interface{}{"Ingress"}, spec["policyTypes"])
		labels := spec["podSelector"].(map[string]interface{})["matchLabels"].(map[string]interface{})
		require.Contains(t, fmt.Sprint(labels), area, "%s: the policy selects another area's pods", area)

		open, restricted := map[string]bool{}, map[string]bool{}
		for _, raw := range spec["ingress"].([]interface{}) {
			rule := raw.(map[string]interface{})
			from, hasFrom := rule["from"]
			for _, p := range rule["ports"].([]interface{}) {
				port := fmt.Sprint(p.(map[string]interface{})["port"])
				if !hasFrom {
					open[port] = true
					continue
				}
				require.Equal(t, []interface{}{map[string]interface{}{"podSelector": map[string]interface{}{}}}, from,
					"%s: port %s admits something other than this namespace's pods", area, port)
				restricted[port] = true
			}
		}
		require.Equal(t, map[string]bool{"8082": true}, restricted, "%s: the namespace-only rule", area)
		require.False(t, open["8082"], "%s: the share-reader port is open to every source", area)
		require.True(t, open["8080"], "%s: the public port is no longer open", area)
		require.True(t, open[fmt.Sprint(core.OpsPort)], "%s: the ops port is no longer open", area)
		if area == "device-management" {
			require.True(t, open["8090"], "an extraPorts entry is denied by the policy")
		}
	}

	for name := range renderedPolicies(t, shareReaderPolicyValues(false)) {
		require.False(t, strings.HasSuffix(name, "-internal-share"), "%s rendered with the network policy off", name)
	}
}
