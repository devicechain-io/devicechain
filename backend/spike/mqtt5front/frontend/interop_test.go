// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package frontend_test

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-mqtt5-frontend/frontend"
	"github.com/eclipse/paho.golang/paho"
	natsserver "github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

const previewTopic = "preview/device/request"

type previewAuth struct{}

func (previewAuth) Authorize(context.Context, string, []byte, string) (*frontend.Grant, error) {
	return &frontend.Grant{Pub: []string{"preview.device.*"}, Sub: []string{"preview.device.*"}}, nil
}

func startPreview(t *testing.T) (string, *nats.Conn, *frontend.Server) {
	t.Helper()
	broker, err := natsserver.NewServer(&natsserver.Options{
		Host: "127.0.0.1", Port: -1, JetStream: true, StoreDir: t.TempDir(),
	})
	require.NoError(t, err)
	go broker.Start()
	t.Cleanup(broker.WaitForShutdown)
	t.Cleanup(broker.Shutdown)
	require.True(t, broker.ReadyForConnections(5*time.Second))
	nc, err := nats.Connect(broker.ClientURL())
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	js, err := nc.JetStream()
	require.NoError(t, err)
	_, err = js.AddStream(&nats.StreamConfig{Name: "preview", Subjects: []string{"preview.device.*"}})
	require.NoError(t, err)
	addr, srv := servePreview(t, nc)
	return addr, nc, srv
}

func servePreview(t *testing.T, nc *nats.Conn) (string, *frontend.Server) {
	t.Helper()
	srv, err := frontend.New(frontend.DefaultConfig(), nc, previewAuth{})
	require.NoError(t, err)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(srv.Close)
	return ln.Addr().String(), srv
}

func previewClient(t *testing.T, addr, id string, props *paho.ConnectProperties, manualAck bool) (*paho.Client, <-chan *paho.Publish) {
	t.Helper()
	nc, err := net.DialTimeout("tcp", addr, 5*time.Second)
	require.NoError(t, err)
	t.Cleanup(func() { _ = nc.Close() })
	in := make(chan *paho.Publish, 16)
	c := paho.NewClient(paho.ClientConfig{
		Conn:                       nc,
		EnableManualAcknowledgment: manualAck,
		OnPublishReceived: []func(paho.PublishReceived) (bool, error){func(r paho.PublishReceived) (bool, error) {
			in <- r.Packet
			return true, nil
		}},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err = c.Connect(ctx, &paho.Connect{ClientID: id, KeepAlive: 30, CleanStart: true, Properties: props})
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Disconnect(&paho.Disconnect{}) })
	return c, in
}

func previewSubscribe(t *testing.T, c *paho.Client, topic string, qos byte, noLocal bool, props *paho.SubscribeProperties) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ack, err := c.Subscribe(ctx, &paho.Subscribe{Properties: props, Subscriptions: []paho.SubscribeOptions{
		{Topic: topic, QoS: qos, NoLocal: noLocal},
	}})
	require.NoError(t, err)
	require.Equal(t, []byte{qos}, ack.Reasons)
}

func previewPublish(t *testing.T, c *paho.Client, topic, payload string, props *paho.PublishProperties) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ack, err := c.Publish(ctx, &paho.Publish{Topic: topic, Payload: []byte(payload), QoS: 1, Properties: props})
	require.NoError(t, err)
	require.Equal(t, byte(0), ack.ReasonCode)
}

func receivePreview(t *testing.T, in <-chan *paho.Publish) *paho.Publish {
	t.Helper()
	select {
	case p := <-in:
		return p
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for downlink")
		return nil
	}
}

func TestPreviewNoLocal(t *testing.T) {
	addr, _, _ := startPreview(t)
	self, selfIn := previewClient(t, addr, "device", nil, false)
	peer, peerIn := previewClient(t, addr, "device:peer", nil, false)
	previewSubscribe(t, self, previewTopic, 0, true, nil)
	previewSubscribe(t, peer, previewTopic, 0, false, nil)
	previewPublish(t, self, previewTopic, "from this connection", nil)
	require.Equal(t, "from this connection", string(receivePreview(t, peerIn).Payload))
	previewPublish(t, peer, previewTopic, "from another connection", nil)
	require.Equal(t, "from another connection", string(receivePreview(t, selfIn).Payload))
	require.Equal(t, "from another connection", string(receivePreview(t, peerIn).Payload))
}

func TestPreviewNoLocalSameClientIDAcrossListeners(t *testing.T) {
	first, nc, _ := startPreview(t)
	second, _ := servePreview(t, nc)
	publisher, _ := previewClient(t, first, "device", nil, false)
	subscriber, in := previewClient(t, second, "device", nil, false)
	peer, _ := previewClient(t, first, "device:peer", nil, false)
	previewSubscribe(t, subscriber, previewTopic, 0, true, nil)
	previewPublish(t, publisher, previewTopic, "same client ID", nil)
	previewPublish(t, peer, previewTopic, "different client ID", nil)
	require.Equal(t, "different client ID", string(receivePreview(t, in).Payload))
}

func TestPreviewRequestResponseProperties(t *testing.T) {
	addr, _, _ := startPreview(t)
	sender, replies := previewClient(t, addr, "sender", nil, false)
	receiver, requests := previewClient(t, addr, "receiver", nil, false)
	replyTopic := "preview/device/reply"
	previewSubscribe(t, receiver, previewTopic, 0, false, nil)
	previewSubscribe(t, sender, replyTopic, 0, false, nil)
	format := byte(0)
	props := &paho.PublishProperties{
		ResponseTopic:   replyTopic,
		CorrelationData: []byte{0xff, 0, '\r', '\n'},
		ContentType:     "application/octet-stream",
		PayloadFormat:   &format,
		User:            paho.UserProperties{{Key: "tag", Value: "first\r\nline"}, {Key: "tag", Value: "second"}},
	}
	previewPublish(t, sender, previewTopic, "request", props)
	request := receivePreview(t, requests)
	require.Equal(t, props, request.Properties)
	previewPublish(t, receiver, request.Properties.ResponseTopic, "response",
		&paho.PublishProperties{CorrelationData: request.Properties.CorrelationData})
	reply := receivePreview(t, replies)
	require.Equal(t, "response", string(reply.Payload))
	require.Equal(t, props.CorrelationData, reply.Properties.CorrelationData)
}

func TestPreviewSubscriptionIdentifier(t *testing.T) {
	addr, _, _ := startPreview(t)
	identified, identifiedIn := previewClient(t, addr, "identified", nil, false)
	plain, plainIn := previewClient(t, addr, "plain", nil, false)
	id := 410
	previewSubscribe(t, identified, "preview/device/+", 0, false, &paho.SubscribeProperties{SubscriptionIdentifier: &id})
	previewSubscribe(t, plain, previewTopic, 0, false, nil)
	previewPublish(t, plain, previewTopic, "identified", nil)
	require.Equal(t, &id, receivePreview(t, identifiedIn).Properties.SubscriptionIdentifier)
	require.Nil(t, receivePreview(t, plainIn).Properties.SubscriptionIdentifier)
}

func TestPreviewMaximumPacketSize(t *testing.T) {
	addr, nc, srv := startPreview(t)
	maximum := uint32(129)
	small, smallIn := previewClient(t, addr, "small", &paho.ConnectProperties{MaximumPacketSize: &maximum}, false)
	large, largeIn := previewClient(t, addr, "large", nil, false)
	previewSubscribe(t, small, previewTopic, 0, false, nil)
	previewSubscribe(t, large, previewTopic, 0, false, nil)
	subject := strings.ReplaceAll(previewTopic, "/", ".")
	// The first packet fits exactly, the second needs a two-byte Remaining Length.
	for _, size := range []int{102, 103, 5} {
		require.NoError(t, nc.Publish(subject, []byte(strings.Repeat("x", size))))
	}
	require.Len(t, receivePreview(t, smallIn).Payload, 102)
	require.Len(t, receivePreview(t, smallIn).Payload, 5)
	for _, size := range []int{102, 103, 5} {
		require.Len(t, receivePreview(t, largeIn).Payload, size)
	}
	require.EqualValues(t, 1, srv.Stats.DownlinkTooLarge.Load())
}

func TestPreviewReceiveMaximum(t *testing.T) {
	addr, nc, _ := startPreview(t)
	maximum := uint16(1)
	dev, in := previewClient(t, addr, "device", &paho.ConnectProperties{ReceiveMaximum: &maximum}, true)
	previewSubscribe(t, dev, previewTopic, 1, false, nil)
	previewSubscribe(t, dev, "preview/device/second", 1, false, nil)
	previewSubscribe(t, dev, "preview/device/marker", 0, false, nil)
	subject := strings.ReplaceAll(previewTopic, "/", ".")
	require.NoError(t, nc.Publish(subject, []byte("first")))
	first := receivePreview(t, in)
	require.Equal(t, byte(1), first.QoS)
	require.Equal(t, "first", string(first.Payload))
	require.NoError(t, nc.Publish("preview.device.second", []byte("second")))
	require.NoError(t, nc.Publish("preview.device.marker", []byte("qos 0 still flows")))
	marker := receivePreview(t, in)
	require.Equal(t, byte(0), marker.QoS)
	require.Equal(t, "qos 0 still flows", string(marker.Payload))
	select {
	case p := <-in:
		t.Fatalf("received %q with the only QoS 1 slot still in use", p.Payload)
	case <-time.After(300 * time.Millisecond):
	}
	require.NoError(t, dev.Ack(first))
	second := receivePreview(t, in)
	require.Equal(t, byte(1), second.QoS)
	require.Equal(t, "second", string(second.Payload))
	require.NotZero(t, second.PacketID)
	require.NoError(t, dev.Ack(second))
}
