// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	natsserver "github.com/nats-io/nats-server/v2/server"
	nats "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"

	mscfg "github.com/devicechain-io/dc-microservice/config"
	core "github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/streams"
	dctest "github.com/devicechain-io/dc-microservice/test"
)

// A device's QoS 1 command response, with the fail-closed store in force, reaches the
// command-responses stream's consumer ONCE, and it is the copy the store holds: the direct copy
// the broker put in the stream is skipped by the consumer (core does that for every reader of
// a direct stream), and the forwarder publishes the store copy there in its place, under the
// store's dedup id and without the gateway's header.
//
// GUARD: kills a forwarder that does not forward (the consumer would read nothing: the direct
// copy is skipped), one that forwards to the wrong subject (the device would not be the
// responder), and a consumer that reads both copies.
func TestACommandResponseReachesItsConsumerOnceFromTheStore(t *testing.T) {
	forwardsOnceFromTheStore(t, streams.CommandResponses, messaging.MqttFailClosedResponses, "command-delivery", "dev-1", `{"commandToken":"c1"}`)
}

// The same for a device report, on both topics a replaced device's unit may use. The consumer
// decides from the message whether the outgoing unit can have sent it, so the copy must say when
// the store accepted the publish, and a subject that names the unit must be forwarded at all.
func TestADeviceReportReachesItsConsumerOnceFromTheStore(t *testing.T) {
	for _, segment := range []string{"dev-1", "dev-1~42"} {
		t.Run(segment, func(t *testing.T) {
			msg := forwardsOnceFromTheStore(t, streams.DeviceReports, messaging.MqttFailClosedReports, "device-management", segment, `{"v":1}`)
			accepted, ok := messaging.DevicePublishedAt(msg)
			require.True(t, ok, "headers %v", msg.Headers)
			require.True(t, accepted.Before(msg.AppendTime), "accepted %v, forwarded %v", accepted, msg.AppendTime)
			require.WithinDuration(t, msg.AppendTime, accepted, time.Minute)
		})
	}
}

func forwardsOnceFromTheStore(t *testing.T, suffix string, kind messaging.MqttFailClosedKind, area, segment, body string) messaging.Message {
	t.Helper()
	srv, err := natsserver.NewServer(&natsserver.Options{Host: "127.0.0.1", Port: -1, JetStream: true,
		StoreDir: dctest.JetStreamStoreDir(t), NoLog: true, NoSigs: true,
		MQTT: natsserver.MQTTOpts{Host: "127.0.0.1", Port: -1}})
	require.NoError(t, err)
	go srv.Start()
	require.True(t, srv.ReadyForConnections(15*time.Second))
	t.Cleanup(srv.Shutdown)
	mqttPort := dctest.MQTTPort(t, srv)
	u, err := url.Parse(srv.ClientURL())
	require.NoError(t, err)
	port, err := strconv.Atoi(u.Port())
	require.NoError(t, err)

	manager := func(area string, oncreate func(*messaging.NatsManager) error) *messaging.NatsManager {
		ms := &core.Microservice{InstanceId: e2eInstance, FunctionalArea: area, Readiness: core.NewReadinessGate()}
		ms.InstanceConfiguration.Infrastructure.Nats = mscfg.NatsConfiguration{Hostname: u.Hostname(),
			Port: uint32(port), MqttFailClosed: true}
		ms.InstanceConfiguration.ApplyDefaults()
		ms.Readiness.MarkReadyWithoutAuthSurface()
		n := messaging.NewNatsManager(ms, core.NewNoOpLifecycleCallbacks(), oncreate)
		n.RecordMaxDeliveries(func(*messaging.NatsManager) (messaging.MaxDeliveryFunc, error) {
			return func(context.Context, messaging.MaxDelivery) (messaging.MaxDeliveryOutcome, error) {
				return messaging.MaxDeliveryLettered, nil
			}, nil
		})
		require.NoError(t, n.Initialize(context.Background()))
		require.NoError(t, n.Start(context.Background()))
		t.Cleanup(func() { _ = n.Stop(context.Background()) })
		return n
	}
	var writer messaging.MessageWriter
	// The from marks are recorded on the pass after the one that creates the durables, once
	// they have settled (0 here); until then the consumer would read the direct copy as well.
	messaging.SetMqttFailClosedFromSettleForTesting(t, 0)
	es := manager("event-sources", func(n *messaging.NatsManager) error {
		for i := 0; i < 2; i++ {
			if _, err := n.ReconcileMqttFailClosed(context.Background()); err != nil {
				return err
			}
		}
		w, err := n.NewWriter(suffix)
		writer = w
		return err
	})
	var responses messaging.MessageReader
	manager(area, func(n *messaging.NatsManager) error {
		r, err := n.NewReader(suffix)
		responses = r
		return err
	})

	r, err := es.NewMqttMessageStoreReader(kind)
	require.NoError(t, err)
	t.Cleanup(r.Close)
	f := NewStoreForwarder(nil, suffix, r, writer)
	f.Start()
	t.Cleanup(func() { f.Stop(context.Background()) })

	clientID, err := messaging.DeviceClientID(e2eInstance, e2eTenant, "dev-1")
	require.NoError(t, err)
	c := mqtt.NewClient(mqtt.NewClientOptions().AddBroker(fmt.Sprintf("tcp://127.0.0.1:%d", mqttPort)).
		SetClientID(clientID).SetConnectTimeout(5 * time.Second))
	tok := c.Connect()
	require.True(t, tok.WaitTimeout(10*time.Second))
	require.NoError(t, tok.Error())
	t.Cleanup(func() { c.Disconnect(100) })
	pub := c.Publish(fmt.Sprintf("%s/%s/%s/%s", e2eInstance, e2eTenant, suffix, segment), 1, false, body)
	require.True(t, pub.WaitTimeout(10*time.Second))
	require.NoError(t, pub.Error())

	read := func(d time.Duration) (messaging.Message, error) {
		ctx, cancel := context.WithTimeout(context.Background(), d)
		defer cancel()
		return responses.ReadMessage(ctx)
	}
	msg, err := read(15 * time.Second)
	require.NoError(t, err, "the publish never reached its consumer")
	require.Equal(t, body, string(msg.Value))
	device, ok := messaging.ParseDeviceFromScopedSubject(msg.Subject, suffix)
	require.True(t, ok)
	require.Equal(t, segment, device, "the responder is the device the broker authorized")
	_, gateway := msg.Headers["Nmqtt-Pub"]
	require.False(t, gateway, "the consumer read the direct copy, not the store's")
	require.True(t, strings.HasPrefix(msg.Headers[nats.MsgIdHdr], e2eTenant+".m"), "no store dedup id: %v", msg.Headers)
	require.NoError(t, msg.Ack())
	_, err = read(2 * time.Second)
	require.ErrorIs(t, err, io.EOF, "the consumer read the publish twice")
	return msg
}
