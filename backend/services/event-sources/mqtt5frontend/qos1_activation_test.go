// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package frontend

import (
	"context"
	"io"
	"strconv"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/eclipse/paho.golang/packets"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestQoS1RetryAndWorkerCrashReachDownstreamOnce(t *testing.T) {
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

	// The append commits before its response is lost. The client sees no PUBACK.
	lostReply := &observedQueueJS{JetStreamContext: js, publish: func(msg *nats.Msg, opts ...nats.PubOpt) (*nats.PubAck, error) {
		if _, err := js.PublishMsg(msg, opts...); err != nil {
			return nil, err
		}
		return nil, nats.ErrTimeout
	}}
	grant := qos1Auth{Tenant: qos1Tenant, TenantIncarnation: qos1Stamp, Pub: []string{qos1Subject}}
	first, addr := qos1Listener(t, app, &qos1Queue{js: lostReply, generation: qos1Generation, handoffReady: qos1Healthy}, grant)
	require.NoError(t, first.probeRoute(t.Context(), qos1Probe))
	client := qos1Connect(t, addr, packets.ConnackSuccess)
	qos1Publish(t, client, 7, qos1Subject, "original")
	_, err = packets.ReadPacket(client)
	require.ErrorIs(t, err, io.EOF)
	first.Close()

	nextDelivery := func() (*nats.Conn, *nats.Msg) {
		conn, err := nats.Connect(broker.ClientURL())
		require.NoError(t, err)
		t.Cleanup(conn.Close)
		worker, err := conn.JetStream()
		require.NoError(t, err)
		sub, err := worker.PullSubscribe("", durable, nats.Bind(target.Stream, durable))
		require.NoError(t, err)
		got, err := sub.Fetch(1, nats.MaxWait(3*time.Second))
		require.NoError(t, err)
		return conn, got[0]
	}
	checkTenant := func(_ context.Context, tenant string, stamp time.Time) error {
		require.Equal(t, qos1Tenant, tenant)
		require.True(t, qos1Stamp.Equal(stamp))
		return nil
	}
	worker, initial := nextDelivery()
	meta, err := initial.Metadata()
	require.NoError(t, err)
	id := messaging.MQTT5QueueDeliveryID(qos1Tenant, qos1Generation, target.Lane, meta.Sequence.Stream)
	crash := &observedQueueJS{JetStreamContext: appJS, publish: func(msg *nats.Msg, opts ...nats.PubOpt) (*nats.PubAck, error) {
		_, err := appJS.PublishMsg(msg, opts...)
		require.NoError(t, err)
		worker.Close()
		return nil, context.Canceled
	}}
	require.ErrorIs(t, handoffQoS1(t.Context(), crash, qos1Instance, qos1Generation, target.Lane, initial, checkTenant), context.Canceled)

	// Reconnect to a fresh replica, which has no in-process retry state.
	second, addr := qos1Listener(t, app, &qos1Queue{js: js, generation: qos1Generation, handoffReady: qos1Healthy}, grant)
	require.NoError(t, second.probeRoute(t.Context(), qos1Probe))
	client = qos1Connect(t, addr, packets.ConnackSuccess)
	qos1Send(t, client, 7, qos1Subject, "original", true)
	qos1Ack(t, client, 7, packets.PubackSuccess)
	_, redelivery := nextDelivery()
	meta, err = redelivery.Metadata()
	require.NoError(t, err)
	require.EqualValues(t, 2, meta.NumDelivered)
	require.NoError(t, handoffQoS1(t.Context(), appJS, qos1Instance, qos1Generation, target.Lane, redelivery, checkTenant))

	// A further DUP after settlement also succeeds without creating a queue record.
	qos1Send(t, client, 7, qos1Subject, "original", true)
	qos1Ack(t, client, 7, packets.PubackSuccess)
	info, err := js.StreamInfo(target.Stream)
	require.NoError(t, err)
	require.EqualValues(t, 1, info.State.LastSeq)
	require.Zero(t, info.State.Msgs)
	info, err = appJS.StreamInfo(destination)
	require.NoError(t, err)
	require.EqualValues(t, 1, info.State.Msgs, "worker redelivery must reuse the first delivery ID")
	got, err := appJS.GetMsg(destination, 1)
	require.NoError(t, err)
	require.Equal(t, id, got.Header.Get(nats.MsgIdHdr))
	require.Equal(t, qos1Subject, got.Subject)
	require.Equal(t, "original", string(got.Data))
	accepted, ok := messaging.DevicePublishedAt(messaging.Message{AppendTime: got.Time,
		Headers: map[string]string{messaging.HeaderDeviceAcceptedAt: got.Header.Get(messaging.HeaderDeviceAcceptedAt)}})
	require.True(t, ok, "the copy states when the queue accepted the publish")
	require.True(t, accepted.Equal(meta.Timestamp), "stated %v, accepted %v, copied %v", accepted, meta.Timestamp, got.Time)
}

func qos1Healthy() bool { return true }

func TestManagedQoS1RequiresLiveHandoffCoverage(t *testing.T) {
	_, app := qos1Broker(t, true)
	_, preview := qos1Broker(t, true)
	src := qos1Topology(t, preview, 100, 1)
	dst, err := app.JetStream()
	require.NoError(t, err)
	for _, lane := range []messaging.MQTT5Lane{messaging.MQTT5LaneEvents, messaging.MQTT5LaneResponses, messaging.MQTT5LaneReports} {
		_, err := dst.AddStream(&nats.StreamConfig{Name: handoffDestination(qos1Instance, lane), Storage: nats.FileStorage,
			Subjects: []string{"destination." + lane.String()}})
		require.NoError(t, err)
	}
	cfg := DefaultConfig()
	cfg.Instance = qos1Instance
	srv, err := New(cfg, app, qos1Auth{})
	require.NoError(t, err)
	t.Cleanup(srv.Close)
	require.Error(t, srv.EnableQoS1(app, qos1Generation))
	require.NoError(t, srv.EnableQoS1(preview, qos1Generation))
	require.ErrorContains(t, srv.qos1.refresh(t.Context(), qos1Instance, false), "no current")

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		RunHandoff(ctx, src, dst, qos1Instance, qos1Generation, false, func(context.Context, string, time.Time) error {
			return nil
		})
	}()
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		require.NoError(c, srv.qos1.refresh(t.Context(), qos1Instance, false))
		require.NotNil(c, srv.qos1.currentSample())
	}, 5*time.Second, 25*time.Millisecond)
	_, err = handoffCoverage(t.Context(), src, qos1Instance, qos1Generation, true)
	require.ErrorContains(t, err, "no current")

	cancel()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("handoff worker did not stop")
	}
	require.Eventually(t, func() bool {
		_, err := handoffCoverage(t.Context(), src, qos1Instance, qos1Generation, false)
		return err != nil
	}, 8*time.Second, 50*time.Millisecond, "the dead worker's heartbeat cannot keep QoS 1 ready")
}

func TestQoS1TenantCapacityAcrossDevices(t *testing.T) {
	_, app := qos1Broker(t, false)
	_, preview := qos1Broker(t, true)
	js := qos1Topology(t, preview, 100, 1)
	queue := &qos1Queue{js: js, generation: qos1Generation, handoffReady: qos1Healthy}
	otherDevice := messaging.DeviceEventsSubject(qos1Instance, qos1Tenant, "another")
	otherTenant := messaging.DeviceEventsSubject(qos1Instance, "other", "sensor")
	grant := qos1Auth{Tenant: qos1Tenant, TenantIncarnation: qos1Stamp, Pub: []string{qos1Subject, otherDevice}}
	srv, addr := qos1Listener(t, app, queue, grant)
	require.NoError(t, srv.probeRoute(t.Context(), qos1Probe))
	first := qos1Connect(t, addr, packets.ConnackSuccess)
	second := qos1ConnectDevice(t, addr, qos1Tenant, "another", packets.ConnackSuccess, 1)
	for i := range messaging.MQTT5TenantQueueMaxMsgs {
		socket, subject := first, qos1Subject
		if i%2 == 1 {
			socket, subject = second, otherDevice
		}
		qos1Publish(t, socket, uint16(i+1), subject, strconv.FormatInt(i, 10))
		qos1Ack(t, socket, uint16(i+1), packets.PubackSuccess)
	}
	qos1Publish(t, first, 100, qos1Subject, "over tenant capacity")
	qos1Ack(t, first, 100, packets.PubackQuotaExceeded)
	require.EqualValues(t, 1, srv.Stats.QoS1QuotaRefused.Load())

	// Another tenant can still append in the same lane.
	other, addr := qos1Listener(t, app, queue, qos1Auth{Tenant: "other", TenantIncarnation: qos1Stamp, Pub: []string{otherTenant}})
	require.NoError(t, other.probeRoute(t.Context(), qos1Probe))
	client := qos1ConnectDevice(t, addr, "other", "sensor", packets.ConnackSuccess, 1)
	qos1Publish(t, client, 1, otherTenant, "accepted")
	qos1Ack(t, client, 1, packets.PubackSuccess)
	info, err := js.StreamInfo(qos1Target(t, qos1Subject).Stream)
	require.NoError(t, err)
	require.EqualValues(t, messaging.MQTT5TenantQueueMaxMsgs+1, info.State.Msgs)
}

func TestQoS1AdvertisementRequiresCompatibleMembership(t *testing.T) {
	_, app := qos1Broker(t, true)
	_, preview := qos1Broker(t, true)
	js := qos1Topology(t, preview, 100, 1)
	queue := &qos1Queue{js: js, generation: qos1Generation, handoffReady: qos1Healthy}
	grant := qos1Auth{Tenant: qos1Tenant, TenantIncarnation: qos1Stamp, Pub: []string{qos1Subject}}
	srv, addr := qos1Listener(t, app, queue, grant)
	locks := messaging.KvStreamName(messaging.LockBucketName(qos1Instance))
	members := messaging.MQTT5MemberSubject(qos1Instance, "*")
	_, err := srv.js.AddStream(&nats.StreamConfig{Name: locks, Subjects: []string{members},
		MaxAge: time.Minute, Discard: nats.DiscardNew, Storage: nats.FileStorage})
	require.NoError(t, err)
	srv.member = qos1MemberPrefix + "upgraded"
	_, err = srv.js.Publish(messaging.MQTT5MemberSubject(qos1Instance, srv.member), []byte("1"))
	require.NoError(t, err)
	old, err := srv.js.Publish(messaging.MQTT5MemberSubject(qos1Instance, "v115"), []byte("1"))
	require.NoError(t, err)
	require.NoError(t, srv.probeRoute(t.Context(), qos1Probe))
	until := time.Now().Add(time.Minute)
	srv.refreshQoS1Fleet(t.Context(), until)
	client := qos1ConnectDevice(t, addr, qos1Tenant, "sensor", packets.ConnackSuccess, 0)
	qos1Publish(t, client, 1, qos1Subject, "must be refused")
	cp, err := packets.ReadPacket(client)
	require.NoError(t, err)
	require.Equal(t, byte(packets.DisconnectQoSNotSupported), cp.Content.(*packets.Disconnect).ReasonCode)

	require.NoError(t, srv.js.DeleteMsg(locks, old.Sequence))
	srv.refreshQoS1Fleet(t.Context(), until)
	qos1Connect(t, addr, packets.ConnackSuccess)
	srv.refreshQoS1Fleet(t.Context(), time.Now())
	qos1ConnectDevice(t, addr, qos1Tenant, "sensor", packets.ConnackSuccess, 0)
}
