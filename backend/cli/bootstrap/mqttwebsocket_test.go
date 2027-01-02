// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"testing"

	tfjson "github.com/hashicorp/terraform-json"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"
)

func TestMQTTWebSocketDeclaration(t *testing.T) {
	for _, choice := range []*bool{nil, boolPtr(false), boolPtr(true)} {
		st := compactState(false)
		st.Instance, st.IngressHost, st.MQTTWebSocket = "prod", "app.example.org", choice
		spec := InstanceSpecFrom(st, ClusterBinding{Cluster: "kind-devicechain", Managed: true}, "local")
		require.Equal(t, choice, spec.MQTTWebSocket)
		inst := atVersion(t, "ghcr.io/devicechain-io", "v1.2.0")
		spec.ImageRegistry, spec.ImageVersion = inst.Spec.ImageRegistry, inst.Spec.ImageVersion
		inst.Spec = spec
		dyn := declaring(t, inst)
		next := compactState(false)
		next.Evolving, next.Instance = true, "prod"
		require.NoError(t, applyUpgradeDeclaration(next, readBack(t, dyn, "prod"), UpgradeOptions{Options: Options{Instance: "prod"}}))
		require.Equal(t, choice, next.MQTTWebSocket)
		next.MQTTHost = "broker.example.org"
		on := choice != nil && *choice
		require.Equal(t, on, mqttWebSocketEnabled(next))
		if on {
			require.Contains(t, infraVars(next), "nats_mqtt_websocket_origin=https://app.example.org")
			require.Contains(t, infraVars(next), "nats_mqtt_websocket=true")
			require.Equal(t, true, helmValues(next)["mqttWebSocket"].(map[string]any)["enabled"])
		} else {
			require.NotContains(t, infraVars(next), "nats_mqtt_websocket=true")
			require.NotContains(t, helmValues(next), "mqttWebSocket")
		}
		next = compactState(false)
		next.Evolving, next.Instance = true, "prod"
		opts := UpgradeOptions{Options: Options{Instance: "prod", MQTTWebSocket: boolPtr(!on)}}
		require.NoError(t, applyUpgradeDeclaration(next, readBack(t, dyn, "prod"), opts))
		next.DcctlVersion, next.ImageRegistry, next.ImageVersion = "v2.3.0", spec.ImageRegistry, spec.ImageVersion
		require.NoError(t, recordUpgradedVersion(t.Context(), dyn, "prod", next))
		require.Equal(t, opts.MQTTWebSocket, readBack(t, dyn, "prod").Spec.MQTTWebSocket)
	}
}

func TestMQTTWebSocketRefusals(t *testing.T) {
	for _, on := range []bool{true, false} {
		st := compactState(false)
		st.MQTTWebSocket = boolPtr(!on)
		require.ErrorContains(t, settleMQTTWebSocket(st, boolPtr(on), true), "--skip-infrastructure")
	}
	st := &State{MQTTWebSocket: boolPtr(true), IngressController: frontEndGateway, IngressHost: "app.example.org"}
	require.NoError(t, checkMQTTWebSocket(st))
	st.NoTLS = true
	require.Error(t, checkMQTTWebSocket(st))
	st.NoTLS, st.IngressController = false, frontEndNginx
	require.Error(t, checkMQTTWebSocket(st))
	st.IngressController, st.IngressHost = frontEndGateway, ""
	require.Error(t, checkMQTTWebSocket(st))
}

func TestMQTTWebSocketNeedsEveryPodAtV23(t *testing.T) {
	for name, tc := range map[string]struct {
		on      *bool
		running string
		refused bool
	}{
		"on, old pods":      {boolPtr(true), "v2.2.0", true},
		"on, new pods":      {boolPtr(true), "v2.3.0", false},
		"on, a local build": {boolPtr(true), "dev", false},
		"off, old pods":     {boolPtr(false), "v2.2.0", false},
		"not set, old pods": {nil, "v2.2.0", false},
	} {
		t.Run(name, func(t *testing.T) {
			typed := fake.NewSimpleClientset(skipAreaPod("device-management", "device-management", "device-management:"+tc.running, corev1.PodRunning))
			err := precheckSwitchReleases(t.Context(), typed, &State{Instance: "i", MQTTWebSocket: tc.on})
			if !tc.refused {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, "--mqtt-websocket needs every pod at v2.3.0 or later, and one still runs v2.2.0")
			require.ErrorContains(t, err, "Nothing has been changed")
		})
	}
}

func TestMQTTWebSocketEnableOrderAndResume(t *testing.T) {
	st := &State{Instance: "prod", MQTTWebSocket: boolPtr(true)}
	ns := InstanceNamespace(st.Instance)
	app := executorReadyDeployment()
	app.Namespace = ns
	st.HA = true
	broker := aBroker(3, "")
	broker.Status.UpdatedReplicas = 2
	svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "dc-nats-mqtt-ws"},
		Spec: corev1.ServiceSpec{Selector: map[string]string{"app": "nats"}, Ports: []corev1.ServicePort{{Port: 8083}}}}
	typed := fake.NewSimpleClientset(app, broker, svc)
	for _, name := range []string{"dc-nats-0", "dc-nats-1", "dc-nats-2"} {
		pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, Labels: svc.Spec.Selector},
			Status: corev1.PodStatus{Phase: corev1.PodRunning, Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}}}
		_, err := typed.CoreV1().Pods(ns).Create(t.Context(), pod, metav1.CreateOptions{})
		require.NoError(t, err)
	}
	var events []string
	lastReady := false
	probe := func(_ context.Context, pod string) error {
		events = append(events, pod)
		if pod == "dc-nats-2" && !lastReady {
			return errors.New("listener missing")
		}
		return nil
	}
	run := func() error {
		ctx, cancel := context.WithCancel(t.Context())
		cancel() // one observation per wait
		events = nil
		return publishMQTTWebSocket(ctx, typed, st, probe, func() error {
			events = append(events, "publish")
			return nil
		})
	}
	require.Error(t, run())
	require.Empty(t, events)
	app.Status.UpdatedReplicas = 0
	_, err := typed.AppsV1().Deployments(ns).UpdateStatus(t.Context(), app, metav1.UpdateOptions{})
	require.NoError(t, err)
	broker.Status.UpdatedReplicas = 3
	_, err = typed.AppsV1().StatefulSets(ns).UpdateStatus(t.Context(), broker, metav1.UpdateOptions{})
	require.NoError(t, err)
	require.Error(t, run())
	require.Empty(t, events)
	app.Status.UpdatedReplicas = 1
	_, err = typed.AppsV1().Deployments(ns).UpdateStatus(t.Context(), app, metav1.UpdateOptions{})
	require.NoError(t, err)
	require.ErrorContains(t, run(), "listener missing")
	require.NotContains(t, events, "publish")
	lastReady = true
	require.NoError(t, run())
	require.Len(t, events, 4)
	require.Equal(t, "publish", events[3])
	require.ElementsMatch(t, []string{"dc-nats-0", "dc-nats-1", "dc-nats-2"}, events[:3])
}

func TestMQTTWebSocketDisableOrder(t *testing.T) {
	st := &State{Instance: "prod", MQTTWebSocket: boolPtr(false)}
	route := &unstructured.Unstructured{}
	route.SetGroupVersionKind(httpRouteGVR.GroupVersion().WithKind("HTTPRoute"))
	route.SetNamespace(InstanceNamespace(st.Instance))
	route.SetName("devicechain-mqtt-ws")
	route.SetAnnotations(map[string]string{"meta.helm.sh/release-name": helmReleaseNameFor(st.Instance)})
	dyn := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme(), route)
	calls := 0
	for range 2 {
		err := applyMQTTInfrastructure(t.Context(), dyn, st, func() error {
			calls++
			got, err := getGatewayAPIObject(t.Context(), dyn, httpRouteGVR, route.GetNamespace(), route.GetName())
			require.NoError(t, err)
			require.Nil(t, got, "listener removed with route still live")
			return nil
		})
		require.NoError(t, err)
	}
	require.Equal(t, 2, calls)
}

func TestMQTTWebSocketDisablePlan(t *testing.T) {
	for _, addr := range []string{"module.nats.kubernetes_service_v1.mqtt_websocket[0]", "module.nats.kubernetes_network_policy_v1.mqtt_websocket[0]", natsReleaseAddress} {
		plan := &tfjson.Plan{ResourceChanges: []*tfjson.ResourceChange{{Address: addr, Change: &tfjson.Change{Actions: tfjson.Actions{tfjson.ActionDelete}}}}}
		_, err := reviewUpgradePlan("prod", plan, nobody)
		require.Error(t, err)
		in := nobody
		in.webSocketOff = true
		_, err = reviewUpgradePlan("prod", plan, in)
		require.Equal(t, addr == natsReleaseAddress, err != nil)
	}
}
