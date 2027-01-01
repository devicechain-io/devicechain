// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package natsauth

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/eclipse/paho.mqtt.golang/packets"
	"github.com/nats-io/jwt/v2"
	natsserver "github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nkeys"
	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/messaging"
	dctest "github.com/devicechain-io/dc-microservice/test"
)

const wsOrigin = "https://devices.example.org"

type wsBroker struct {
	*natsserver.Server
	tcp, ws, id string
	requests    chan jwt.AuthorizationRequest
}

// Both modules pin the same nats-server. Plaintext on loopback models the
// hop after TLS termination. Preview adds MQTT_WS only to the test JWT.
func startWSBroker(t *testing.T, preview bool, ttl time.Duration, limit int) *wsBroker {
	t.Helper()
	creds, err := GenerateCredentials()
	require.NoError(t, err)
	key, err := nkeys.FromSeed([]byte(creds.IssuerSeed))
	require.NoError(t, err)
	srv, port := mqttPermissionBroker(t, fmt.Sprintf(`
max_connections: %d
websocket {
  listen: "127.0.0.1:-1"
  no_tls: true
  allowed_origins: [%q]
}
system_account: SYS
accounts {
  APP { jetstream: enabled, users: [{user: %q, password: "svc", allowed_connection_types: [STANDARD, MQTT]}] }
  SYS { users: [{
    user: %q, password: "sys", allowed_connection_types: [STANDARD]
    permissions: { publish: { allow: [%s] }, subscribe: { allow: [%s] } }
  }] }
}
authorization {
  auth_callout { issuer: %q, auth_users: [%q, %q], account: "APP" }
}
`, limit, wsOrigin, ServiceUser, SysUser, quotedList(SysPublishAllow()), quotedList(SysSubscribeAllow()),
		creds.IssuerPublic, ServiceUser, SysUser))
	id, err := messaging.DeviceClientID(denyInstance, denyTenant, denyDevice)
	require.NoError(t, err)
	b := &wsBroker{
		Server:   srv,
		tcp:      fmt.Sprintf("tcp://127.0.0.1:%d", port),
		ws:       srv.WebsocketURL() + "/mqtt",
		id:       id,
		requests: make(chan jwt.AuthorizationRequest, 16),
	}
	serveCallout(t, srv, creds, nil, func(req jwt.AuthorizationRequest) (string, error) {
		select {
		case b.requests <- req:
		default:
			t.Error("unexpected extra callout")
			return "", nil
		}
		if req.ConnectOptions.Username != downlinkDeviceUser || req.ConnectOptions.Password != downlinkPassword {
			return "", nil
		}
		// Deliberately issue the same grant to native NATS. A missing MQTT ID
		// must not mask a broker that fails to enforce the signed type list.
		if req.ClientInformation.Type == "mqtt" && !messaging.DeviceClientIDMatches(req.ClientInformation.MQTT, id) {
			return "", nil
		}
		token, err := SignDeviceUserJWT(creds.IssuerSeed, req.UserNkey, denyInstance, denyTenant, denyDevice, time.Now(), ttl)
		if err != nil || !preview {
			return token, err
		}
		user, err := jwt.DecodeUserClaims(token)
		if err != nil {
			return "", err
		}
		user.AllowedConnectionTypes.Add(jwt.ConnectionTypeMqttWS)
		return user.Encode(key)
	})
	return b
}

func previewWSBroker(t *testing.T) *wsBroker {
	t.Helper()
	return startWSBroker(t, true, time.Hour, 100)
}

func (b *wsBroker) options(url string) *mqtt.ClientOptions {
	return mqtt.NewClientOptions().AddBroker(url).SetProtocolVersion(4).
		SetUsername(downlinkDeviceUser).SetPassword(downlinkPassword).SetClientID(b.id).
		SetAutoReconnect(false).SetConnectTimeout(downlinkWait)
}

func (b *wsBroker) checkCallout(t *testing.T, kind, id string) {
	t.Helper()
	select {
	case req := <-b.requests:
		require.Equal(t, kind, req.ClientInformation.Type)
		require.Equal(t, id, req.ClientInformation.MQTT)
		require.Equal(t, downlinkDeviceUser, req.ConnectOptions.Username)
		require.Equal(t, downlinkPassword, req.ConnectOptions.Password)
	case <-time.After(downlinkWait):
		t.Fatal("missing authorization request")
	}
}

// The callout sees "mqtt" on both listeners. The JWT check is finer:
// today's MQTT-only grant works on TCP and is refused on /mqtt.
func TestMQTTWebSocketGrant(t *testing.T) {
	current := startWSBroker(t, false, time.Hour, 100)
	tcp, _ := dctest.ConnectPersistentMQTT(t, current.options(current.tcp))
	current.checkCallout(t, "mqtt", current.id)
	tcp.Disconnect(250)
	err := mqtt.WaitTokenTimeout(mqtt.NewClient(current.options(current.ws)).Connect(), downlinkWait)
	current.checkCallout(t, "mqtt", current.id)
	require.ErrorIs(t, err, packets.ErrorRefusedNotAuthorised)

	b := previewWSBroker(t)
	dctest.ConnectPersistentMQTT(t, b.options(b.ws))
	b.checkCallout(t, "mqtt", b.id)
}

// The device grant includes the shared MQTT delivery wildcard. Each path
// must reach native WebSocket authorization and fail there, even though
// this responder signs a grant for the device credentials on every path.
func TestDeviceGrantRejectsPlainWebSocket(t *testing.T) {
	b := previewWSBroker(t)
	dctest.ConnectPersistentMQTT(t, b.options(b.ws))
	b.checkCallout(t, "mqtt", b.id)
	for _, path := range []string{"/", "/other", "/mqtt/"} {
		t.Run(path, func(t *testing.T) {
			requirePlainRefused(t, b.WebsocketURL()+path, downlinkDeviceUser, downlinkPassword, func() {
				b.checkCallout(t, "websocket", "")
			})
		})
	}
}

func TestMQTTWebSocketCredentialBoundary(t *testing.T) {
	b := previewWSBroker(t)
	wrongID, err := messaging.DeviceClientID(denyInstance, "other", denyDevice)
	require.NoError(t, err)
	c := mqtt.NewClient(b.options(b.ws).SetClientID(wrongID))
	require.ErrorIs(t, mqtt.WaitTokenTimeout(c.Connect(), downlinkWait), packets.ErrorRefusedNotAuthorised)
	b.checkCallout(t, "mqtt", wrongID)

	// An exempt platform login has STANDARD and MQTT, neither WebSocket type.
	svc := b.options(b.ws).SetUsername(ServiceUser).SetPassword("svc").SetClientID("service")
	require.ErrorIs(t, mqtt.WaitTokenTimeout(mqtt.NewClient(svc).Connect(), downlinkWait), packets.ErrorRefusedNotAuthorised)
	requirePlainRefused(t, b.WebsocketURL(), ServiceUser, "svc", func() {})
	require.Empty(t, b.requests)
}

func TestMQTTWebSocketOrigin(t *testing.T) {
	b := previewWSBroker(t)
	withOrigin := func(origin string) *mqtt.ClientOptions {
		return b.options(b.ws).SetHTTPHeaders(http.Header{"Origin": {origin}})
	}
	dctest.ConnectPersistentMQTT(t, withOrigin(wsOrigin))
	b.checkCallout(t, "mqtt", b.id)
	for _, origin := range []string{"https://elsewhere.example.org", "http://devices.example.org", wsOrigin + ":8443"} {
		c := mqtt.NewClient(withOrigin(origin).SetClientID(b.id + ":browser"))
		err := mqtt.WaitTokenTimeout(c.Connect(), downlinkWait)
		require.ErrorContains(t, err, "bad handshake", origin)
		require.Empty(t, b.requests, "wrong Origin reached the callout")
	}
}

func TestMQTTWebSocketTenantGrants(t *testing.T) {
	b := previewWSBroker(t)
	observer := serviceConn(t, b.Server)
	events, err := observer.SubscribeSync(messaging.DeviceEventsWildcard(denyInstance))
	require.NoError(t, err)
	require.NoError(t, observer.Flush())
	c, _ := dctest.ConnectPersistentMQTT(t, b.options(b.ws))
	command := func(tenant string) string {
		return messaging.SubjectToMqttTopic(messaging.DeviceScopedSubject(denyInstance, tenant, messaging.SubjectDeviceCommands, denyDevice))
	}
	require.NoError(t, messaging.SubscribeMqttConfirmed(c, command(denyTenant), 1, nil, downlinkWait))
	require.ErrorIs(t, messaging.SubscribeMqttConfirmed(c, command("other"), 1, nil, downlinkWait), messaging.ErrSubscriptionRefused)

	// A denied QoS 1 publish still gets PUBACK. Send an allowed marker on
	// the same connection and read the first event across BOTH tenants.
	for _, tenant := range []string{"other", denyTenant} {
		topic := messaging.SubjectToMqttTopic(messaging.DeviceEventsSubject(denyInstance, tenant, denyDevice))
		require.NoError(t, mqtt.WaitTokenTimeout(c.Publish(topic, 1, false, tenant), downlinkWait))
	}
	msg, err := events.NextMsg(downlinkWait)
	require.NoError(t, err)
	require.Equal(t, deviceEventsSubject(), msg.Subject)
	require.Equal(t, denyTenant, string(msg.Data))
}

func TestMQTTWebSocketResume(t *testing.T) {
	b := previewWSBroker(t)
	subject := messaging.DeviceScopedSubject(denyInstance, denyTenant, messaging.SubjectDeviceCommands, denyDevice)
	topic := messaging.SubjectToMqttTopic(subject)
	tcp, resumed := dctest.ConnectPersistentMQTT(t, b.options(b.tcp))
	require.False(t, resumed)
	b.checkCallout(t, "mqtt", b.id)
	require.NoError(t, messaging.SubscribeMqttConfirmed(tcp, topic, 1, nil, downlinkWait))
	tcp.Disconnect(250)
	require.Eventually(t, func() bool {
		z, err := b.Connz(&natsserver.ConnzOptions{MQTTClient: b.id})
		return err == nil && len(z.Conns) == 0
	}, downlinkWait, 10*time.Millisecond)

	received := make(chan mqtt.Message, 1)
	opts := b.options(b.ws).SetDefaultPublishHandler(func(_ mqtt.Client, m mqtt.Message) {
		select {
		case received <- m:
		default:
		}
	})
	_, resumed = dctest.ConnectPersistentMQTT(t, opts)
	require.True(t, resumed)
	b.checkCallout(t, "mqtt", b.id)
	// CONNACK precedes subscription restoration. Publish only once it is visible.
	require.Eventually(t, func() bool {
		z, err := b.Connz(&natsserver.ConnzOptions{MQTTClient: b.id, Subscriptions: true})
		return err == nil && len(z.Conns) == 1 && slices.Contains(z.Conns[0].Subs, subject)
	}, downlinkWait, 10*time.Millisecond)
	require.NoError(t, serviceConn(t, b.Server).Publish(subject, []byte("resumed")))
	select {
	case m := <-received:
		require.Equal(t, topic, m.Topic())
		require.Equal(t, "resumed", string(m.Payload()))
	case <-time.After(downlinkWait):
		t.Fatal("no command on the restored subscription")
	}
}

func TestMQTTWebSocketPresence(t *testing.T) {
	for _, tc := range []struct {
		reason natsserver.ClosedState
		ttl    time.Duration
	}{
		{natsserver.Kicked, time.Hour},
		{natsserver.AuthenticationExpired, 3 * time.Second},
	} {
		t.Run(tc.reason.String(), func(t *testing.T) {
			b := startWSBroker(t, true, tc.ttl, 100)
			sys := dialSys(t, b.Server).nc
			up, err := sys.SubscribeSync(SysConnectSubject)
			require.NoError(t, err)
			down, err := sys.SubscribeSync(SysDisconnectSubject)
			require.NoError(t, err)
			require.NoError(t, sys.Flush())

			lost := make(chan struct{})
			opts := b.options(b.ws).SetConnectionLostHandler(func(mqtt.Client, error) { close(lost) })
			dctest.ConnectPersistentMQTT(t, opts)
			msg, err := up.NextMsg(downlinkWait)
			require.NoError(t, err)
			var birth natsserver.ConnectEventMsg
			require.NoError(t, json.Unmarshal(msg.Data, &birth))
			require.Equal(t, b.id, birth.Client.MQTTClient)
			require.Equal(t, "mqtt", birth.Client.ClientType)
			require.Equal(t, AppAccount, birth.Client.Account)
			require.NotNil(t, birth.Client.Start)
			require.False(t, birth.Client.Start.IsZero())

			// Use the same wire endpoints as presence reconciliation and revocation.
			prefix := "$SYS.REQ.SERVER." + b.ID()
			msg, err = sys.Request(prefix+".CONNZ", []byte(`{"limit":1024}`), downlinkWait)
			require.NoError(t, err)
			var reply natsserver.ServerAPIConnzResponse
			require.NoError(t, json.Unmarshal(msg.Data, &reply))
			require.Nil(t, reply.Error)
			require.NotNil(t, reply.Data)
			var cid uint64
			for _, c := range reply.Data.Conns {
				if c.MQTTClient == b.id {
					require.Equal(t, *birth.Client.Start, c.Start)
					require.Equal(t, birth.Client.ID, c.Cid)
					cid = c.Cid
				}
			}
			require.NotZero(t, cid, "missing MQTT client in CONNZ")
			if tc.reason == natsserver.Kicked {
				ack, err := sys.Request(prefix+".KICK", fmt.Appendf(nil, `{"cid":%d}`, cid), downlinkWait)
				require.NoError(t, err)
				var result natsserver.ServerAPIResponse
				require.NoError(t, json.Unmarshal(ack.Data, &result))
				require.Nil(t, result.Error)
			}
			msg, err = down.NextMsg(downlinkWait)
			require.NoError(t, err)
			var death natsserver.DisconnectEventMsg
			require.NoError(t, json.Unmarshal(msg.Data, &death))
			require.Equal(t, b.id, death.Client.MQTTClient)
			require.Equal(t, birth.Client.ClientType, death.Client.ClientType)
			require.Equal(t, birth.Client.Start, death.Client.Start)
			require.Equal(t, cid, death.Client.ID)
			require.NotNil(t, death.Client.Stop)
			require.False(t, death.Client.Stop.Before(*birth.Client.Start))
			require.Equal(t, tc.reason.String(), death.Reason)
			select {
			case <-lost:
			case <-time.After(downlinkWait):
				t.Fatal("client missed disconnect")
			}
		})
	}
}

func TestMQTTWebSocketSharedLimit(t *testing.T) {
	// One responder and two device sessions fill this server.
	b := startWSBroker(t, true, time.Hour, 3)
	tcp, _ := dctest.ConnectPersistentMQTT(t, b.options(b.tcp))
	ws, _ := dctest.ConnectPersistentMQTT(t, b.options(b.ws).SetClientID(b.id+":browser"))
	require.Equal(t, 3, b.NumClients())
	for _, url := range []string{b.tcp, b.ws} {
		extra := mqtt.NewClient(b.options(url).SetClientID(b.id + ":extra"))
		err := mqtt.WaitTokenTimeout(extra.Connect(), downlinkWait)
		require.Error(t, err, "over limit on %s", url)
		require.False(t, extra.IsConnectionOpen())
	}
	b.checkCallout(t, "mqtt", b.id)
	b.checkCallout(t, "mqtt", b.id+":browser")
	require.Empty(t, b.requests, "over-limit client reached authorization")

	// Read the broker refusal before writing CONNECT. A native client
	// racing the close can report a broken pipe instead of the reason.
	probe, err := net.DialTimeout("tcp", b.Addr().String(), downlinkWait)
	require.NoError(t, err)
	defer probe.Close()
	require.NoError(t, probe.SetReadDeadline(time.Now().Add(downlinkWait)))
	reader := bufio.NewReader(probe)
	info, err := reader.ReadString('\n')
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(info, "INFO "), info)
	refusal, err := reader.ReadString('\n')
	require.NoError(t, err)
	require.Contains(t, refusal, natsserver.ErrTooManyConnections.Error())
	require.True(t, tcp.IsConnectionOpen() && ws.IsConnectionOpen())
	ws.Disconnect(250)
	require.Eventually(t, func() bool { return b.NumClients() == 2 }, downlinkWait, 10*time.Millisecond)
	serviceConn(t, b.Server)
}

// requirePlainRefused connects a plain NATS client until it reads the broker's refusal. The
// broker closes the socket right after refusing, so a client still writing can meet the closed
// socket before the message. A connection that is accepted fails at once.
func requirePlainRefused(t *testing.T, url, user, password string, check func()) {
	t.Helper()
	var err error
	for range 50 {
		var nc *nats.Conn
		nc, err = nats.Connect(url, nats.NoReconnect(), nats.UserInfo(user, password))
		if nc != nil {
			nc.Close()
		}
		require.Error(t, err)
		check()
		if errors.Is(err, nats.ErrAuthorization) {
			return
		}
	}
	require.ErrorIs(t, err, nats.ErrAuthorization)
}
