// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/messaging"
	dctest "github.com/devicechain-io/dc-microservice/test"
	natsserver "github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

const handoffInstance = "inst-handoff"

var handoffTenantCreated = time.Unix(1, 0).UTC()

func handoffTenantIncarnation(context.Context, string) (time.Time, error) {
	return handoffTenantCreated, nil
}

func handoffStamp(msg *nats.Msg) {
	msg.Header.Set(messaging.MQTT5HeaderTenantIncarnation, handoffTenantCreated.Format(time.RFC3339Nano))
}

func publishHandoff(js nats.JetStreamContext, subject, payload string) (*nats.PubAck, error) {
	msg := nats.NewMsg(subject)
	msg.Data = []byte(payload)
	handoffStamp(msg)
	return js.PublishMsg(msg)
}

func handoffBroker(t *testing.T) (*nats.Conn, nats.JetStreamContext) {
	t.Helper()
	server, err := natsserver.NewServer(&natsserver.Options{
		Host: "127.0.0.1", Port: -1, JetStream: true, StoreDir: dctest.JetStreamStoreDir(t),
	})
	require.NoError(t, err)
	go server.Start()
	t.Cleanup(server.Shutdown)
	require.True(t, server.ReadyForConnections(5*time.Second))
	nc, err := nats.Connect(server.ClientURL())
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	js, err := nc.JetStream()
	require.NoError(t, err)
	return nc, js
}

func handoffPull(t *testing.T, js nats.JetStreamContext, lane messaging.MQTT5Lane) (*nats.Msg, time.Time) {
	t.Helper()
	stream := messaging.MQTT5QueueStream(handoffInstance, lane)
	info, err := js.StreamInfo(stream)
	require.NoError(t, err)
	durable := messaging.MQTT5QueueDurable(handoffInstance, lane, info.Created)
	sub, err := js.PullSubscribe("", durable, nats.Bind(stream, durable))
	require.NoError(t, err)
	t.Cleanup(func() { _ = sub.Unsubscribe() })
	msgs, err := sub.Fetch(1, nats.MaxWait(3*time.Second))
	require.NoError(t, err)
	return msgs[0], info.Created
}

func TestMQTT5HandoffRedeliveryAfterCommit(t *testing.T) {
	for _, tc := range []struct {
		name    string
		stripID bool
		want    uint64
	}{{"redelivery stores one event", false, 1}, {"negative control without dedup stores twice", true, 2}} {
		t.Run(tc.name, func(t *testing.T) {
			_, js := handoffBroker(t)
			ctx := t.Context()
			limits := messaging.MQTT5QueueLimits{MaxBytes: 1 << 20, MaxMsgs: 100}
			require.NoError(t, messaging.EnsureMQTT5Queues(ctx, js, handoffInstance, limits))
			_, err := js.AddStream(&nats.StreamConfig{Name: "destination", Subjects: []string{"destination"}, Duplicates: time.Minute})
			require.NoError(t, err)
			subject := messaging.DeviceEventsSubject(handoffInstance, "acme", "sensor")
			target, ok := messaging.MQTT5QueueFor(handoffInstance, subject, false)
			require.True(t, ok)
			ack, err := publishHandoff(js, target.Subject, "event")
			require.NoError(t, err)
			require.Equal(t, target.Stream, ack.Stream)
			first, incarnation := handoffPull(t, js, target.Lane)
			md, err := first.Metadata()
			require.NoError(t, err)
			var ids []string
			w := &MQTT5Handoff{instance: handoffInstance, js: js, routes: MQTT5HandoffRoutes{
				TenantIncarnation: handoffTenantIncarnation,
				Event: func(_ context.Context, msg messaging.Message) error {
					require.Equal(t, subject, msg.Subject)
					require.True(t, md.Timestamp.Equal(msg.AppendTime))
					ids = append(ids, msg.DedupID)
					out := nats.NewMsg("destination")
					out.Data = msg.Value
					if !tc.stripID {
						out.Header.Set(nats.MsgIdHdr, msg.DedupID)
					}
					_, err := js.PublishMsg(out, nats.ExpectStream("destination"))
					return err
				},
			}}

			// Crash at the seam after the destination acknowledges and before the source ACK.
			require.NoError(t, w.forward(ctx, target.Lane, incarnation, first))
			require.NoError(t, js.DeleteConsumer(target.Stream, md.Consumer))
			require.NoError(t, messaging.EnsureMQTT5Queues(ctx, js, handoffInstance, limits))
			replay, epoch := handoffPull(t, js, target.Lane)
			require.NoError(t, w.settle(ctx, target.Lane, epoch, replay))
			require.Len(t, ids, 2)
			require.NotEmpty(t, ids[0])
			require.Equal(t, ids[0], ids[1])
			for stream, count := range map[string]uint64{target.Stream: 0, "destination": tc.want} {
				info, err := js.StreamInfo(stream)
				require.NoError(t, err)
				require.Equal(t, count, info.State.Msgs, stream)
			}
		})
	}
}

func TestMQTT5HandoffKeepsSourceUntilTerminalRecordCommits(t *testing.T) {
	// Exercise the raw-disabled disposition after the deferral window expires.
	fence := handoffRawFence
	handoffRawFence = 0
	t.Cleanup(func() { handoffRawFence = fence })

	_, js := handoffBroker(t)
	ctx := t.Context()
	require.NoError(t, messaging.EnsureMQTT5Queues(ctx, js, handoffInstance, messaging.MQTT5QueueLimits{MaxBytes: 1 << 20, MaxMsgs: 100}))
	lane := messaging.MQTT5LaneEvents
	raw, ok := messaging.MQTT5QueueFor(handoffInstance, messaging.DeviceUplinkSubject(handoffInstance, "acme", "sensor"), true)
	require.True(t, ok)
	for _, subject := range []string{raw.Subject, "$DC." + handoffInstance + ".mqtt5q.events.acme.invalid"} {
		_, err := publishHandoff(js, subject, "invalid input")
		require.NoError(t, err)
	}
	var restored bool
	var decisions []string
	w := &MQTT5Handoff{instance: handoffInstance, js: js, routes: MQTT5HandoffRoutes{
		TenantIncarnation: handoffTenantIncarnation,
		Event: func(context.Context, messaging.Message) error {
			t.Fatal("disabled raw or malformed route reached the event writer")
			return nil
		},
		Terminal: func(_ context.Context, tenant string, msg messaging.Message, reason error) error {
			require.Equal(t, "acme", tenant)
			require.NotEmpty(t, msg.DedupID)
			if !restored {
				return errors.New("disposition destination unavailable")
			}
			decisions = append(decisions, reason.Error())
			return nil
		},
	}}
	subjects := []string{raw.Subject, "$DC." + handoffInstance + ".mqtt5q.events.acme.invalid"}
	for i := range subjects {
		restored = false
		msg, epoch := handoffPull(t, js, lane)
		require.Equal(t, subjects[i], msg.Subject)
		require.Error(t, w.settle(ctx, lane, epoch, msg))
		info, err := js.StreamInfo(raw.Stream)
		require.NoError(t, err)
		require.EqualValues(t, len(subjects)-i, info.State.Msgs)
		restored = true
		require.NoError(t, w.settle(ctx, lane, epoch, msg))
	}
	require.Equal(t, []string{errHandoffRawOff.Error(), errHandoffRoute.Error()}, decisions)
}
