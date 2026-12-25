// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package frontend_test

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-sources/mqtt5frontend"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/natsauth"
	"github.com/eclipse/paho.golang/packets"
	natsserver "github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

func TestTransportAdvertisesMaximumQoSZero(t *testing.T) {
	addr, _, _ := startPreview(t)
	_, ack := rawPreviewConnect(t, addr, nil)
	require.Zero(t, ack.ReasonCode)
	require.NotNil(t, ack.Properties.MaximumQOS, "an omitted Maximum QoS advertises support for QoS 2")
	require.Zero(t, *ack.Properties.MaximumQOS)
}

func TestTransportRefusesQoSOneOnWire(t *testing.T) {
	addr, nc, _ := startPreview(t)
	uplinks, err := nc.SubscribeSync("preview.device.request")
	require.NoError(t, err)
	require.NoError(t, nc.Flush())

	socket, ack := rawPreviewConnect(t, addr, nil)
	require.Zero(t, ack.ReasonCode)
	publish := &packets.Publish{Topic: previewTopic, QoS: 1, PacketID: 1, Payload: []byte("unsupported")}
	_, err = publish.WriteTo(socket)
	require.NoError(t, err)

	refusal := readControl(t, socket, packets.DISCONNECT)
	require.Equal(t, byte(0x9b), refusal.Content.(*packets.Disconnect).ReasonCode)
	_, err = uplinks.NextMsg(100 * time.Millisecond)
	require.ErrorIs(t, err, nats.ErrTimeout, "a refused publish must never reach APP")
}

func TestTransportDeliversQoSZeroToAPP(t *testing.T) {
	addr, nc, _ := startPreview(t)
	uplinks, err := nc.SubscribeSync("preview.device.request")
	require.NoError(t, err)
	require.NoError(t, nc.Flush())

	socket, ack := rawPreviewConnect(t, addr, nil)
	require.Zero(t, ack.ReasonCode)
	body := []byte{0, 0xff, '\n'}
	publish := &packets.Publish{Topic: previewTopic, Payload: body}
	_, err = publish.WriteTo(socket)
	require.NoError(t, err)
	_, err = (&packets.Pingreq{}).WriteTo(socket)
	require.NoError(t, err)
	readControl(t, socket, packets.PINGRESP)

	delivered, err := uplinks.NextMsg(5 * time.Second)
	require.NoError(t, err)
	require.Equal(t, body, delivered.Data)
}

type managedTransportAuth struct{ subject string }

func (a managedTransportAuth) Authorize(context.Context, string, []byte, string) (*frontend.Grant, error) {
	return &frontend.Grant{Tenant: "acme", Pub: []string{a.subject}, SuffixLimit: 1}, nil
}

func TestManagedTransportUsesDedicatedAPPGrant(t *testing.T) {
	const instance, subject = "inst-1", "inst-1.acme.devices.sensor.events"
	grant, err := natsauth.MQTT5FrontendPermissions(instance, false)
	require.NoError(t, err)
	broker, err := natsserver.NewServer(&natsserver.Options{
		Host: "127.0.0.1", Port: -1, JetStream: true, StoreDir: t.TempDir(),
		Users: []*natsserver.User{
			{Username: "test-admin", Password: "admin"},
			{Username: natsauth.MQTT5FrontendUser, Password: "listener", Permissions: &natsserver.Permissions{
				Publish:   &natsserver.SubjectPermission{Allow: grant.Publish.Allow},
				Subscribe: &natsserver.SubjectPermission{Allow: grant.Subscribe.Allow},
			}},
		},
	})
	require.NoError(t, err)
	go broker.Start()
	t.Cleanup(broker.WaitForShutdown)
	t.Cleanup(broker.Shutdown)
	require.True(t, broker.ReadyForConnections(5*time.Second))

	admin, err := nats.Connect(broker.ClientURL(), nats.UserInfo("test-admin", "admin"))
	require.NoError(t, err)
	t.Cleanup(admin.Close)
	js, err := admin.JetStream()
	require.NoError(t, err)
	_, err = js.CreateKeyValue(&nats.KeyValueConfig{Bucket: messaging.LockBucketName(instance), TTL: 30 * time.Second})
	require.NoError(t, err)
	uplinks, err := admin.SubscribeSync(subject)
	require.NoError(t, err)
	presence, err := admin.SubscribeSync(messaging.MQTT5PresenceSubject(instance))
	require.NoError(t, err)
	require.NoError(t, admin.Flush())

	nc, err := nats.Connect(broker.ClientURL(), nats.UserInfo(natsauth.MQTT5FrontendUser, "listener"),
		nats.CustomInboxPrefix(messaging.InboxPrefix(messaging.MQTT5FrontendPrincipal)))
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	cfg := frontend.DefaultConfig()
	cfg.Instance = instance
	srv, err := frontend.New(cfg, nc, managedTransportAuth{subject: subject})
	require.NoError(t, err)
	t.Cleanup(srv.Close)
	_, err = srv.ServeSessionControl()
	require.NoError(t, err)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() { _ = srv.Serve(ln) }()
	defer ln.Close()

	doorUnavailable := errors.New("v3 probe failed")
	require.ErrorIs(t, srv.CheckRoute(t.Context(), func(context.Context) error { return doorUnavailable }), doorUnavailable)
	_, ack := rawPreviewConnect(t, ln.Addr().String(), nil)
	require.Equal(t, byte(packets.ConnackServerUnavailable), ack.ReasonCode)

	require.NoError(t, srv.CheckRoute(t.Context(), func(context.Context) error { return nil }))
	id, err := messaging.DeviceClientID(instance, "acme", "sensor")
	require.NoError(t, err)
	socket, ack := rawPreviewConnect(t, ln.Addr().String(), func(p *packets.Connect) { p.ClientID = id })
	require.Zero(t, ack.ReasonCode)
	online, err := presence.NextMsg(time.Second)
	require.NoError(t, err)
	require.Contains(t, string(online.Data), id)

	publish := &packets.Publish{Topic: strings.ReplaceAll(subject, ".", "/"), Payload: []byte("reading")}
	_, err = publish.WriteTo(socket)
	require.NoError(t, err)
	got, err := uplinks.NextMsg(time.Second)
	require.NoError(t, err)
	require.Equal(t, publish.Payload, got.Data)
}

func (managedTransportAuth) DownlinkMode(context.Context, string) (control.Mode, error) {
	return control.ModeShadow, nil
}
