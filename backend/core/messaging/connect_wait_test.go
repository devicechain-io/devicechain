// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	dctest "github.com/devicechain-io/dc-microservice/test"
	natsserver "github.com/nats-io/nats-server/v2/server"
	nats "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

// These pin the property that a service's initialization does not proceed on a
// connection that has not actually connected.
//
// The failure it prevents is not obvious from the symptom. nats.Connect with
// RetryOnFailedConnect returns a non-nil conn and a NIL error while still
// dialling; everything that reads connection-derived state then gets a zero
// value, and nats.go's KV layer turns that into "key-value requires at least
// server version 2.6.2" against a 2.14 server. Observed on a live cluster:
// device-management crashlooped every restart with an error blaming the server.

// TestWaitForConnectedReturnsOnAConnectedConn is the common case: the connection
// is already up by the time initialization looks, and the wait costs nothing.
func TestWaitForConnectedReturnsOnAConnectedConn(t *testing.T) {
	srv := runTestServer(t)
	nc, err := nats.Connect(srv.ClientURL())
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer nc.Close()

	start := time.Now()
	if err := waitForConnected(context.Background(), nc, 5*time.Second); err != nil {
		t.Fatalf("an established connection must satisfy the wait immediately: %v", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("the wait took %s on an already-connected conn; it must not poll needlessly", elapsed)
	}
}

// TestWaitForConnectedTimesOutOnAStillDiallingConn is the case that matters.
//
// With RetryOnFailedConnect against a broker that is not there, the conn is
// non-nil and the error is nil — so without this wait, initialization proceeds
// and the KV path fails with a message about the server's VERSION.
func TestWaitForConnectedTimesOutOnAStillDiallingConn(t *testing.T) {
	// A port nothing is listening on. RetryOnFailedConnect makes this succeed.
	nc, err := nats.Connect("nats://127.0.0.1:1",
		nats.RetryOnFailedConnect(true), nats.MaxReconnects(-1))
	if err != nil {
		t.Fatalf("RetryOnFailedConnect is supposed to return a conn and no error "+
			"against an unreachable broker; got %v", err)
	}
	defer nc.Close()

	if nc.IsConnected() {
		t.Fatal("the fixture is wrong: this conn must NOT be connected")
	}
	err = waitForConnected(context.Background(), nc, 300*time.Millisecond)
	if err == nil {
		t.Fatal("a connection that never connected must not satisfy the wait; " +
			"proceeding past it is what makes js.KeyValue report a bogus server version")
	}
	if !strings.Contains(err.Error(), "still") {
		t.Fatalf("the error should name the connection's status; got %q", err)
	}
}

// TestConnectedConnCanCreateKeyValue is the end of the causal chain, asserted
// rather than reasoned about: on a CONNECTED conn the KV layer works. Paired with
// the case below, it shows the version error is about connectedness and nothing
// else.
func TestConnectedConnCanCreateKeyValue(t *testing.T) {
	srv := runTestServer(t)
	nc, err := nats.Connect(srv.ClientURL())
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer nc.Close()
	js, err := testJetStream(nc)
	if err != nil {
		t.Fatalf("jetstream: %v", err)
	}
	if _, err := js.CreateKeyValue(&nats.KeyValueConfig{Bucket: "probe", MaxBytes: 1 << 20}); err != nil {
		t.Fatalf("a connected conn must be able to create a KV bucket: %v", err)
	}
}

// TestUnconnectedConnReportsTheMisleadingVersionError documents the actual
// upstream behaviour this guard exists for, so a future reader does not have to
// rediscover that "server version 2.6.2" means "not connected yet".
func TestUnconnectedConnReportsTheMisleadingVersionError(t *testing.T) {
	nc, err := nats.Connect("nats://127.0.0.1:1",
		nats.RetryOnFailedConnect(true), nats.MaxReconnects(-1))
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer nc.Close()
	js, err := testJetStream(nc)
	if err != nil {
		t.Fatalf("jetstream: %v", err)
	}
	_, err = js.CreateKeyValue(&nats.KeyValueConfig{Bucket: "probe", MaxBytes: 1 << 20})
	if err == nil {
		t.Skip("upstream no longer refuses KV on an unconnected conn; the guard is " +
			"now belt-and-braces rather than load-bearing")
	}
	if !strings.Contains(err.Error(), "2.6.2") {
		t.Logf("note: upstream's message has changed to %q — the guard still holds, "+
			"but the comment in nats.go naming this error is now stale", err)
	}
}

// runTestServer starts a plain in-process JetStream server.
func runTestServer(t *testing.T) *natsserver.Server {
	t.Helper()
	srv, err := natsserver.NewServer(&natsserver.Options{
		Host: "127.0.0.1", Port: -1, JetStream: true, StoreDir: dctest.JetStreamStoreDir(t),
		// Not 75% of the free disk: see dctest.JetStreamMaxStore.
		JetStreamMaxStore: dctest.JetStreamMaxStore,
	})
	if err != nil {
		t.Fatalf("new nats server: %v", err)
	}
	go srv.Start()
	if !srv.ReadyForConnections(10 * time.Second) {
		t.Fatal("embedded nats server not ready")
	}
	t.Cleanup(srv.Shutdown)
	return srv
}

// A broker that never answers must fail initialization, not report it.
//
// Initialize used to run out its connection wait, log a warning, build a JetStream
// context on the still-dialling connection, log "Verified connectivity" and return nil
// — so a service whose broker was unreachable at startup looked initialized, and either
// served while mute or died later with an error about something else (a KV bucket
// refusing a "server version 2.6.2" it was never asked about).
//
// It goes through Initialize, the call every service makes, so the lifecycle wrapper
// is shown to carry the error rather than absorb it.
func TestInitializeFailsWhenTheBrokerNeverAnswers(t *testing.T) {
	logs := captureLogs(t)
	ms := &core.Microservice{InstanceId: "test", FunctionalArea: uniqueArea("unreachable")}
	ms.InstanceConfiguration.ApplyDefaults()
	ms.InstanceConfiguration.Infrastructure.Nats.Hostname = "127.0.0.1"
	ms.InstanceConfiguration.Infrastructure.Nats.Port = 1 // nothing listening
	nmgr := NewNatsManager(ms, core.NewNoOpLifecycleCallbacks(), func(*NatsManager) error { return nil })
	// Long enough for one retry: the client waits its reconnect interval (2s plus jitter)
	// before the first, and the initial attempt's error is not kept anywhere.
	nmgr.connectWait = 3 * time.Second

	start := time.Now()
	err := nmgr.Initialize(t.Context())
	elapsed := time.Since(start)
	if err == nil {
		t.Cleanup(nmgr.closeConn)
		t.Fatal("Initialize reported success against a broker that never answered")
	}
	if elapsed > nmgr.connectWait+10*time.Second {
		t.Errorf("Initialize took %s to fail with a %s wait; the wait it applied is not the "+
			"manager's", elapsed, nmgr.connectWait)
	}
	if !errors.Is(err, ErrBrokerUnreachable) {
		t.Fatalf("Initialize failed with %v, want ErrBrokerUnreachable", err)
	}
	if !strings.Contains(err.Error(), "127.0.0.1:1") {
		t.Errorf("the error does not name the broker address it could not reach: %q", err)
	}
	// WHY it could not reach it is the half an operator acts on (a name that does not
	// resolve, a refused port, a dial that times out), and nats.go keeps none of it for a
	// dial that fails before the handshake: LastError is nil for exactly the failures an
	// unreachable broker produces.
	var dialErr *net.OpError
	if !errors.As(err, &dialErr) {
		t.Errorf("the error does not carry the dial failure that made the broker unreachable: %q", err)
	}
	if rec := findLog(logs, "Verified connectivity"); rec != nil {
		t.Errorf("a failed connect logged that connectivity was verified: %v", rec["message"])
	}
	if nmgr.Conn() != nil {
		t.Error("a failed initialize kept the connection it could not establish")
	}
	// The dialled connection is closed, so the client's background retry ends with the
	// failed initialize — and the close is this process's own, so it does not also mark
	// the process as needing a restart for a dead connection.
	waitFor(t, "the abandoned connection to be closed", func() bool {
		return findLog(logs, "closed during shutdown") != nil
	})
	if err := ms.Live(); err != nil {
		t.Errorf("a failed initialize marked the process not live: %v", err)
	}
}

func TestBrokerStartupErrorsOmitURLCredentials(t *testing.T) {
	const host = "127.0.0.1:1"
	const username = "startup-test-user"
	const password = "startup-test-password"
	const token = "startup-test-token"
	for _, tc := range []struct {
		name, userinfo string
		credentials    []string
		unreachable    bool
	}{
		{"username and password", username + ":" + password, []string{username, password}, true},
		{"token", token, []string{token}, true},
		{"malformed userinfo", username + ":" + password + "/%zz", []string{username, password}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ms := &core.Microservice{InstanceId: "test", FunctionalArea: uniqueArea("broker-startup")}
			ms.InstanceConfiguration.ApplyDefaults()
			natscfg := &ms.InstanceConfiguration.Infrastructure.Nats
			natscfg.Hostname = tc.userinfo + "@127.0.0.1"
			natscfg.Port = 1
			natscfg.Auth.IdentityAccount = true
			nmgr := NewNatsManager(ms, core.NewNoOpLifecycleCallbacks(), func(*NatsManager) error { return nil })
			nmgr.connectWait = 150 * time.Millisecond
			nmgr.UseIdentityLogin("test-identity-login")

			for _, dial := range []struct {
				name string
				run  func() error
			}{
				{"main", func() error { return nmgr.Initialize(t.Context()) }},
				{"identity", func() error { return nmgr.initializeIdentity(t.Context(), nil) }},
			} {
				t.Run(dial.name, func(t *testing.T) {
					err := dial.run()
					if err == nil || errors.Is(err, ErrBrokerUnreachable) != tc.unreachable {
						t.Fatalf("unexpected startup error: %v", err)
					}
					want := host
					if !tc.unreachable {
						want = invalidNatsURL
					}
					require.ErrorContains(t, err, want)
					for _, credential := range tc.credentials {
						if strings.Contains(err.Error(), credential) {
							t.Error("startup error contains a credential from the broker URL")
						}
					}
				})
			}
		})
	}
}

func TestStartupWaitOnAClosedConnection(t *testing.T) {
	nc, err := nats.Connect(runTestServer(t).ClientURL())
	if err != nil {
		t.Fatal(err)
	}
	nc.Close()
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		require.ErrorContains(t, waitForConnected(t.Context(), nc, connectWaitTimeout), "still CLOSED")
		require.Equal(t, connectWaitTimeout+100*time.Millisecond, time.Since(start))
		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(time.Second, cancel)
		start = time.Now()
		require.ErrorIs(t, waitForConnected(ctx, nc, connectWaitTimeout), context.Canceled)
		require.Equal(t, time.Second, time.Since(start))
	})
}

func TestStartupAndConnectionLogsRedactBrokerErrors(t *testing.T) {
	const password = "echo-password/a@b"
	escaped := url.QueryEscape(password)
	const unrelated = "unconfigured-user:unconfigured-password@other.example:4222"
	fault := fmt.Sprintf("login refused for %s, %s, nats://%s", password, escaped, unrelated)

	logs := captureLogs(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	done := make(chan struct{})
	t.Cleanup(func() { _ = ln.Close(); <-done })
	var accept atomic.Bool
	go func() {
		defer close(done)
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			// A handshake error outside the known NATS authorization codes reaches
			// the manager as opaque text, via the retry callback.
			_ = conn.SetDeadline(time.Now().Add(time.Second))
			_, _ = fmt.Fprintf(conn, "INFO {\"cluster\":%q}\r\n", fault)
			lines := bufio.NewScanner(conn)
			for lines.Scan() {
				if lines.Text() == "PING" {
					if accept.Load() {
						_, _ = fmt.Fprintf(conn, "PONG\r\n-ERR 'Permissions Violation for %s'\r\n", fault)
						continue
					}
					_, _ = fmt.Fprintf(conn, "-ERR '%s'\r\n", fault)
					break
				}
			}
			_ = conn.Close()
		}
	}()
	ms := &core.Microservice{InstanceId: "test", FunctionalArea: uniqueArea("error-redaction")}
	ms.InstanceConfiguration.ApplyDefaults()
	cfg := &ms.InstanceConfiguration.Infrastructure.Nats
	cfg.Hostname = "127.0.0.1"
	cfg.Port = uint32(ln.Addr().(*net.TCPAddr).Port)
	cfg.Auth.User, cfg.Auth.Password = "broker-user", password
	nmgr := NewNatsManager(ms, core.NewNoOpLifecycleCallbacks(), func(*NatsManager) error { return nil })
	nmgr.connectWait = 4 * time.Second
	err = nmgr.Initialize(t.Context())
	require.ErrorIs(t, err, ErrBrokerUnreachable)
	require.ErrorContains(t, err, "NATS broker error [details redacted]")
	require.ErrorContains(t, err, ln.Addr().String())

	accept.Store(true)
	require.NoError(t, nmgr.Initialize(t.Context()))
	t.Cleanup(nmgr.closeConn)
	require.Equal(t, fault, nmgr.nc.ConnectedClusterName())
	waitFor(t, "the connect log and the broker's async permission error", func() bool {
		return ownLog(logs, nmgr, "Connected to NATS") != nil &&
			findLog(logs, "NATS asynchronous error")["error"] == nats.ErrPermissionViolation.Error()
	})
	for _, secret := range []string{password, escaped, "unconfigured-user", "unconfigured-password"} {
		if strings.Contains(err.Error(), secret) || strings.Contains(logs.String(), secret) {
			t.Error("a broker diagnostic exposed credentials")
		}
	}
}

// The counterweight: a broker that is merely LATE — it starts while initialization is
// waiting — is still tolerated. That is what the wait exists for (a cold start of the
// whole instance races the services against NATS), and failing the unreachable case
// must not have shortened it to nothing.
func TestInitializeToleratesABrokerThatArrivesWithinTheWait(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserving a port: %v", err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	_ = l.Close()

	ms := &core.Microservice{InstanceId: "test", FunctionalArea: uniqueArea("late-broker")}
	ms.InstanceConfiguration.ApplyDefaults()
	ms.InstanceConfiguration.Infrastructure.Nats.Hostname = "127.0.0.1"
	ms.InstanceConfiguration.Infrastructure.Nats.Port = uint32(port)
	nmgr := NewNatsManager(ms, core.NewNoOpLifecycleCallbacks(), func(*NatsManager) error { return nil })
	nmgr.connectWait = 20 * time.Second

	started := make(chan struct{})
	go func() {
		defer close(started)
		time.Sleep(500 * time.Millisecond)
		startBrokerOnPort(t, port)
	}()
	err = nmgr.Initialize(t.Context())
	<-started
	if err != nil {
		t.Fatalf("a broker that arrived inside the wait failed initialization: %v", err)
	}
	t.Cleanup(nmgr.closeConn)
	if c := nmgr.Conn(); c == nil || !c.IsConnected() {
		t.Fatal("Initialize succeeded without a live connection")
	}
}

// Initialize leaves the replica clamp with an observation of the broker it reached, so a
// connection that drops before the first create still clamps for a single server rather than
// asking it for the configured count and being refused (user-management's identity buckets are
// created on a connection of their own, and the administrator's KV pass has no retry).
func TestInitializeRecordsTheBrokerTopologyForTheReplicaClamp(t *testing.T) {
	srv := runTestServer(t)
	ms := &core.Microservice{InstanceId: "test", FunctionalArea: uniqueArea("clamp-prime")}
	ms.InstanceConfiguration.ApplyDefaults()
	ms.InstanceConfiguration.Infrastructure.Nats.Hostname = "127.0.0.1"
	ms.InstanceConfiguration.Infrastructure.Nats.Port = uint32(srv.Addr().(*net.TCPAddr).Port)
	ms.InstanceConfiguration.Infrastructure.Nats.StreamReplicas = 3
	nmgr := NewNatsManager(ms, core.NewNoOpLifecycleCallbacks(), func(*NatsManager) error { return nil })
	if err := nmgr.Initialize(t.Context()); err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	t.Cleanup(nmgr.closeConn)
	if got := nmgr.observedClustering.Load(); got != clusteringSingle {
		t.Fatalf("observedClustering = %d after Initialize against a single server, want %d "+
			"(clusteringSingle): the clamp has nothing to answer from if the connection drops "+
			"before the first create", got, clusteringSingle)
	}
}
