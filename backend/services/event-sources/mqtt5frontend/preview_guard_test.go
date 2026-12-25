// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package frontend_test

import (
	"context"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-sources/mqtt5frontend"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/eclipse/paho.golang/packets"
	"github.com/eclipse/paho.golang/paho"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

func readControl(t *testing.T, nc net.Conn, typ byte) *packets.ControlPacket {
	t.Helper()
	cp, err := packets.ReadPacket(nc)
	require.NoError(t, err)
	require.Equal(t, typ, cp.Type)
	return cp
}

func rawPreviewConnect(t *testing.T, addr string, configure func(*packets.Connect)) (net.Conn, *packets.Connack) {
	t.Helper()
	nc, err := net.DialTimeout("tcp", addr, 5*time.Second)
	require.NoError(t, err)
	t.Cleanup(func() { _ = nc.Close() })
	require.NoError(t, nc.SetDeadline(time.Now().Add(5*time.Second)))
	cp := packets.NewControlPacket(packets.CONNECT)
	p := cp.Content.(*packets.Connect)
	p.ClientID, p.KeepAlive, p.CleanStart = "raw", 30, true
	if configure != nil {
		configure(p)
	}
	_, err = cp.WriteTo(nc)
	require.NoError(t, err)
	return nc, readControl(t, nc, packets.CONNACK).Content.(*packets.Connack)
}

func TestPreviewConnectRefusals(t *testing.T) {
	addr, _, _ := startPreview(t)
	t.Run("Will", func(t *testing.T) {
		_, ack := rawPreviewConnect(t, addr, func(p *packets.Connect) {
			p.WillFlag, p.WillTopic, p.WillMessage = true, previewTopic, []byte("offline")
			p.WillProperties = &packets.Properties{}
		})
		require.Equal(t, byte(0x83), ack.ReasonCode)
		require.NotEmpty(t, ack.Properties.ReasonString)
	})
	t.Run("certificate", func(t *testing.T) {
		_, ack := rawPreviewConnect(t, addr, func(p *packets.Connect) {
			p.UsernameFlag, p.Username = true, "acme:@x509"
		})
		require.Equal(t, byte(0x87), ack.ReasonCode)
	})
	t.Run("enhanced auth", func(t *testing.T) {
		_, ack := rawPreviewConnect(t, addr, func(p *packets.Connect) {
			p.Properties.AuthMethod = "example"
		})
		require.Equal(t, byte(0x8c), ack.ReasonCode)
	})
	t.Run("persistent session", func(t *testing.T) {
		expiry := uint32(3600)
		_, ack := rawPreviewConnect(t, addr, func(p *packets.Connect) {
			p.CleanStart = false
			p.Properties.SessionExpiryInterval = &expiry
		})
		require.Zero(t, ack.ReasonCode)
		require.False(t, ack.SessionPresent)
		require.NotNil(t, ack.Properties.SessionExpiryInterval)
		require.Zero(t, *ack.Properties.SessionExpiryInterval)
	})
}

func TestPreviewUnsupportedPublishAndSharedSubscription(t *testing.T) {
	addr, _, _ := startPreview(t)
	for _, tc := range []struct {
		name string
		edit func(*packets.Publish)
		code byte
	}{
		{"QoS 2", func(p *packets.Publish) { p.QoS, p.PacketID = 2, 1 }, 0x9b},
		{"retain", func(p *packets.Publish) { p.Retain = true }, 0x9a},
		{"alias", func(p *packets.Publish) { alias := uint16(1); p.Properties.TopicAlias = &alias }, 0x94},
	} {
		t.Run(tc.name, func(t *testing.T) {
			nc, ack := rawPreviewConnect(t, addr, nil)
			require.Zero(t, ack.ReasonCode)
			cp := packets.NewControlPacket(packets.PUBLISH)
			p := cp.Content.(*packets.Publish)
			p.Topic = previewTopic
			tc.edit(p)
			_, err := cp.WriteTo(nc)
			require.NoError(t, err)
			d := readControl(t, nc, packets.DISCONNECT).Content.(*packets.Disconnect)
			require.Equal(t, tc.code, d.ReasonCode)
		})
	}
	nc, ack := rawPreviewConnect(t, addr, nil)
	require.Zero(t, ack.ReasonCode)
	cp := packets.NewControlPacket(packets.SUBSCRIBE)
	sub := cp.Content.(*packets.Subscribe)
	sub.PacketID = 1
	sub.Subscriptions = []packets.SubOptions{{Topic: "$share/group/" + previewTopic}}
	_, err := cp.WriteTo(nc)
	require.NoError(t, err)
	reasons := readControl(t, nc, packets.SUBACK).Content.(*packets.Suback).Reasons
	require.Equal(t, []byte{0x9e}, reasons)
}

func TestPreviewSubscriptionCap(t *testing.T) {
	addr, _, _ := startPreview(t)
	dev, _ := previewClient(t, addr, "device", nil, false)
	for i := range 32 {
		previewSubscribe(t, dev, fmt.Sprintf("preview/device/sub-%d", i), 0, false, nil)
	}
	previewSubscribe(t, dev, "preview/device/sub-0", 1, true, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ack, err := dev.Subscribe(ctx, &paho.Subscribe{Subscriptions: []paho.SubscribeOptions{{Topic: previewTopic}}})
	require.Error(t, err)
	require.NotNil(t, ack)
	require.Equal(t, []byte{0x97}, ack.Reasons)
	_, err = dev.Unsubscribe(ctx, &paho.Unsubscribe{Topics: []string{"preview/device/sub-0"}})
	require.NoError(t, err)
	previewSubscribe(t, dev, previewTopic, 0, false, nil)
}

func TestPreviewBoundsUnauthenticatedSockets(t *testing.T) {
	addr, _, srv := startPreview(t)
	for i := range 100 {
		dialer := net.Dialer{Timeout: time.Second, LocalAddr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, byte(2+i/8))}}
		nc, err := dialer.Dial("tcp", addr)
		require.NoError(t, err)
		t.Cleanup(func() { _ = nc.Close() })
	}
	require.Eventually(t, func() bool {
		return srv.Stats.ConnectionLimit.Load() > 0
	}, time.Second, 10*time.Millisecond)
	require.LessOrEqual(t, srv.Connections(), 64)
}

type deadlineAuthorizer struct {
	remaining chan time.Duration
}

func (a deadlineAuthorizer) Authorize(ctx context.Context, _ string, _ []byte, _ string) (*frontend.Grant, error) {
	deadline, _ := ctx.Deadline()
	a.remaining <- time.Until(deadline)
	return nil, frontend.ErrNotAuthorized
}

func TestPreviewConnectDeadlineIncludesAuthorization(t *testing.T) {
	_, nc, _ := startPreview(t)
	cfg := frontend.DefaultConfig()
	cfg.ConnectTimeout = time.Second
	cfg.AuthTimeout = 10 * time.Second
	auth := deadlineAuthorizer{remaining: make(chan time.Duration, 1)}
	srv, err := frontend.New(cfg, nc, auth)
	require.NoError(t, err)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(srv.Close)

	_, ack := rawPreviewConnect(t, ln.Addr().String(), nil)
	require.Equal(t, byte(packets.ConnackNotAuthorized), ack.ReasonCode)
	remaining := <-auth.remaining
	require.Positive(t, remaining)
	require.LessOrEqual(t, remaining, cfg.ConnectTimeout)
}

func TestPreviewDisconnectsStalledDownlinkAcknowledgements(t *testing.T) {
	addr, nc, srv := startPreview(t)
	dev, in := previewClient(t, addr, "device", nil, true)
	previewSubscribe(t, dev, previewTopic, 1, false, nil)
	require.NoError(t, nc.Publish("preview.device.request", []byte("live downlink")))
	require.Equal(t, byte(1), receivePreview(t, in).QoS)
	select {
	case <-dev.Done():
		require.EqualValues(t, 1, srv.Stats.DownlinkAckDropped.Load())
	case <-time.After(6 * time.Second):
		t.Fatal("listener kept the stalled QoS 1 session open")
	}
}

func TestPreviewClosesSessionOnDownlinkQueueOverflow(t *testing.T) {
	addr, nc, srv := startPreview(t)
	dev, in := previewClient(t, addr, "device", &paho.ConnectProperties{ReceiveMaximum: new(uint16(1))}, true)
	previewSubscribe(t, dev, previewTopic, 1, false, nil)
	require.NoError(t, nc.Publish("preview.device.request", []byte("unacknowledged")))
	receivePreview(t, in)
	// Each message fits the NATS pending limit, but two exceed the MQTT queue's byte cap.
	for i := range 2 {
		require.NoError(t, nc.Publish("preview.device.request", []byte(strings.Repeat("a", 80<<10))))
		require.NoError(t, nc.FlushTimeout(time.Second))
		if i == 0 {
			time.Sleep(20 * time.Millisecond)
		}
	}
	select {
	case <-dev.Done():
		require.EqualValues(t, 1, srv.Stats.DownlinkQueueFull.Load())
	case <-time.After(2 * time.Second):
		t.Fatal("downlink overflow left the session open")
	}
}

func TestPreviewClosesSessionOnBrokerPendingDrop(t *testing.T) {
	addr, nc, _ := startPreview(t)
	dropped := make(chan error, 1)
	nc.SetErrorHandler(func(_ *nats.Conn, _ *nats.Subscription, err error) {
		select {
		case dropped <- err:
		default:
		}
	})
	dev, _ := previewClient(t, addr, "device", nil, false)
	previewSubscribe(t, dev, previewTopic, 1, false, nil)
	// One oversized pending delivery is dropped by NATS before MQTT sees it.
	require.NoError(t, nc.Publish("preview.device.request", make([]byte, 192<<10)))
	select {
	case err := <-dropped:
		require.ErrorIs(t, err, nats.ErrSlowConsumer)
	case <-time.After(time.Second):
		t.Fatal("NATS did not signal the pending-limit drop")
	}
	select {
	case <-dev.Done():
	case <-time.After(time.Second):
		t.Fatal("the subscription's session remained open after delivery was dropped")
	}
}

func TestPreviewKickEndsMatchingLiveSessionsBeforeReply(t *testing.T) {
	addr, _, srv := startPreview(t)
	a, _ := previewClient(t, addr, "inst-1:acme:sensor-1", nil, false)
	b, _ := previewClient(t, addr, "inst-1:acme:sensor-1:another", nil, false)
	other, _ := previewClient(t, addr, "inst-1:acme:sensor-2", nil, false)
	n := srv.KickDevices("inst-1", messaging.SessionKickRequest{Tenant: "acme",
		Tokens: []string{"sensor-1"}, Reason: messaging.SessionKickCredentialChanged})
	require.Equal(t, 2, n)
	require.Eventually(t, func() bool { return srv.Connections() == 1 }, time.Second, 10*time.Millisecond)
	for _, done := range []<-chan struct{}{a.Done(), b.Done()} {
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("kicked session is still connected")
		}
	}
	select {
	case <-other.Done():
		t.Fatal("kick ended an unrelated session")
	default:
	}
}

type parkedPreviewAuthorization struct {
	started chan struct{}
}

func (a parkedPreviewAuthorization) Authorize(ctx context.Context, _ string, _ []byte, _ string) (*frontend.Grant, error) {
	close(a.started)
	<-ctx.Done()
	return &frontend.Grant{}, nil
}

func TestPreviewKickFencesInFlightAuthorization(t *testing.T) {
	_, broker, _ := startPreview(t)
	started := make(chan struct{})
	srv, err := frontend.New(frontend.DefaultConfig(), broker, parkedPreviewAuthorization{started: started})
	require.NoError(t, err)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(srv.Close)
	device, err := net.DialTimeout("tcp", ln.Addr().String(), time.Second)
	require.NoError(t, err)
	t.Cleanup(func() { _ = device.Close() })
	require.NoError(t, device.SetDeadline(time.Now().Add(time.Second)))
	req := packets.NewControlPacket(packets.CONNECT)
	connect := req.Content.(*packets.Connect)
	connect.ClientID, connect.CleanStart = "inst-1:acme:sensor-1", true
	_, err = req.WriteTo(device)
	require.NoError(t, err)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("authorization never started")
	}
	require.Equal(t, 1, srv.KickDevices("inst-1", messaging.SessionKickRequest{Tenant: "acme", Tokens: []string{"sensor-1"},
		Reason: messaging.SessionKickCredentialChanged}))
	_, err = packets.ReadPacket(device)
	require.ErrorIs(t, err, io.EOF)
	require.Zero(t, srv.Stats.Connects.Load())
}

func (deadlineAuthorizer) DownlinkMode(context.Context, string) (control.Mode, error) {
	return control.ModeShadow, nil
}

func (parkedPreviewAuthorization) DownlinkMode(context.Context, string) (control.Mode, error) {
	return control.ModeShadow, nil
}
