// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"strings"
	"testing"
	"time"

	"github.com/eclipse/paho.golang/packets"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

// 🔴 TWO TENANTS, ONE PREVIEW LISTENER. The listener's broker login is instance-wide by design (the
// Preview's account boundary separates it from APP, not tenants from each other), so tenant
// isolation on this door is enforced by the door's per-device grant and the listener's check of
// every PUBLISH and SUBSCRIBE against it. End to end, with the real responder: a session of tenant
// acme's device publishes its own uplink, and cannot publish into, or subscribe to, another tenant's
// subjects, although the listener's own broker login could.
func TestMQTT5PreviewSessionCannotReachAnotherTenant(t *testing.T) {
	rig := newPreviewDoorRig(t)
	addr, _ := startPreviewListener(t, rig)
	const foreign = "inst-1.foreign.devices.dev.events"
	own, err := rig.admin.SubscribeSync(previewSubject)
	require.NoError(t, err)
	stolen, err := rig.admin.SubscribeSync("inst-1.foreign.>")
	require.NoError(t, err)
	require.NoError(t, rig.admin.Flush())

	socket := connectPreview(t, addr, "acme:"+previewBearer, previewClientID)
	publish := func(subject string) {
		t.Helper()
		_, err := (&packets.Publish{Topic: strings.ReplaceAll(subject, ".", "/"), Payload: []byte(subject)}).WriteTo(socket)
		require.NoError(t, err)
	}
	publish(previewSubject)
	in, err := own.NextMsg(2 * time.Second)
	require.NoError(t, err, "premise: the session publishes its own device's uplink")
	require.Equal(t, previewSubject, string(in.Data))

	// The listener's login itself can reach the other tenant's subject: the isolation is not the
	// broker's here, which is exactly why the door and the listener must hold it.
	require.NoError(t, rig.authorizer.NC.Publish(foreign, []byte("premise")))
	got, err := stolen.NextMsg(2 * time.Second)
	require.NoError(t, err, "premise: the listener's broker login spans tenants")
	require.Equal(t, "premise", string(got.Data))

	publish(foreign)
	_, err = stolen.NextMsg(time.Second)
	require.ErrorIs(t, err, nats.ErrTimeout, "a Preview session of tenant acme published into tenant foreign")

	// SUBSCRIBE to the other tenant's uplinks, on a session of its own (the refused PUBLISH may have
	// ended the first): the SUBACK refuses it, and nothing of that tenant is delivered.
	subscriber := connectPreview(t, addr, "acme:"+previewBearer, previewClientID)
	sub := packets.NewControlPacket(packets.SUBSCRIBE)
	sub.Content.(*packets.Subscribe).PacketID = 7
	sub.Content.(*packets.Subscribe).Subscriptions = []packets.SubOptions{{Topic: "inst-1/foreign/devices/+/events", QoS: 0}}
	require.NoError(t, subscriber.SetDeadline(time.Now().Add(3*time.Second)))
	_, err = sub.WriteTo(subscriber)
	require.NoError(t, err)
	p, err := packets.ReadPacket(subscriber)
	require.NoError(t, err, "the listener neither answered nor closed a cross-tenant SUBSCRIBE")
	if p.Type != packets.DISCONNECT {
		ack, ok := p.Content.(*packets.Suback)
		require.True(t, ok, "a cross-tenant SUBSCRIBE was answered with packet type %d", p.Type)
		require.Len(t, ack.Reasons, 1)
		require.GreaterOrEqual(t, ack.Reasons[0], byte(0x80), "a cross-tenant subscription was granted")
	}
	require.NoError(t, rig.admin.Publish("inst-1.foreign.devices.other.events", []byte("foreign uplink")))
	require.NoError(t, rig.admin.Flush())
	require.NoError(t, subscriber.SetReadDeadline(time.Now().Add(time.Second)))
	for {
		p, err := packets.ReadPacket(subscriber)
		if err != nil {
			break // a read timeout (nothing delivered) or the listener ended the refused session
		}
		if pub, ok := p.Content.(*packets.Publish); ok {
			t.Fatalf("tenant foreign's uplink %q was delivered to a session of tenant acme", pub.Topic)
		}
	}
}
