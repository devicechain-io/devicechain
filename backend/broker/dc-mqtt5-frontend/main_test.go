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

func TestPreviewStorePressureRefusesReadinessAndConnect(t *testing.T) {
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
	_, err = js.AddStream(&nats.StreamConfig{
		Name: messaging.MqttMessageStore, Subjects: []string{messaging.MqttMsgsSubject(">")},
		Retention: nats.InterestPolicy, Storage: nats.FileStorage, Discard: nats.DiscardNew,
		MaxBytes: 1 << 20, MaxMsgs: 20,
		Metadata: map[string]string{"io.devicechain.mqtt-fail-closed.owner": instance},
		RePublish: &nats.RePublish{
			Source: messaging.MqttMsgsSubject(">"), Destination: messaging.MQTT5StoredSubject(instance), HeadersOnly: true,
		},
	})
	require.NoError(t, err)
	for _, durable := range messaging.MqttFailClosedDurables(instance) {
		_, err := js.AddConsumer(messaging.MqttMessageStore, messaging.MqttFailClosedConsumerConfig(durable, 1))
		require.NoError(t, err)
	}
	const subject = "inst-1.acme.devices.sensor.events"
	for range 13 {
		_, err := js.Publish(messaging.MqttMsgsSubject(subject), []byte("waiting for a reader"))
		require.NoError(t, err)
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
	readiness := func() int {
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/readyz", nil))
		return rr.Code
	}
	connect := func() (net.Conn, byte) {
		conn, err := net.DialTimeout("tcp", ln.Addr().String(), time.Second)
		require.NoError(t, err)
		t.Cleanup(func() { _ = conn.Close() })
		require.NoError(t, conn.SetDeadline(time.Now().Add(2*time.Second)))
		packet := packets.NewControlPacket(packets.CONNECT)
		request := packet.Content.(*packets.Connect)
		request.ClientID, request.CleanStart, request.KeepAlive = instance+":acme:sensor", true, 30
		_, err = packet.WriteTo(conn)
		require.NoError(t, err)
		reply, err := packets.ReadPacket(conn)
		require.NoError(t, err)
		require.Equal(t, byte(packets.CONNACK), reply.Type)
		return conn, reply.Content.(*packets.Connack).ReasonCode
	}
	probe := func(context.Context) error { return nil }
	require.NoError(t, srv.CheckRoute(t.Context(), probe))
	assert.Equal(t, http.StatusServiceUnavailable, readiness(), "13/20 is above Preview's reservation ceiling")
	_, reason := connect()
	assert.Equal(t, byte(0x88), reason, "CONNECT must be refused before the first QoS 1 publish fails")

	require.NoError(t, js.PurgeStream(messaging.MqttMessageStore))
	require.NoError(t, srv.CheckRoute(t.Context(), probe))
	require.Equal(t, http.StatusOK, readiness())
	conn, reason := connect()
	require.Zero(t, reason)
	packet := packets.NewControlPacket(packets.PUBLISH)
	publish := packet.Content.(*packets.Publish)
	publish.Topic, publish.QoS, publish.PacketID, publish.Payload = strings.ReplaceAll(subject, ".", "/"), 1, 1, []byte("after drain")
	_, err = packet.WriteTo(conn)
	require.NoError(t, err)
	reply, err := packets.ReadPacket(conn)
	require.NoError(t, err)
	require.Equal(t, byte(packets.PUBACK), reply.Type)
	require.Zero(t, reply.Content.(*packets.Puback).ReasonCode)
}
