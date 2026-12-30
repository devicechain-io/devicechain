// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	dctest "github.com/devicechain-io/dc-microservice/test"
	mqtt "github.com/eclipse/paho.mqtt.golang"
	natsserver "github.com/nats-io/nats-server/v2/server"

	"net/http"

	"github.com/devicechain-io/dc-edge-agent/config"
	"github.com/devicechain-io/dc-microservice/messaging"
)

func testLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// syncBuffer is a goroutine-safe io.Writer + reader for capturing an agent's log output:
// Run writes from its own goroutine while the test reads, so an unguarded bytes.Buffer
// would race under -race.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// newAgentLog is newAgent with the log routed to w (for tests that assert on log output).
func newAgentLog(t *testing.T, cfg config.Configuration, w io.Writer) *Agent {
	t.Helper()
	cfg.ApplyDefaults()
	a, err := New(cfg, slog.New(slog.NewTextHandler(w, nil)))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	a.metricsAddrOverride = "127.0.0.1:0"
	return a
}

// Tests construct an agent directly, bypassing the external config parser. NATS
// binds -1 atomically. Read the chosen port only after the agent is ready.
func (a *Agent) mqttAddr(t *testing.T) string {
	t.Helper()
	return fmt.Sprintf("127.0.0.1:%d", dctest.MQTTPort(t, a.srv))
}

// NATS reports startup bind errors only to its logger. Keep the first fatal
// even if shutdown produces more diagnostics.
type cloudStartupLog chan string

func (cloudStartupLog) Noticef(string, ...any) {}
func (cloudStartupLog) Warnf(string, ...any)   {}
func (cloudStartupLog) Errorf(string, ...any)  {}
func (cloudStartupLog) Debugf(string, ...any)  {}
func (cloudStartupLog) Tracef(string, ...any)  {}
func (l cloudStartupLog) Fatalf(format string, args ...any) {
	select {
	case l <- fmt.Sprintf(format, args...):
	default:
	}
}

// newCloudBroker stands in for the cloud Instance's broker: an embedded nats-server
// with the MQTT gateway on mqttPort (-1 binds one of the kernel's choosing: read it back
// with dctest.MQTTPort), so the agent's uplink can publish to it and a subscriber can
// assert receipt. It returns the server so a test can stop/restart it; it does NOT
// auto-register cleanup — the caller owns the lifecycle. storeDir is passed in so a
// restart on the same port reuses the store.
func newCloudBroker(t *testing.T, mqttPort int, storeDir string) *natsserver.Server {
	t.Helper()
	srv, err := listenCloudBroker(mqttPort, storeDir)
	if err != nil {
		t.Fatal(err)
	}
	return srv
}

func listenCloudBroker(mqttPort int, storeDir string) (*natsserver.Server, error) {
	srv, err := natsserver.NewServer(&natsserver.Options{
		Host:      "127.0.0.1",
		Port:      -1,
		JetStream: true,
		StoreDir:  storeDir,
		MQTT:      natsserver.MQTTOpts{Host: "127.0.0.1", Port: mqttPort},
	})
	if err != nil {
		return nil, fmt.Errorf("new cloud broker: %w", err)
	}
	log := make(cloudStartupLog, 1)
	srv.SetLoggerV2(log, false, false, false)
	go srv.Start()
	if !srv.ReadyForConnections(15 * time.Second) {
		srv.Shutdown()
		var fatal string
		select {
		case fatal = <-log:
		default:
			fatal = "(none logged)"
		}
		return nil, fmt.Errorf("cloud broker not ready: mqtt=127.0.0.1:%d store=%q first fatal: %s", mqttPort, storeDir, fatal)
	}
	return srv, nil
}

// Reproduce the old pick-close-bind interleaving with the competing socket
// already listening. The diagnostic must identify the failed MQTT bind.
func TestCloudBrokerReportsOccupiedMQTTPort(t *testing.T) {
	thief, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer thief.Close()
	port := thief.Addr().(*net.TCPAddr).Port
	srv, err := listenCloudBroker(port, dctest.JetStreamStoreDir(t))
	if err == nil {
		srv.Shutdown()
		t.Fatal("cloud broker reported ready on the competing listener's port")
	}
	_, fatal, ok := strings.Cut(err.Error(), "first fatal: ")
	if !ok || !strings.Contains(fatal, "Unable to listen for MQTT connections") || !strings.Contains(fatal, thief.Addr().String()) {
		t.Fatalf("missing MQTT bind diagnostic for %s: %v", thief.Addr(), err)
	}
}

// startCloudBroker is the auto-cleaned convenience wrapper for tests that only need a
// broker running for the whole test. It returns the MQTT port the broker bound.
func startCloudBroker(t *testing.T) int {
	t.Helper()
	srv := newCloudBroker(t, -1, dctest.JetStreamStoreDir(t))
	t.Cleanup(srv.Shutdown)
	return dctest.MQTTPort(t, srv)
}

// testMQTTConnect bounds one test client's MQTT CONNECT. It is paho's own default, not a
// latency bar: nats-server creates an account's $MQTT_* streams and consumers lazily, on the
// FIRST MQTT CONNECT it serves, and on a contended runner each of those internal JetStream
// requests has taken 2-7 s, so the first CONNECT of a fresh broker can take well over the
// 5 s these helpers used to allow. Past that, paho gave up, fell back to MQTT 3.1
// ("MQIsdp"), which nats-server refuses, and the test failed with a bare EOF.
//
// testMQTTOptions also pins MQTT 3.1.1, so a CONNECT that does fail reports its own error
// rather than the refused 3.1 fallback's, and a rejection a test asserts is the broker's
// answer, not a timeout.
const testMQTTConnect = 30 * time.Second

func testMQTTOptions(addr, clientID string) *mqtt.ClientOptions {
	return mqtt.NewClientOptions().
		AddBroker("tcp://" + addr).
		SetClientID(clientID).
		SetProtocolVersion(4).
		SetConnectTimeout(testMQTTConnect)
}

func mqttConnect(t *testing.T, addr, clientID string) mqtt.Client {
	t.Helper()
	c := mqtt.NewClient(testMQTTOptions(addr, clientID))
	tok := c.Connect()
	if !tok.WaitTimeout(testMQTTConnect+5*time.Second) || tok.Error() != nil {
		t.Fatalf("mqtt connect %s: %v", addr, tok.Error())
	}
	t.Cleanup(func() { c.Disconnect(100) })
	return c
}

// mqttConnectAuth is mqttConnect with a username/password on the CONNECT, and it does NOT
// fatal on failure — it returns the connect token's error so a test can assert either
// acceptance (nil, client usable) or rejection (non-nil). A "" username/password presents
// an anonymous CONNECT (the empty-vs-empty fail-open shape to guard against). The returned
// client is auto-disconnected only on a successful connect.
func mqttConnectAuth(t *testing.T, addr, clientID, user, pass string) (mqtt.Client, error) {
	t.Helper()
	opts := testMQTTOptions(addr, clientID)
	if user != "" {
		opts.SetUsername(user)
	}
	if pass != "" {
		opts.SetPassword(pass)
	}
	c := mqtt.NewClient(opts)
	tok := c.Connect()
	if !tok.WaitTimeout(testMQTTConnect + 5*time.Second) {
		return c, fmt.Errorf("connect timed out")
	}
	if tok.Error() == nil {
		t.Cleanup(func() { c.Disconnect(100) })
	}
	return c, tok.Error()
}

func devicePublish(t *testing.T, addr, clientID, topic string, payload []byte) {
	t.Helper()
	device := mqttConnect(t, addr, clientID)
	if tok := device.Publish(topic, 1, false, payload); !tok.WaitTimeout(5*time.Second) || tok.Error() != nil {
		t.Fatalf("device publish: %v", tok.Error())
	}
}

func waitUntil(t *testing.T, d time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("condition not met within %s", d)
}

// newAgent builds an agent and applies optional configuration (e.g. a publishOverride)
// before it is started.
func newAgent(t *testing.T, cfg config.Configuration, configure func(*Agent)) *Agent {
	t.Helper()
	cfg.ApplyDefaults()
	a, err := New(cfg, testLogger())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	// Bind the metrics endpoint on an ephemeral loopback port for every test agent, so
	// the many-agents-per-process and restart-on-same-store tests never collide on the
	// fixed default port (config defaults it to 9090). A test that scrapes reads
	// a.metrics.addr; a test may override this in configure.
	a.metricsAddrOverride = "127.0.0.1:0"
	if configure != nil {
		configure(a)
	}
	return a
}

// runReady starts a.Run and waits for readiness, returning a stop func that cancels Run
// and waits for it to return (draining the store cleanly before t.TempDir removal). It
// does NOT auto-register cleanup — tests that stop-and-restart own the lifecycle.
func runReady(t *testing.T, a *Agent) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	runErr := make(chan error, 1)
	go func() { runErr <- a.Run(ctx) }()
	select {
	case <-a.ready:
	case err := <-runErr:
		t.Fatalf("agent exited before ready: %v", err)
	case <-time.After(25 * time.Second):
		t.Fatal("agent not ready within 25s")
	}
	return func() {
		cancel()
		select {
		case <-runErr:
		case <-time.After(10 * time.Second):
			// A hung Run must fail the test, not return quietly: the restart test would
			// then open the SAME StoreDir from a second agent while this one is still
			// live, and nats-server takes no OS-level store lock → silent corruption
			// surfacing as an unrelated flake.
			t.Fatal("agent Run did not return within 10s of cancellation")
		}
	}
}

// startAgent runs an agent for the whole test (auto-cleaned) and returns it once ready.
func startAgent(t *testing.T, cfg config.Configuration) *Agent {
	t.Helper()
	a := newAgent(t, cfg, nil)
	t.Cleanup(runReady(t, a))
	return a
}

// cloudSubscribe uses the confirmed helper because a REFUSED subscription leaves paho's
// token error nil: the sink would simply stay empty and the bridge would be blamed.
func cloudSubscribe(t *testing.T, cloudAddr, clientID string, sink chan<- mqtt.Message) {
	t.Helper()
	sub := mqttConnect(t, cloudAddr, clientID)
	if err := messaging.SubscribeMqttConfirmed(sub, "test/+/gateways/+/devices/+/events", 1, func(_ mqtt.Client, m mqtt.Message) {
		sink <- m
	}, 5*time.Second); err != nil {
		t.Fatalf("cloud subscribe: %v", err)
	}
}

// TestBridgeForwardsDeviceTransparently: a device publishing golden MQTT to the agent's
// local listener has its event forwarded to the cloud, in the gateway's namespace and with
// the SAME bytes — the device-transparent bridge. Because this device supplies BOTH idempotency
// fields, E2's stamping is a no-op and the payload is byte-identical (which also pins
// that device-set values are never rewritten).
func TestBridgeForwardsDeviceTransparently(t *testing.T) {
	cloudPort := startCloudBroker(t)
	cloudAddr := fmt.Sprintf("127.0.0.1:%d", cloudPort)

	a := startAgent(t, config.Configuration{
		InstanceId: "test",
		Local:      config.LocalConfiguration{ListenHost: "127.0.0.1", ListenPort: -1, StoreDir: dctest.JetStreamStoreDir(t)},
		Uplink:     config.UplinkConfiguration{Tenant: "tenant1", GatewayToken: "gw1", BrokerURL: fmt.Sprintf("tcp://%s", cloudAddr)},
	})
	waitUntil(t, 15*time.Second, a.uplink.Connected)

	got := make(chan mqtt.Message, 1)
	cloudSubscribe(t, cloudAddr, "cloud-sub", got)

	topic := "test/tenant1/devices/dev1/events"
	payload := []byte(`{"altId":"dev-1","occurredTime":"2026-07-22T10:30:00Z","eventType":"measurement","values":{"temp":21.5}}`)
	devicePublish(t, a.mqttAddr(t), "dev1", topic, payload)

	select {
	case m := <-got:
		// The DEVICE is transparent (it publishes its golden topic, unchanged, to the local
		// listener); the UPLINK is the gateway's own namespace, with the same child token.
		wantTopic := "test/tenant1/gateways/gw1/devices/dev1/events"
		if m.Topic() != wantTopic {
			t.Errorf("forwarded topic = %q, want %q", m.Topic(), wantTopic)
		}
		if !bytes.Equal(m.Payload(), payload) {
			t.Errorf("forwarded payload = %q, want %q (byte-identical; device-set keys must not be rewritten)", m.Payload(), payload)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("cloud did not receive the forwarded event within 15s")
	}
	// 🔴 POLLED, NOT READ ONCE. The cloud subscriber above and this counter are two
	// different observations of the same forward, and they are not ordered: the agent
	// increments only AFTER forwardOne returns, so the message can be sitting in `got`
	// while the forwarding goroutine has not yet run `forwarded.Add(1)`. Reading the
	// counter straight after the receive fails whenever that goroutine is scheduled
	// late, which is a coin-flip on a loaded CI runner and never on an idle laptop.
	waitUntil(t, 5*time.Second, func() bool { return a.forwarded.Load() > 0 })
	// A correctly-addressed event must NOT be counted as an instance mismatch — this
	// keeps the mismatch counter honest (paired with TestInstanceMismatchIsCounted, it
	// pins that the predicate discriminates rather than counting everything).
	if a.mismatched.Load() != 0 {
		t.Errorf("mismatched = %d for a correctly-addressed event, want 0", a.mismatched.Load())
	}
}

// TestStampsIdempotencyWhenDeviceOmitsThem: a device that omits altId and occurredTime
// has both spliced in on the way to the cloud (the exactly-once carve-outs), while its
// own payload fields survive. altId is minted in the edge: namespace; occurredTime is a
// valid timestamp.
func TestStampsIdempotencyWhenDeviceOmitsThem(t *testing.T) {
	cloudPort := startCloudBroker(t)
	cloudAddr := fmt.Sprintf("127.0.0.1:%d", cloudPort)

	a := startAgent(t, config.Configuration{
		InstanceId: "test",
		Local:      config.LocalConfiguration{ListenHost: "127.0.0.1", ListenPort: -1, StoreDir: dctest.JetStreamStoreDir(t)},
		Uplink:     config.UplinkConfiguration{Tenant: "tenant1", GatewayToken: "gw1", BrokerURL: fmt.Sprintf("tcp://%s", cloudAddr)},
	})
	waitUntil(t, 15*time.Second, a.uplink.Connected)

	got := make(chan mqtt.Message, 1)
	cloudSubscribe(t, cloudAddr, "cloud-sub", got)

	devicePublish(t, a.mqttAddr(t), "dev1",
		"test/tenant1/devices/dev1/events",
		[]byte(`{"eventType":"measurement","values":{"temp":7.5}}`))

	select {
	case m := <-got:
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(m.Payload(), &obj); err != nil {
			t.Fatalf("forwarded payload not JSON: %v (%s)", err, m.Payload())
		}
		var altId, occurred string
		_ = json.Unmarshal(obj["altId"], &altId)
		_ = json.Unmarshal(obj["occurredTime"], &occurred)
		if !strings.HasPrefix(altId, fmt.Sprintf("edge:%s:", a.installId)) {
			t.Errorf("minted altId = %q, want edge:%s:<epoch>:<seq>", altId, a.installId)
		}
		if _, err := time.Parse(time.RFC3339Nano, occurred); err != nil {
			t.Errorf("stamped occurredTime %q not a valid timestamp: %v", occurred, err)
		}
		if _, ok := obj["values"]; !ok {
			t.Error("device payload field 'values' was dropped by stamping")
		}
	case <-time.After(15 * time.Second):
		t.Fatal("cloud did not receive the forwarded event within 15s")
	}
}

// TestForwardFailureLeavesEventBufferedWithStableKey is E2's check that matters. It
// pins BOTH load-bearing guards at once, deterministically:
//   - ack-after-PUBACK: a forward that FAILS is not acked, so the event is redelivered
//     (not lost). Mutating the ack to unconditional makes the event vanish → 0 deliveries.
//   - replay-stable key: the failed attempt and the redelivered attempt carry a
//     BYTE-IDENTICAL altId and occurredTime — the only thing that lets the cloud's
//     partial unique index fold the duplicate. Mutating the stamp to a per-forward
//     clock/counter makes the two keys differ.
//
// publishOverride fails the first attempt while the real uplink is genuinely connected
// (the mid-batch-drop case the Connected() pause cannot otherwise produce), then lets
// the redelivery through.
func TestForwardFailureLeavesEventBufferedWithStableKey(t *testing.T) {
	cloudPort := startCloudBroker(t) // real cloud up so the uplink is Connected() and the drain runs
	cloudAddr := fmt.Sprintf("127.0.0.1:%d", cloudPort)

	var mu sync.Mutex
	var attempts [][]byte
	failing := true

	a := newAgent(t, config.Configuration{
		InstanceId: "test",
		Local:      config.LocalConfiguration{ListenHost: "127.0.0.1", ListenPort: -1, StoreDir: dctest.JetStreamStoreDir(t)},
		// Low connect timeout ⇒ AckWait = 2s, so the redelivery after the failed
		// attempt lands within the test's patience.
		Uplink: config.UplinkConfiguration{Tenant: "tenant1", GatewayToken: "gw1", BrokerURL: fmt.Sprintf("tcp://%s", cloudAddr), ConnectTimeoutSeconds: 1},
	}, func(a *Agent) {
		a.publishOverride = func(topic string, payload []byte) error {
			mu.Lock()
			attempts = append(attempts, append([]byte(nil), payload...))
			f := failing
			mu.Unlock()
			if f {
				return fmt.Errorf("simulated cloud rejection")
			}
			return nil // "delivered"
		}
	})
	t.Cleanup(runReady(t, a))
	waitUntil(t, 15*time.Second, a.uplink.Connected)

	// A device that OMITS occurredTime, so minting is exercised (a device that stamped
	// its own would false-pass the stamp).
	devicePublish(t, a.mqttAddr(t), "dev1",
		"test/tenant1/devices/dev1/events",
		[]byte(`{"eventType":"measurement","values":{"temp":1}}`))

	attemptCount := func() int { mu.Lock(); defer mu.Unlock(); return len(attempts) }
	// First attempt fails → event stays buffered.
	waitUntil(t, 10*time.Second, func() bool { return attemptCount() >= 1 })
	// Let the redelivery through.
	mu.Lock()
	failing = false
	mu.Unlock()
	// Redelivery after AckWait → a second attempt, which succeeds and is acked.
	waitUntil(t, 15*time.Second, func() bool { return attemptCount() >= 2 })

	// Give the loop a beat to confirm no THIRD attempt (a successful forward must be
	// acked and never redelivered).
	time.Sleep(3 * time.Second)

	mu.Lock()
	defer mu.Unlock()
	if len(attempts) != 2 {
		t.Fatalf("attempts = %d, want exactly 2 (fail then redeliver-succeed); a 3rd means the successful forward was not acked", len(attempts))
	}
	first, second := attempts[0], attempts[1]

	altId := func(b []byte) string {
		var o map[string]json.RawMessage
		if err := json.Unmarshal(b, &o); err != nil {
			t.Fatalf("attempt not JSON: %v", err)
		}
		var s string
		_ = json.Unmarshal(o["altId"], &s)
		return s
	}
	occurred := func(b []byte) string {
		var o map[string]json.RawMessage
		_ = json.Unmarshal(b, &o)
		var s string
		_ = json.Unmarshal(o["occurredTime"], &s)
		return s
	}
	if altId(first) == "" || !strings.HasPrefix(altId(first), "edge:") {
		t.Errorf("first attempt altId = %q, want a minted edge: key", altId(first))
	}
	if altId(first) != altId(second) {
		t.Errorf("altId differs across redelivery: %q vs %q (key not replay-stable)", altId(first), altId(second))
	}
	if occurred(first) == "" || occurred(first) != occurred(second) {
		t.Errorf("occurredTime differs across redelivery: %q vs %q (stamp not replay-stable)", occurred(first), occurred(second))
	}
}

// TestBuffersAcrossOutageAndRestart is the WAN-outage store-and-forward drive: sever the
// uplink, publish while it is down, RESTART the agent during the outage, then restore
// the cloud — the buffered event must survive both the outage and the restart and drain
// exactly once. A never-severed run would not exercise the buffer at all.
func TestBuffersAcrossOutageAndRestart(t *testing.T) {
	cloudStore := dctest.JetStreamStoreDir(t)
	srv := newCloudBroker(t, -1, cloudStore)
	cloudPort := dctest.MQTTPort(t, srv) // read back; the restart below reuses it
	cloudAddr := fmt.Sprintf("127.0.0.1:%d", cloudPort)
	cloudURL := fmt.Sprintf("tcp://%s", cloudAddr)

	storeDir := dctest.JetStreamStoreDir(t) // shared across the restart — this is where the spool lives

	// Agent boot #1.
	a1 := newAgent(t, config.Configuration{
		InstanceId: "test",
		Local:      config.LocalConfiguration{ListenHost: "127.0.0.1", ListenPort: -1, StoreDir: storeDir},
		Uplink:     config.UplinkConfiguration{Tenant: "tenant1", GatewayToken: "gw1", BrokerURL: cloudURL},
	}, nil)
	stop1 := runReady(t, a1)
	waitUntil(t, 15*time.Second, a1.uplink.Connected)
	agent1Addr := a1.mqttAddr(t)

	// Sever the cloud.
	srv.Shutdown()
	waitUntil(t, 15*time.Second, func() bool { return !a1.uplink.Connected() })

	// A device publishes while the uplink is down (omitting occurredTime). The LOCAL
	// gateway PUBACKs it durably; the drain is paused, so it must be buffered, not lost.
	devicePublish(t, agent1Addr, "dev-outage",
		"test/tenant1/devices/dev1/events",
		[]byte(`{"eventType":"measurement","values":{"t":42}}`))
	waitUntil(t, 10*time.Second, func() bool { return a1.spoolDepth() >= 1 })
	if a1.forwarded.Load() != 0 {
		t.Fatalf("forwarded = %d during an outage, want 0 (nothing should reach the cloud while it is down)", a1.forwarded.Load())
	}

	// Restart the agent DURING the outage: stop #1, boot #2 on the SAME store.
	stop1()
	a2 := newAgent(t, config.Configuration{
		InstanceId: "test",
		Local:      config.LocalConfiguration{ListenHost: "127.0.0.1", ListenPort: -1, StoreDir: storeDir},
		Uplink:     config.UplinkConfiguration{Tenant: "tenant1", GatewayToken: "gw1", BrokerURL: cloudURL},
	}, nil)
	t.Cleanup(runReady(t, a2))
	// The buffered event survived the restart (cloud still down, so still spooled).
	waitUntil(t, 10*time.Second, func() bool { return a2.spoolDepth() >= 1 })

	// Restore the cloud on the same port+store, subscribe, and expect the drain.
	srv2 := newCloudBroker(t, cloudPort, cloudStore)
	t.Cleanup(srv2.Shutdown)
	got := make(chan mqtt.Message, 1)
	cloudSubscribe(t, cloudAddr, "cloud-sub-restore", got)
	waitUntil(t, 20*time.Second, a2.uplink.Connected)

	select {
	case m := <-got:
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(m.Payload(), &obj); err != nil {
			t.Fatalf("drained payload not JSON: %v", err)
		}
		var altId string
		_ = json.Unmarshal(obj["altId"], &altId)
		if !strings.HasPrefix(altId, "edge:") {
			t.Errorf("drained event altId = %q, want a minted edge: key", altId)
		}
	case <-time.After(25 * time.Second):
		t.Fatal("buffered event never drained to the restored cloud (lost across outage+restart)")
	}
}

// TestMintedKeyIsStableAcrossRestart pins the MAJOR-4 guard's testable half: the minted
// altId (edge:<installId>:<streamEpoch>:<seq>) must be BYTE-IDENTICAL for the same
// buffered event before and after an agent restart — i.e. installId, streamEpoch and the
// stream sequence are all RECOVERED from the persisted store, not regenerated per boot.
// (The single-process failure test can't catch a per-boot epoch; this can.)
//
// Boot #1 fails the forward (event stays buffered) and captures its minted key; boot #2
// on the same store redelivers it, succeeds, and captures the key again. They must match.
func TestMintedKeyIsStableAcrossRestart(t *testing.T) {
	cloudPort := startCloudBroker(t) // up throughout so both agents' uplinks are Connected()
	cloudURL := fmt.Sprintf("tcp://127.0.0.1:%d", cloudPort)
	storeDir := dctest.JetStreamStoreDir(t) // shared across the restart

	var mu sync.Mutex
	var keys []string
	fail := true // boot #1 fails (buffer the event); flipped before boot #2
	capture := func(_ string, payload []byte) error {
		var o map[string]json.RawMessage
		_ = json.Unmarshal(payload, &o)
		var altId string
		_ = json.Unmarshal(o["altId"], &altId)
		mu.Lock()
		keys = append(keys, altId)
		f := fail
		mu.Unlock()
		if f {
			return fmt.Errorf("simulated failure to keep the event buffered")
		}
		return nil
	}
	keyCount := func() int { mu.Lock(); defer mu.Unlock(); return len(keys) }

	// Boot #1: a device omits occurredTime (so minting is exercised); the forward fails.
	a1 := newAgent(t, config.Configuration{
		InstanceId: "test",
		Local:      config.LocalConfiguration{ListenHost: "127.0.0.1", ListenPort: -1, StoreDir: storeDir},
		Uplink:     config.UplinkConfiguration{Tenant: "tenant1", GatewayToken: "gw1", BrokerURL: cloudURL, ConnectTimeoutSeconds: 1},
	}, func(a *Agent) { a.publishOverride = capture })
	stop1 := runReady(t, a1)
	waitUntil(t, 15*time.Second, a1.uplink.Connected)
	devicePublish(t, a1.mqttAddr(t), "dev1",
		"test/tenant1/devices/dev1/events", []byte(`{"eventType":"measurement","values":{"t":1}}`))
	waitUntil(t, 10*time.Second, func() bool { return keyCount() >= 1 })
	mu.Lock()
	keyBefore := keys[0]
	mu.Unlock()
	stop1() // restart

	// Boot #2 on the SAME store: let the redelivery through.
	mu.Lock()
	fail = false
	mu.Unlock()
	a2 := newAgent(t, config.Configuration{
		InstanceId: "test",
		Local:      config.LocalConfiguration{ListenHost: "127.0.0.1", ListenPort: -1, StoreDir: storeDir},
		Uplink:     config.UplinkConfiguration{Tenant: "tenant1", GatewayToken: "gw1", BrokerURL: cloudURL, ConnectTimeoutSeconds: 1},
	}, func(a *Agent) { a.publishOverride = capture })
	t.Cleanup(runReady(t, a2))
	waitUntil(t, 20*time.Second, func() bool { return keyCount() >= 2 })

	mu.Lock()
	keyAfter := keys[len(keys)-1]
	mu.Unlock()
	if keyBefore == "" || !strings.HasPrefix(keyBefore, "edge:") {
		t.Fatalf("boot #1 minted key = %q, want an edge: key", keyBefore)
	}
	if keyBefore != keyAfter {
		t.Errorf("minted altId changed across restart: %q -> %q (streamEpoch/seq not recovered from the persisted stream)", keyBefore, keyAfter)
	}
}

// collectSeqs subscribes to the cloud and records the values.seq of every forwarded
// event (order and multiplicity preserved so the caller can assert no duplicates and a
// contiguous survivor set).
//
// Confirmed, as in cloudSubscribe: an unread 0x80 would present as a store that dropped
// every event across the restart, which is precisely the claim under test.
func collectSeqs(t *testing.T, cloudAddr, clientID string, mu *sync.Mutex, seqs *[]int) {
	t.Helper()
	sub := mqttConnect(t, cloudAddr, clientID)
	if err := messaging.SubscribeMqttConfirmed(sub, "test/+/gateways/+/devices/+/events", 1, func(_ mqtt.Client, m mqtt.Message) {
		var o struct {
			Values struct {
				Seq int `json:"seq"`
			} `json:"values"`
		}
		if err := json.Unmarshal(m.Payload(), &o); err != nil {
			return
		}
		mu.Lock()
		*seqs = append(*seqs, o.Values.Seq)
		mu.Unlock()
	}, 5*time.Second); err != nil {
		t.Fatalf("cloud subscribe: %v", err)
	}
}

// grepLine returns the lines of s containing sub — a compact excerpt for failure messages
// so an assertion on one Prometheus metric doesn't dump the whole /metrics body.
func grepLine(s, sub string) string {
	var out []string
	for _, ln := range strings.Split(s, "\n") {
		if strings.Contains(ln, sub) {
			out = append(out, ln)
		}
	}
	return strings.Join(out, "\n")
}

func httpGet(t *testing.T, url string) (int, string) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// TestSpoolBoundedRingBufferDropsOldestVisibly is E3's check that cannot fail: a forced
// overflow. With a tiny spool cap and the uplink DOWN, a device publishes far past the
// cap; the spool must behave as a ring buffer that (a) stays healthy (no disk-full wedge),
// (b) counts every drop — LIVE during the outage and PRESERVED across an agent restart,
// the leg that would fail an ack-floor-seeded design — and (c) on restore drains the
// SURVIVING (newest) events exactly once, with the dropped set being the oldest prefix.
//
// A clean run that never overflows is indeterminate (it proves the bound isn't hit, not
// that overflow is safe) — so the drive asserts eviction STRUCTURALLY (FirstSeq > 1).
//
// Mutation checks this pins: remove MaxBytes ⇒ no eviction ⇒ the FirstSeq>1 wait times
// out; flip DiscardOld→DiscardNew ⇒ the newest are lost ⇒ the survivor-suffix assertion
// fails (max seq ≠ nEvents-1); zero the drop computation ⇒ dropped_total ≠ published−received.
func TestSpoolBoundedRingBufferDropsOldestVisibly(t *testing.T) {
	cloudPort := startCloudBroker(t)
	cloudAddr := fmt.Sprintf("127.0.0.1:%d", cloudPort)
	proxy := newDelayProxy(t, cloudAddr, 0)
	proxy.setUp(false)
	cloudURL := "tcp://" + proxy.addr
	storeDir := dctest.JetStreamStoreDir(t) // shared across the restart; the spool lives here

	const cap = config.SpoolMinBytes // 16 MiB — the floor, tiny on purpose
	const nEvents = 40
	const padBytes = 500 * 1024 // ~500 KiB each ⇒ ~20 MiB ≫ 16 MiB ⇒ forced eviction
	pad := strings.Repeat("x", padBytes)

	// Boot #1 with the uplink down at the proxy so the agent never
	// connects and the drain stays paused while the spool fills.
	a1 := newAgent(t, config.Configuration{
		InstanceId: "test",
		Local:      config.LocalConfiguration{ListenHost: "127.0.0.1", ListenPort: -1, StoreDir: storeDir, SpoolMaxBytes: cap},
		Uplink:     config.UplinkConfiguration{Tenant: "tenant1", GatewayToken: "gw1", BrokerURL: cloudURL},
	}, nil)
	stop1 := runReady(t, a1)

	dev := mqttConnect(t, a1.mqttAddr(t), "dev-overflow")
	for i := 0; i < nEvents; i++ {
		payload := []byte(fmt.Sprintf(`{"eventType":"m","values":{"seq":%d,"pad":%q}}`, i, pad))
		if tok := dev.Publish("test/tenant1/devices/dev1/events", 1, false, payload); !tok.WaitTimeout(10*time.Second) || tok.Error() != nil {
			t.Fatalf("device publish %d: %v", i, tok.Error())
		}
	}

	// Eviction MUST have occurred: the stream's first sequence advanced past 1 because the
	// oldest events were dropped to fit the cap. Structural, not byte arithmetic.
	waitUntil(t, 20*time.Second, func() bool {
		info, err := a1.js.StreamInfo(captureStream)
		return err == nil && info.State.FirstSeq > 1
	})
	// The agent is still alive and accepting (no disk-full wedge): a fresh publish is captured.
	if tok := dev.Publish("test/tenant1/devices/dev1/events",
		1, false, []byte(fmt.Sprintf(`{"eventType":"m","values":{"seq":%d,"pad":%q}}`, nEvents, pad))); !tok.WaitTimeout(10*time.Second) || tok.Error() != nil {
		t.Fatalf("agent rejected a publish after overflow (should ring-buffer, not wedge): %v", tok.Error())
	}
	const totalPublished = nEvents + 1

	// 🔴 WAIT FOR THE APPEND, NOT FOR THE ACK. The publish above returns as soon as the
	// MQTT QoS-1 handshake completes, which says nothing about the agent having stored the
	// event — and storing it EVICTS another, because the spool is already at cap. Sampling
	// straight after the ack can therefore read a drop count one eviction stale, while the
	// post-restart sample below is recomputed from settled durable state and includes it.
	// That is a race in this test, not a defect in drop accounting: it made CI report
	// "dropped_total = 9 after restart, want 8" on a run whose durable count was right on
	// both sides. Note which way it failed — a genuine loss of drop history, the thing the
	// assertion is really for, would make the post-restart value LOWER, not higher.
	//
	// LastSeq is the deterministic settling point rather than a quiescence window: the
	// stream is 1:1 with device publishes, and JetStream enforces DiscardOld limits inside
	// the store operation, so any state snapshot showing the last append also shows the
	// FirstSeq that append produced.
	waitUntil(t, 20*time.Second, func() bool {
		info, err := a1.js.StreamInfo(captureStream)
		return err == nil && info.State.LastSeq >= totalPublished
	})

	a1.sampleMetrics()
	dropped1 := a1.droppedTotal.Load()
	if dropped1 <= 0 {
		t.Fatalf("dropped_total = %d after overflow, want > 0 (drops must be counted live, not silent)", dropped1)
	}

	// Restart DURING the outage on the SAME store — the leg that fails an ack-floor-seeded
	// design (nats-server drags the consumer floor past evicted messages on restore).
	stop1()
	a2 := newAgent(t, config.Configuration{
		InstanceId: "test",
		Local:      config.LocalConfiguration{ListenHost: "127.0.0.1", ListenPort: -1, StoreDir: storeDir, SpoolMaxBytes: cap},
		Uplink:     config.UplinkConfiguration{Tenant: "tenant1", GatewayToken: "gw1", BrokerURL: cloudURL},
	}, nil)
	t.Cleanup(runReady(t, a2))
	a2.sampleMetrics()
	if dropped2 := a2.droppedTotal.Load(); dropped2 != dropped1 {
		t.Fatalf("dropped_total = %d after restart, want %d preserved (drop history erased by the ack-floor drag?)", dropped2, dropped1)
	}

	// A competing bind during the outage used to succeed and prevent restore.
	if thief, err := net.Listen("tcp", proxy.addr); err == nil {
		thief.Close()
		t.Fatalf("uplink address %s was unowned during the outage", proxy.addr)
	}
	// Subscribe before releasing the drain, including its very first survivor.
	var mu sync.Mutex
	var seqs []int
	collectSeqs(t, cloudAddr, "cloud-collect", &mu, &seqs)
	proxy.setUp(true)
	waitUntil(t, 20*time.Second, a2.uplink.Connected)
	waitUntil(t, 40*time.Second, func() bool { return a2.spoolDepth() == 0 })
	time.Sleep(1 * time.Second) // let the last in-flight deliveries land

	a2.sampleMetrics()
	droppedFinal := int(a2.droppedTotal.Load())

	mu.Lock()
	defer mu.Unlock()
	// No duplicates: the surviving events each drain exactly once.
	seen := map[int]bool{}
	for _, s := range seqs {
		if seen[s] {
			t.Fatalf("duplicate event seq %d at the cloud (exactly-once violated on the drain path)", s)
		}
		seen[s] = true
	}
	// Survivor IDENTITY: DiscardOld keeps the NEWEST, so the received set must be exactly
	// the contiguous suffix [droppedFinal .. totalPublished-1]. (A wrong DiscardNew would
	// keep the oldest prefix, so max(received) ≠ totalPublished-1.)
	if len(seqs) != totalPublished-droppedFinal {
		t.Fatalf("received %d events, want %d (= %d published − %d dropped); count reconciliation failed",
			len(seqs), totalPublished-droppedFinal, totalPublished, droppedFinal)
	}
	for want := droppedFinal; want < totalPublished; want++ {
		if !seen[want] {
			t.Errorf("survivor set is not the newest contiguous suffix: missing seq %d (dropped=%d)", want, droppedFinal)
		}
	}
	if seen[droppedFinal-1] {
		t.Errorf("seq %d survived but should have been dropped as part of the oldest prefix", droppedFinal-1)
	}
}

// TestLoadOrSeedAckedCountClampsAndSeeds pins the acked-count token logic directly:
// absent → seed FirstSeq-1; present-and-sane → load verbatim; present-but-above-FirstSeq-1
// (a re-created/wiped stream incarnation, or corruption) → CLAMP to FirstSeq-1 so a
// stale-high value cannot mask real evictions (drops would clamp to 0); fresh stream → 0.
func TestLoadOrSeedAckedCountClampsAndSeeds(t *testing.T) {
	dir := t.TempDir()
	if n, err := loadOrSeedAckedCount(dir, 6); err != nil || n != 5 {
		t.Fatalf("absent-token seed with FirstSeq 6 = %d, %v; want 5", n, err)
	}
	if n, _ := loadOrSeedAckedCount(dir, 10); n != 5 {
		t.Fatalf("sane loaded token = %d; want 5 (verbatim)", n)
	}
	// Stale-high token (e.g. the stream was deleted+recreated to FirstSeq 3) must clamp.
	if err := persistAckedCount(dir, 100); err != nil {
		t.Fatal(err)
	}
	if n, _ := loadOrSeedAckedCount(dir, 3); n != 2 {
		t.Fatalf("stale-high token with FirstSeq 3 = %d; want 2 (clamp to FirstSeq-1)", n)
	}
	if n, _ := loadOrSeedAckedCount(t.TempDir(), 0); n != 0 {
		t.Fatalf("fresh-stream seed (FirstSeq 0) = %d; want 0", n)
	}
}

// TestAckedCountSeedsFromDrainedStoreOnMigration pins the E2→E3 migration branch: a
// pre-E3 store that has drained events has no acked-count token yet, and its stream's
// FirstSeq is well past 1. Adopting it must seed the count from FirstSeq-1 (everything
// already removed was acked, because a pre-E3 stream never evicted), so dropped_total
// reads 0 — NOT the drained history counted as phantom drops. (Mutating the seed to a
// constant 0 makes this report the whole drained history as drops.)
func TestAckedCountSeedsFromDrainedStoreOnMigration(t *testing.T) {
	cloudPort := startCloudBroker(t)
	cloudURL := fmt.Sprintf("tcp://127.0.0.1:%d", cloudPort)
	storeDir := dctest.JetStreamStoreDir(t)
	const n = 5

	// Boot #1: publish and fully drain n events, so FirstSeq advances past 1.
	a1 := newAgent(t, config.Configuration{
		InstanceId: "test",
		Local:      config.LocalConfiguration{ListenHost: "127.0.0.1", ListenPort: -1, StoreDir: storeDir},
		Uplink:     config.UplinkConfiguration{Tenant: "tenant1", GatewayToken: "gw1", BrokerURL: cloudURL},
	}, nil)
	stop1 := runReady(t, a1)
	waitUntil(t, 15*time.Second, a1.uplink.Connected)
	dev := mqttConnect(t, a1.mqttAddr(t), "dev-mig")
	for i := 0; i < n; i++ {
		if tok := dev.Publish("test/tenant1/devices/dev1/events", 1, false,
			[]byte(fmt.Sprintf(`{"eventType":"m","values":{"seq":%d}}`, i))); !tok.WaitTimeout(5*time.Second) || tok.Error() != nil {
			t.Fatalf("publish %d: %v", i, tok.Error())
		}
	}
	waitUntil(t, 15*time.Second, func() bool { return a1.forwarded.Load() >= n && a1.spoolDepth() == 0 })
	stop1()

	// Simulate the first E3 boot over a drained pre-E3 store: no acked-count token yet.
	if err := os.Remove(filepath.Join(storeDir, ackedCountFile)); err != nil {
		t.Fatalf("remove acked-count token: %v", err)
	}

	// Boot #2 on the same store: the seed assumes the removed events were acked → 0 drops.
	a2 := newAgent(t, config.Configuration{
		InstanceId: "test",
		Local:      config.LocalConfiguration{ListenHost: "127.0.0.1", ListenPort: -1, StoreDir: storeDir},
		Uplink:     config.UplinkConfiguration{Tenant: "tenant1", GatewayToken: "gw1", BrokerURL: cloudURL},
	}, nil)
	t.Cleanup(runReady(t, a2))
	a2.sampleMetrics()
	if d := a2.droppedTotal.Load(); d != 0 {
		t.Fatalf("dropped_total = %d after adopting a drained pre-E3 store, want 0 (drained history must not count as drops)", d)
	}
}

// TestMetricsAndHealthEndpoint pins the E3 observability surface: the loopback endpoint
// serves the expected Prometheus metric family names and a 200 /healthz once the agent is
// up. (The endpoint binds an ephemeral loopback port via the test harness override.)
func TestMetricsAndHealthEndpoint(t *testing.T) {
	cloudPort := startCloudBroker(t)
	a := startAgent(t, config.Configuration{
		InstanceId: "test",
		Local:      config.LocalConfiguration{ListenHost: "127.0.0.1", ListenPort: -1, StoreDir: dctest.JetStreamStoreDir(t)},
		Uplink:     config.UplinkConfiguration{Tenant: "tenant1", GatewayToken: "gw1", BrokerURL: fmt.Sprintf("tcp://127.0.0.1:%d", cloudPort)},
	})
	waitUntil(t, 15*time.Second, a.uplink.Connected)
	if a.metrics == nil || a.metrics.addr == "" {
		t.Fatal("metrics endpoint not bound")
	}
	base := "http://" + a.metrics.addr

	code, body := httpGet(t, base+"/metrics")
	if code != http.StatusOK {
		t.Fatalf("/metrics = %d, want 200", code)
	}
	for _, name := range []string{
		"devicechain_edge_spool_used_bytes",
		"devicechain_edge_spool_limit_bytes",
		"devicechain_edge_spool_used_messages",
		"devicechain_edge_spool_oldest_age_seconds",
		"devicechain_edge_dropped_total",
		"devicechain_edge_uplink_connected",
		"devicechain_edge_received_total",
		"devicechain_edge_forwarded_total",
	} {
		if !strings.Contains(body, name) {
			t.Errorf("/metrics missing metric family %q", name)
		}
	}

	if code, _ := httpGet(t, base+"/healthz"); code != http.StatusOK {
		t.Errorf("/healthz = %d, want 200 (agent is up and the last sample succeeded)", code)
	}
}

// TestMetricsDisabledWhenPortZero pins that an explicit metricsPort of 0 disables the
// endpoint (nil default → the default port; only an explicit 0 turns it off).
func TestMetricsDisabledWhenPortZero(t *testing.T) {
	zero := 0
	cfg := config.Configuration{
		InstanceId: "test",
		Local:      config.LocalConfiguration{ListenHost: "127.0.0.1", ListenPort: -1, StoreDir: dctest.JetStreamStoreDir(t), MetricsPort: &zero},
		Uplink:     config.UplinkConfiguration{Tenant: "tenant1", GatewayToken: "gw1", BrokerURL: "tcp://127.0.0.1:1"},
	}
	cfg.ApplyDefaults()
	a, err := New(cfg, testLogger())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if addr := a.metricsListenAddr(); addr != "" {
		t.Errorf("metricsListenAddr = %q with metricsPort 0, want disabled (empty)", addr)
	}
}

// TestClientPortUnboundMqttOnly pins F5: DontListen keeps the plain NATS client port
// UNBOUND while the MQTT listener is the only exposed surface. Mutation check: flipping
// DontListen to false in newServer makes srv.Addr() non-nil and fails this test.
func TestClientPortUnboundMqttOnly(t *testing.T) {
	cfg := config.Configuration{
		InstanceId: "test",
		Local:      config.LocalConfiguration{ListenHost: "127.0.0.1", ListenPort: -1, StoreDir: dctest.JetStreamStoreDir(t)},
		Uplink:     config.UplinkConfiguration{Tenant: "tenant1", GatewayToken: "gw1", BrokerURL: "tcp://127.0.0.1:1"},
	}
	cfg.ApplyDefaults()
	a, err := New(cfg, testLogger())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv, err := a.newServer(t.Context(), true)
	if err != nil {
		t.Fatalf("newServer: %v", err)
	}
	t.Cleanup(srv.Shutdown)

	// The plain NATS client port must NOT be bound.
	if addr := srv.Addr(); addr != nil {
		t.Errorf("client port is bound at %v; DontListen should leave it unbound (F5)", addr)
	}
	// The MQTT listener MUST be reachable (it is the intended device surface).
	agentPort := dctest.MQTTPort(t, srv)
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", agentPort), 3*time.Second)
	if err != nil {
		t.Fatalf("MQTT listener not reachable on :%d: %v", agentPort, err)
	}
	_ = conn.Close()
}

// TestInstanceMismatchIsCounted pins F9: a device publishing on a DIFFERENT instanceId
// than the agent forwards is not silently dropped without trace — the mismatch is
// counted so a config typo is visible.
func TestInstanceMismatchIsCounted(t *testing.T) {
	cloudPort := startCloudBroker(t)

	a := startAgent(t, config.Configuration{
		InstanceId: "test",
		Local:      config.LocalConfiguration{ListenHost: "127.0.0.1", ListenPort: -1, StoreDir: dctest.JetStreamStoreDir(t)},
		Uplink:     config.UplinkConfiguration{Tenant: "tenant1", GatewayToken: "gw1", BrokerURL: fmt.Sprintf("tcp://127.0.0.1:%d", cloudPort)},
	})

	// Publish on instanceId "wrong", not "test".
	devicePublish(t, a.mqttAddr(t), "dev-wrong",
		"wrong/tenant1/devices/dev1/events", []byte(`{}`))
	waitUntil(t, 10*time.Second, func() bool { return a.mismatched.Load() > 0 })
}

// TestLocalAuthGatesLocalMqtt is E4-A's check that cannot fail: with local.username +
// local.passwordEnv set, the embedded MQTT gateway must reject a CONNECT that presents the
// wrong password AND an anonymous CONNECT (the empty-vs-empty fail-open shape), while the
// CORRECT credential is accepted and its event forwards end-to-end — the last part proving
// the load-bearing seam: MQTT auth gates the device surface ONLY, leaving the agent's own
// in-process drain client (which carries no credentials) working. The metric asserts the
// posture is continuously auditable.
//
// Mutations this pins: drop the opts.MQTT.Username/Password wiring in newServer ⇒ the wrong
// and anonymous CONNECTs are accepted; thread the creds into the in-process client (wrong
// fix) ⇒ the drain can't connect and nothing forwards.
func TestLocalAuthGatesLocalMqtt(t *testing.T) {
	const user, pass = "edge", "s3cret-xyz"
	t.Setenv("DC_EDGE_LOCAL_PASSWORD", pass)

	cloudPort := startCloudBroker(t)
	cloudAddr := fmt.Sprintf("127.0.0.1:%d", cloudPort)

	a := startAgent(t, config.Configuration{
		InstanceId: "test",
		Local: config.LocalConfiguration{
			ListenHost: "127.0.0.1", ListenPort: -1, StoreDir: dctest.JetStreamStoreDir(t),
			Username: user, PasswordEnv: "DC_EDGE_LOCAL_PASSWORD",
		},
		Uplink: config.UplinkConfiguration{Tenant: "tenant1", GatewayToken: "gw1", BrokerURL: fmt.Sprintf("tcp://%s", cloudAddr)},
	})
	waitUntil(t, 15*time.Second, a.uplink.Connected)
	addr := a.mqttAddr(t)

	// Wrong password → rejected.
	if _, err := mqttConnectAuth(t, addr, "dev-wrong", user, "nope"); err == nil {
		t.Error("CONNECT with a wrong password was accepted; the local gate is not enforcing")
	}
	// Anonymous (no username/password) → rejected. This is the fail-open shape:
	// nats-server compares an empty configured password against an empty presented one as
	// equal, so a listener with an empty resolved secret would accept this. (New refuses to
	// reach that state; this pins the gate rejects anonymous even so.)
	if _, err := mqttConnectAuth(t, addr, "dev-anon", "", ""); err == nil {
		t.Error("anonymous CONNECT was accepted; the local gate is porous")
	}

	// Correct creds → accepted, and the event forwards all the way to the cloud (proving
	// the in-process drain is unaffected by the MQTT gate).
	dev, err := mqttConnectAuth(t, addr, "dev-ok", user, pass)
	if err != nil {
		t.Fatalf("CONNECT with correct creds was rejected: %v", err)
	}
	got := make(chan mqtt.Message, 1)
	cloudSubscribe(t, cloudAddr, "cloud-sub-auth", got)
	payload := []byte(`{"altId":"dev-a","occurredTime":"2026-07-22T10:30:00Z","eventType":"measurement","values":{"temp":5}}`)
	if tok := dev.Publish("test/tenant1/devices/dev1/events", 1, false, payload); !tok.WaitTimeout(5*time.Second) || tok.Error() != nil {
		t.Fatalf("authed device publish: %v", tok.Error())
	}
	select {
	case m := <-got:
		if !bytes.Equal(m.Payload(), payload) {
			t.Errorf("forwarded payload = %q, want %q", m.Payload(), payload)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("authed device's event did not forward to the cloud (in-process drain broken by MQTT auth?)")
	}

	// Posture is continuously auditable: local_auth_enabled == 1.
	_, body := httpGet(t, "http://"+a.metrics.addr+"/metrics")
	if !strings.Contains(body, "devicechain_edge_local_auth_enabled 1") {
		t.Errorf("metrics missing local_auth_enabled 1 (posture not exported); body excerpt:\n%s", grepLine(body, "local_auth_enabled"))
	}
}

// TestLocalAuthMissingSecretFailsClosed pins the fail-closed guard on the env indirection:
// a configured local.username whose passwordEnv resolves to empty (the Secret did not
// project) must make New refuse to start — NOT silently degrade to an effectively-open
// listener (nats-server would require the username but accept any password against the
// empty configured one). Removing the guard in New makes New succeed here.
func TestLocalAuthMissingSecretFailsClosed(t *testing.T) {
	// Ensure the referenced variable is empty for this test.
	t.Setenv("DC_EDGE_LOCAL_PASSWORD_MISSING", "")
	cfg := config.Configuration{
		InstanceId: "test",
		Local: config.LocalConfiguration{
			ListenHost: "127.0.0.1", ListenPort: -1, StoreDir: dctest.JetStreamStoreDir(t),
			Username: "edge", PasswordEnv: "DC_EDGE_LOCAL_PASSWORD_MISSING",
		},
		Uplink: config.UplinkConfiguration{Tenant: "tenant1", GatewayToken: "gw1", BrokerURL: "tcp://127.0.0.1:1"},
	}
	cfg.ApplyDefaults()
	if _, err := New(cfg, testLogger()); err == nil {
		t.Fatal("New accepted a configured local username with an empty resolved password; it must fail closed")
	}
}

// TestLocalAuthOpenByDefaultWarns pins the trusted-LAN default: with no local.username the
// listener accepts an anonymous CONNECT AND the agent emits the loud UNAUTHENTICATED WARN
// (deterministic — it precedes close(a.ready), which runReady waited on) AND exports
// local_auth_enabled 0. Deleting the WARN, or defaulting the listener closed, fails this.
func TestLocalAuthOpenByDefaultWarns(t *testing.T) {
	cloudPort := startCloudBroker(t)
	buf := &syncBuffer{}
	a := newAgentLog(t, config.Configuration{
		InstanceId: "test",
		Local:      config.LocalConfiguration{ListenHost: "127.0.0.1", ListenPort: -1, StoreDir: dctest.JetStreamStoreDir(t)},
		Uplink:     config.UplinkConfiguration{Tenant: "tenant1", GatewayToken: "gw1", BrokerURL: fmt.Sprintf("tcp://127.0.0.1:%d", cloudPort)},
	}, buf)
	t.Cleanup(runReady(t, a))

	if _, err := mqttConnectAuth(t, a.mqttAddr(t), "dev-open", "", ""); err != nil {
		t.Errorf("anonymous CONNECT was rejected on an open listener: %v", err)
	}
	if !strings.Contains(buf.String(), "UNAUTHENTICATED") {
		t.Errorf("open listener did not emit the UNAUTHENTICATED warning; log:\n%s", buf.String())
	}
	_, body := httpGet(t, "http://"+a.metrics.addr+"/metrics")
	if !strings.Contains(body, "devicechain_edge_local_auth_enabled 0") {
		t.Errorf("metrics missing local_auth_enabled 0 (open posture not exported); body excerpt:\n%s", grepLine(body, "local_auth_enabled"))
	}
}

// TestStoreDirPermsHardened pins E4-B's core fix: a world-accessible store (the 0755
// `mkdir -p`/container-volume default, or 0707) has its WORLD bits stripped and the action
// logged, while a private (0700) or group-shared (0770 / setgid-2770 — the container
// fsGroup path) store is left untouched and silent. Two mutations this catches: reverting
// to WARN-only (no chmod) leaves world bits set on the 0755/0707 cases; widening the strip
// to group bits (&^ 0o077, forcing 0700) destroys the group bits the fsGroup case needs to
// reach its own store.
func TestStoreDirPermsHardened(t *testing.T) {
	cases := []struct {
		name       string
		mode       os.FileMode
		wantWarn   bool
		wantGroup  os.FileMode // group bits that must remain after hardening
		wantSetgid bool        // setgid bit that must survive the tightening
	}{
		{"0700 private", 0o700, false, 0o000, false},
		{"0770 group-shared", 0o770, false, 0o070, false},
		{"2770 setgid group-shared", os.ModeSetgid | 0o770, false, 0o070, true},
		{"0755 mkdir default", 0o755, true, 0o050, false},
		{"2775 setgid world-readable", os.ModeSetgid | 0o775, true, 0o070, true},
		{"0707 world-rwx", 0o707, true, 0o000, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Chmod(dir, tc.mode); err != nil {
				t.Fatalf("chmod: %v", err)
			}
			buf := &syncBuffer{}
			a := &Agent{
				cfg: config.Configuration{Local: config.LocalConfiguration{StoreDir: dir}},
				log: slog.New(slog.NewTextHandler(buf, nil)),
			}
			a.hardenStoreDirPerms()

			fi, err := os.Stat(dir)
			if err != nil {
				t.Fatalf("stat: %v", err)
			}
			perm := fi.Mode().Perm()
			if perm&0o007 != 0 {
				t.Errorf("mode %#o: world bits remain after hardening (%#o)", tc.mode, perm)
			}
			if perm&0o070 != tc.wantGroup {
				t.Errorf("mode %#o: group bits = %#o after hardening, want %#o (fsGroup share must be preserved)", tc.mode, perm&0o070, tc.wantGroup)
			}
			// setgid must survive: a group-shared store sets it so JetStream-created files
			// inherit the group; stripping it (the Perm()-then-Chmod bug) rots group access.
			if hasSetgid := fi.Mode()&os.ModeSetgid != 0; hasSetgid != tc.wantSetgid {
				t.Errorf("mode %#o: setgid=%v after hardening, want %v (special bits must survive world-bit stripping)", tc.mode, hasSetgid, tc.wantSetgid)
			}
			warned := strings.Contains(buf.String(), "world-accessible")
			if warned != tc.wantWarn {
				t.Errorf("mode %#o: logged=%v, want %v; log:\n%s", tc.mode, warned, tc.wantWarn, buf.String())
			}
		})
	}
}

// TestStoreArtifactsArePrivate is the end-to-end guard: after a normal run over a store
// provisioned with the common world-readable default (0755), the store must carry no world
// bits (hardened) and every identity token must be owner-only (0600). Removing the
// hardening call in Run leaves the store world-traversable and fails this.
func TestStoreArtifactsArePrivate(t *testing.T) {
	cloudPort := startCloudBroker(t)
	storeDir := dctest.JetStreamStoreDir(t)
	if err := os.Chmod(storeDir, 0o755); err != nil { // the mkdir -p / volume default
		t.Fatalf("chmod storeDir: %v", err)
	}
	a := startAgent(t, config.Configuration{
		InstanceId: "test",
		Local:      config.LocalConfiguration{ListenHost: "127.0.0.1", ListenPort: -1, StoreDir: storeDir},
		Uplink:     config.UplinkConfiguration{Tenant: "tenant1", GatewayToken: "gw1", BrokerURL: fmt.Sprintf("tcp://127.0.0.1:%d", cloudPort)},
	})
	waitUntil(t, 15*time.Second, a.uplink.Connected)

	if fi, err := os.Stat(storeDir); err != nil {
		t.Fatalf("stat storeDir: %v", err)
	} else if fi.Mode().Perm()&0o007 != 0 {
		t.Errorf("storeDir mode = %#o, want no world bits (a spool carries in-flight credentials)", fi.Mode().Perm())
	}
	for _, name := range []string{installIdFile, streamEpochFile, ackedCountFile} {
		fi, err := os.Stat(filepath.Join(storeDir, name))
		if err != nil {
			t.Fatalf("stat token %s: %v", name, err)
		}
		if fi.Mode().Perm()&0o077 != 0 {
			t.Errorf("token %s mode = %#o, want owner-only (0600)", name, fi.Mode().Perm())
		}
	}
}

// TestUplinkReconnectsAndResumesForwarding exercises the reconnect loop: the uplink
// notices the cloud broker drop, reconnects when it returns, and forwards again.
// Without this, a mutation to clearClient, the waitUntilDisconnected return, or the
// backoff reset passes the whole suite. The device supplies both idempotency fields so
// the post-reconnect payload is byte-identical.
func TestUplinkReconnectsAndResumesForwarding(t *testing.T) {
	cloudStore := dctest.JetStreamStoreDir(t)
	srv := newCloudBroker(t, -1, cloudStore)
	cloudPort := dctest.MQTTPort(t, srv) // read back; the restart below reuses it
	cloudAddr := fmt.Sprintf("127.0.0.1:%d", cloudPort)

	a := startAgent(t, config.Configuration{
		InstanceId: "test",
		Local:      config.LocalConfiguration{ListenHost: "127.0.0.1", ListenPort: -1, StoreDir: dctest.JetStreamStoreDir(t)},
		Uplink:     config.UplinkConfiguration{Tenant: "tenant1", GatewayToken: "gw1", BrokerURL: fmt.Sprintf("tcp://%s", cloudAddr)},
	})
	waitUntil(t, 15*time.Second, a.uplink.Connected)

	// Cloud broker drops.
	srv.Shutdown()
	waitUntil(t, 15*time.Second, func() bool { return !a.uplink.Connected() })

	// Cloud broker returns on the same port; the uplink must reconnect on its own.
	srv2 := newCloudBroker(t, cloudPort, cloudStore)
	t.Cleanup(srv2.Shutdown)
	waitUntil(t, 20*time.Second, a.uplink.Connected)

	got := make(chan mqtt.Message, 1)
	cloudSubscribe(t, cloudAddr, "cloud-sub-2", got)
	payload := []byte(`{"altId":"dev-rc","occurredTime":"2026-07-22T10:30:00Z","eventType":"measurement","values":{"temp":9.0}}`)
	devicePublish(t, a.mqttAddr(t), "dev-reconnect",
		"test/tenant1/devices/dev1/events", payload)
	select {
	case m := <-got:
		if !bytes.Equal(m.Payload(), payload) {
			t.Errorf("post-reconnect payload = %q, want %q", m.Payload(), payload)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("event was not forwarded after the uplink reconnected")
	}
}
