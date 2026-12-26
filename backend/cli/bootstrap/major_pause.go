// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/nats-io/nats.go"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes"
)

const (
	// Planning assumption until a timed major migration rehearsal supplies a pause budget.
	majorPauseExpected = 15 * time.Minute
	majorPauseRequired = 2 * majorPauseExpected
	majorPauseBudget   = 20 * time.Second
	majorPauseWindow   = 8 * time.Second
)

var probeMajorPause = measureMajorPause

func previewMajorPause(ctx context.Context, typed kubernetes.Interface, st *State) {
	if !st.majorPause {
		return
	}
	c := out(ctx)
	c.printf(`
Planned v1.18 to v2.0 service pause (advisory preview). This command stops every service of the instance before it migrates the databases. It can restart the broker before the pause.
  During the pause the broker stays up. Already-connected platform MQTT devices can publish while their grants remain valid. New connections and reconnects can fail.
  MQTT QoS 0 is best effort. A broker crash, leader change or full buffer can cost messages.
  MQTT command responses and device reports can be kept in their own bounded streams or in the MQTT message store with fail-closed QoS 1. The sample checks telemetry capture and the fail-closed store when present.
  New HTTP ingest and LoRaWAN webhook requests are not accepted or stored during the pause. DeviceChain does not buffer LwM2M, external MQTT or Sparkplug.
  The API and console are unavailable during the pause. Check interrupted writes before retrying.
  The plan assumes a %v pause and calls for %v of MQTT buffer capacity at the fleet's peak load. Taking a short live observation. Capacity at peak load remains unverified.
`, majorPauseExpected, majorPauseRequired)
	sample, cancel := context.WithTimeout(ctx, majorPauseBudget)
	defer cancel()
	if err := probeMajorPause(sample, typed, st); err != nil {
		c.printf("  Warning: could not measure MQTT capture. %v\n", err)
	}
}

func measureMajorPause(ctx context.Context, typed kubernetes.Interface, st *State) error {
	restCfg, err := RestConfig(st.KubeContext)
	if err != nil {
		return err
	}
	cfg, err := deployedInstanceConfigWithLogins(ctx, typed, st.Instance)
	if err != nil {
		return err
	}
	ns, n := InstanceNamespace(st.Instance), cfg.Infrastructure.Nats
	pods, err := natsPods(ctx, typed, ns)
	if err != nil {
		return err
	}
	return probeReadyBrokerPods(ctx, pods, func(ctx context.Context, pod string) error {
		local, stop, err := forwardPortCtx(ctx, restCfg, ns, pod, int(n.Port))
		if err != nil {
			return err
		}
		defer stop()
		nc, err := dialBrokerCtx(ctx, fmt.Sprintf("nats://127.0.0.1:%d", local), n)
		if err != nil {
			return err
		}
		defer nc.Close()
		return sampleMajorPause(ctx, nc, st.Instance, n, majorPauseWindow)
	})
}

func probeReadyBrokerPods(ctx context.Context, pods []corev1.Pod, probe func(context.Context, string) error) error {
	lastErr := errors.New("no Ready broker pods")
	for _, pod := range pods {
		if !servingPodReady(pod) || pod.DeletionTimestamp != nil {
			continue
		}
		attempt, cancel := context.WithTimeout(ctx, majorPauseBudget/2)
		err := probe(attempt, pod.Name)
		cancel()
		if err == nil {
			return nil
		}
		lastErr = fmt.Errorf("broker pod %s: %w", pod.Name, err)
		if ctx.Err() != nil {
			break
		}
	}
	return lastErr
}

func sampleMajorPause(ctx context.Context, nc *nats.Conn, instance string, cfg config.NatsConfiguration, window time.Duration) error {
	js, err := nc.JetStream(nats.Context(ctx))
	if err != nil {
		return err
	}
	suffix := streams.DeviceEventsCapture
	groups := 1
	if g := cfg.ShardGroups; g != nil && slices.Contains(g.Suffixes, suffix) {
		groups = g.Count
	}
	type capture struct {
		name    string
		first   *nats.StreamInfo
		started time.Time
	}
	var captures []capture
	for group := range groups {
		captures = append(captures, capture{name: messaging.StreamName(instance, messaging.GroupSuffix(suffix, group))})
	}
	mqtt, err := js.StreamInfo(messaging.MqttMessageStore)
	if err != nil && (!errors.Is(err, nats.ErrStreamNotFound) || cfg.MqttFailClosed) {
		return fmt.Errorf("reading MQTT message store: %w", err)
	}
	if mqtt != nil && (cfg.MqttFailClosed || mqtt.Config.Discard == nats.DiscardNew) {
		captures = append(captures, capture{name: messaging.MqttMessageStore})
	}
	for i := range captures {
		c := &captures[i]
		durables := []messaging.MqttFailClosedDurable{{Name: messaging.ReaderDurableName(instance, "event-sources", messaging.GroupSuffix(suffix, i))}}
		if c.name == messaging.MqttMessageStore {
			durables = messaging.MqttFailClosedDurables(instance)
		}
		for _, d := range durables {
			ci, err := js.ConsumerInfo(c.name, d.Name)
			if err != nil {
				return fmt.Errorf("%s has no verified capture durable %s: %w", c.name, d.Name, err)
			}
			if ci.Config.Durable != d.Name || ci.Config.AckPolicy != nats.AckExplicitPolicy ||
				ci.Config.FilterSubject != d.Filter || len(ci.Config.FilterSubjects) != 0 {
				return fmt.Errorf("%s has incompatible capture durable %s", c.name, d.Name)
			}
		}
		c.first, err = js.StreamInfo(c.name)
		if err != nil {
			return fmt.Errorf("reading %s: %w", c.name, err)
		}
		c.started = time.Now()
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(window):
	}
	for _, c := range captures {
		last, err := js.StreamInfo(c.name)
		if err != nil {
			return fmt.Errorf("re-reading %s: %w", c.name, err)
		}
		if err := printPauseObservation(out(ctx), c.first, last, time.Now(), c.started); err != nil {
			return err
		}
	}
	return nil
}

func printPauseObservation(c console, first, last *nats.StreamInfo, now, started time.Time) error {
	bounds, state := last.Config, last.State
	mqtt := bounds.Name == messaging.MqttMessageStore
	if bounds.Storage != nats.FileStorage || bounds.MaxBytes <= 0 || bounds.MaxMsgsPerSubject > 0 ||
		(!mqtt && (bounds.Retention != nats.WorkQueuePolicy || bounds.MaxMsgs <= 0 || bounds.MaxAge <= 0)) ||
		(mqtt && (bounds.Retention != nats.InterestPolicy || bounds.Discard != nats.DiscardNew)) {
		return fmt.Errorf("%s has unsupported storage, retention or limits", bounds.Name)
	}
	elapsed := now.Sub(started)
	if elapsed <= 0 || first.Created.IsZero() || !first.Created.Equal(last.Created) || state.LastSeq < first.State.LastSeq ||
		first.Config.MaxBytes != bounds.MaxBytes || first.Config.MaxMsgs != bounds.MaxMsgs || first.Config.MaxAge != bounds.MaxAge {
		return fmt.Errorf("%s changed during the sample", bounds.Name)
	}
	var oldest time.Duration
	if state.Msgs > 0 {
		oldest = now.Sub(state.FirstTime)
		if state.FirstTime.IsZero() || oldest < 0 {
			return fmt.Errorf("%s has no usable oldest-message timestamp", bounds.Name)
		}
	}
	// Appends advance the sequence even as readers acknowledge. Bytes/Msgs describes queued records.
	rate := float64(state.LastSeq-first.State.LastSeq) / elapsed.Seconds()
	c.printf("  %s has %d/%d bytes and %d queued records. Oldest age %v. Observed %.2f records/s over %.1fs.\n",
		bounds.Name, state.Bytes, bounds.MaxBytes, state.Msgs, oldest.Round(time.Second), rate, elapsed.Seconds())
	var recordBytes float64
	if state.Msgs > 0 {
		recordBytes = float64(state.Bytes) / float64(state.Msgs)
		c.printf("    Average queued record size was %.1f bytes.\n", recordBytes)
	} else {
		c.println("    Average record size unavailable because the queue snapshot was empty.")
	}
	if warning := majorPauseVerdict(bounds, state, oldest, rate, recordBytes); warning != "" {
		c.printf("    Warning for %s: %s\n", bounds.Name, warning)
	}
	return nil
}

// majorPauseVerdict judges the margin using a fleet peak rate and record size bound.
func majorPauseVerdict(bounds nats.StreamConfig, state nats.StreamState, oldest time.Duration, peakRate, recordBytes float64) string {
	records := peakRate * majorPauseRequired.Seconds()
	switch {
	case float64(state.Bytes)*2 >= float64(bounds.MaxBytes),
		bounds.MaxMsgs > 0 && float64(state.Msgs)*2 >= float64(bounds.MaxMsgs):
		return "The queue is at least half full."
	case bounds.MaxAge > 0 && bounds.MaxAge-oldest < majorPauseRequired:
		return "The age limit leaves less than the planned margin."
	case !(peakRate > 0 && recordBytes > 0):
		return "The pause margin cannot be estimated without traffic and record size measurements."
	case float64(bounds.MaxBytes)-float64(state.Bytes) < records*recordBytes:
		return "The byte limit leaves less than the planned margin at this rate and record size."
	case bounds.MaxMsgs > 0 && float64(bounds.MaxMsgs)-float64(state.Msgs) < records:
		return "The record limit leaves less than the planned margin at this rate."
	default:
		return ""
	}
}
