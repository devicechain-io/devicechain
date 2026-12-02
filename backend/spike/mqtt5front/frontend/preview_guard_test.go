// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package frontend_test

import (
	"context"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/natsauth"
	"github.com/devicechain-io/dc-mqtt5-frontend/frontend"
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

func TestPreviewAuthorizationDoorRejectsPlaintextAndOtherPublishers(t *testing.T) {
	api, _ := newDeviceManagement(t)
	f := start(t, api)
	fnc, err := f.broker.FrontendConn()
	require.NoError(t, err)
	t.Cleanup(fnc.Close)
	_, err = fnc.Request(frontend.AuthorizeSubject, []byte("{}"), 200*time.Millisecond)
	require.ErrorIs(t, err, nats.ErrTimeout)

	denied := make(chan error, 1)
	svc, err := nats.Connect(f.broker.Server.ClientURL(), nats.UserInfo(natsauth.ServiceUser, f.broker.Creds.ServicePassword),
		nats.ErrorHandler(func(_ *nats.Conn, _ *nats.Subscription, err error) { denied <- err }))
	require.NoError(t, err)
	t.Cleanup(svc.Close)
	require.NoError(t, svc.Publish(frontend.AuthorizeSubject, []byte("{}")))
	select {
	case err := <-denied:
		require.ErrorContains(t, err, "Permissions Violation")
	case <-time.After(5 * time.Second):
		t.Fatal("broker did not reject service publish to the authorizer")
	}
}
