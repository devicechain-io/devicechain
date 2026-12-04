// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/streams"
	nats "github.com/nats-io/nats.go"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
)

type captureGapTestJS struct {
	nats.JetStreamContext
	capture, mqtt *nats.StreamInfo
	calls         []string
}

func (js *captureGapTestJS) StreamInfo(name string, _ ...nats.JSOpt) (*nats.StreamInfo, error) {
	js.calls = append(js.calls, name)
	if name == MqttMessageStore {
		return js.mqtt, nil
	}
	return js.capture, nil
}

func TestMqttCaptureGapSamplerUsesOnlyFailOpen(t *testing.T) {
	for _, failClosed := range []bool{false, true} {
		name := "fail-open"
		if failClosed {
			name = "fail-closed"
		}
		t.Run(name, func(t *testing.T) {
			ms := &core.Microservice{InstanceId: "test", FunctionalArea: "event-sources"}
			ms.InstanceConfiguration.Infrastructure.Nats.MqttFailClosed = failClosed
			reg := prometheus.NewRegistry()
			ms.UseMetricsRegistry(reg)
			m := newStreamMetrics(ms)
			const gaps = "devicechain_eventsources_mqtt_capture_gap_estimated_total"
			const enabled = "devicechain_eventsources_mqtt_capture_accounting_enabled"
			require.NoError(t, testutil.GatherAndCompare(reg, strings.NewReader(`
# HELP devicechain_eventsources_mqtt_capture_gap_estimated_total Estimated MQTT capture sequence shortfall around capture leadership changes in fail-open mode.
# TYPE devicechain_eventsources_mqtt_capture_gap_estimated_total counter
devicechain_eventsources_mqtt_capture_gap_estimated_total 0
# HELP devicechain_eventsources_mqtt_capture_accounting_enabled 1 when fail-open MQTT capture accounting has a comparable sample interval, 0 otherwise.
# TYPE devicechain_eventsources_mqtt_capture_accounting_enabled gauge
devicechain_eventsources_mqtt_capture_accounting_enabled 0
`), gaps, enabled))
			epoch := time.Unix(1000, 0)
			js := &captureGapTestJS{
				capture: &nats.StreamInfo{Created: epoch, Cluster: &nats.ClusterInfo{Leader: "nats-0"}},
				mqtt:    &nats.StreamInfo{Created: epoch, Cluster: &nats.ClusterInfo{Leader: "nats-2"}},
			}
			captureName := StreamName(ms.InstanceId, streams.DeviceEventsCapture)
			sample := func() {
				m.sample(context.Background(), js, []string{captureName}, nil, nil, nil, 3, true, nil)
			}
			sample()
			require.Zero(t, testutil.ToFloat64(m.captureGap.enabled))
			js.capture.Cluster.Leader = "nats-1"
			js.capture.State.LastSeq = 30
			// The MQTT store may also elect a new leader between brackets.
			js.mqtt.Cluster.Leader = "nats-3"
			js.mqtt.State.LastSeq = 50
			sample()
			if failClosed {
				require.Equal(t, []string{captureName, captureName}, js.calls)
				require.Zero(t, testutil.ToFloat64(m.captureGap.gaps))
				require.Zero(t, testutil.ToFloat64(m.captureGap.enabled))
				return
			}
			require.Equal(t, []string{MqttMessageStore, captureName, MqttMessageStore, MqttMessageStore, captureName, MqttMessageStore}, js.calls)
			require.EqualValues(t, 20, testutil.ToFloat64(m.captureGap.gaps))
			require.EqualValues(t, 1, testutil.ToFloat64(m.captureGap.enabled))

			js.mqtt.Config.Metadata = map[string]string{mqttFailClosedOwnerKey: ms.InstanceId}
			sample()
			require.Zero(t, testutil.ToFloat64(m.captureGap.enabled), "a store marked by a fail-closed pod invalidates accounting")
			require.EqualValues(t, 20, testutil.ToFloat64(m.captureGap.gaps))
		})
	}
}
