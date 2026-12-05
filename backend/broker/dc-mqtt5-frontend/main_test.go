// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/natsauth"
	dctest "github.com/devicechain-io/dc-microservice/test"
	"github.com/devicechain-io/dc-mqtt5-frontend/frontend"
	"github.com/eclipse/paho.golang/packets"
	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nkeys"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func validEnv(t *testing.T) map[string]string {
	t.Helper()
	seed, _, err := natsauth.GenerateXKey()
	if err != nil {
		t.Fatal(err)
	}
	_, responder, err := natsauth.GenerateXKey()
	if err != nil {
		t.Fatal(err)
	}
	acct, err := nkeys.CreateAccount()
	if err != nil {
		t.Fatal(err)
	}
	issuer, err := acct.PublicKey()
	if err != nil {
		t.Fatal(err)
	}
	return map[string]string{
		"DC_INSTANCE_ID": "inst-1", "DC_NATS_USER": natsauth.MQTT5FrontendUser, "DC_NATS_PASSWORD": "pw",
		"DC_MQTT5_XKEY_SEED": seed, "DC_MQTT5_RESPONDER_XKEY_PUBLIC": responder, "DC_MQTT5_ISSUER_PUBLIC": issuer,
	}
}

func TestSettingsDefaults(t *testing.T) {
	env := validEnv(t)
	s, err := readSettings(func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	if s.listen != ":1884" || s.opsListen != ":8083" || s.natsURL != "nats://dc-nats:4222" {
		t.Fatalf("defaults: %+v", s)
	}
	env["DC_MQTT5_TLS_CERT_FILE"], env["DC_MQTT5_TLS_KEY_FILE"] = "c", "k"
	if s, err = readSettings(func(k string) string { return env[k] }); err != nil || s.listen != ":8884" {
		t.Fatalf("TLS default listen: %q, %v", s.listen, err)
	}
}

// 🔴 FAIL CLOSED: every required value, and each half-configured pair, stops the process.
func TestSettingsRefuseWhatIsMissingOrWrong(t *testing.T) {
	for key, bad := range map[string]string{
		"DC_INSTANCE_ID":                 "",
		"DC_NATS_USER":                   "",
		"DC_NATS_PASSWORD":               "",
		"DC_MQTT5_XKEY_SEED":             "SUAnotacurveseed",
		"DC_MQTT5_RESPONDER_XKEY_PUBLIC": "ABADKEY",
		"DC_MQTT5_ISSUER_PUBLIC":         "XNOTANACCOUNT",
		"DC_MQTT5_TLS_CERT_FILE":         "cert-without-key",
	} {
		env := validEnv(t)
		env[key] = bad
		_, err := readSettings(func(k string) string { return env[k] })
		if err == nil {
			t.Errorf("%s=%q was accepted", key, bad)
			continue
		}
		if !strings.Contains(err.Error(), strings.TrimSuffix(key, "_FILE")) && key != "DC_NATS_PASSWORD" {
			t.Errorf("%s: the refusal does not name it: %v", key, err)
		}
	}
}

func TestPublicPreviewRequiresBothTLSConnections(t *testing.T) {
	env := validEnv(t)
	env["DC_MQTT5_PUBLIC"] = "true"
	env["DC_NATS_CA_FILE"] = "/broker/ca.crt"
	read := func() error {
		_, err := readSettings(func(k string) string { return env[k] })
		return err
	}
	if err := read(); err == nil {
		t.Fatal("public configuration accepted a plaintext device listener")
	}
	env["DC_MQTT5_TLS_CERT_FILE"], env["DC_MQTT5_TLS_KEY_FILE"] = "c", "k"
	delete(env, "DC_NATS_CA_FILE")
	if err := read(); err == nil {
		t.Fatal("public configuration accepted a plaintext broker connection")
	}
	env["DC_NATS_CA_FILE"] = "/broker/ca.crt"
	if err := read(); err != nil {
		t.Fatal(err)
	}
}

func TestReadinessFollowsVerifiedDependencies(t *testing.T) {
	ready := false
	mux := opsMux(prometheus.NewRegistry(), func() bool { return ready })
	for _, want := range []int{http.StatusServiceUnavailable, http.StatusOK, http.StatusServiceUnavailable} {
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/readyz", nil))
		if rr.Code != want {
			t.Fatalf("ready=%v returned %d, want %d", ready, rr.Code, want)
		}
		ready = !ready
	}
}

type pressureAuthorizer struct{}

func (pressureAuthorizer) Authorize(context.Context, string, []byte, string) (*frontend.Grant, error) {
	return &frontend.Grant{Tenant: "acme", SuffixLimit: 1, Pub: []string{"inst-1.acme.devices.sensor.events"}}, nil
}

type previewWire struct {
	srv       *frontend.Server
	js        nats.JetStreamContext
	addr      string
	readiness func() int
	check     func()
}

func startPreviewWire(t *testing.T, limits messaging.MQTT5QueueLimits, noHandoff ...bool) *previewWire {
	t.Helper()
	const instance = "inst-1"
	cfg := frontend.DefaultConfig()
	cfg.Instance = instance
	broker, err := server.NewServer(&server.Options{
		Host: "127.0.0.1", Port: -1, JetStream: true, StoreDir: dctest.JetStreamStoreDir(t),
	})
	require.NoError(t, err)
	go broker.Start()
	t.Cleanup(broker.Shutdown)
	require.True(t, broker.ReadyForConnections(5*time.Second))
	nc, err := nats.Connect(broker.ClientURL())
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	js, err := nc.JetStream()
	require.NoError(t, err)
	_, err = js.CreateKeyValue(&nats.KeyValueConfig{Bucket: messaging.LockBucketName(instance), TTL: 30 * time.Second})
	require.NoError(t, err)
	require.NoError(t, messaging.EnsureMQTT5Queues(t.Context(), js, instance, limits))
	if len(noHandoff) == 0 {
		// The wire tests hold the queues for inspection instead of draining them.
		sub, err := messaging.QueueSubscribeSynced(nc, messaging.MQTT5HandoffHealthSubject(instance), "", func(msg *nats.Msg) {
			_ = msg.Respond([]byte(messaging.MQTT5HandoffMode(false)))
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = sub.Unsubscribe() })
	}
	srv, err := frontend.New(cfg, nc, pressureAuthorizer{})
	require.NoError(t, err)
	t.Cleanup(srv.Close)
	_, err = srv.ServeSessionControl()
	require.NoError(t, err)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() { _ = srv.Serve(ln) }()
	mux := opsMux(prometheus.NewRegistry(), srv.RouteReady)
	return &previewWire{srv: srv, js: js, addr: ln.Addr().String(),
		readiness: func() int {
			rr := httptest.NewRecorder()
			mux.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/readyz", nil))
			return rr.Code
		},
		check: func() { require.NoError(t, srv.CheckRoute(t.Context(), func(context.Context) error { return nil })) },
	}
}

func (w *previewWire) connect(t *testing.T) (net.Conn, byte) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", w.addr, time.Second)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	require.NoError(t, conn.SetDeadline(time.Now().Add(5*time.Second)))
	packet := packets.NewControlPacket(packets.CONNECT)
	request := packet.Content.(*packets.Connect)
	request.ClientID, request.CleanStart, request.KeepAlive = "inst-1:acme:sensor", true, 30
	_, err = packet.WriteTo(conn)
	require.NoError(t, err)
	reply, err := packets.ReadPacket(conn)
	require.NoError(t, err)
	require.Equal(t, byte(packets.CONNACK), reply.Type)
	return conn, reply.Content.(*packets.Connack).ReasonCode
}

const pressureSubject = "inst-1.acme.devices.sensor.events"

func TestPreviewQueuesWithoutHandoffRefuseReadinessAndConnect(t *testing.T) {
	w := startPreviewWire(t, messaging.MQTT5QueueLimits{MaxBytes: 1 << 20, MaxMsgs: 100}, true)
	err := w.srv.CheckRoute(t.Context(), func(context.Context) error { return nil })
	require.Error(t, err)
	require.Equal(t, http.StatusServiceUnavailable, w.readiness())
	_, code := w.connect(t)
	require.Equal(t, byte(0x88), code)
}

// publish1 sends one QoS 1 PUBLISH and returns its PUBACK reason, or an error if the session ended
// without one.
func publish1(t *testing.T, conn net.Conn, pid uint16, payload string) (byte, error) {
	t.Helper()
	packet := packets.NewControlPacket(packets.PUBLISH)
	publish := packet.Content.(*packets.Publish)
	publish.Topic, publish.QoS, publish.PacketID, publish.Payload = strings.ReplaceAll(pressureSubject, ".", "/"), 1, pid, []byte(payload)
	_, err := packet.WriteTo(conn)
	require.NoError(t, err)
	reply, err := packets.ReadPacket(conn)
	if err != nil {
		return 0, err
	}
	require.Equal(t, byte(packets.PUBACK), reply.Type)
	ack := reply.Content.(*packets.Puback)
	require.Equal(t, pid, ack.PacketID)
	return ack.ReasonCode, nil
}

func fillQueue(t *testing.T, js nats.JetStreamContext, n int) {
	t.Helper()
	target, ok := messaging.MQTT5QueueFor("inst-1", pressureSubject, false)
	require.True(t, ok)
	for range n {
		_, err := js.PublishMsg(&nats.Msg{Subject: target.Subject, Data: []byte("waiting for a reader")}, nats.ExpectStream(target.Stream))
		require.NoError(t, err)
	}
}

func drainQueue(t *testing.T, js nats.JetStreamContext, n int) []*nats.Msg {
	t.Helper()
	stream := messaging.MQTT5QueueStream("inst-1", messaging.MQTT5LaneEvents)
	info, err := js.StreamInfo(stream)
	require.NoError(t, err)
	durable := messaging.MQTT5QueueDurable("inst-1", messaging.MQTT5LaneEvents, info.Created)
	sub, err := js.PullSubscribe("", durable, nats.Bind(stream, durable))
	require.NoError(t, err)
	defer func() { _ = sub.Unsubscribe() }()
	var got []*nats.Msg
	for len(got) < n {
		msgs, err := sub.Fetch(n-len(got), nats.MaxWait(2*time.Second))
		require.NoError(t, err)
		for _, m := range msgs {
			require.NoError(t, m.AckSync())
		}
		got = append(got, msgs...)
	}
	return got
}

// A full queue withdraws readiness and refuses CONNECT (0x88) before the first QoS 1 publish could
// fail; a drained queue admits and acknowledges again.
func TestPreviewQueuePressureRefusesReadinessAndConnect(t *testing.T) {
	w := startPreviewWire(t, messaging.MQTT5QueueLimits{MaxBytes: 1 << 20, MaxMsgs: 4, Replicas: 1})
	fillQueue(t, w.js, 4)
	w.check()
	assert.Equal(t, http.StatusServiceUnavailable, w.readiness(), "the events queue has no slot")
	_, reason := w.connect(t)
	assert.Equal(t, byte(0x88), reason, "CONNECT must be refused before the first QoS 1 publish fails")

	drainQueue(t, w.js, 4)
	w.check()
	require.Equal(t, http.StatusOK, w.readiness())
	conn, reason := w.connect(t)
	require.Zero(t, reason)
	code, err := publish1(t, conn, 1, "after drain")
	require.NoError(t, err)
	require.Zero(t, code)
}

// 🔴 The queue itself refusing a record (full under discard-new, after the listener's last sample)
// is DEFINITE: the device gets 0x97 in-band on the same session, and the accepted prefix survives.
func TestPreviewAnswersAFullQueueWithQuotaExceededInBand(t *testing.T) {
	w := startPreviewWire(t, messaging.MQTT5QueueLimits{MaxBytes: 1 << 20, MaxMsgs: 3, Replicas: 1})
	w.check()
	conn, reason := w.connect(t)
	require.Zero(t, reason)
	code, err := publish1(t, conn, 1, "accepted")
	require.NoError(t, err)
	require.Zero(t, code)
	fillQueue(t, w.js, 2) // another writer takes the rest after the listener's sample
	code, err = publish1(t, conn, 2, "refused by the queue")
	require.NoError(t, err, "a definite refusal does not end the session")
	require.Equal(t, byte(packets.PubackQuotaExceeded), code)
	code, err = publish1(t, conn, 3, "refused locally")
	require.NoError(t, err)
	require.Equal(t, byte(packets.PubackQuotaExceeded), code)
	got := drainQueue(t, w.js, 3)
	require.Equal(t, "accepted", string(got[0].Data), "the accepted prefix survives the refusal")
	w.check()
	code, err = publish1(t, conn, 4, "after drain")
	require.NoError(t, err)
	require.Zero(t, code, "the same session publishes again once the queue has room")
}

// 🔴 THE r4 RE-REVIEW SCENARIO, ON THE WIRE. A device receives a success PUBACK; THEN the only
// reader of the record is deleted before handing it off. On the gateway's interest store that let
// JetStream discard the record. Here the record is still held, and a recreated reader recovers it
// with its device subject.
func TestPreviewSuccessPubAckSurvivesDeletionOfTheOnlyReader(t *testing.T) {
	limits := messaging.MQTT5QueueLimits{MaxBytes: 1 << 20, MaxMsgs: 100, Replicas: 1}
	w := startPreviewWire(t, limits)
	w.check()
	conn, reason := w.connect(t)
	require.Zero(t, reason)
	const n = 5
	for k := range n {
		code, err := publish1(t, conn, uint16(k+1), "acknowledged-"+string(rune('a'+k)))
		require.NoError(t, err)
		require.Zero(t, code)
	}
	stream := messaging.MQTT5QueueStream("inst-1", messaging.MQTT5LaneEvents)
	info, err := w.js.StreamInfo(stream)
	require.NoError(t, err)
	require.NoError(t, w.js.DeleteConsumer(stream, messaging.MQTT5QueueDurable("inst-1", messaging.MQTT5LaneEvents, info.Created)))
	info, err = w.js.StreamInfo(stream)
	require.NoError(t, err)
	require.EqualValues(t, n, info.State.Msgs, "an acknowledged record was discarded with its reader")

	require.NoError(t, messaging.EnsureMQTT5Queues(t.Context(), w.js, "inst-1", limits))
	got := drainQueue(t, w.js, n)
	for k, m := range got {
		require.Equal(t, "acknowledged-"+string(rune('a'+k)), string(m.Data))
		original, ok := messaging.MQTT5QueueOriginal("inst-1", messaging.MQTT5LaneEvents, m.Subject)
		require.True(t, ok)
		require.Equal(t, pressureSubject, original)
	}
}

// 🔴 FAIL CLOSED: with a lane's queue missing or not holding the contract, the replica is not
// ready, refuses CONNECT, and an established session's QoS 1 publish is refused, never appended
// anywhere else.
func TestPreviewRefusesWhenAQueueDoesNotHoldTheContract(t *testing.T) {
	limits := messaging.MQTT5QueueLimits{MaxBytes: 1 << 20, MaxMsgs: 100, Replicas: 1}
	w := startPreviewWire(t, limits)
	w.check()
	conn, reason := w.connect(t)
	require.Zero(t, reason)
	stream := messaging.MQTT5QueueStream("inst-1", messaging.MQTT5LaneEvents)
	require.NoError(t, w.js.DeleteStream(stream))
	cfg := messaging.MQTT5QueueConfig("inst-1", messaging.MQTT5LaneEvents, limits)
	cfg.Retention = nats.InterestPolicy // the shape that lost the r4 record
	_, err := w.js.AddStream(cfg)
	require.NoError(t, err)
	require.Error(t, w.srv.CheckRoute(t.Context(), func(context.Context) error { return nil }))
	require.Equal(t, http.StatusServiceUnavailable, w.readiness())
	code, err := publish1(t, conn, 1, "must not be accepted")
	require.NoError(t, err)
	require.Equal(t, byte(packets.PubackQuotaExceeded), code, "refused before any append")
	info, err := w.js.StreamInfo(stream)
	require.NoError(t, err)
	require.Zero(t, info.State.Msgs, "nothing was appended to the drifted queue")
	_, reason = w.connect(t)
	require.Equal(t, byte(0x88), reason)
}
