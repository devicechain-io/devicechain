// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/natsauth"
	dctest "github.com/devicechain-io/dc-microservice/test"
	"github.com/eclipse/paho.mqtt.golang/packets"
	"github.com/nats-io/jwt/v2"
	srvlog "github.com/nats-io/nats-server/v2/logger"
	natsserver "github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nkeys"
	"github.com/stretchr/testify/require"
)

const outgoingMQTTClient = "inst-1:acme:unit"

func unitBrokerCensus(replicas int) UnitMQTTBrokerCensus {
	return func(context.Context) (cj.BrokerGeneration, error) {
		g := cj.BrokerGeneration{StatefulSetUID: "set", Generation: 1, Revision: "rev"}
		for i := range replicas {
			g.Ordinals = append(g.Ordinals, cj.BrokerOrdinal{
				PodUID: fmt.Sprintf("uid-%d", i), ContainerID: fmt.Sprintf("container-%d", i),
				ContainerStartedAt: time.Unix(1, 0).UTC(),
			})
		}
		return g, nil
	}
}

func startUnitBroker(t *testing.T, ordinal int, issuer string) *natsserver.Server {
	t.Helper()
	var auth string
	if issuer != "" {
		auth = fmt.Sprintf(`authorization {
			timeout: 0.5
			auth_callout { issuer: %q, account: APP, auth_users: [app, sys] }
		}`, issuer)
	}
	dir := dctest.JetStreamStoreDir(t)
	path := filepath.Join(dir, "nats.conf")
	require.NoError(t, os.WriteFile(path, fmt.Appendf(nil, `
		port: -1
		server_name: "dc-nats-%d"
		jetstream { store_dir: %q }
		mqtt { listen: "127.0.0.1:-1" }
		system_account: SYS
		accounts {
			APP { jetstream: enabled, users: [{user: app, password: app}] }
			SYS { users: [{user: sys, password: sys}] }
		}
		%s`, ordinal, dir, auth), 0o600))
	opts, err := natsserver.ProcessConfigFile(path)
	require.NoError(t, err)
	opts.NoSigs, opts.NoLog = true, true
	opts.Metadata = map[string]string{"dc_pod_uid": fmt.Sprintf("uid-%d", ordinal)}
	srv, err := natsserver.NewServer(opts)
	require.NoError(t, err)
	go srv.Start()
	require.True(t, srv.ReadyForConnections(10*time.Second))
	t.Cleanup(srv.Shutdown)
	return srv
}

func unitNATS(t *testing.T, srv *natsserver.Server, user string) *nats.Conn {
	t.Helper()
	nc, err := nats.Connect(srv.ClientURL(), nats.UserInfo(user, user))
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	return nc
}

func unitMQTT(t *testing.T, srv *natsserver.Server, clientID, user string) net.Conn {
	t.Helper()
	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", dctest.MQTTPort(t, srv)), 5*time.Second)
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })
	require.NoError(t, c.SetDeadline(time.Now().Add(8*time.Second)))
	connect := packets.NewControlPacket(packets.Connect).(*packets.ConnectPacket)
	connect.ProtocolName, connect.ProtocolVersion = "MQTT", 4
	connect.ClientIdentifier, connect.CleanSession = clientID, true
	connect.Username, connect.Password = user, []byte(user)
	connect.UsernameFlag, connect.PasswordFlag = true, true
	require.NoError(t, connect.Write(c))
	return c
}

func TestUnitMQTTClearanceRefusesIsolatedBroker(t *testing.T) {
	reachable := startUnitBroker(t, 0, "")
	isolated := startUnitBroker(t, 1, "")
	old := unitMQTT(t, isolated, outgoingMQTTClient+":historical", "app")
	packet, err := packets.ReadPacket(old)
	require.NoError(t, err)
	require.Zero(t, packet.(*packets.ConnackPacket).ReturnCode)

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	request := unitNATS(t, reachable, "sys").RequestWithContext
	err = clearUnitMQTT(ctx, unitBrokerCensus(2), request, request, "inst-1", "acme", "unit", 0)
	require.ErrorContains(t, err, "1 of 2 brokers answered")
	require.ErrorContains(t, err, "Restore dc-nats-1")
}

type mqttSessionPause struct {
	natsserver.Logger
	reached, release chan struct{}
}

func (p mqttSessionPause) Noticef(format string, args ...any) {
	if strings.HasPrefix(format, "Creating MQTT streams/consumers") {
		close(p.reached)
		<-p.release
	}
}

func unitAuthAnswer(t *testing.T, app *nats.Conn, seed []byte, start func() net.Conn) (net.Conn, func()) {
	t.Helper()
	sub, err := app.SubscribeSync(natsauth.AuthCalloutRequestSubject)
	require.NoError(t, err)
	require.NoError(t, app.Flush())
	socket := start()
	msg, err := sub.NextMsg(3 * time.Second)
	require.NoError(t, err)
	req, err := jwt.DecodeAuthorizationRequestClaims(string(msg.Data))
	require.NoError(t, err)
	user, err := natsauth.SignDeviceUserJWT(string(seed), req.UserNkey, "inst-1", "acme", "unit", time.Now(), time.Minute)
	require.NoError(t, err)
	reply, err := natsauth.EncodeAuthResponse(string(seed), req.Server.ID, req.UserNkey, user, "")
	require.NoError(t, err)
	return socket, func() {
		require.NoError(t, app.Publish(msg.Reply, []byte(reply)))
		require.NoError(t, app.Flush())
	}
}

func TestUnitMQTTClearanceKicksBeforeConnack(t *testing.T) {
	key, err := nkeys.CreateAccount()
	require.NoError(t, err)
	issuer, err := key.PublicKey()
	require.NoError(t, err)
	seed, err := key.Seed()
	require.NoError(t, err)
	srv := startUnitBroker(t, 0, issuer)
	app, sys := unitNATS(t, srv, "app"), unitNATS(t, srv, "sys")
	pause := mqttSessionPause{srvlog.NewTestLogger("mqtt setup", false), make(chan struct{}), make(chan struct{})}
	srv.SetLogger(pause, false, false)
	release := sync.OnceFunc(func() { close(pause.release) })
	defer release()
	socket, answer := unitAuthAnswer(t, app, seed, func() net.Conn { return unitMQTT(t, srv, outgoingMQTTClient, "device") })
	answer()
	select {
	case <-pause.reached: // APP is bound. Session setup has yet to create its streams.
	case <-time.After(4 * time.Second):
		t.Fatal("broker never accepted the answer and entered MQTT session setup")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	kicked := false
	kick := func(ctx context.Context, subject string, body []byte) (*nats.Msg, error) {
		kicked = true
		return sys.RequestWithContext(ctx, subject, body)
	}
	err = clearUnitMQTT(ctx, unitBrokerCensus(1), sys.RequestWithContext, kick, "inst-1", "acme", "unit", 0)
	require.NoError(t, err)
	require.True(t, kicked, "CONNZ missed the authorized connection waiting for CONNACK")
	release()
	_, err = packets.ReadPacket(socket)
	require.ErrorIs(t, err, io.EOF, "kick must close the socket before it receives CONNACK")
}

func TestUnitMQTTLateCalloutAnswerIsIgnored(t *testing.T) {
	key, err := nkeys.CreateAccount()
	require.NoError(t, err)
	issuer, err := key.PublicKey()
	require.NoError(t, err)
	seed, err := key.Seed()
	require.NoError(t, err)
	srv := startUnitBroker(t, 0, issuer)
	app := unitNATS(t, srv, "app")
	socket, answer := unitAuthAnswer(t, app, seed, func() net.Conn { return unitMQTT(t, srv, outgoingMQTTClient, "device") })
	// The broker answers Not Authorized once its authorization timeout passes. The reply that follows is late.
	require.NoError(t, socket.SetReadDeadline(time.Now().Add(5*time.Second)))
	packet, err := packets.ReadPacket(socket)
	require.NoError(t, err)
	require.Equal(t, byte(5), packet.(*packets.ConnackPacket).ReturnCode, "a late reply must yield Not Authorized")
	answer()
	_, err = packets.ReadPacket(socket)
	require.Error(t, err, "a late reply must not admit the connection")
}

func TestUnitMQTTClearanceFindsHistoricalReconnectAcrossPageGap(t *testing.T) {
	srv := startUnitBroker(t, 0, "")
	sys := unitNATS(t, srv, "sys")
	s := connected(2)
	s.mqtt = map[uint64]string{1: outgoingMQTTClient, 2: outgoingMQTTClient + "-other:historical"}
	s.step = func(s *churningServer, page int) {
		if page == 2 { // Between the first and second pages of the post-kick walk.
			s.open = s.open[45:]
			s.mqtt[s.next] = outgoingMQTTClient + ":old:historical"
			for range 16 {
				s.open = append(s.open, s.next)
				s.next++
			}
		}
	}
	request := func(ctx context.Context, subject string, body []byte) (*nats.Msg, error) {
		if !strings.HasSuffix(subject, ".CONNZ") {
			return sys.RequestWithContext(ctx, subject, body)
		}
		var q struct {
			Account string `json:"acc"`
		}
		require.NoError(t, json.Unmarshal(body, &q))
		require.Equal(t, natsauth.AppAccount, q.Account)
		msg, err := s.request(srv.ID(), 0)(ctx, subject, body)
		require.NoError(t, err)
		msg.Data = []byte(strings.Replace(string(msg.Data), `"dc_pod_uid":"uid"`, `"dc_pod_uid":"uid-0"`, 1))
		return msg, nil
	}
	kicks := 0
	kick := func(_ context.Context, subject string, body []byte) (*nats.Msg, error) {
		kicks++
		require.Equal(t, "$SYS.REQ.SERVER."+srv.ID()+".KICK", subject)
		require.JSONEq(t, `{"cid":1}`, string(body))
		s.open = s.open[1:]
		for len(s.open) < 260 {
			s.open = append(s.open, s.next)
			s.next++
		}
		return &nats.Msg{Data: []byte("{}")}, nil
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	err := clearUnitMQTT(ctx, unitBrokerCensus(1), request, kick, "inst-1", "acme", "unit", 0)
	require.Equal(t, 1, kicks)
	require.ErrorContains(t, err, "still has MQTT connections on dc-nats-0")
}

func TestUnitMQTTClearanceRefusesContainerChange(t *testing.T) {
	srv := startUnitBroker(t, 0, "")
	sys := unitNATS(t, srv, "sys")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	base := unitBrokerCensus(1)
	calls := 0
	census := func(ctx context.Context) (cj.BrokerGeneration, error) {
		roster, err := base(ctx)
		calls++
		if calls > 1 {
			roster.Ordinals[0].ContainerID = "restarted"
		}
		return roster, err
	}
	request := sys.RequestWithContext
	err := clearUnitMQTT(ctx, census, request, request, "inst-1", "acme", "unit", 0)
	require.ErrorContains(t, err, "broker pods or containers changed")
}
