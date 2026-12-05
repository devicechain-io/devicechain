// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

type handoffDeviceWriter struct {
	messaging.MessageWriter
	js      nats.JetStreamContext
	subject string
}

func (w handoffDeviceWriter) WriteToDevice(ctx context.Context, _ string, msgs ...messaging.Message) error {
	for _, msg := range msgs {
		out := nats.NewMsg(w.subject)
		out.Data = msg.Value
		out.Header.Set(nats.MsgIdHdr, msg.DedupID)
		for key, value := range msg.Headers {
			out.Header.Set(key, value)
		}
		if _, err := w.js.PublishMsg(out, nats.Context(ctx)); err != nil {
			return err
		}
	}
	return nil
}

func TestMQTT5WorkerRetriesPastLegacyBudgetAndWithdrawsHealth(t *testing.T) {
	nc, js := handoffBroker(t)
	ctx := t.Context()
	_, err := js.AddStream(&nats.StreamConfig{Name: "destination", Subjects: []string{"destination.>"}})
	require.NoError(t, err)
	var delivered atomic.Int32
	var recovered atomic.Bool
	accepted := make(chan string, 4)
	writer := handoffDeviceWriter{js: js, subject: "destination.events"}
	worker, err := StartMQTT5Handoff(ctx, nc, handoffInstance, false,
		messaging.MQTT5QueueLimits{MaxBytes: 1 << 20, MaxMsgs: 100}, MQTT5HandoffRoutes{
			Event: func(ctx context.Context, msg messaging.Message) error {
				delivered.Store(int32(msg.NumDelivered))
				if !recovered.Load() {
					return messaging.ErrUnplacedTenant
				}
				if err := writer.WriteToDevice(ctx, "sensor", msg); err != nil {
					return err
				}
				accepted <- msg.DedupID
				return nil
			},
			Responses:         handoffDeviceWriter{js: js, subject: "destination.response"},
			Reports:           handoffDeviceWriter{js: js, subject: "destination.report"},
			Terminal:          func(context.Context, string, messaging.Message, error) error { return nil },
			TenantGone:        func(string) bool { return false },
			TenantIncarnation: handoffTenantIncarnation,
		})
	require.NoError(t, err)
	t.Cleanup(func() {
		stop, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		worker.Stop(stop)
	})
	probe := func(raw bool) error {
		check, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
		defer cancel()
		return messaging.ProbeMQTT5Handoff(check, nc, handoffInstance, raw)
	}
	require.Eventually(t, func() bool { return probe(false) == nil }, 10*time.Second, 100*time.Millisecond)
	require.Error(t, probe(true), "health must match the listener's raw-uplink setting")

	event := messaging.DeviceEventsSubject(handoffInstance, "acme", "sensor")
	target, ok := messaging.MQTT5QueueFor(handoffInstance, event, false)
	require.True(t, ok)
	pub := nats.NewMsg(target.Subject)
	handoffStamp(pub)
	pub.Data = []byte("event")
	pub.Header.Set(messaging.MQTT5HeaderProperties, "properties")
	ack, err := js.PublishMsg(pub)
	require.NoError(t, err)
	require.Equal(t, target.Stream, ack.Stream)
	require.Eventually(t, func() bool { return delivered.Load() > int32(messaging.MaxDeliver) },
		time.Duration(messaging.MaxDeliver+5)*time.Second, 100*time.Millisecond)
	require.Error(t, probe(false), "a destination refusal withdraws worker health")
	info, err := js.StreamInfo(target.Stream)
	require.NoError(t, err)
	require.EqualValues(t, 1, info.State.Msgs)

	recovered.Store(true)
	require.Eventually(t, func() bool { return probe(false) == nil }, 10*time.Second, 100*time.Millisecond)
	info, err = js.StreamInfo(target.Stream)
	require.NoError(t, err)
	require.Zero(t, info.State.Msgs)
	out, err := js.GetMsg("destination", 1)
	require.NoError(t, err)
	require.Equal(t, event, out.Header.Get(messaging.MQTT5HeaderSubject))
	require.Equal(t, "properties", out.Header.Get(messaging.MQTT5HeaderProperties))
	require.NotEmpty(t, out.Header.Get(messaging.MQTT5HeaderAppendTime))
	select {
	case id := <-accepted:
		require.Equal(t, id, out.Header.Get(nats.MsgIdHdr))
	default:
		t.Fatal("the worker reported healthy without forwarding the held event")
	}
}
