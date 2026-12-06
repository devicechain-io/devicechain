// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-edge-agent/config"
	dctest "github.com/devicechain-io/dc-microservice/test"
	natsserver "github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
)

// A slow but healthy broker answers a JetStream API request after six seconds, longer than the
// client library's five-second default. The agent's JetStream client waits for it.
func TestEmbeddedJetStreamClientOutwaitsTheLibraryDefault(t *testing.T) {
	srv, err := natsserver.NewServer(&natsserver.Options{Host: "127.0.0.1", Port: -1, NoLog: true, NoSigs: true})
	if err != nil {
		t.Fatal(err)
	}
	go srv.Start()
	t.Cleanup(srv.Shutdown)
	if !srv.ReadyForConnections(10 * time.Second) {
		t.Fatal("test broker not ready")
	}
	responder, err := nats.Connect("", nats.InProcessServer(srv))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(responder.Close)
	const delay = 6 * time.Second
	if _, err := responder.Subscribe("$JS.API.STREAM.INFO.slow", func(m *nats.Msg) {
		time.Sleep(delay)
		_ = m.Respond([]byte(fmt.Sprintf(`{"type":"io.nats.jetstream.api.v1.stream_info_response",`+
			`"config":{"name":"slow","subjects":["slow"]},"created":%q,"state":{}}`, time.Now().UTC().Format(time.RFC3339Nano))))
	}); err != nil {
		t.Fatal(err)
	}
	if err := responder.Flush(); err != nil {
		t.Fatal(err)
	}

	nc, err := nats.Connect("", nats.InProcessServer(srv))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(nc.Close)
	js, err := jetStreamOf(nc)
	if err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	info, err := js.StreamInfo("slow")
	if err != nil {
		t.Fatalf("a JetStream API reply after %s failed after %s: %v", delay, time.Since(started).Round(time.Millisecond), err)
	}
	if info.Config.Name != "slow" {
		t.Fatalf("stream info = %+v", info.Config)
	}
}

// Both of the agent's connections to its embedded broker, the bootstrap one and the phase-2
// one, build their JetStream client through jetStreamOf, so both carry its wait.
func TestBothEmbeddedJetStreamClientsUseTheAgentWait(t *testing.T) {
	var mu sync.Mutex
	var built []string
	prev := jetStreamOf
	t.Cleanup(func() { jetStreamOf = prev })
	jetStreamOf = func(nc *nats.Conn) (nats.JetStreamContext, error) {
		mu.Lock()
		built = append(built, nc.Opts.Name)
		mu.Unlock()
		return prev(nc)
	}

	cloudAddr := fmt.Sprintf("127.0.0.1:%d", startCloudBroker(t))
	startAgent(t, config.Configuration{
		InstanceId: "test",
		Local:      config.LocalConfiguration{ListenHost: "127.0.0.1", ListenPort: freePort(t), StoreDir: dctest.JetStreamStoreDir(t)},
		Uplink:     config.UplinkConfiguration{Tenant: "tenant1", GatewayToken: "gw1", BrokerURL: "tcp://" + cloudAddr},
	})
	mu.Lock()
	defer mu.Unlock()
	for _, name := range []string{"dc-edge-agent-bootstrap", "dc-edge-agent"} {
		if !slices.Contains(built, name) {
			t.Errorf("the %q connection did not build its JetStream client through jetStreamOf (built: %q)", name, built)
		}
	}
}
