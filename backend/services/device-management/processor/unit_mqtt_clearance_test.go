// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/natsauth"
	"github.com/devicechain-io/dc-microservice/rdb"
	dctest "github.com/devicechain-io/dc-microservice/test"
	"github.com/devicechain-io/dc-microservice/unitswap"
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

func startUnitBroker(t *testing.T, ordinal int, issuer string, seed ...string) *natsserver.Server {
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
	if len(seed) != 0 {
		opts.Cluster = natsserver.ClusterOpts{Name: "clearance", Host: "127.0.0.1", Port: -1}
		opts.Routes = natsserver.RoutesFromStr("nats-route://" + seed[0])
		opts.MQTT.StreamReplicas = 3
	}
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

type replacementKickHook struct {
	model.ReplacementBoundary
	beforeKick func()
}

func (h replacementKickHook) ClearMQTT(ctx context.Context, b unitswap.Binding, token string, check func(context.Context) error) error {
	return h.ReplacementBoundary.ClearMQTT(ctx, b, token, func(ctx context.Context) error {
		h.beforeKick()
		return check(ctx)
	})
}

func TestReplacementMQTTClearance(t *testing.T) {
	testReplacementMQTTClearance(t, fixtureOpts{})
}

func testReplacementMQTTClearance(t *testing.T, opts fixtureOpts) {
	r := newX509FixtureWith(t, opts)
	api, ctx := r.api, r.ctx
	db := api.RDB.DB(ctx)
	if db.Dialector.Name() == "sqlite" {
		require.NoError(t, db.WithContext(core.WithSystemContext(ctx)).AutoMigrate(&model.DeviceClaim{}))
	}
	r.device("unit")
	const bearer = "fixture-outgoing-unit-0123456789"
	old, err := api.CreateDeviceCredential(ctx, &model.DeviceCredentialCreateRequest{
		DeviceToken: "unit", Token: "original", CredentialType: string(model.CredentialAccessToken), CredentialId: bearer, Enabled: true,
	})
	require.NoError(t, err)
	id := "inst-1:" + r.tenant + ":unit"
	req := &model.DeviceReplaceRequest{DeviceToken: "unit"}
	start := func() (*model.DeviceReplaceResult, error) { return api.ReplaceDevice(ctx, req, "tech", time.Now()) }
	// The proxy mesh fixture requires Unix. Hold a private bootstrap address
	// and let the two followers dial the first broker's real route listener.
	seed, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = seed.Close() })
	first := startUnitBroker(t, 0, "", seed.Addr().String())
	route := first.ClusterAddr().String()
	servers := []*natsserver.Server{first, startUnitBroker(t, 1, "", route), startUnitBroker(t, 2, "", route)}
	require.Eventually(t, func() bool {
		return slices.ContainsFunc(servers, func(s *natsserver.Server) bool { return len(s.JetStreamClusterPeers()) == 3 })
	}, 30*time.Second, 100*time.Millisecond)
	sys := unitNATS(t, servers[0], "sys")
	app := unitNATS(t, servers[0], "app")
	observer := &CalloutResponder{publisherObserver: sys}
	pods := map[string]string{"dc-nats-0": "uid-0", "dc-nats-1": "uid-1", "dc-nats-2": "uid-2"}
	connect := func(i int, clientID string) net.Conn {
		t.Helper()
		c := unitMQTT(t, servers[i], clientID, "app")
		p, err := packets.ReadPacket(c)
		require.NoError(t, err)
		require.Zero(t, p.(*packets.ConnackPacket).ReturnCode)
		return c
	}
	unrelated := connect(0, id+"-other")
	oldSocket := connect(2, id+":historical")
	var looks int
	var fault string
	var competing func()
	look := func(ctx context.Context) (cj.BrokerPin, error) {
		looks++
		if fault == "timeout" {
			<-ctx.Done()
			return "", ctx.Err()
		}
		g, err := unitBrokerCensus(3)(ctx)
		if err != nil {
			return "", err
		}
		if fault == "changed" && looks == 2 {
			g.Revision = "next"
		}
		l := cj.ShadowLook{ShadowBoot: cj.ShadowBoot{BootID: "dm"}, LookID: fmt.Sprint(looks)}
		observation, err := observer.ObservePublisherBrokers(ctx, cj.PublisherBrokerLook{Look: l, Pods: pods})
		if err != nil {
			return "", err
		}
		if fault == "missing" {
			servers[2].Shutdown()
		}
		if fault == "stale" {
			observation.Servers["dc-nats-1"] = cj.ShadowServerObservation{ID: r.srv.ID(), PodUID: "uid-1"}
		}
		if looks == 1 && competing != nil {
			competing()
		}
		return observation.Pin(l, g)
	}
	pending := func(result *model.DeviceReplaceResult, err error, want string) model.UnitReplacement {
		t.Helper()
		require.ErrorContains(t, err, want)
		require.Nil(t, result)
		var op model.UnitReplacement
		require.NoError(t, db.Where("device_id = ?", old.DeviceId).Take(&op).Error)
		require.Nil(t, op.Generation)
		var credential model.DeviceCredential
		require.NoError(t, db.Where("device_id = ?", old.DeviceId).Take(&credential).Error)
		require.Equal(t, old.ID, credential.ID)
		require.True(t, credential.Enabled)
		return op
	}

	api.Replacement = WithUnitMQTTClearance(acceptingReplacementBoundary{}, look, sys, app, "inst-1")
	// Interrupt the callout after the successful lookup, on its way to signing.
	// Prepare must finish and leave the old credential fenced even if the kick fails.
	var startErr error
	r.resp.tenantFenced = func(context.Context, string) error {
		var result *model.DeviceReplaceResult
		result, startErr = start()
		require.Nil(t, result)
		return nil
	}
	request := testRequestFromClient(t, r.tenant+":"+bearer, "", id)
	// The synthetic callout and DB run synchronously inside the explicit checkpoint.
	r.resp.lookupTimeout = 15 * time.Second
	signed, why := r.resp.authorize(request)
	require.Empty(t, signed)
	require.Equal(t, genericAuthFailure, why)
	op := pending(nil, startErr, "check kick access to dc-nats-2")
	r.resp.tenantFenced = noFence
	binding := unitswap.Binding{Tenant: r.tenant, Incarnation: rdb.TenantIncarnation{Known: true, Epoch: *op.TenantEpoch},
		DeviceID: op.DeviceID, Operation: op.Operation, Expected: op.Expected, Next: op.NextGeneration}
	resume := func() (*model.DeviceReplaceResult, error) {
		return api.ResumeReplacement(ctx, req, "tech", time.Now(), binding)
	}
	boundary := WithUnitMQTTClearance(acceptingReplacementBoundary{}, look, sys, sys, "inst-1")
	api.Replacement = boundary
	fault = "stale"
	result, err := resume()
	pending(result, err, "Restore dc-nats-1")
	fault = "timeout"
	timed, cancel := context.WithTimeout(ctx, 3*time.Second)
	result, err = api.ResumeReplacement(timed, req, "tech", time.Now(), binding)
	cancel()
	pending(result, err, "restore broker and census responsiveness")
	require.ErrorIs(t, err, context.DeadlineExceeded)

	fault = ""
	var survivor net.Conn
	api.Replacement = replacementKickHook{boundary, func() { survivor = connect(0, id+":late") }}
	result, err = resume()
	pending(result, err, "still has MQTT connections on dc-nats-0")
	require.NoError(t, survivor.Close())
	require.NoError(t, oldSocket.SetDeadline(time.Now().Add(2*time.Second)))
	_, err = packets.ReadPacket(oldSocket)
	require.ErrorIs(t, err, io.EOF)

	api.Replacement = boundary
	fault = "changed"
	looks = 0
	result, err = resume()
	pending(result, err, "broker pods or containers changed")

	fault = ""
	looks = 0
	if db.Dialector.Name() == "postgres" {
		// Another replica has its own pool, so only the database lock can refuse it.
		peer := opts.newApi(t, r.srv)
		peer.DeviceSecretKey, peer.Replacement = api.DeviceSecretKey, boundary
		competing = func() {
			_, err := resume()
			require.ErrorIs(t, err, model.ErrReplacementBusy)
			_, err = peer.ResumeReplacement(ctx, req, "tech", time.Now(), binding)
			require.ErrorContains(t, err, "is being cleared")
		}
	}
	started := time.Now()
	result, err = resume()
	require.NoError(t, err)
	require.GreaterOrEqual(t, time.Since(started), UnitMQTTAuthSettle)
	require.Equal(t, 2, looks, "resume needs two fresh looks")
	_, err = r.connect(id, r.tenant+":"+bearer, "")
	require.ErrorIs(t, err, io.EOF)
	current, err := r.connect(id, r.tenant+":"+result.NewCredential.IssuedCredentialId, "")
	require.NoError(t, err)
	// A retry after commit returns the recorded swap, and no bearer ever comes back.
	again, err := resume()
	require.NoError(t, err)
	require.Equal(t, result.Replacement.ID, again.Replacement.ID)
	require.Nil(t, again.NewCredential)
	require.True(t, current.IsConnectionOpen())
	require.Equal(t, 2, looks, "a committed operation must never walk again")
	var credentials int64
	require.NoError(t, db.Model(&model.DeviceCredential{}).Where("device_id = ?", old.DeviceId).Count(&credentials).Error)
	require.EqualValues(t, 2, credentials)
	require.NoError(t, unrelated.SetDeadline(time.Now().Add(2*time.Second)))
	require.NoError(t, packets.NewControlPacket(packets.Pingreq).Write(unrelated))
	ping, err := packets.ReadPacket(unrelated)
	require.NoError(t, err)
	require.IsType(t, &packets.PingrespPacket{}, ping)
	fault = "missing"
	result, err = start()
	require.Nil(t, result)
	require.ErrorContains(t, err, "Restore dc-nats-2")
}

func TestUnitMQTTClearanceStopsWhenTheLockCheckFails(t *testing.T) {
	srv := startUnitBroker(t, 0, "")
	sys := unitNATS(t, srv, "sys")
	old := unitMQTT(t, srv, outgoingMQTTClient+":historical", "app")
	packet, err := packets.ReadPacket(old)
	require.NoError(t, err)
	require.Zero(t, packet.(*packets.ConnackPacket).ReturnCode)

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	lost := errors.New("replacement lock lost")
	err = ClearUnitMQTT(ctx, unitBrokerCensus(1), sys, sys, "inst-1", "acme", "unit", func(context.Context) error { return lost })
	require.ErrorIs(t, err, lost)
	// The check failed before the KICK, so the outgoing connection must still be open.
	require.NoError(t, old.SetReadDeadline(time.Now().Add(300*time.Millisecond)))
	_, err = packets.ReadPacket(old)
	var timeout net.Error
	require.ErrorAs(t, err, &timeout)
	require.True(t, timeout.Timeout(), "a kick was sent after the lock check failed: %v", err)
}

func TestUnitMQTTClearanceRefusesWithoutALockCheck(t *testing.T) {
	srv := startUnitBroker(t, 0, "")
	sys := unitNATS(t, srv, "sys")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	require.NotPanics(t, func() {
		err := ClearUnitMQTT(ctx, unitBrokerCensus(1), sys, sys, "inst-1", "acme", "unit", nil)
		require.ErrorContains(t, err, "lock check")
	})
}

func TestUnitMQTTClearanceKeepsTheCauseWhenTheContextEnds(t *testing.T) {
	srv := startUnitBroker(t, 0, "")
	sys := unitNATS(t, srv, "sys")
	censusDown := errors.New("census is down")
	boundary := WithUnitMQTTClearance(nil, func(context.Context) (cj.BrokerPin, error) { return "", censusDown },
		sys, sys, "inst-1").(mqttReplacementBoundary)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err := boundary.ClearMQTT(ctx, unitswap.Binding{Tenant: "acme"}, "unit", func(context.Context) error { return nil })
	require.ErrorIs(t, err, censusDown, "the context ending must not replace the cause")
	require.ErrorIs(t, err, context.Canceled)
}

func TestUnitMQTTClearanceBoundsEachBrokerRequest(t *testing.T) {
	srv := startUnitBroker(t, 0, "")
	sys := unitNATS(t, srv, "sys")
	old := unitMQTTRequestBound
	unitMQTTRequestBound = 100 * time.Millisecond
	t.Cleanup(func() { unitMQTTRequestBound = old })
	request := func(ctx context.Context, subject string, body []byte) (*nats.Msg, error) {
		if !strings.HasSuffix(subject, ".CONNZ") {
			return sys.RequestWithContext(ctx, subject, body)
		}
		<-ctx.Done() // a stalled broker answers nothing
		return nil, ctx.Err()
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	err := clearUnitMQTT(ctx, unitBrokerCensus(1), request, request, "inst-1", "acme", "unit", 0)
	require.ErrorContains(t, err, "CONNZ access to dc-nats-0")
	// The stalled request ended on its own bound: had it waited for the caller's deadline, ctx would be done.
	require.NoError(t, ctx.Err(), "one stalled request held the whole clearance deadline")
}
