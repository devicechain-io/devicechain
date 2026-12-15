// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package frontend

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/eclipse/paho.golang/packets"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

func TestHandoffRequiresValidDownstreamPubAckBeforeSettlement(t *testing.T) {
	_, preview := qos1Broker(t, true)
	js := qos1Topology(t, preview, 100, 1)
	target := qos1Target(t, qos1Subject)
	reader := messaging.MQTT5QueueReaderConfig(qos1Instance, qos1Generation, target.Lane)
	reader.AckWait = 150 * time.Millisecond
	_, err := js.UpdateConsumer(target.Stream, reader)
	require.NoError(t, err)
	sub, err := js.PullSubscribe("", reader.Durable, nats.Bind(target.Stream, reader.Durable))
	require.NoError(t, err)

	record := nats.NewMsg(messaging.MQTT5QueueAppendSubject(qos1Instance, target.Lane, qos1Tenant))
	record.Header.Set(messaging.MQTT5HeaderOriginalSubject, qos1Subject)
	record.Header.Set(messaging.MQTT5HeaderTenantIncarnation, qos1Stamp.Format(time.RFC3339Nano))
	stored, err := js.PublishMsg(record)
	require.NoError(t, err)

	current := func(context.Context, string, time.Time) error { return nil }
	destination := messaging.StreamName(qos1Instance, streams.DeviceEventsCapture)
	for i, ack := range []*nats.PubAck{
		nil,
		{Stream: target.Stream, Sequence: 1},
		{Stream: destination, Sequence: 0},
		{Stream: destination, Sequence: 1},
	} {
		msgs, err := sub.Fetch(1, nats.MaxWait(3*time.Second))
		require.NoError(t, err)
		meta, err := msgs[0].Metadata()
		require.NoError(t, err)
		require.Equal(t, stored.Sequence, meta.Sequence.Stream)
		require.EqualValues(t, i+1, meta.NumDelivered)
		dst := &observedQueueJS{publish: func(*nats.Msg, ...nats.PubOpt) (*nats.PubAck, error) {
			return ack, nil
		}}
		err = handoffQoS1(t.Context(), dst, qos1Instance, qos1Generation, target.Lane, msgs[0], current)
		if i < 3 {
			require.ErrorContains(t, err, "downstream storage confirmation", "ack %+v", ack)
			info, err := js.ConsumerInfo(target.Stream, reader.Durable)
			require.NoError(t, err)
			require.Equal(t, 1, info.NumAckPending)
		} else {
			require.NoError(t, err)
		}
	}
	info, err := js.StreamInfo(target.Stream)
	require.NoError(t, err)
	require.Zero(t, info.State.Msgs)
}

// A record whose tenant is gone, or was recreated since the record was accepted, can never
// be delivered. Left unacknowledged it would hold its tenant's share of the queue for ever
// (WorkQueue retention, no age limit), so the worker acknowledges it without publishing.
// Records of the current incarnation on the same subject are untouched, and an
// indeterminate lookup leaves its record queued for redelivery.
func TestQoS1StaleIncarnationRecordsDrainWithoutDownstream(t *testing.T) {
	_, app := qos1Broker(t, true)
	broker, preview := qos1Broker(t, true)
	js := qos1Topology(t, preview, 100, 1)
	appJS, err := app.JetStream()
	require.NoError(t, err)
	destination := messaging.StreamName(qos1Instance, streams.DeviceEventsCapture)
	_, err = appJS.AddStream(&nats.StreamConfig{Name: destination, Subjects: []string{qos1Subject}, Storage: nats.FileStorage})
	require.NoError(t, err)
	target := qos1Target(t, qos1Subject)
	durable := messaging.MQTT5QueueDurable(qos1Instance, qos1Generation, target.Lane)
	reader := messaging.MQTT5QueueReaderConfig(qos1Instance, qos1Generation, target.Lane)
	reader.AckWait = 150 * time.Millisecond
	_, err = js.UpdateConsumer(target.Stream, reader)
	require.NoError(t, err)

	// The previous incarnation fills the tenant's share of the lane.
	queue := &qos1Queue{js: js, generation: qos1Generation, handoffReady: qos1Healthy}
	old, addr := qos1Listener(t, app, queue, qos1Auth{Tenant: qos1Tenant, TenantIncarnation: qos1Stamp, Pub: []string{qos1Subject}})
	require.NoError(t, old.probeRoute(t.Context(), qos1Probe))
	client := qos1Connect(t, addr, packets.ConnackSuccess)
	for i := range messaging.MQTT5TenantQueueMaxMsgs {
		qos1Publish(t, client, uint16(i+1), qos1Subject, "old "+strconv.FormatInt(i, 10))
		qos1Ack(t, client, uint16(i+1), packets.PubackSuccess)
	}
	qos1Publish(t, client, 100, qos1Subject, "over tenant capacity")
	qos1Ack(t, client, 100, packets.PubackQuotaExceeded)

	conn, err := nats.Connect(broker.ClientURL())
	require.NoError(t, err)
	t.Cleanup(conn.Close)
	worker, err := conn.JetStream()
	require.NoError(t, err)
	sub, err := worker.PullSubscribe("", durable, nats.Bind(target.Stream, durable))
	require.NoError(t, err)
	next := func() *nats.Msg {
		got, err := sub.Fetch(1, nats.MaxWait(3*time.Second))
		require.NoError(t, err)
		return got[0]
	}
	recreated := qos1Stamp.Add(time.Hour)
	check := func(_ context.Context, tenant string, stamp time.Time) error {
		require.Equal(t, qos1Tenant, tenant)
		if stamp.Equal(recreated) {
			return nil
		}
		return fmt.Errorf("%w: recreated", ErrStaleTenantIncarnation)
	}

	// An indeterminate answer first: the record stays queued and is delivered again.
	first := next()
	firstMeta, err := first.Metadata()
	require.NoError(t, err)
	down := errors.New("user-management unreachable")
	require.ErrorIs(t, handoffQoS1(t.Context(), appJS, qos1Instance, qos1Generation, target.Lane, first,
		func(context.Context, string, time.Time) error { return down }), down)

	// Then the definite answer, for every record of the old incarnation.
	redelivered := false
	for settled := 0; settled < int(messaging.MQTT5TenantQueueMaxMsgs); settled++ {
		msg := next()
		meta, err := msg.Metadata()
		require.NoError(t, err)
		if meta.Sequence.Stream == firstMeta.Sequence.Stream {
			require.EqualValues(t, 2, meta.NumDelivered)
			redelivered = true
		}
		require.NoError(t, handoffQoS1(t.Context(), appJS, qos1Instance, qos1Generation, target.Lane, msg, check))
	}
	require.True(t, redelivered, "an indeterminate lookup must not settle the record")
	info, err := js.StreamInfo(target.Stream)
	require.NoError(t, err)
	require.Zero(t, info.State.Msgs, "stale records must be acknowledged")
	info, err = appJS.StreamInfo(destination)
	require.NoError(t, err)
	require.Zero(t, info.State.Msgs, "stale records must not reach downstream")

	// The recreated tenant has its capacity back, and its record on the same subject is
	// delivered even with a stale one of the old incarnation queued ahead of it.
	client = qos1Connect(t, addr, packets.ConnackSuccess)
	qos1Publish(t, client, 1, qos1Subject, "old again")
	qos1Ack(t, client, 1, packets.PubackSuccess)
	current, addr := qos1Listener(t, app, queue, qos1Auth{Tenant: qos1Tenant, TenantIncarnation: recreated, Pub: []string{qos1Subject}})
	require.NoError(t, current.probeRoute(t.Context(), qos1Probe))
	fresh := qos1Connect(t, addr, packets.ConnackSuccess)
	qos1Publish(t, fresh, 1, qos1Subject, "current")
	qos1Ack(t, fresh, 1, packets.PubackSuccess)
	require.NoError(t, handoffQoS1(t.Context(), appJS, qos1Instance, qos1Generation, target.Lane, next(), check))
	require.NoError(t, handoffQoS1(t.Context(), appJS, qos1Instance, qos1Generation, target.Lane, next(), check))
	info, err = js.StreamInfo(target.Stream)
	require.NoError(t, err)
	require.Zero(t, info.State.Msgs)
	info, err = appJS.StreamInfo(destination)
	require.NoError(t, err)
	require.EqualValues(t, 1, info.State.Msgs)
	got, err := appJS.GetMsg(destination, 1)
	require.NoError(t, err)
	require.Equal(t, "current", string(got.Data))
}

// A record that fails validation is never settled, whatever the tenant lookup would say:
// the lookup is not even asked.
func TestQoS1MalformedRecordIsNotSettledAsStale(t *testing.T) {
	broker, preview := qos1Broker(t, true)
	js := qos1Topology(t, preview, 100, 1)
	target := qos1Target(t, qos1Subject)
	durable := messaging.MQTT5QueueDurable(qos1Instance, qos1Generation, target.Lane)
	reader := messaging.MQTT5QueueReaderConfig(qos1Instance, qos1Generation, target.Lane)
	reader.AckWait = 150 * time.Millisecond
	_, err := js.UpdateConsumer(target.Stream, reader)
	require.NoError(t, err)
	record := nats.NewMsg(messaging.MQTT5QueueAppendSubject(qos1Instance, target.Lane, qos1Tenant))
	record.Header.Set(messaging.MQTT5HeaderOriginalSubject, qos1Subject)
	record.Data = []byte("no incarnation")
	_, err = js.PublishMsg(record)
	require.NoError(t, err)

	conn, err := nats.Connect(broker.ClientURL())
	require.NoError(t, err)
	t.Cleanup(conn.Close)
	worker, err := conn.JetStream()
	require.NoError(t, err)
	sub, err := worker.PullSubscribe("", durable, nats.Bind(target.Stream, durable))
	require.NoError(t, err)
	got, err := sub.Fetch(1, nats.MaxWait(3*time.Second))
	require.NoError(t, err)
	err = handoffQoS1(t.Context(), nil, qos1Instance, qos1Generation, target.Lane, got[0],
		func(context.Context, string, time.Time) error {
			t.Fatal("a malformed record reached the tenant lookup")
			return nil
		})
	require.ErrorContains(t, err, "without a tenant incarnation")
	got, err = sub.Fetch(1, nats.MaxWait(3*time.Second))
	require.NoError(t, err)
	meta, err := got[0].Metadata()
	require.NoError(t, err)
	require.EqualValues(t, 2, meta.NumDelivered)
}
