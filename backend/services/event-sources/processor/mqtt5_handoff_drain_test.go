// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

func handoffTestRoutes(js nats.JetStreamContext, event func(context.Context, messaging.Message) error) MQTT5HandoffRoutes {
	return MQTT5HandoffRoutes{
		Event:             event,
		Responses:         handoffDeviceWriter{js: js, subject: "destination.response"},
		Reports:           handoffDeviceWriter{js: js, subject: "destination.report"},
		Terminal:          func(context.Context, string, messaging.Message, error) error { return nil },
		TenantGone:        func(string) bool { return false },
		TenantIncarnation: handoffTenantIncarnation,
	}
}

func stopHandoff(t *testing.T, w *MQTT5Handoff) {
	t.Cleanup(func() {
		stop, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		w.Stop(stop)
	})
}

func probeHandoff(nc *nats.Conn) error {
	check, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	return messaging.ProbeMQTT5Handoff(check, nc, handoffInstance, false)
}

// 🔴 DISABLE WITH A BACKLOG, THEN DRAIN. With the listener turned off, draining workers hand off
// every record the queues still hold, report the backlog falling to zero, and never answer the
// admission probe: no listener can be made ready by a draining fleet.
func TestMQTT5DrainHandsOffTheBacklogWithoutAdmitting(t *testing.T) {
	nc, js := handoffBroker(t)
	require.NoError(t, messaging.EnsureMQTT5Queues(t.Context(), js, handoffInstance,
		messaging.MQTT5QueueLimits{MaxBytes: 1 << 20, MaxMsgs: 100}))
	event := messaging.DeviceEventsSubject(handoffInstance, "acme", "sensor")
	target, ok := messaging.MQTT5QueueFor(handoffInstance, event, false)
	require.True(t, ok)
	const backlog = 4
	for range backlog {
		_, err := publishHandoff(js, target.Subject, "held across the disable")
		require.NoError(t, err)
	}
	var mu sync.Mutex
	var handed []string
	w, err := StartMQTT5HandoffDrain(t.Context(), nc, handoffInstance, false, handoffTestRoutes(js,
		func(_ context.Context, msg messaging.Message) error {
			mu.Lock()
			defer mu.Unlock()
			handed = append(handed, msg.DedupID)
			return nil
		}))
	require.NoError(t, err)
	stopHandoff(t, w)
	require.Eventually(t, func() bool { return w.Backlog() == [messaging.MQTT5LaneCount]int64{} }, 15*time.Second, 50*time.Millisecond,
		"the backlog drains to zero on every lane")
	mu.Lock()
	require.Len(t, handed, backlog)
	mu.Unlock()
	info, err := js.StreamInfo(target.Stream)
	require.NoError(t, err)
	require.Zero(t, info.State.Msgs)
	require.Error(t, probeHandoff(nc), "a draining worker never admits a listener")
}

// Draining never creates a queue: a broker with none reports nothing to drain and still has none.
func TestMQTT5DrainNeverProvisions(t *testing.T) {
	nc, js := handoffBroker(t)
	w, err := StartMQTT5HandoffDrain(t.Context(), nc, handoffInstance, false, handoffTestRoutes(js,
		func(context.Context, messaging.Message) error { return nil }))
	require.NoError(t, err)
	stopHandoff(t, w)
	require.Eventually(t, func() bool { return w.Backlog() == [messaging.MQTT5LaneCount]int64{} }, 10*time.Second, 50*time.Millisecond)
	for _, lane := range messaging.MQTT5Lanes() {
		_, err := js.StreamInfo(messaging.MQTT5QueueStream(handoffInstance, lane))
		require.ErrorIs(t, err, nats.ErrStreamNotFound)
	}
}

// 🔴 Two records fail; the first then settles. The lane is NOT healthy while the second is
// still held, so the listener cannot be admitted on the strength of a half-recovered lane.
func TestMQTT5WorkerHealthWaitsForEveryUnsettledRecord(t *testing.T) {
	nc, js := handoffBroker(t)
	var releaseFirst, releaseSecond atomic.Bool
	var seen sync.Map
	w, err := StartMQTT5Handoff(t.Context(), nc, handoffInstance, false,
		messaging.MQTT5QueueLimits{MaxBytes: 1 << 20, MaxMsgs: 100}, handoffTestRoutes(js,
			func(_ context.Context, msg messaging.Message) error {
				seen.Store(string(msg.Value), true)
				switch string(msg.Value) {
				case "first":
					if releaseFirst.Load() {
						return nil
					}
				case "second":
					if releaseSecond.Load() {
						return nil
					}
				}
				return errors.New("destination refused")
			}))
	require.NoError(t, err)
	stopHandoff(t, w)
	require.Eventually(t, func() bool { return probeHandoff(nc) == nil }, 10*time.Second, 100*time.Millisecond)
	target, ok := messaging.MQTT5QueueFor(handoffInstance, messaging.DeviceEventsSubject(handoffInstance, "acme", "sensor"), false)
	require.True(t, ok)
	for _, payload := range []string{"first", "second"} {
		_, err := publishHandoff(js, target.Subject, payload)
		require.NoError(t, err)
	}
	require.Eventually(t, func() bool {
		_, a := seen.Load("first")
		_, b := seen.Load("second")
		return a && b
	}, 10*time.Second, 50*time.Millisecond)
	releaseFirst.Store(true)
	require.Eventually(t, func() bool {
		info, err := js.StreamInfo(target.Stream)
		return err == nil && info.State.Msgs == 1
	}, 10*time.Second, 50*time.Millisecond, "the first record settles")
	require.Never(t, func() bool { return probeHandoff(nc) == nil }, 3*time.Second, 100*time.Millisecond,
		"the lane reported healthy while the second record is still unsettled")
	releaseSecond.Store(true)
	require.Eventually(t, func() bool { return probeHandoff(nc) == nil }, 10*time.Second, 100*time.Millisecond)
}
