// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	core "github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/stretchr/testify/require"
)

type handoffTestWriter struct {
	messaging.MessageWriter
	write func(context.Context, string, ...messaging.Message) error
}

func TestMQTT5PausedLaneWithdrawsReadiness(t *testing.T) {
	nc, js := handoffBroker(t)
	worker, err := StartMQTT5Handoff(t.Context(), nc, handoffInstance, false,
		messaging.MQTT5QueueLimits{MaxBytes: 1 << 20, MaxMsgs: 100},
		handoffTestRoutes(js, func(context.Context, messaging.Message) error { return nil }))
	require.NoError(t, err)
	stopHandoff(t, worker)
	require.Eventually(t, func() bool { return probeHandoff(nc) == nil }, 10*time.Second, 50*time.Millisecond)
	modern, err := jetstream.New(nc)
	require.NoError(t, err)
	lane := messaging.MQTT5LaneReports
	stream := messaging.MQTT5QueueStream(handoffInstance, lane)
	info, err := js.StreamInfo(stream)
	require.NoError(t, err)
	durable := messaging.MQTT5QueueDurable(handoffInstance, lane, info.Created)
	_, err = modern.PauseConsumer(t.Context(), stream, durable, time.Now().Add(time.Minute))
	require.NoError(t, err)
	require.Eventually(t, func() bool { return probeHandoff(nc) != nil }, 5*time.Second, 50*time.Millisecond)
	_, err = modern.ResumeConsumer(t.Context(), stream, durable)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return probeHandoff(nc) == nil }, 10*time.Second, 50*time.Millisecond)
}

func (w handoffTestWriter) WriteToDevice(ctx context.Context, token string, msgs ...messaging.Message) error {
	return w.write(ctx, token, msgs...)
}

func TestMQTT5HandoffHealthTracksUnsettledLanes(t *testing.T) {
	nc, js := handoffBroker(t)
	probe := func(raw bool) error {
		ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
		defer cancel()
		return messaging.ProbeMQTT5Handoff(ctx, nc, handoffInstance, raw)
	}
	require.Error(t, probe(false))
	var refuse atomic.Bool
	var attempts atomic.Int32
	w, err := StartMQTT5Handoff(t.Context(), nc, handoffInstance, false,
		messaging.MQTT5QueueLimits{MaxBytes: 1 << 20, MaxMsgs: 100}, MQTT5HandoffRoutes{
			Event: func(context.Context, messaging.Message) error {
				attempts.Add(1)
				if refuse.Load() {
					return messaging.ErrUnplacedTenant
				}
				return nil
			},
			Responses: handoffTestWriter{},
			Reports:   handoffTestWriter{},
			Terminal: func(context.Context, string, messaging.Message, error) error {
				return errors.New("unexpected terminal disposition")
			},
			TenantGone:        func(string) bool { return false },
			TenantIncarnation: handoffTenantIncarnation,
		})
	require.NoError(t, err)
	t.Cleanup(func() { w.Stop(context.Background()) })
	require.Eventually(t, func() bool { return probe(false) == nil }, 10*time.Second, 50*time.Millisecond)
	require.Error(t, probe(true), "an older route mode cannot vouch for raw uplinks")
	refuse.Store(true)
	target, ok := messaging.MQTT5QueueFor(handoffInstance, messaging.DeviceEventsSubject(handoffInstance, "acme", "sensor"), false)
	require.True(t, ok)
	_, err = publishHandoff(js, target.Subject, "accepted")
	require.NoError(t, err)
	require.Eventually(t, func() bool { return attempts.Load() > 0 }, 5*time.Second, 25*time.Millisecond)
	require.Eventually(t, func() bool { return probe(false) != nil }, 5*time.Second, 25*time.Millisecond)
	info, err := js.StreamInfo(target.Stream)
	require.NoError(t, err)
	require.EqualValues(t, 1, info.State.Msgs)
	refuse.Store(false)
	require.Eventually(t, func() bool { return probe(false) == nil }, 5*time.Second, 25*time.Millisecond)
	w.Stop(t.Context())
	require.Error(t, probe(false))
}

func TestMQTT5IdleReplicaCannotVouchForAnotherWorkersFailedLane(t *testing.T) {
	nc, js := handoffBroker(t)
	ctx := t.Context()
	limits := messaging.MQTT5QueueLimits{MaxBytes: 1 << 20, MaxMsgs: 100}
	var calls atomic.Int32
	retrying, recoverDownstream := make(chan struct{}), make(chan struct{})
	routes := handoffTestRoutes(js, func(ctx context.Context, _ messaging.Message) error {
		switch calls.Add(1) {
		case 1:
			return errors.New("destination unavailable")
		case 2:
			close(retrying)
		}
		select {
		case <-recoverDownstream:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	first, err := StartMQTT5Handoff(ctx, nc, handoffInstance, false, limits, routes)
	require.NoError(t, err)
	stopHandoff(t, first)
	require.Eventually(t, func() bool { return probeHandoff(nc) == nil }, 10*time.Second, 50*time.Millisecond)
	target, ok := messaging.MQTT5QueueFor(handoffInstance,
		messaging.DeviceEventsSubject(handoffInstance, "acme", "sensor"), false)
	require.True(t, ok)
	_, err = publishHandoff(js, target.Subject, "accepted")
	require.NoError(t, err)
	select {
	case <-retrying:
	case <-time.After(5 * time.Second):
		t.Fatal("the failing replica did not get a second delivery")
	}
	require.Error(t, probeHandoff(nc))

	// The first process still holds the unresolved delivery. The second
	// process has no local record of the downstream failure.
	second, err := StartMQTT5Handoff(ctx, nc, handoffInstance, false, limits, routes)
	require.NoError(t, err)
	stopHandoff(t, second)
	require.Never(t, func() bool { return probeHandoff(nc) == nil }, 3*time.Second, 25*time.Millisecond)
	require.True(t, queueHasRecords(js, target.Stream, 1))
	close(recoverDownstream)
	require.Eventually(t, func() bool {
		return queueHasRecords(js, target.Stream, 0) && probeHandoff(nc) == nil
	}, 10*time.Second, 50*time.Millisecond)
}

func TestMQTT5HandoffRoutesPreserveSourceMetadata(t *testing.T) {
	const tenant, device = "acme", "sensor"
	i := handoffInstance
	for _, tc := range []struct {
		subject     string
		destination string
	}{
		{messaging.DeviceEventsSubject(i, tenant, device), "events"},
		{messaging.GatewayDeviceSubject(i, tenant, "gateway", device, messaging.SegmentEvents), "events"},
		{messaging.DeviceUplinkSubject(i, tenant, device), "raw"},
		{messaging.DeviceScopedSubject(i, tenant, messaging.SubjectCommandResponses, device), "responses"},
		{messaging.DeviceScopedSubject(i, tenant, messaging.SubjectDeviceReports, device), "reports"},
	} {
		t.Run(tc.destination, func(t *testing.T) {
			_, js := handoffBroker(t)
			ctx := t.Context()
			require.NoError(t, messaging.EnsureMQTT5Queues(ctx, js, i, messaging.MQTT5QueueLimits{MaxBytes: 1 << 20, MaxMsgs: 100}))
			_, err := js.AddStream(&nats.StreamConfig{Name: "destination", Subjects: []string{tc.destination}})
			require.NoError(t, err)
			target, ok := messaging.MQTT5QueueFor(i, tc.subject, true)
			require.True(t, ok)
			msg := nats.NewMsg(target.Subject)
			handoffStamp(msg)
			msg.Data = []byte("payload")
			msg.Header.Set(messaging.MQTT5HeaderProperties, "preserved-properties")
			msg.Header.Set(messaging.MQTT5HeaderOrigin, "accepted-session")
			_, err = js.PublishMsg(msg, nats.ExpectStream(target.Stream))
			require.NoError(t, err)
			input, epoch := handoffPull(t, js, target.Lane)
			md, err := input.Metadata()
			require.NoError(t, err)
			write := func(ctx context.Context, destination string, msg messaging.Message) error {
				gotTenant, _ := core.TenantFromContext(ctx)
				require.Equal(t, tenant, gotTenant)
				out := nats.NewMsg(destination)
				out.Data = msg.Value
				for k, v := range msg.Headers {
					out.Header.Set(k, v)
				}
				_, err := js.PublishMsg(out, nats.MsgId(msg.DedupID), nats.ExpectStream("destination"))
				return err
			}
			deviceWriter := func(destination string) handoffTestWriter {
				return handoffTestWriter{write: func(ctx context.Context, token string, msgs ...messaging.Message) error {
					require.Equal(t, device, token)
					require.Len(t, msgs, 1)
					return write(ctx, destination, msgs[0])
				}}
			}
			w := &MQTT5Handoff{instance: i, raw: true, js: js, routes: MQTT5HandoffRoutes{
				TenantIncarnation: handoffTenantIncarnation,
				Event: func(ctx context.Context, msg messaging.Message) error {
					require.Equal(t, tc.subject, msg.Subject)
					require.True(t, md.Timestamp.Equal(msg.AppendTime))
					if _, raw := messaging.ParseDeviceUplinkSubject(msg.Subject); raw {
						return write(ctx, "raw", msg)
					}
					return write(ctx, "events", msg)
				},
				Responses: deviceWriter("responses"),
				Reports:   deviceWriter("reports"),
			}}
			require.NoError(t, w.settle(ctx, target.Lane, epoch, input))
			stored, err := js.GetMsg("destination", 1)
			require.NoError(t, err)
			require.Equal(t, "payload", string(stored.Data))
			require.Equal(t, tc.subject, stored.Header.Get(messaging.MQTT5HeaderSubject))
			require.Equal(t, md.Timestamp.UTC().Format(time.RFC3339Nano), stored.Header.Get(messaging.MQTT5HeaderAppendTime))
			require.Equal(t, "preserved-properties", stored.Header.Get(messaging.MQTT5HeaderProperties))
			require.Equal(t, "accepted-session", stored.Header.Get(messaging.MQTT5HeaderOrigin))
		})
	}
}

func TestMQTT5HandoffRetriesPastTheLegacyDeliveryLimit(t *testing.T) {
	_, js := handoffBroker(t)
	ctx := t.Context()
	require.NoError(t, messaging.EnsureMQTT5Queues(ctx, js, handoffInstance,
		messaging.MQTT5QueueLimits{MaxBytes: 1 << 20, MaxMsgs: 100}))
	target, ok := messaging.MQTT5QueueFor(handoffInstance,
		messaging.DeviceEventsSubject(handoffInstance, "acme", "sensor"), false)
	require.True(t, ok)
	_, err := publishHandoff(js, target.Subject, "accepted")
	require.NoError(t, err)
	info, err := js.StreamInfo(target.Stream)
	require.NoError(t, err)
	durable := messaging.MQTT5QueueDurable(handoffInstance, target.Lane, info.Created)
	sub, err := js.PullSubscribe("", durable, nats.Bind(target.Stream, durable))
	require.NoError(t, err)
	defer sub.Unsubscribe()
	w := &MQTT5Handoff{instance: handoffInstance, js: js, routes: MQTT5HandoffRoutes{
		TenantIncarnation: handoffTenantIncarnation,
		Event:             func(context.Context, messaging.Message) error { return messaging.ErrUnplacedTenant },
	}}
	for attempt := 1; attempt <= 12; attempt++ {
		msgs, err := sub.Fetch(1, nats.MaxWait(2*time.Second))
		require.NoError(t, err)
		md, err := msgs[0].Metadata()
		require.NoError(t, err)
		require.EqualValues(t, attempt, md.NumDelivered)
		require.ErrorIs(t, w.settle(ctx, target.Lane, info.Created, msgs[0]), messaging.ErrUnplacedTenant)
		require.NoError(t, msgs[0].Nak())
	}
	info, err = js.StreamInfo(target.Stream)
	require.NoError(t, err)
	require.EqualValues(t, 1, info.State.Msgs)
}
