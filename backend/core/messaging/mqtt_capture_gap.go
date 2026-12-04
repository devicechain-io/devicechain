// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging/internal/capturegap"
	"github.com/devicechain-io/dc-microservice/streams"
	nats "github.com/nats-io/nats.go"
	"github.com/prometheus/client_golang/prometheus"
)

const (
	captureGapReadTimeout = 2 * time.Second
	// Allow one poll that observes a leaderless capture stream between two reads.
	captureGapMaxInterval = 2*streamMetricsSampleInterval + captureGapReadTimeout
)

type captureGapMetrics struct {
	stream  string
	gaps    prometheus.Counter
	enabled prometheus.Gauge
	tracker capturegap.Tracker
}

func newCaptureGapMetrics(ms *core.Microservice) *captureGapMetrics {
	if ms.FunctionalArea != "event-sources" {
		return nil
	}
	g := &captureGapMetrics{
		gaps: ms.NewCounter("mqtt_capture_gap_estimated_total",
			"Estimated MQTT capture sequence shortfall around capture leadership changes in fail-open mode."),
		enabled: ms.NewGauge("mqtt_capture_accounting_enabled",
			"1 when fail-open MQTT capture accounting has a comparable sample interval, 0 otherwise."),
	}
	if !ms.InstanceConfiguration.Infrastructure.Nats.MqttFailClosed {
		g.stream = StreamName(ms.InstanceId, streams.DeviceEventsCapture)
	}
	return g
}

// sample wraps the existing capture StreamInfo read. The extra reads have a shared
// deadline so a slow response cannot become a wide bracket. Leave the capture read's
// own deadline intact for the regular stream metrics.
func (g *captureGapMetrics) sample(ctx context.Context, js nats.JetStreamContext, name string, clustered bool) (*nats.StreamInfo, error) {
	if g == nil || g.stream != name {
		return js.StreamInfo(name, nats.Context(ctx))
	}
	if !clustered {
		g.invalidate()
		return js.StreamInfo(name, nats.Context(ctx))
	}
	bracket, cancel := context.WithTimeout(ctx, captureGapReadTimeout)
	defer cancel()
	before, beforeErr := js.StreamInfo(MqttMessageStore, nats.Context(bracket))
	capture, err := js.StreamInfo(name, nats.Context(ctx))
	if beforeErr != nil || err != nil || capture.Cluster == nil || capture.Created.IsZero() || !captureGapMqttStore(before) {
		g.invalidate()
		return capture, err
	}
	after, afterErr := js.StreamInfo(MqttMessageStore, nats.Context(bracket))
	if afterErr != nil || bracket.Err() != nil || !captureGapMqttStore(after) ||
		!after.Created.Equal(before.Created) || leaderOfStream(after) != leaderOfStream(before) ||
		after.State.LastSeq < before.State.LastSeq {
		g.invalidate()
		return capture, err
	}

	gap, comparable := g.tracker.Observe(capturegap.Snapshot{
		At:                time.Now(),
		CaptureGeneration: capture.Created,
		MQTTGeneration:    after.Created,
		CaptureLeader:     leaderOfStream(capture),
		CaptureSeq:        capture.State.LastSeq,
		MQTTBefore:        before.State.LastSeq,
		MQTTAfter:         after.State.LastSeq,
	}, captureGapMaxInterval)
	g.enabled.Set(boolGauge(comparable))
	g.gaps.Add(float64(gap))
	return capture, err
}

func (g *captureGapMetrics) invalidate() {
	g.tracker = capturegap.Tracker{}
	g.enabled.Set(0)
}

func captureGapMqttStore(info *nats.StreamInfo) bool {
	if info == nil || info.Created.IsZero() || (info.Cluster != nil && leaderOfStream(info) == "") {
		return false
	}
	// During a rolling configuration change a fail-open pod can see a store
	// still held by fail-closed pods or still draining their platform durables.
	return info.Config.Discard == nats.DiscardOld &&
		info.Config.Metadata[mqttFailClosedOwnerKey] == "" &&
		info.Config.Metadata[mqttFailClosedReleasedKey] == ""
}
