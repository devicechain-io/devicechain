// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/nats-io/jwt/v2"
	natsserver "github.com/nats-io/nats-server/v2/server"
	nats "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"

	esproto "github.com/devicechain-io/dc-event-sources/proto"
	mscfg "github.com/devicechain-io/dc-microservice/config"
	core "github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/natsauth"
	"github.com/devicechain-io/dc-microservice/streams"
	dctest "github.com/devicechain-io/dc-microservice/test"
)

// A DEVICE'S MQTT LAST WILL, THROUGH THE REAL INGEST PATH.
//
// A Will is the one device message the device never sends: the broker publishes it, on the
// device's behalf, when the connection ends without a DISCONNECT. Nothing in the platform
// depends on Wills today, but a device may set one, and the broker publishes it as that
// device. So two things about it are claims about the broker that no unit test can make:
//
//   - a Will on the device's own events topic is captured, decoded and stored like any
//     QoS 1 publish of that device, attributed to the device and tenant it was granted as;
//   - a Will on a topic outside the device's grant (another tenant's, another device's) is
//     refused by the broker exactly as an ordinary publish there would be, so the Will is
//     not a way to write as someone else.
//
// The broker here is configured the way the deployed one is: an APP account with the static
// service login, and an auth_callout whose responder authenticates each device and mints its
// grant with the platform's own natsauth.SignDeviceUserJWT (the device-management callout,
// minus its credential store). The ingest half is the real one: the capture-stream source
// over the durable reader the service builds, its decode workers, and the ordered writer to
// inbound-events. "Stored" below means held in the inbound-events stream, the durable hand-
// off event-sources owns; what event-management does after that is not this test's claim.
//
// Only the capture-stream path is covered, which is the default. With MqttFailClosed on, a
// QoS 1 publish is read from the gateway's message store instead; a Will is not.

const (
	willTenant      = "acme"
	willOtherTenant = "globex"
	willDevice      = "sensor-001"
	willOtherDevice = "sensor-002"
	// willMarkerDevice publishes the end markers. It is a third device on purpose: a marker
	// from the device under test would reuse its client id, and a CONNECT that takes over a
	// session the broker has not yet closed discards that session's Will, which would make
	// every absence below hold for the wrong reason.
	willMarkerDevice = "sensor-003"
	// willArrivalBound is how long a Will may take from the connection's end to the stored
	// event. Generous for CI; the measured figure on a quiet machine is well under a second.
	willArrivalBound = 15 * time.Second
)

// willRig is one broker with the callout on, the service-side ingest running against it,
// and a raw observer of every device-events subject the broker publishes.
type willRig struct {
	t        *testing.T
	srv      *natsserver.Server
	log      *willBrokerLog
	mqttPort int
	js       nats.JetStreamContext
	// secrets is the one password per "{tenant}:{device}" the responder accepts.
	secrets map[string]string

	mu sync.Mutex
	// observed is every subject the broker published under the device-events wildcard, in
	// arrival order: what reached the capture stream's subject space at all, whether or not
	// it was later stored.
	observed []string
}

func startWillRig(t *testing.T) *willRig {
	t.Helper()
	creds, err := natsauth.GenerateCredentials()
	require.NoError(t, err)

	dir := dctest.JetStreamStoreDir(t)
	conf := filepath.Join(dir, "nats.conf")
	require.NoError(t, os.WriteFile(conf, []byte(fmt.Sprintf(`
listen: "127.0.0.1:-1"
server_name: "will-capture"
jetstream { store_dir: %q }
mqtt { host: "127.0.0.1", port: -1 }
system_account: SYS
accounts {
  APP { jetstream: enabled, users: [{user: %q, password: %q}] }
  SYS {}
}
authorization {
  timeout: 5
  auth_callout { issuer: %q, auth_users: [%q], account: "APP" }
}
`, filepath.Join(dir, "js"), natsauth.ServiceUser, creds.ServicePassword, creds.IssuerPublic,
		natsauth.ServiceUser)), 0o600))
	opts, err := natsserver.ProcessConfigFile(conf)
	require.NoError(t, err)
	opts.NoLog, opts.NoSigs = true, true
	srv, err := natsserver.NewServer(opts)
	require.NoError(t, err)
	log := &willBrokerLog{}
	srv.SetLoggerV2(log, false, false, false)
	go srv.Start()
	require.True(t, srv.ReadyForConnections(20*time.Second), "embedded broker not ready")
	t.Cleanup(srv.Shutdown)

	r := &willRig{t: t, srv: srv, log: log, mqttPort: dctest.MQTTPort(t, srv), secrets: map[string]string{
		willTenant + ":" + willDevice:       "pw-" + willDevice,
		willTenant + ":" + willOtherDevice:  "pw-" + willOtherDevice,
		willTenant + ":" + willMarkerDevice: "pw-" + willMarkerDevice,
	}}

	svc, err := nats.Connect(srv.ClientURL(), nats.UserInfo(natsauth.ServiceUser, creds.ServicePassword))
	require.NoError(t, err)
	t.Cleanup(svc.Close)
	r.js, err = svc.JetStream()
	require.NoError(t, err)

	// The responder: username "{tenant}:{device}", the device's own password, and an MQTT
	// client id that is the device's own; then the platform's grant for exactly that device.
	_, err = svc.Subscribe(natsauth.AuthCalloutRequestSubject, func(msg *nats.Msg) {
		rc, err := jwt.DecodeAuthorizationRequestClaims(string(msg.Data))
		if err != nil {
			return
		}
		req := rc.AuthorizationRequest
		tenant, device, _ := strings.Cut(req.ConnectOptions.Username, ":")
		var userJWT, errMsg string
		required, cerr := messaging.DeviceClientID(testInstance, tenant, device)
		switch {
		case cerr != nil:
			errMsg = "bad identity"
		case r.secrets[req.ConnectOptions.Username] == "" ||
			req.ConnectOptions.Password != r.secrets[req.ConnectOptions.Username]:
			errMsg = "device authentication failed"
		case !messaging.DeviceClientIDMatches(req.ClientInformation.MQTT, required):
			errMsg = "client id is not the device's own"
		default:
			userJWT, err = natsauth.SignDeviceUserJWT(creds.IssuerSeed, req.UserNkey, testInstance, tenant, device,
				time.Now(), time.Hour)
			if err != nil {
				errMsg = err.Error()
			}
		}
		resp, err := natsauth.EncodeAuthResponse(creds.IssuerSeed, req.Server.ID, req.UserNkey, userJWT, errMsg)
		if err != nil {
			return
		}
		_ = msg.Respond([]byte(resp))
	})
	require.NoError(t, err)

	_, err = svc.Subscribe(messaging.DeviceEventsWildcard(testInstance), func(m *nats.Msg) {
		r.mu.Lock()
		r.observed = append(r.observed, m.Subject)
		r.mu.Unlock()
	})
	require.NoError(t, err)
	require.NoError(t, svc.Flush())

	r.startIngest(srv.ClientURL(), creds.ServicePassword)
	return r
}

// willBrokerLog keeps the broker's error lines, which is where it reports a publish it
// refused for permissions ("Publish Violation - Subject ..."). That line is the positive
// evidence that the broker evaluated a Will and refused it: without it, "nothing was stored"
// could equally mean the Will had not been published YET.
type willBrokerLog struct {
	mu   sync.Mutex
	errs []string
}

func (l *willBrokerLog) Noticef(string, ...interface{}) {}
func (l *willBrokerLog) Warnf(string, ...interface{})   {}
func (l *willBrokerLog) Fatalf(string, ...interface{})  {}
func (l *willBrokerLog) Debugf(string, ...interface{})  {}
func (l *willBrokerLog) Tracef(string, ...interface{})  {}
func (l *willBrokerLog) Errorf(format string, v ...interface{}) {
	l.mu.Lock()
	l.errs = append(l.errs, fmt.Sprintf(format, v...))
	l.mu.Unlock()
}

func (l *willBrokerLog) refusedPublishTo(subject string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	want := fmt.Sprintf("Publish Violation - Subject %q", subject)
	for _, e := range l.errs {
		if strings.Contains(e, want) {
			return true
		}
	}
	return false
}

// startIngest runs the service side: the broker manager authenticated as the service login,
// the durable capture reader and the inbound-events writer it builds, and the capture-stream
// source over them. The reader ensures the capture stream, so it exists before any device
// connects.
func (r *willRig) startIngest(serverURL, servicePassword string) {
	t := r.t
	u, err := url.Parse(serverURL)
	require.NoError(t, err)
	port, err := strconv.Atoi(u.Port())
	require.NoError(t, err)
	ms := &core.Microservice{InstanceId: testInstance, FunctionalArea: "event-sources", Readiness: core.NewReadinessGate()}
	ms.InstanceConfiguration.Infrastructure.Nats = mscfg.NatsConfiguration{Hostname: u.Hostname(), Port: uint32(port),
		Auth: mscfg.NatsAuthConfiguration{User: natsauth.ServiceUser, Password: servicePassword}}
	ms.Readiness.MarkReadyWithoutAuthSurface()

	var reader messaging.MessageReader
	var writer messaging.OrderedWriter
	nmgr := messaging.NewNatsManager(ms, core.NewNoOpLifecycleCallbacks(), func(n *messaging.NatsManager) error {
		rd, err := n.NewReader(streams.DeviceEventsCapture)
		if err != nil {
			return err
		}
		reader = rd
		writer, err = NewInboundWriter(n, pinnedWindow)
		return err
	})
	nmgr.RecordMaxDeliveries(func(*messaging.NatsManager) (messaging.MaxDeliveryFunc, error) {
		return func(context.Context, messaging.MaxDelivery) (messaging.MaxDeliveryOutcome, error) {
			t.Error("a capture message ran out of deliveries")
			return messaging.MaxDeliveryLettered, nil
		}, nil
	})
	ctx := context.Background()
	require.NoError(t, nmgr.Initialize(ctx))
	require.NoError(t, nmgr.Start(ctx))
	t.Cleanup(func() { _ = nmgr.Stop(context.Background()) })

	src := NewGatewayJetStreamSource(nil, "gw-will", NewJsonDecoder(map[string]string{}),
		func(string, []byte) {}, benchInboundMessage,
		func(_ string, _ string, payload []byte, err error) error {
			t.Errorf("unexpected failed-decode of %q: %v", payload, err)
			return nil
		}, nil, admitAllReadings, nil)
	require.NoError(t, src.Initialize(ctx))
	src.SetReader(reader)
	src.SetWriter(writer)
	require.NoError(t, src.Start(ctx))
	t.Cleanup(func() { _ = src.Stop(context.Background()) })
}

// storedWill is one event held in inbound-events.
type storedWill struct {
	subject, device, altId string
	// brokerAsserted is the mark the resolver reads in required-auth mode: a Will carries no
	// body credential, so without it the resolver refuses the event as unauthenticated.
	brokerAsserted bool
}

// stored reads every event inbound-events holds.
func (r *willRig) stored() []storedWill {
	t := r.t
	name := messaging.StreamName(testInstance, streams.InboundEvents)
	info, err := r.js.StreamInfo(name)
	require.NoError(t, err)
	var out []storedWill
	if info.State.Msgs == 0 {
		return out
	}
	for seq := info.State.FirstSeq; seq <= info.State.LastSeq; seq++ {
		m, err := r.js.GetMsg(name, seq)
		require.NoError(t, err)
		ev, err := esproto.UnmarshalUnresolvedEvent(m.Data)
		require.NoError(t, err)
		s := storedWill{subject: m.Subject, device: ev.Device, brokerAsserted: ev.BrokerAsserted}
		if ev.AltId != nil {
			s.altId = *ev.AltId
		}
		out = append(out, s)
	}
	return out
}

// awaitStored waits for the event with altId to be stored, and returns it with how long it
// took from since.
func (r *willRig) awaitStored(altId string, since time.Time, what string) (storedWill, time.Duration) {
	r.t.Helper()
	var got storedWill
	found := func() bool {
		for _, s := range r.stored() {
			if s.altId == altId {
				got = s
				return true
			}
		}
		return false
	}
	require.Eventually(r.t, found, willArrivalBound, 20*time.Millisecond,
		"%s (altId %q) was not stored in inbound-events within %v", what, altId, willArrivalBound)
	return got, time.Since(since)
}

func (r *willRig) observedSubjects() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.observed...)
}

// willBody is a Measurement the JSON decoder accepts for device, marked with altId.
func willBody(device, altId string) []byte {
	return []byte(fmt.Sprintf(`{"device":%q,"altId":%q,"eventType":"Measurement",`+
		`"payload":{"entries":[{"measurements":{"battery":"0"}}]}}`, device, altId))
}

func eventsTopic(tenant, device string) string {
	return messaging.SubjectToMqttTopic(messaging.DeviceEventsSubject(testInstance, tenant, device))
}

// willClient is a device connection whose socket the test holds, so it can end it without
// a DISCONNECT, the way a device losing power or network does.
type willClient struct {
	cl   mqtt.Client
	mu   sync.Mutex
	conn net.Conn
}

// connectWithWill connects as tenant/device with a QoS 1 Will of body on willTopic, or with
// no Will when willTopic is empty.
func (r *willRig) connectWithWill(device, willTopic string, body []byte) *willClient {
	t := r.t
	t.Helper()
	clientID, err := messaging.DeviceClientID(testInstance, willTenant, device)
	require.NoError(t, err)
	wc := &willClient{}
	opts := mqtt.NewClientOptions()
	opts.AddBroker(fmt.Sprintf("tcp://127.0.0.1:%d", r.mqttPort))
	opts.SetClientID(clientID)
	opts.SetUsername(willTenant + ":" + device)
	opts.SetPassword(r.secrets[willTenant+":"+device])
	opts.SetAutoReconnect(false)
	opts.SetConnectRetry(false)
	opts.SetConnectionLostHandler(func(mqtt.Client, error) {})
	if willTopic != "" {
		opts.SetBinaryWill(willTopic, body, 1, false)
	}
	opts.SetCustomOpenConnectionFn(func(uri *url.URL, _ mqtt.ClientOptions) (net.Conn, error) {
		c, err := net.DialTimeout("tcp", uri.Host, 10*time.Second)
		if err == nil {
			wc.mu.Lock()
			wc.conn = c
			wc.mu.Unlock()
		}
		return c, err
	})
	wc.cl = mqtt.NewClient(opts)
	tok := wc.cl.Connect()
	require.True(t, tok.WaitTimeout(20*time.Second), "connect timed out for %s", device)
	require.NoError(t, tok.Error(), "connect refused for %s", device)
	t.Cleanup(func() { wc.cl.Disconnect(50) })
	return wc
}

// sever ends the connection with no DISCONNECT: the broker sees the socket close.
func (wc *willClient) sever(t *testing.T) {
	t.Helper()
	wc.mu.Lock()
	c := wc.conn
	wc.mu.Unlock()
	require.NotNil(t, c, "the device's socket was never captured")
	require.NoError(t, c.Close())
}

// publishMarker publishes an ordinary QoS 1 event as the marker device, awaits its PUBACK and
// then its storage: the end marker, which also shows the ingest path was live throughout.
func (r *willRig) publishMarker(altId string) {
	r.t.Helper()
	device := willMarkerDevice
	wc := r.connectWithWill(device, "", nil)
	pub := wc.cl.Publish(eventsTopic(willTenant, device), 1, false, willBody(device, altId))
	require.True(r.t, pub.WaitTimeout(10*time.Second), "marker publish timed out")
	require.NoError(r.t, pub.Error())
	wc.cl.Disconnect(250)
	r.awaitStored(altId, time.Now(), "the end marker")
}

// The positive arm: a device that sets a telemetry Will on its own events topic and then
// drops off the network has that Will captured, decoded and stored as its own event.
func TestAnUngracefulDisconnectStoresTheDevicesWill(t *testing.T) {
	r := startWillRig(t)
	wc := r.connectWithWill(willDevice, eventsTopic(willTenant, willDevice), willBody(willDevice, "will-abrupt"))

	require.Empty(t, r.stored(), "nothing may be stored before the device drops")
	cut := time.Now()
	wc.sever(t)

	got, took := r.awaitStored("will-abrupt", cut, "the Will of a device that dropped without DISCONNECT")
	require.Equal(t, messaging.ScopedSubject(testInstance, willTenant, streams.InboundEvents), got.subject,
		"the Will was stored under another tenant than the one the device was granted as")
	require.Equal(t, willDevice, got.device, "the Will was attributed to another device")
	require.True(t, got.brokerAsserted,
		"the stored Will lost the broker's assertion, so a required-auth resolver would refuse it for want of a credential")
	require.Less(t, took, willArrivalBound)
	t.Logf("Will stored %v after the connection was cut", took)

	// Exactly once: one Will, one stored event.
	n := 0
	for _, s := range r.stored() {
		if s.altId == "will-abrupt" {
			n++
		}
	}
	require.Equal(t, 1, n, "the Will was stored %d times", n)
}

// The graceful control: a DISCONNECT discards the Will, so nothing is published for it.
// Without this the positive arm would also pass against a broker (or a harness) that
// published every Will on every close.
func TestAGracefulDisconnectPublishesNoWill(t *testing.T) {
	r := startWillRig(t)
	before := r.srv.NumClients()
	wc := r.connectWithWill(willDevice, eventsTopic(willTenant, willDevice), willBody(willDevice, "will-graceful"))
	wc.cl.Disconnect(250)

	// On a DISCONNECT the broker drops the Will and runs its closed-session handling (where a
	// Will is published) BEFORE it unregisters the connection, so once the connection is gone
	// from the broker's table, a Will it was going to publish has been published.
	require.Eventually(t, func() bool { return r.srv.NumClients() == before }, 10*time.Second, 10*time.Millisecond,
		"the broker never closed the device's connection after DISCONNECT")
	r.publishMarker("marker-graceful")

	stored := r.stored()
	require.Len(t, stored, 1, "exactly the marker must be stored, got %+v", stored)
	require.Equal(t, "marker-graceful", stored[0].altId,
		"a Will was stored for a connection that ended with DISCONNECT; the broker must discard it")
	for _, s := range r.observedSubjects() {
		require.NotEqual(t, messaging.DeviceEventsSubject(testInstance, willTenant, willDevice), s,
			"the broker published on the device's subject after a DISCONNECT: its Will was not discarded")
	}
}

// The authorization control: a Will is a publish the broker makes as the device, so it is
// held to the device's grant. A Will on another tenant's topic, or on another device's topic
// in the same tenant, is refused by the broker and never reaches the capture stream, let
// alone inbound-events; the connection itself is admitted, since the grant is checked when
// the Will is published, not at CONNECT.
func TestAWillOutsideTheDevicesGrantIsNeverStored(t *testing.T) {
	cases := []struct {
		name, topic, subject string
		// body names the device the TOPIC addresses, so that if the broker let it through the
		// decoder would accept it rather than refuse it on a device mismatch: the refusal
		// asserted here must be the broker's.
		body []byte
	}{
		{name: "another tenant", topic: eventsTopic(willOtherTenant, willDevice),
			subject: messaging.DeviceEventsSubject(testInstance, willOtherTenant, willDevice),
			body:    willBody(willDevice, "will-cross")},
		{name: "another device", topic: eventsTopic(willTenant, willOtherDevice),
			subject: messaging.DeviceEventsSubject(testInstance, willTenant, willOtherDevice),
			body:    willBody(willOtherDevice, "will-cross")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := startWillRig(t)
			wc := r.connectWithWill(willDevice, tc.topic, tc.body)
			wc.sever(t)

			// The broker's own word that it evaluated the Will against the grant and refused
			// it. Without this the absences below could hold only because the Will had not been
			// published yet.
			require.Eventually(t, func() bool { return r.log.refusedPublishTo(tc.subject) },
				willArrivalBound, 20*time.Millisecond,
				"the broker never refused the Will on %s; it was published or never evaluated", tc.subject)
			r.publishMarker("marker-cross")

			for _, s := range r.observedSubjects() {
				require.NotEqual(t, tc.subject, s,
					"the broker published a Will outside the device's grant (%s)", tc.subject)
			}
			for _, s := range r.stored() {
				require.NotEqual(t, "will-cross", s.altId,
					"a Will outside the device's grant was stored: %+v", s)
				require.Equal(t, messaging.ScopedSubject(testInstance, willTenant, streams.InboundEvents), s.subject,
					"an event was stored for another tenant: %+v", s)
			}
		})
	}
}
