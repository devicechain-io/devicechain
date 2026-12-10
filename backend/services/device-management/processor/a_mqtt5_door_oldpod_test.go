// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"encoding/json"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/eclipse/paho.golang/packets"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

// answerBrokerKicks stands in for event-sources: the queue-group responder that ends broker
// sessions and answers every session-kick request OK.
func answerBrokerKicks(t *testing.T, rig *previewDoorRig) {
	t.Helper()
	sub, err := messaging.QueueSubscribeSynced(rig.admin, messaging.SessionKickSubject(previewInstance),
		messaging.SessionKickQueue, func(msg *nats.Msg) {
			body, _ := json.Marshal(messaging.SessionKickReply{OK: true})
			_ = msg.Respond(body)
		})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sub.Unsubscribe() })
}

// During a rolling upgrade a device-management pod that predates the Preview kicker still serves
// credential mutations. Its revocation sends only the broker session kick. A Preview session must
// end on that kick too, or it keeps publishing until its grant expires.
func TestMQTT5PreviewSessionEndsOnAnOldPodsBrokerKick(t *testing.T) {
	rig := newPreviewDoorRig(t)
	answerBrokerKicks(t, rig)
	addr, _ := startPreviewListener(t, rig)
	api, ctx := rig.resolver.api, rig.resolver.ctx

	socket := connectPreview(t, addr, "acme:"+previewBearer, previewClientID)
	old := messaging.NewSessionKickRequester(rig.service, previewInstance)
	old.Attempts, old.AttemptTimeout = 1, 2*time.Second
	api.SessionKicker = old
	_, err := api.UpdateDeviceCredential(ctx, "access", &model.DeviceCredentialUpdateRequest{Enabled: dcgraphql.OptionalBoolOf(false)})
	require.NoError(t, err, "the old pod's broker kick must still be answered")
	requireClosed(t, socket)
}

// A kick for another tenant's device, or an expired quarantine kick, leaves the session alone.
func TestMQTT5PreviewSessionIgnoresABrokerKickThatIsNotItsOwn(t *testing.T) {
	rig := newPreviewDoorRig(t)
	answerBrokerKicks(t, rig)
	addr, _ := startPreviewListener(t, rig)
	socket := connectPreview(t, addr, "acme:"+previewBearer, previewClientID)

	old := messaging.NewSessionKickRequester(rig.service, previewInstance)
	old.Attempts = 1
	require.NoError(t, old.KickDeviceSessions(t.Context(), "foreign", messaging.SessionKickDeviceDisabled, []string{"dev"}))
	requireOpen(t, socket)
}

// An eviction names a session by an eight-character digest, which two devices' client ids can
// share. The listener ends a session only when its full client id belongs to the owner the
// eviction carries, so another device's session under the same digest is left alone.
func TestMQTT5PreviewEvictionChecksTheOwner(t *testing.T) {
	rig := newPreviewDoorRig(t)
	addr, _ := startPreviewListener(t, rig)
	clientID := previewClientID + ":a"
	socket := connectPreview(t, addr, "acme:"+previewBearer, clientID)
	hash := messaging.MqttSessionClientIDHash(clientID)

	var kicked int
	visit := func(reply messaging.MQTT5ReplicaSessions) { kicked += reply.Kicked }
	for _, owner := range []string{"inst-1:acme:other", "inst-1:foreign:dev", previewClientID + ":a"} {
		require.NoError(t, messaging.VisitMQTT5Replicas(t.Context(), rig.service, previewInstance,
			messaging.MQTT5ReplicaControl{Evict: hash, Owner: owner}, visit))
	}
	require.Zero(t, kicked, "a session whose client id another owner's eviction names by digest must not end")
	requireOpen(t, socket)

	evictor := PreviewSessionEvictor{Broker: newFakeEvictor(), Conn: func() *nats.Conn { return rig.service }, Instance: previewInstance}
	removed, err := evictor.Evict(t.Context(), hash, previewClientID)
	require.NoError(t, err)
	require.True(t, removed)
	requireClosed(t, socket)
}

// A quarantine kick that arrives after its expiry, delayed past the point where the token may
// belong to another device, ends nothing, on either path the listener hears it.
func TestMQTT5PreviewIgnoresAnExpiredQuarantineKick(t *testing.T) {
	rig := newPreviewDoorRig(t)
	addr, _ := startPreviewListener(t, rig)
	socket := connectPreview(t, addr, "acme:"+previewBearer, previewClientID)
	expired := time.Now().Add(-time.Second)
	kick := messaging.SessionKickRequest{Tenant: "acme", Reason: messaging.SessionKickQuarantinedToken,
		Tokens: []string{"dev"}, Generation: 7, ExpiresAt: &expired}

	visited := false
	err := messaging.VisitMQTT5Replicas(t.Context(), rig.service, previewInstance, messaging.MQTT5ReplicaControl{Kick: &kick},
		func(messaging.MQTT5ReplicaSessions) { visited = true })
	require.ErrorContains(t, err, "MQTT 5 replica declined the session request", "an expired quarantine kick is answered not-OK")
	require.False(t, visited, "a refused reply is not counted as a confirmed kick")
	requireOpen(t, socket)
	body, err := json.Marshal(kick)
	require.NoError(t, err)
	require.NoError(t, rig.service.Publish(messaging.SessionKickSubject(previewInstance), body))
	require.NoError(t, rig.service.Flush())
	requireOpen(t, socket)
}

// A kick published while the listener's broker connection is down never reaches it, so the
// listener ends every session the moment the connection drops instead of serving them until
// its serving lease runs out, which a quick reconnect could renew first.
func TestMQTT5PreviewSessionsEndWhenTheListenerLosesTheBroker(t *testing.T) {
	rig := newPreviewDoorRig(t)
	addr, _ := startPreviewListener(t, rig)
	socket := connectPreview(t, addr, "acme:"+previewBearer, previewClientID)

	cid, err := rig.authorizer.NC.GetClientID()
	require.NoError(t, err)
	require.NoError(t, rig.broker.DisconnectClientByID(cid))
	// Well inside the lease the renewal loop keeps (2s, renewed every 400ms).
	require.NoError(t, socket.SetReadDeadline(time.Now().Add(time.Second)))
	for {
		packet, err := packets.ReadPacket(socket)
		if err != nil {
			var ne net.Error
			require.False(t, errors.As(err, &ne) && ne.Timeout(), "the session must end when the listener loses the broker")
			return
		}
		if packet.Type == packets.DISCONNECT {
			return
		}
	}
}
