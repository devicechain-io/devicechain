// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/messaging"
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

	// SUBSCRIBE to the other tenant's device commands, a downlink a Preview session may subscribe
	// to for its own device, on a session of its own (the refused PUBLISH may have ended the first).
	ownCommands := messaging.DeviceScopedSubject(previewInstance, "acme", messaging.SubjectDeviceCommands, "dev")
	foreignCommands := messaging.DeviceScopedSubject(previewInstance, "foreign", messaging.SubjectDeviceCommands, "dev")
	// Premise: the listener's own login can subscribe to the other tenant's commands, so only the
	// grant and the listener's check stand between the session and them.
	premise, err := rig.authorizer.NC.SubscribeSync(foreignCommands)
	require.NoError(t, err)
	require.NoError(t, rig.authorizer.NC.Flush())
	require.NoError(t, rig.admin.Publish(foreignCommands, []byte("premise")))
	_, err = premise.NextMsg(2 * time.Second)
	require.NoError(t, err, "premise: the listener's broker login can hear another tenant's commands")
	require.NoError(t, premise.Unsubscribe())

	subscriber := connectPreview(t, addr, "acme:"+previewBearer, previewClientID)
	sub := packets.NewControlPacket(packets.SUBSCRIBE)
	sub.Content.(*packets.Subscribe).PacketID = 7
	sub.Content.(*packets.Subscribe).Subscriptions = []packets.SubOptions{
		{Topic: strings.ReplaceAll(ownCommands, ".", "/"), QoS: 0},
		{Topic: strings.ReplaceAll(foreignCommands, ".", "/"), QoS: 0},
	}
	require.NoError(t, subscriber.SetDeadline(time.Now().Add(3*time.Second)))
	_, err = sub.WriteTo(subscriber)
	require.NoError(t, err)
	p, err := packets.ReadPacket(subscriber)
	require.NoError(t, err, "the listener neither answered nor closed a cross-tenant SUBSCRIBE")
	ack, ok := p.Content.(*packets.Suback)
	require.True(t, ok, "the SUBSCRIBE was answered with packet type %d", p.Type)
	require.Len(t, ack.Reasons, 2)
	require.Less(t, ack.Reasons[0], byte(0x80), "premise: the session may subscribe to its own device's commands")
	require.GreaterOrEqual(t, ack.Reasons[1], byte(0x80), "a cross-tenant subscription was granted")

	// The control: the device's own command is delivered, so a delivery of the other tenant's would
	// have been seen.
	require.NoError(t, rig.admin.Publish(ownCommands, []byte("own command")))
	require.NoError(t, rig.admin.Publish(foreignCommands, []byte("foreign command")))
	require.NoError(t, rig.admin.Flush())
	require.NoError(t, subscriber.SetReadDeadline(time.Now().Add(2*time.Second)))
	delivered := false
	for {
		p, err := packets.ReadPacket(subscriber)
		if err != nil {
			break // a read timeout (nothing delivered) or the listener ended the refused session
		}
		if pub, ok := p.Content.(*packets.Publish); ok {
			require.Equal(t, strings.ReplaceAll(ownCommands, ".", "/"), pub.Topic,
				"tenant foreign's command was delivered to a session of tenant acme")
			delivered = true
		}
	}
	require.True(t, delivered, "premise: the session's own command is delivered")
}
