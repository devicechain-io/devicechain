// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package e2e_test

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	dmtest "github.com/devicechain-io/dc-device-management/test"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/natsauth"
	"github.com/devicechain-io/dc-microservice/rdb"
	putest "github.com/devicechain-io/dc-microservice/rdb/partialupdatetest"
	dctest "github.com/devicechain-io/dc-microservice/test"
	"github.com/devicechain-io/dc-mqtt5-bench/rig"
	"github.com/devicechain-io/dc-mqtt5-frontend/frontend"
	"github.com/eclipse/paho.golang/paho"
	paho3 "github.com/eclipse/paho.mqtt.golang"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const token1 = "e2e-access-token-0123456789abcdefghij" // an ACCESS_TOKEN credential id (the bearer)

// newDeviceManagement is the REAL device-management model over SQLite, holding two devices and one
// access-token credential for sensor-1.
func newDeviceManagement(t *testing.T) (*model.Api, context.Context) {
	tables := []any{&model.EntityGroupFacetRef{}, &model.Device{}, &model.DeviceType{}, &model.DeviceProfile{}, &model.DeviceProfileVersion{}, &model.AutomationReviewPolicy{}, &model.AutomationReviewPolicyChange{}, &model.AutomationReviewBreakGlass{},
		&model.DeviceProfileActivation{}, &model.MetricDefinition{}, &model.CommandDefinition{}, &model.DetectionRule{},
		&model.DetectionRuleScopeRef{}, &model.ProvisioningProfile{}, &model.DeviceCredential{}, &model.PendingSessionKick{}, &model.PendingRevocationKick{}, &model.PendingRevocationExpansion{}, &model.PendingRevocationExpansionSerial{}}
	api := model.NewApi(&rdb.RdbManager{Database: putest.NewSQLiteDB(t, tables...)})
	api.DeviceSecretKey = dmtest.DeviceSecretKey()
	ctx := putest.TenantContext("acme")()
	_, err := api.CreateDeviceType(ctx, &model.DeviceTypeCreateRequest{Token: "dt-a"})
	require.NoError(t, err)
	for _, d := range []string{"sensor-1", "sensor-2"} {
		_, err = api.CreateDevice(ctx, &model.DeviceCreateRequest{Token: d, DeviceTypeToken: "dt-a"})
		require.NoError(t, err)
	}
	_, err = api.CreateDeviceCredential(ctx, &model.DeviceCredentialCreateRequest{Token: "cred-1", DeviceToken: "sensor-1",
		CredentialType: string(model.CredentialAccessToken), CredentialId: token1, Enabled: true})
	require.NoError(t, err)
	return api, ctx
}

type fixture struct {
	broker  *rig.Broker
	front   *frontend.Server
	addr    string
	capture string
	js      nats.JetStreamContext
}

func start(t *testing.T, api model.DeviceManagementApi) *fixture {
	t.Helper()
	b, err := rig.Start(rig.Options{Dir: dctest.JetStreamStoreDir(t), MQTTPort: -1, ClientPort: -1}, api)
	require.NoError(t, err)
	t.Cleanup(b.Close)
	capture, err := b.CaptureStream(16 << 20)
	require.NoError(t, err)
	fnc, err := b.FrontendConn()
	require.NoError(t, err)
	t.Cleanup(fnc.Close)
	srv, err := frontend.New(frontend.DefaultConfig(), fnc, b.Authorizer(fnc))
	require.NoError(t, err)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(srv.Close)
	js, err := b.Service.JetStream()
	require.NoError(t, err)
	return &fixture{broker: b, front: srv, addr: ln.Addr().String(), capture: capture, js: js}
}

// dial5 is an MQTT 5 device (Eclipse Paho's Go client) on addr.
func dial5(t *testing.T, addr, username, clientID string, onMsg func(*paho.Publish)) (*paho.Client, error) {
	t.Helper()
	nc, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		return nil, err
	}
	cfg := paho.ClientConfig{Conn: nc}
	if onMsg != nil {
		cfg.OnPublishReceived = []func(paho.PublishReceived) (bool, error){func(r paho.PublishReceived) (bool, error) {
			onMsg(r.Packet)
			return true, nil
		}}
	}
	c := paho.NewClient(cfg)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := c.Connect(ctx, &paho.Connect{ClientID: clientID, KeepAlive: 30, CleanStart: true,
		Username: username, UsernameFlag: true}); err != nil {
		_ = nc.Close()
		return nil, err
	}
	t.Cleanup(func() { _ = c.Disconnect(&paho.Disconnect{}) })
	return c, nil
}

func publish1(t *testing.T, c *paho.Client, topic, payload string) byte {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pr, err := c.Publish(ctx, &paho.Publish{QoS: 1, Topic: topic, Payload: []byte(payload)})
	if pr == nil {
		require.NoError(t, err, "no PUBACK at all")
	}
	return pr.ReasonCode
}

func streamCount(t *testing.T, js nats.JetStreamContext, stream string) uint64 {
	t.Helper()
	si, err := js.StreamInfo(stream)
	require.NoError(t, err)
	return si.State.Msgs
}

// queueRecords reads every record of one lane's queue through its reader and ACKs it.
func queueRecords(t *testing.T, js nats.JetStreamContext, lane messaging.MQTT5Lane, n int) []*nats.Msg {
	t.Helper()
	stream := messaging.MQTT5QueueStream(rig.Instance, lane)
	info, err := js.StreamInfo(stream)
	require.NoError(t, err)
	durable := messaging.MQTT5QueueDurable(rig.Instance, lane, info.Created)
	sub, err := js.PullSubscribe("", durable, nats.Bind(stream, durable))
	require.NoError(t, err)
	defer func() { _ = sub.Unsubscribe() }()
	var got []*nats.Msg
	for len(got) < n {
		msgs, err := sub.Fetch(n-len(got), nats.MaxWait(5*time.Second))
		require.NoError(t, err)
		for _, m := range msgs {
			require.NoError(t, m.AckSync())
		}
		got = append(got, msgs...)
	}
	return got
}

// 🔴 Through the real callout, the listener's real broker grant and a real broker: a success PUBACK
// is a record in the lane's Preview work queue — not in the gateway's interest store — and it is
// still there after the only reader is deleted AFTER the PUBACK (the r4 re-review's scenario).
func TestPreviewAcceptsQoS1IntoItsWorkQueues(t *testing.T) {
	api, _ := newDeviceManagement(t)
	b, err := rig.Start(rig.Options{Dir: dctest.JetStreamStoreDir(t), MQTTPort: -1, ClientPort: -1}, api)
	require.NoError(t, err)
	t.Cleanup(b.Close)

	broker, err := b.Server.Varz(nil)
	require.NoError(t, err)
	ic := config.NewDefaultInstanceConfiguration()
	nc := &ic.Infrastructure.Nats
	nc.Hostname, nc.Port = "127.0.0.1", uint32(broker.Port)
	nc.Auth.User, nc.Auth.Password = natsauth.ServiceUser, b.Creds.ServicePassword
	nc.MqttFailClosed = true
	ic.ApplyDefaults()
	ms := &core.Microservice{InstanceId: rig.Instance, FunctionalArea: "event-sources", InstanceConfiguration: *ic}
	store := messaging.NewNatsManager(ms, core.LifecycleCallbacks{}, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
	defer cancel()
	require.NoError(t, store.ExecuteInitialize(ctx))
	t.Cleanup(func() { _ = store.ExecuteStop(context.Background()) })
	_, err = store.ReconcileMqttFailClosed(ctx)
	require.NoError(t, err, "the gateway's own store coexists, untouched by the Preview")
	js, err := b.Service.JetStream()
	require.NoError(t, err)
	const queueBytes = 64 << 10
	limits := messaging.MQTT5QueueLimits{MaxBytes: queueBytes, MaxMsgs: 1000, Replicas: 1}
	require.NoError(t, messaging.EnsureMQTT5Queues(ctx, js, rig.Instance, limits))
	// This test inspects the accepted queue records directly.
	handoff, err := messaging.QueueSubscribeSynced(b.Service, messaging.MQTT5HandoffHealthSubject(rig.Instance), "", func(msg *nats.Msg) {
		_ = msg.Respond([]byte(messaging.MQTT5HandoffMode(false)))
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = handoff.Unsubscribe() })

	fnc, err := b.FrontendConn()
	require.NoError(t, err)
	t.Cleanup(fnc.Close)
	auth := b.Authorizer(fnc)
	cfg := frontend.DefaultConfig()
	cfg.Instance = rig.Instance
	srv, err := frontend.New(cfg, fnc, auth)
	require.NoError(t, err)
	t.Cleanup(srv.Close)
	control, err := srv.ServeSessionControl()
	require.NoError(t, err)
	t.Cleanup(func() { _ = control.Unsubscribe() })
	require.NoError(t, srv.CheckRoute(ctx, auth.Probe), "the listener's own grant can check every queue")

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() { _ = srv.Serve(ln) }()
	t.Run("mixed responders use separate routes", func(t *testing.T) {
		legacyDoor := "$DC." + rig.Instance + ".mqtt5-authorize"
		legacy, err := messaging.QueueSubscribeSynced(b.Service, legacyDoor, "dc-device-mqtt5-frontend", func(*nats.Msg) {
			// The predecessor cannot claim its nonce under the current broker ACL.
		})
		require.NoError(t, err)
		defer func() { _ = legacy.Unsubscribe() }()
		// Observe every send to the legacy route, independent of the queue's choice.
		monitor, err := b.Service.SubscribeSync(legacyDoor)
		require.NoError(t, err)
		defer func() { _ = monitor.Unsubscribe() }()
		require.NoError(t, b.Service.FlushTimeout(time.Second))
		require.NoError(t, srv.CheckRoute(ctx, auth.Probe))
		require.True(t, srv.RouteReady())
		_, connectErr := dial5(t, ln.Addr().String(), "acme:"+token1, rig.ClientID("acme", "sensor-1"), nil)
		require.NoError(t, b.Service.FlushTimeout(time.Second))
		pending, _, err := monitor.Pending()
		require.NoError(t, err)
		require.Zero(t, pending, "a ready listener must never send CONNECTs to an incompatible queue")
		require.NoError(t, connectErr)
	})
	dev, err := dial5(t, ln.Addr().String(), "acme:"+token1, rig.ClientID("acme", "sensor-1"), nil)
	require.NoError(t, err)
	topics := map[messaging.MQTT5Lane]string{
		messaging.MQTT5LaneEvents:    rig.Instance + "/acme/devices/sensor-1/events",
		messaging.MQTT5LaneResponses: rig.Instance + "/acme/command-responses/sensor-1",
		messaging.MQTT5LaneReports:   rig.Instance + "/acme/device-reports/sensor-1",
	}
	gatewayBefore := streamCount(t, js, messaging.MqttMessageStore)
	for _, lane := range messaging.MQTT5Lanes() {
		require.NoError(t, srv.CheckRoute(ctx, auth.Probe))
		require.Zero(t, publish1(t, dev, topics[lane], topics[lane]), "a success PUBACK on the %s lane", lane)
		require.EqualValues(t, 1, streamCount(t, js, messaging.MQTT5QueueStream(rig.Instance, lane)))
	}
	require.Equal(t, gatewayBefore, streamCount(t, js, messaging.MqttMessageStore), "the Preview no longer appends to the gateway store")
	t.Run("failed health probe preserves established sessions", func(t *testing.T) {
		errProbe := errors.New("probe reply lost")
		require.ErrorIs(t, srv.CheckRoute(ctx, func(context.Context) error { return errProbe }), errProbe)
		require.Never(t, func() bool {
			select {
			case <-dev.Done():
				return true
			default:
				return false
			}
		}, 100*time.Millisecond, 10*time.Millisecond, "the session still holds its broker lease")
	})

	// 🔴 THE r4 SCENARIO: every lane's only reader is deleted AFTER the success PUBACK and before
	// any handoff. Nothing is lost; recreated readers recover each record with its device subject.
	for _, lane := range messaging.MQTT5Lanes() {
		stream := messaging.MQTT5QueueStream(rig.Instance, lane)
		info, err := js.StreamInfo(stream)
		require.NoError(t, err)
		require.NoError(t, js.DeleteConsumer(stream, messaging.MQTT5QueueDurable(rig.Instance, lane, info.Created)))
		require.EqualValues(t, 1, streamCount(t, js, stream), "the %s record went with its reader", lane)
	}
	require.NoError(t, messaging.EnsureMQTT5Queues(ctx, js, rig.Instance, limits))
	for _, lane := range messaging.MQTT5Lanes() {
		got := queueRecords(t, js, lane, 1)
		require.Equal(t, topics[lane], string(got[0].Data))
		original, ok := messaging.MQTT5QueueOriginal(rig.Instance, lane, got[0].Subject)
		require.True(t, ok)
		require.Equal(t, strings.ReplaceAll(topics[lane], "/", "."), original)
	}

	t.Run("a publish the queue cannot hold is refused in-band", func(t *testing.T) {
		require.NoError(t, srv.CheckRoute(ctx, auth.Probe))
		response, err := dev.Publish(ctx, &paho.Publish{QoS: 1, Topic: topics[messaging.MQTT5LaneEvents], Payload: make([]byte, queueBytes)})
		require.Error(t, err)
		require.NotNil(t, response, "a definite refusal is answered, not left unsettled")
		require.EqualValues(t, 0x97, response.ReasonCode)
		require.Zero(t, publish1(t, dev, topics[messaging.MQTT5LaneEvents], "after the refusal"), "the session goes on")
		got := queueRecords(t, js, messaging.MQTT5LaneEvents, 1)
		require.Equal(t, "after the refusal", string(got[0].Data))
	})

	t.Run("a queue that loses the contract withdraws admission", func(t *testing.T) {
		stream := messaging.MQTT5QueueStream(rig.Instance, messaging.MQTT5LaneReports)
		require.NoError(t, js.DeleteStream(stream))
		require.Error(t, srv.CheckRoute(ctx, auth.Probe))
		require.False(t, srv.RouteReady())
		response, err := dev.Publish(ctx, &paho.Publish{QoS: 1, Topic: topics[messaging.MQTT5LaneReports], Payload: []byte("no queue")})
		require.Error(t, err)
		require.NotNil(t, response)
		require.EqualValues(t, 0x97, response.ReasonCode, "refused before any append")
		_, err = dial5(t, ln.Addr().String(), "acme:"+token1, rig.ClientID("acme", "sensor-1"), nil)
		require.Error(t, err, "CONNECT is refused while a lane's queue is missing")
		require.NoError(t, messaging.EnsureMQTT5Queues(ctx, js, rig.Instance, limits))
		require.NoError(t, srv.CheckRoute(ctx, auth.Probe))
		dev, err := dial5(t, ln.Addr().String(), "acme:"+token1, rig.ClientID("acme", "sensor-1"), nil)
		require.NoError(t, err)
		require.Zero(t, publish1(t, dev, topics[messaging.MQTT5LaneReports], "after repair"))
	})
}

// 🔴 END TO END, through the real callout decision over the real device-management model.
func TestMqtt5FrontEndEndToEnd(t *testing.T) {
	api, ctx := newDeviceManagement(t)
	f := start(t, api)
	user := "acme:" + token1
	id := rig.ClientID("acme", "sensor-1")
	events := rig.Instance + "/acme/devices/sensor-1/events"

	var mu sync.Mutex
	var got []string
	dev, err := dial5(t, f.addr, user, id, func(p *paho.Publish) {
		mu.Lock()
		got = append(got, p.Topic+"="+string(p.Payload))
		mu.Unlock()
	})
	require.NoError(t, err, "the control: a device with its own access token and client id connects over MQTT 5")

	// (b)+(c): the device topic maps to the gateway's subject, and the PUBACK follows the stream's ack.
	before := streamCount(t, f.js, f.capture)
	require.Equal(t, byte(0), publish1(t, dev, events, `{"readings":[]}`))
	require.Equal(t, before+1, streamCount(t, f.js, f.capture), "a successful PUBACK means the capture stream holds it")
	m, err := f.js.GetLastMsg(f.capture, rig.Instance+".acme.devices.sensor-1.events")
	require.NoError(t, err)
	assert.Equal(t, `{"readings":[]}`, string(m.Data))

	// Another device's topic: refused on the wire (0x87), and nothing stored.
	assert.Equal(t, byte(0x87), publish1(t, dev, rig.Instance+"/acme/devices/sensor-2/events", "x"))
	assert.Equal(t, before+1, streamCount(t, f.js, f.capture))

	// A granted subject NO stream captures: no durable copy, so no positive PUBACK (0x80).
	assert.Equal(t, byte(0x80), publish1(t, dev, rig.Instance+"/acme/command-responses/sensor-1", "{}"),
		"a PUBACK without a durable copy would be a lie")

	// A full discard-new stream: 0x97 Quota exceeded, which tells the device to keep the message.
	_, err = f.js.AddStream(&nats.StreamConfig{Name: "reports", Subjects: []string{rig.Instance + ".acme.device-reports.>"},
		MaxMsgs: 1, Discard: nats.DiscardNew, Storage: nats.FileStorage})
	require.NoError(t, err)
	reports := rig.Instance + "/acme/device-reports/sensor-1"
	assert.Equal(t, byte(0), publish1(t, dev, reports, "1"))
	assert.Equal(t, byte(0x97), publish1(t, dev, reports, "2"))

	// (d) downlink: its own command subject is granted, another device's is not.
	sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	sa, err := dev.Subscribe(sctx, &paho.Subscribe{Subscriptions: []paho.SubscribeOptions{
		{Topic: rig.Instance + "/acme/device-commands/sensor-1", QoS: 1},
		{Topic: rig.Instance + "/acme/device-commands/sensor-2", QoS: 0},
	}})
	if sa == nil {
		require.NoError(t, err)
	}
	require.Equal(t, []byte{1, 0x87}, sa.Reasons)
	require.NoError(t, f.broker.Service.Publish(rig.Instance+".acme.device-commands.sensor-2", []byte("not yours")))
	require.NoError(t, f.broker.Service.Publish(rig.Instance+".acme.device-commands.sensor-1", []byte(`{"name":"reboot"}`)))
	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(got) == 1
	}, 5*time.Second, 20*time.Millisecond)
	mu.Lock()
	assert.Equal(t, []string{rig.Instance + `/acme/device-commands/sensor-1={"name":"reboot"}`}, got)
	mu.Unlock()

	// Refusals, each with the control above: wrong token, wrong client id, and a disabled device
	// (the decision reads current state, as the broker's callout does).
	_, err = dial5(t, f.addr, "acme:not-a-token-xxxxxxxxxxxxxxxxxxxxxxxx", id+":x", nil)
	assert.Error(t, err)
	_, err = dial5(t, f.addr, user, rig.ClientID("acme", "sensor-2"), nil)
	assert.Error(t, err)
	_, err = api.UpdateDevice(ctx, "sensor-1", &model.DeviceUpdateRequest{Enabled: dcgraphql.OptionalBoolOf(false)})
	require.NoError(t, err)
	_, err = dial5(t, f.addr, user, id+":again", nil)
	assert.Error(t, err, "a disabled device connected")
	_, err = api.UpdateDevice(ctx, "sensor-1", &model.DeviceUpdateRequest{Enabled: dcgraphql.OptionalBoolOf(true)})
	require.NoError(t, err)
	_, err = dial5(t, f.addr, user, id+":again", nil)
	assert.NoError(t, err, "control: re-enabled, it connects")
}

// The same device on the 3.1.1 gateway, beside it: 3.1.1 works there and MQTT 5 is refused, which
// is the gap this front end exists to close. And a 3.1.1 client on the front end is told why.
func TestCoexistenceWithTheNatsGateway(t *testing.T) {
	api, _ := newDeviceManagement(t)
	f := start(t, api)
	port, err := f.broker.MQTTPort()
	require.NoError(t, err)
	gw := fmt.Sprintf("127.0.0.1:%d", port)
	user := "acme:" + token1
	id := rig.ClientID("acme", "sensor-1")

	o := paho3.NewClientOptions().AddBroker("tcp://" + gw).SetClientID(id + ":v3").SetUsername(user).
		SetAutoReconnect(false).SetConnectRetry(false)
	c3 := paho3.NewClient(o)
	tok := c3.Connect()
	require.True(t, tok.WaitTimeout(10*time.Second))
	require.NoError(t, tok.Error(), "control: the same device connects to the 3.1.1 gateway")
	before := streamCount(t, f.js, f.capture)
	pt := c3.Publish(rig.Instance+"/acme/devices/sensor-1/events", 1, false, `{"via":"gateway"}`)
	require.True(t, pt.WaitTimeout(10*time.Second))
	require.NoError(t, pt.Error())
	require.Eventually(t, func() bool { return streamCount(t, f.js, f.capture) == before+1 }, 5*time.Second, 20*time.Millisecond,
		"the gateway's copy and the front end's land in the same capture stream")
	c3.Disconnect(100)

	_, err = dial5(t, gw, user, id+":v5", nil)
	require.Error(t, err, "nats-server's gateway speaks 3.1.1 only")
	t.Logf("MQTT 5 against the NATS gateway: %v", err)

	o2 := paho3.NewClientOptions().AddBroker("tcp://" + f.addr).SetClientID(id + ":v3b").SetUsername(user).
		SetAutoReconnect(false).SetConnectRetry(false).SetProtocolVersion(4)
	c := paho3.NewClient(o2)
	tok = c.Connect()
	require.True(t, tok.WaitTimeout(10*time.Second))
	require.Error(t, tok.Error())
	assert.True(t, strings.Contains(strings.ToLower(tok.Error().Error()), "protocol"), tok.Error().Error())
}

// Pipelining: many QoS 1 PUBLISHes in flight on one connection, every PUBACK successful and none
// held to the ack timeout (an ack loop that loses a settled future stalls here for 5 s each).
func TestPipelinedPublishesAllAckPromptly(t *testing.T) {
	api, _ := newDeviceManagement(t)
	f := start(t, api)
	dev, err := dial5(t, f.addr, "acme:"+token1, rig.ClientID("acme", "sensor-1"), nil)
	require.NoError(t, err)
	before := streamCount(t, f.js, f.capture)
	const n = 500
	start := time.Now()
	var wg sync.WaitGroup
	codes := make([]byte, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			codes[i] = publish1(t, dev, rig.Instance+"/acme/devices/sensor-1/events", fmt.Sprintf(`{"i":%d}`, i))
		}(i)
	}
	wg.Wait()
	for i, c := range codes {
		require.Equalf(t, byte(0), c, "publish %d", i)
	}
	assert.Less(t, time.Since(start), 4*time.Second, "an ack was held to the timeout")
	assert.Equal(t, before+n, streamCount(t, f.js, f.capture))
}

// Only the listener's login may publish on the door, and a request that is not sealed to the
// responder gets no answer.
func TestAuthorizationDoorRejectsPlaintextAndOtherPublishers(t *testing.T) {
	api, _ := newDeviceManagement(t)
	f := start(t, api)
	fnc, err := f.broker.FrontendConn()
	require.NoError(t, err)
	t.Cleanup(fnc.Close)
	_, err = fnc.Request(messaging.MQTT5AuthorizeSubject(rig.Instance), []byte("{}"), 200*time.Millisecond)
	require.ErrorIs(t, err, nats.ErrTimeout)

	denied := make(chan error, 1)
	svc, err := nats.Connect(f.broker.Server.ClientURL(), nats.UserInfo(natsauth.ServiceUser, f.broker.Creds.ServicePassword),
		nats.ErrorHandler(func(_ *nats.Conn, _ *nats.Subscription, err error) { denied <- err }))
	require.NoError(t, err)
	t.Cleanup(svc.Close)
	require.NoError(t, svc.Publish(messaging.MQTT5AuthorizeSubject(rig.Instance), []byte("{}")))
	select {
	case err := <-denied:
		require.ErrorContains(t, err, "Permissions Violation")
	case <-time.After(5 * time.Second):
		t.Fatal("broker did not reject service publish to the authorizer")
	}
}
