// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/gorilla/websocket"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
)

const (
	mqttWebSocketRoute = "devicechain-mqtt-ws"
	mqttWebSocketPort  = 8083
)

func mqttWebSocketEnabled(st *State) bool {
	return st.MQTTWebSocket != nil && *st.MQTTWebSocket
}

func settleMQTTWebSocket(st *State, given *bool, skip bool) error {
	if given != nil {
		st.MQTTWebSocketChange = !sameBoolPtr(st.MQTTWebSocket, given)
		st.MQTTWebSocket = copyBoolPtr(given)
	}
	if skip && st.MQTTWebSocketChange {
		return fmt.Errorf("changing --mqtt-websocket requires the broker. Run without --skip-infrastructure")
	}
	return nil
}

func checkMQTTWebSocket(st *State) error {
	if mqttWebSocketEnabled(st) && (st.NoTLS || st.IngressController != frontEndGateway || ValidateMQTTHost(st.IngressHost) != nil) {
		return fmt.Errorf("--mqtt-websocket needs an HTTPS Gateway and a full DNS name for the instance (--host)")
	}
	return nil
}

func verifyMQTTWebSocketRecorded(st *State, got *bool) error {
	if !sameBoolPtr(st.MQTTWebSocket, got) {
		return fmt.Errorf("the instance declaration did not retain mqttWebSocket. Run dcctl install to update the Instance definition")
	}
	return nil
}

// The declaration precedes the apply. Even a flagless retry of an explicit off
// must withdraw the live route before OpenTofu can remove its backend.
func applyMQTTInfrastructure(ctx context.Context, dyn dynamic.Interface, st *State, apply func() error) error {
	if st.MQTTWebSocket != nil && !mqttWebSocketEnabled(st) {
		ns := InstanceNamespace(st.Instance)
		live, err := getGatewayAPIObject(ctx, dyn, httpRouteGVR, ns, mqttWebSocketRoute)
		if err != nil {
			return err
		}
		if live != nil {
			if live.GetAnnotations()["meta.helm.sh/release-name"] != helmReleaseNameFor(st.Instance) {
				return fmt.Errorf("refusing to remove foreign HTTPRoute %s/%s", ns, mqttWebSocketRoute)
			}
			uid := live.GetUID()
			opts := metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid}}
			if err := dyn.Resource(httpRouteGVR).Namespace(ns).Delete(ctx, mqttWebSocketRoute, opts); err != nil {
				return err
			}
			_, err = pollUntil(ctx, helmTimeout, rolloutPollInterval, 1, func() (bool, string, error) {
				route, err := getGatewayAPIObject(ctx, dyn, httpRouteGVR, ns, mqttWebSocketRoute)
				return route == nil, "waiting for removal of " + mqttWebSocketRoute, err
			})
			if err != nil {
				return err
			}
		}
	}
	return apply()
}

// A ready broker can still be serving the old configuration. Check every
// backend selected by the actual Service, including on a no-change reapply.
func publishMQTTWebSocket(ctx context.Context, typed kubernetes.Interface, st *State,
	probe func(context.Context, string) error, publish func() error) error {
	ns := InstanceNamespace(st.Instance)
	if err := waitForAreasStep(ctx, typed, ns, "waiting for the services before publishing /mqtt",
		areaReadyTimeout, areaReadyPollInterval); err != nil {
		return err
	}
	if err := waitForBrokerRollout(ctx, typed, ns, brokerRolloutTimeout, rolloutPollInterval); err != nil {
		return err
	}
	svc, err := typed.CoreV1().Services(ns).Get(ctx, natsStatefulSetName+"-mqtt-ws", metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("reading the MQTT WebSocket Service: %w", err)
	}
	if len(svc.Spec.Selector) == 0 || len(svc.Spec.Ports) != 1 || svc.Spec.Ports[0].Port != mqttWebSocketPort {
		return fmt.Errorf("unexpected MQTT WebSocket Service %s/%s", ns, svc.Name)
	}
	pods, err := typed.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{LabelSelector: labels.SelectorFromSet(svc.Spec.Selector).String()})
	if err != nil {
		return err
	}
	if len(pods.Items) != brokerTopology(st).ServerReplicas {
		return fmt.Errorf("incomplete MQTT WebSocket backend set (%d pods)", len(pods.Items))
	}
	for _, p := range pods.Items {
		if p.DeletionTimestamp != nil || !servingPodReady(p) {
			return fmt.Errorf("MQTT WebSocket backend %s is not ready", p.Name)
		}
		if err := probe(ctx, p.Name); err != nil {
			return fmt.Errorf("checking MQTT WebSocket on %s: %w", p.Name, err)
		}
	}
	return publish()
}

func (st *State) probeMQTTWebSocket(ctx context.Context, pod string) error {
	cfg, err := RestConfig(st.KubeContext)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	port, stop, err := forwardPortCtx(ctx, cfg, InstanceNamespace(st.Instance), pod, mqttWebSocketPort)
	if err != nil {
		return err
	}
	defer stop()
	dial := websocket.Dialer{Subprotocols: []string{"mqtt"}}
	header := http.Header{"Origin": {"https://" + ingressHostFor(st)}}
	conn, _, err := dial.DialContext(ctx, fmt.Sprintf("ws://127.0.0.1:%d/mqtt", port), header)
	if err != nil {
		return err
	}
	return conn.Close()
}
