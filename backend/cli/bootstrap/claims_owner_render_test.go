// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"strconv"
	"testing"

	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"
)

func TestClaimsOwnerChart(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		name := "off"
		if enabled {
			name = "catalogue"
		}
		t.Run(name, func(t *testing.T) {
			vals := map[string]any{
				"claimReadinessCensus":      map[string]any{"enabled": enabled, "release": "fixture"},
				"fleetSnapshotScalePreview": map[string]any{"enabled": true},
				"service":                   map[string]any{"port": 8089},
				"functionalAreas": map[string]any{"command-delivery": map[string]any{
					"extraEnv": []any{map[string]any{"name": "DC_PROFILER_ADDRESS", "value": "0.0.0.0:6061"}},
				}},
			}
			manifest, err := renderChart(t, vals)
			require.NoError(t, err)
			ports, private, gates := map[string]bool{}, map[string]map[string]bool{}, 0
			var accountGrant bool
			for _, raw := range splitManifests(manifest) {
				var obj struct{ Kind string }
				require.NoError(t, yaml.Unmarshal([]byte(raw), &obj))
				switch obj.Kind {
				case "Deployment":
					var pod appsv1.Deployment
					require.NoError(t, yaml.Unmarshal([]byte(raw), &pod))
					for _, c := range pod.Spec.Template.Spec.Containers {
						for _, p := range c.Ports {
							if p.Name == "owner-rpc" {
								require.Equal(t, controljournal.OwnerRPCPort, strconv.Itoa(int(p.ContainerPort)))
								ports[pod.Labels["devicechain.io/functional-area"]] = true
							}
						}
					}
				case "Service":
					var svc corev1.Service
					require.NoError(t, yaml.Unmarshal([]byte(raw), &svc))
					for _, p := range svc.Spec.Ports {
						if p.TargetPort.StrVal == "owner-rpc" {
							// The one name for Command Delivery's gate: headless, so no virtual IP.
							require.Equal(t, "command-delivery-gate", svc.Name)
							require.Equal(t, corev1.ClusterIPNone, svc.Spec.ClusterIP)
							require.Equal(t, "command-delivery", svc.Spec.Selector["devicechain.io/functional-area"])
							gates++
						}
					}
				case "NetworkPolicy":
					var policy networkingv1.NetworkPolicy
					require.NoError(t, yaml.Unmarshal([]byte(raw), &policy))
					area := policy.Spec.PodSelector.MatchLabels["devicechain.io/functional-area"]
					if area != "device-management" && area != "command-delivery" {
						continue
					}
					open, local := map[int32]bool{}, false
					for _, rule := range policy.Spec.Ingress {
						require.NotEmpty(t, rule.Ports, "an all-ports rule would also admit owner RPCs")
						for _, port := range rule.Ports {
							require.Nil(t, port.EndPort)
							if port.Port.String() == controljournal.OwnerRPCPort {
								require.Len(t, rule.From, 1, "an unlisted pod can reach the owner listener")
								peer := rule.From[0]
								require.Nil(t, peer.NamespaceSelector)
								require.Nil(t, peer.IPBlock)
								require.Equal(t, "dctest", peer.PodSelector.MatchLabels["devicechain.io/instance"])
								require.Len(t, peer.PodSelector.MatchLabels, 2)
								if private[area] == nil {
									private[area] = map[string]bool{}
								}
								private[area][peer.PodSelector.MatchLabels["devicechain.io/functional-area"]] = true
							}
							if port.Port.IntVal == 8082 {
								require.Equal(t, []networkingv1.NetworkPolicyPeer{{PodSelector: &metav1.LabelSelector{}}}, rule.From,
									"another namespace can reach the share readers")
								local = true
							}
							if len(rule.From) == 0 {
								open[port.Port.IntVal] = true
							}
						}
					}
					if area == "command-delivery" {
						require.True(t, open[8089] && open[8080] && open[6061], "Command Delivery's existing listeners must be reachable")
					} else {
						require.True(t, local, "the share readers must stay reachable from the namespace")
						require.Equal(t, enabled, open[8080], "the HTTP listener behind another service port")
						require.False(t, open[6061])
					}
				case "Role":
					var role rbacv1.Role
					require.NoError(t, yaml.Unmarshal([]byte(raw), &role))
					if role.Name == "dc-dctest-claim-readiness" {
						for _, rule := range role.Rules {
							if rule.Resources[0] == "serviceaccounts" {
								require.Equal(t, []string{"get"}, rule.Verbs)
								require.ElementsMatch(t, []string{"dc-dctest-snapshot-scale", "dc-dctest-owner-command-delivery"}, rule.ResourceNames)
								accountGrant = true
							}
						}
					}
				}
			}
			if enabled {
				owners := map[string]bool{"device-management": true, "command-delivery": true}
				require.Equal(t, owners, ports)
				// Only user-management reaches device-management; command-delivery also answers
				// device-management's handoff, through the one headless name.
				require.Equal(t, map[string]map[string]bool{
					"device-management": {"user-management": true},
					"command-delivery":  {"user-management": true, "device-management": true},
				}, private)
				require.Equal(t, 1, gates)
				require.True(t, accountGrant)
			} else {
				require.Empty(t, ports, "claims off rendered a new listener")
				require.Empty(t, private)
				require.Zero(t, gates)
				require.False(t, accountGrant)
			}
		})
	}
}
