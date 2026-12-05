// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

func rawTarget(t *testing.T) messaging.MQTT5QueueTarget {
	t.Helper()
	target, ok := messaging.MQTT5QueueFor(handoffInstance, messaging.DeviceUplinkSubject(handoffInstance, "acme", "sensor"), true)
	require.True(t, ok)
	return target
}

func queueHasRecords(js nats.JetStreamContext, stream string, count uint64) bool {
	info, err := js.StreamInfo(stream)
	return err == nil && info.State.Msgs == count
}

// A raw-disabled worker must leave an accepted raw uplink for a raw-capable worker.
func TestMQTT5RawOffWorkerLeavesAFreshRawUplinkForARawWorker(t *testing.T) {
	nc, js := handoffBroker(t)
	limits := messaging.MQTT5QueueLimits{MaxBytes: 1 << 20, MaxMsgs: 100}
	var disposed, forwarded atomic.Int32
	routes := handoffTestRoutes(js, func(context.Context, messaging.Message) error {
		forwarded.Add(1)
		return nil
	})
	routes.Terminal = func(context.Context, string, messaging.Message, error) error {
		disposed.Add(1)
		return nil
	}
	off, err := StartMQTT5Handoff(t.Context(), nc, handoffInstance, false, limits, routes)
	require.NoError(t, err)
	stopHandoff(t, off)
	require.Eventually(t, func() bool { return probeHandoff(nc) == nil }, 10*time.Second, 100*time.Millisecond)

	target := rawTarget(t)
	_, err = js.Publish(target.Subject, []byte("raw frame"))
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		return disposed.Load() != 0 || off.Backlog()[messaging.MQTT5LaneEvents] == 1
	}, 10*time.Second, 50*time.Millisecond, "the raw-off worker must handle the delivery")
	require.Never(t, func() bool { return disposed.Load() != 0 }, time.Second, 50*time.Millisecond,
		"the raw-off worker must retain an acknowledged raw uplink")
	require.NoError(t, probeHandoff(nc), "a deferred raw record keeps the lane healthy")

	stop, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	off.Stop(stop)
	require.Zero(t, forwarded.Load())
	require.True(t, queueHasRecords(js, target.Stream, 1))

	on, err := StartMQTT5Handoff(t.Context(), nc, handoffInstance, true, limits, routes)
	require.NoError(t, err)
	stopHandoff(t, on)
	require.Eventually(t, func() bool {
		return forwarded.Load() == 1 && queueHasRecords(js, target.Stream, 0)
	}, 15*time.Second, 50*time.Millisecond)
	require.Zero(t, disposed.Load())
}

// Confirmed erasure drains the record without forwarding it or writing a disposition.
func TestMQTT5WorkerRemovesAConfirmedErasedTenantsRecords(t *testing.T) {
	for _, tc := range []struct {
		name   string
		erased bool
	}{{"confirmed erased", true}, {"unverified", false}} {
		t.Run(tc.name, func(t *testing.T) {
			nc, js := handoffBroker(t)
			var touched, checked atomic.Int32
			r := handoffTestRoutes(js, func(context.Context, messaging.Message) error { touched.Add(1); return nil })
			r.Terminal = func(context.Context, string, messaging.Message, error) error { touched.Add(1); return nil }
			r.TenantGone = func(tenant string) bool {
				checked.Add(1)
				return tenant == "acme"
			}
			r.TenantErased = func(tenant string) bool { return tc.erased && tenant == "acme" }
			w, err := StartMQTT5Handoff(t.Context(), nc, handoffInstance, false, messaging.MQTT5QueueLimits{MaxBytes: 1 << 20, MaxMsgs: 100}, r)
			require.NoError(t, err)
			stopHandoff(t, w)
			require.Eventually(t, func() bool { return probeHandoff(nc) == nil }, 10*time.Second, 100*time.Millisecond)
			target, ok := messaging.MQTT5QueueFor(handoffInstance, messaging.DeviceEventsSubject(handoffInstance, "acme", "sensor"), false)
			require.True(t, ok)
			_, err = js.Publish(target.Subject, []byte("erased tenant's event"))
			require.NoError(t, err)
			require.Eventually(t, func() bool { return checked.Load() > 0 }, 10*time.Second, 50*time.Millisecond)
			if tc.erased {
				require.Eventually(t, func() bool { return queueHasRecords(js, target.Stream, 0) }, 10*time.Second, 50*time.Millisecond)
			} else {
				require.Never(t, func() bool { return queueHasRecords(js, target.Stream, 0) }, 3*time.Second, 50*time.Millisecond)
				require.True(t, queueHasRecords(js, target.Stream, 1))
			}
			require.Zero(t, touched.Load(), "an erased or unverified tenant's record reaches no destination")
		})
	}
}

// A failed disposition write leaves the refused record subject to the ceiling on redelivery.
func TestMQTT5ForwarderChargesARefusedRecordAgainOnRedelivery(t *testing.T) {
	var exempt []bool
	es := &GatewayJetStreamSource{Id: "gw", allow: func(_ string, _ string, _ time.Time, redelivery bool, _ Origin) bool {
		exempt = append(exempt, redelivery)
		return false
	}}
	fails := true
	forward, err := es.MQTT5EventForwarder(false, nil, nil, nil,
		func(context.Context, string, messaging.Message, error) error {
			if fails {
				fails = false
				return errors.New("disposition store unavailable")
			}
			return nil
		})
	require.NoError(t, err)
	ctx := core.WithTenant(t.Context(), "acme")
	msg := messaging.Message{Subject: messaging.DeviceEventsSubject(handoffInstance, "acme", "sensor"), DedupID: "mqtt5:acme:1:events:7",
		NumDelivered: 1, AppendTime: time.Now()}
	require.Error(t, forward(ctx, msg), "the refusal could not be recorded, so the record is retried")
	msg.NumDelivered = 2
	require.NoError(t, forward(ctx, msg), "the retry is refused and recorded again")
	require.Equal(t, []bool{false, false}, exempt, "a refused record was treated as already admitted")
}

func TestAdmittedSetIsBounded(t *testing.T) {
	paid := newAdmittedSet(2)
	paid.add("first")
	paid.add("second")
	paid.add("second")
	require.True(t, paid.has("first"))
	paid.add("third")
	require.False(t, paid.has("first"), "the oldest admission is forgotten first")
	require.True(t, paid.has("second"))
	require.True(t, paid.has("third"))
	paid.add("")
	require.False(t, paid.has(""))
}
