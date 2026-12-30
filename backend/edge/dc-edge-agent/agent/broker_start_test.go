// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	natsserver "github.com/nats-io/nats-server/v2/server"

	"github.com/devicechain-io/dc-edge-agent/config"
)

func setStartBroker(t *testing.T, f func(*natsserver.Server)) {
	t.Helper()
	prev := startBroker
	startBroker = f
	t.Cleanup(func() { startBroker = prev })
}

func brokerStartAgent(t *testing.T, storeDir string, port int, log io.Writer) *Agent {
	t.Helper()
	return newAgentLog(t, config.Configuration{
		InstanceId: "test",
		Local:      config.LocalConfiguration{ListenHost: "127.0.0.1", ListenPort: port, StoreDir: storeDir},
		Uplink:     config.UplinkConfiguration{Tenant: "tenant1", GatewayToken: "gw1", BrokerURL: "tcp://127.0.0.1:1"},
	}, log)
}

// synctest's clock is fake: a slow opening costs nothing here and the waits are exact.
func TestAStoreThatOpensSlowlyStillStarts(t *testing.T) {
	setStartBroker(t, func(srv *natsserver.Server) {
		time.Sleep(5*time.Minute - time.Second)
		srv.Start()
	})
	// The broker listens for signals. The first use starts a goroutine that never ends, which a bubble
	// does not allow inside.
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt)
	signal.Stop(sig)
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		var out bytes.Buffer
		a := brokerStartAgent(t, dir, 1, &out)
		srv, err := a.newServer(t.Context(), false)
		if err != nil {
			t.Fatalf("a store that takes long to open must still start: %v", err)
		}
		if !srv.JetStreamEnabled() {
			t.Error("the broker is up without its store")
		}
		srv.Shutdown()
		srv.WaitForShutdown()
		if n := strings.Count(out.String(), "still opening the local store"); n != 19 {
			t.Errorf("%d progress lines, want one every 15 seconds: 19", n)
		}
	})
}

func TestAStoreThatNeverOpensIsGivenUp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, began := &Agent{log: slog.New(slog.DiscardHandler)}, time.Now()
		if err := a.waitForBroker(t.Context(), nil); err == nil || time.Since(began) != brokerStartLimit {
			t.Fatalf("gave up after %s with %v, want an error after %s", time.Since(began), err, brokerStartLimit)
		}
	})
}

// Run comes back while the store is still being opened, and a requested stop is not an error.
func TestAStopWhileTheStoreOpensEndsTheAgent(t *testing.T) {
	for _, opening := range []int{1, 2} {
		reached, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
		n := 0
		setStartBroker(t, func(srv *natsserver.Server) {
			if n++; n == opening {
				close(reached)
				<-release
				close(done)
				return
			}
			srv.Start()
		})
		a := brokerStartAgent(t, t.TempDir(), -1, io.Discard)
		ctx, cancel := context.WithCancel(t.Context())
		ended := make(chan error, 1)
		go func() { ended <- a.Run(ctx) }()
		<-reached
		cancel()
		select {
		case err := <-ended:
			if err != nil {
				t.Errorf("opening %d: a requested stop returned %v", opening, err)
			}
		case <-time.After(time.Minute):
			t.Errorf("opening %d: the agent waited for the store after it was told to stop", opening)
		}
		close(release)
		<-done
	}
}

func TestABrokerThatCannotStartSaysWhy(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	a := brokerStartAgent(t, t.TempDir(), l.Addr().(*net.TCPAddr).Port, io.Discard)
	if err := a.Run(t.Context()); err == nil || !strings.Contains(err.Error(), "Unable to listen for MQTT connections") {
		t.Errorf("a port in use: %v", err)
	}

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "jetstream"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	a = brokerStartAgent(t, dir, 1, io.Discard)
	if _, err := a.newServer(t.Context(), false); err == nil || !strings.Contains(err.Error(), "Can't start JetStream") {
		t.Errorf("a store that cannot be opened: %v", err)
	}
}
