// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bufio"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-automation/graphql"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/brokerprobe"
	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
)

// switchable is a classifier whose answer the test sets, counting the probes it answers.
type switchable struct {
	mu     sync.Mutex
	result brokerprobe.Result
	calls  atomic.Int32
}

func (s *switchable) set(r brokerprobe.Result) {
	s.mu.Lock()
	s.result = r
	s.mu.Unlock()
}

func (s *switchable) Classify(context.Context) brokerprobe.Result {
	s.calls.Add(1)
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.result
}

// boundedService is probedService with every probe route readable.
func boundedService(t *testing.T) (*core.Microservice, *prometheus.Registry, func(path string) int) {
	t.Helper()
	ms := &core.Microservice{FunctionalArea: area}
	reg := prometheus.NewRegistry()
	ms.UseMetricsRegistry(reg)
	gate := core.NewReadinessGate()
	gate.MarkReadyWithoutAuthSurface()
	ms.RegisterProbes(gate)
	return ms, reg, func(path string) int {
		rec := httptest.NewRecorder()
		ms.OpsMux().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec.Code
	}
}

// 🔴 A BROKER THAT ADMITS THE ANONYMOUS PROBE AT START IS A REFUSAL TO START, and the admission is
// counted. Nothing scrapes that count (the pod never serves its metrics): the refusal is the signal.
func TestTheAreaRefusesToStartOnAnOpenBroker(t *testing.T) {
	ms, reg, _ := boundedService(t)
	c := &switchable{result: brokerprobe.Open}
	b, err := newBoundary(context.Background(), ms, c)
	require.ErrorIs(t, err, errBrokerOpenAtStart)
	require.Nil(t, b)
	require.EqualValues(t, 1, c.calls.Load())
	require.Equal(t, 1.0, probeCount(t, reg, brokerprobe.Open))
}

// Every other first answer starts the area. Refused and Unreachable hold the boundary and the pod
// is ready; Inconclusive does not, so the pod starts unready — never restarted, since /startupz
// and /healthz do not read the boundary.
func TestEveryOtherFirstAnswerStartsTheArea(t *testing.T) {
	for r, ready := range map[brokerprobe.Result]bool{
		brokerprobe.Refused:      true,
		brokerprobe.Unreachable:  true,
		brokerprobe.Inconclusive: false,
	} {
		ms, reg, get := boundedService(t)
		b, err := newBoundary(context.Background(), ms, &switchable{result: r})
		require.NoError(t, err, "%s at start", r)
		require.Equal(t, ready, b.Held(), "%s at start", r)
		want := http.StatusOK
		if !ready {
			want = http.StatusServiceUnavailable
		}
		require.Equal(t, want, get("/readyz"), "%s at start", r)
		require.Equal(t, http.StatusOK, get("/startupz"), "%s: the startup probe never reads the boundary", r)
		require.Equal(t, http.StatusOK, get("/healthz"), "%s: liveness never reads the boundary", r)
		require.Equal(t, 1.0, probeCount(t, reg, r))
	}
}

// The metric is the area's own, devicechain_automation_broker_probe_total, with every result
// pre-seeded at zero, so each exists from the first scrape. No alert reads it for an open broker:
// a pod that finds the broker open at start refuses to start and is never scraped.
func TestTheProbeCounterIsTheAreasOwnAndPreSeeded(t *testing.T) {
	ms, reg, _ := boundedService(t)
	_, err := newBoundary(context.Background(), ms, &switchable{result: brokerprobe.Refused})
	require.NoError(t, err)
	families, err := reg.Gather()
	require.NoError(t, err)
	var seen []string
	for _, f := range families {
		if f.GetName() != "devicechain_automation_broker_probe_total" {
			continue
		}
		for _, m := range f.GetMetric() {
			for _, l := range m.GetLabel() {
				seen = append(seen, l.GetValue())
			}
		}
	}
	require.ElementsMatch(t, []string{"open", "refused", "unreachable", "inconclusive"}, seen)
}

// 🔴 PROPERTY 13, THIS SLICE'S HALF: the broker opening under a running area takes it out of its
// endpoints and refuses every intent change that could act, while suspend and retire stay served;
// the broker refusing again restores both. Liveness and startup are untouched throughout.
func TestABrokerOpenedLaterHoldsReadinessAndTheWorkUntilItClosesAgain(t *testing.T) {
	ms, reg, get := boundedService(t)
	c := &switchable{result: brokerprobe.Refused}
	b, err := newBoundary(context.Background(), ms, c)
	require.NoError(t, err)
	r := newResolver(&wiring{lifecycle: &graphql.Lifecycle{
		Strict: func(string) bool { return false }, Deleted: func(string) bool { return false }}}, b, nil)
	plane := gqlcore.MustParseSchema(graphql.SchemaContent, r)
	mutate := func(doc string) string {
		claims := &auth.Claims{Tenant: "acme", Username: "jane", TokenType: auth.TokenTypeAccess,
			Authorities: []string{string(auth.IntentWrite), string(auth.DeviceRead)}}
		resp := plane.Exec(auth.WithClaims(core.WithTenant(context.Background(), "acme"), claims), doc, "", nil)
		require.Len(t, resp.Errors, 1)
		return resp.Errors[0].Extensions["code"].(string)
	}
	publish := `mutation { publishIntent(token: "t", draftDigest: "d") { token } }`
	suspend := `mutation { suspendIntent(token: "t") { token } }`

	require.Equal(t, http.StatusOK, get("/readyz"))
	require.Equal(t, graphql.CodeDependencyUnavailable, mutate(publish), "held: publish passes the boundary")

	c.set(brokerprobe.Open)
	_, ok := b.watcher.ProbeNow(context.Background())
	require.True(t, ok)
	require.False(t, b.Held())
	require.Equal(t, http.StatusServiceUnavailable, get("/readyz"))
	require.Equal(t, http.StatusOK, get("/startupz"))
	require.Equal(t, http.StatusOK, get("/healthz"))
	require.Equal(t, graphql.CodeBoundaryNotHeld, mutate(publish))
	require.Equal(t, graphql.CodeDependencyUnavailable, mutate(suspend), "stopping an intent stays served")
	require.Equal(t, 1.0, probeCount(t, reg, brokerprobe.Open))

	c.set(brokerprobe.Refused)
	_, ok = b.watcher.ProbeNow(context.Background())
	require.True(t, ok)
	require.True(t, b.Held())
	require.Equal(t, http.StatusOK, get("/readyz"))
	require.Equal(t, graphql.CodeDependencyUnavailable, mutate(publish))
}

// The watcher runs between start and stop: start probes at once, and once stopped the boundary
// reads as not held, the fail-closed answer for a pod that has stopped checking. stop on a
// boundary never started, and a second start, change nothing.
func TestTheWatcherRunsFromStartToStop(t *testing.T) {
	ms, _, _ := boundedService(t)
	c := &switchable{result: brokerprobe.Refused}
	b, err := newBoundary(context.Background(), ms, c)
	require.NoError(t, err)
	b.stop()
	require.True(t, b.Held(), "stop before start is a no-op")

	require.NoError(t, b.start())
	require.NoError(t, b.start())
	require.Eventually(t, func() bool { return c.calls.Load() >= 2 }, 5*time.Second, 10*time.Millisecond,
		"Run probes as soon as it starts")
	require.True(t, b.Held())
	b.stop()
	require.False(t, b.Held(), "a stopped watcher does not vouch for the boundary")
	require.EqualValues(t, 2, c.calls.Load(), "a second start ran a second watcher")
}

// A nil boundary is not held, and newResolver hands the plane the boundary's own answer.
func TestThePlaneReadsTheBoundary(t *testing.T) {
	require.False(t, newResolver(&wiring{}, nil, nil).BoundaryHeld(), "no boundary is not held")

	ms, _, _ := boundedService(t)
	c := &switchable{result: brokerprobe.Refused}
	b, err := newBoundary(context.Background(), ms, c)
	require.NoError(t, err)
	r := newResolver(&wiring{}, b, nil)
	require.True(t, r.BoundaryHeld())
	c.set(brokerprobe.Inconclusive)
	b.watcher.ProbeNow(context.Background())
	require.False(t, r.BoundaryHeld())
}

// 🔴 THE AREA'S OWN INITIALIZATION PROBES THE BROKER IN ITS DOCUMENT, AND STOPS ON AN OPEN ONE,
// before it builds a service, a store or a plane. The broker here is a real socket speaking the
// client protocol and admitting a client that presents nothing; the area must refuse to start
// and must not have presented a credential.
func TestInitializationRefusesAnOpenBrokerBeforeBuildingAnything(t *testing.T) {
	fb := newOpenBroker(t)
	saved, savedSvc, savedBoundary := Microservice, Svc, Boundary
	t.Cleanup(func() { Microservice, Svc, Boundary = saved, savedSvc, savedBoundary })

	ms := &core.Microservice{FunctionalArea: area}
	ms.UseMetricsRegistry(prometheus.NewRegistry())
	ms.InstanceConfiguration.Infrastructure.Nats = mscfg.NatsConfiguration{Hostname: "127.0.0.1", Port: uint32(fb.port)}
	Microservice, Svc, Boundary = ms, nil, nil

	err := afterMicroserviceInitialized(context.Background())
	require.ErrorIs(t, err, errBrokerOpenAtStart)
	require.Nil(t, Svc, "a service was built on an open broker")
	lines := fb.lines()
	require.NotEmpty(t, lines, "premise: the probe reached the broker")
	for _, l := range lines {
		if strings.HasPrefix(l, "CONNECT ") {
			for _, field := range []string{`"user"`, `"pass"`, `"auth_token"`, `"jwt"`, `"nkey"`, `"sig"`} {
				require.NotContains(t, l, field, "the probe presented a credential")
			}
		}
	}

	// A broker endpoint the probe cannot faithfully dial is a refusal too, never a skipped check.
	ms.InstanceConfiguration.Infrastructure.Nats = mscfg.NatsConfiguration{Hostname: "user@nats", Port: 4222}
	err = afterMicroserviceInitialized(context.Background())
	require.Error(t, err)
	require.Contains(t, err.Error(), "broker boundary cannot be probed")
	require.Nil(t, Svc)
}

// openBroker is a minimal broker that admits every client: INFO, then PONG to every PING.
type openBroker struct {
	port int
	mu   sync.Mutex
	got  []string
}

func newOpenBroker(t *testing.T) *openBroker {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	fb := &openBroker{port: ln.Addr().(*net.TCPAddr).Port}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go fb.serve(conn)
		}
	}()
	return fb
}

func (fb *openBroker) serve(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := conn.Write([]byte(`INFO {"server_id":"fake","version":"2.10.0","proto":1,"max_payload":1048576,"headers":true}` + "\r\n")); err != nil {
		return
	}
	r := bufio.NewReader(conn)
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		fb.mu.Lock()
		fb.got = append(fb.got, line)
		fb.mu.Unlock()
		if strings.HasPrefix(line, "PING") {
			_, _ = conn.Write([]byte("PONG\r\n"))
		}
	}
}

func (fb *openBroker) lines() []string {
	fb.mu.Lock()
	defer fb.mu.Unlock()
	return append([]string(nil), fb.got...)
}

func probeCount(t *testing.T, reg *prometheus.Registry, r brokerprobe.Result) float64 {
	t.Helper()
	families, err := reg.Gather()
	require.NoError(t, err)
	for _, f := range families {
		if f.GetName() != "devicechain_automation_broker_probe_total" {
			continue
		}
		for _, m := range f.GetMetric() {
			for _, l := range m.GetLabel() {
				if l.GetValue() == string(r) {
					return m.GetCounter().GetValue()
				}
			}
		}
	}
	t.Fatalf("no %s series", r)
	return 0
}

// The serving lifecycle runs the watcher from the Starter's first step to the Stopper's last, and
// refuses to start a pod whose initialization built no boundary.
func TestTheLifecycleRunsTheWatcher(t *testing.T) {
	saved, savedSvc, savedBoundary := Microservice, Svc, Boundary
	t.Cleanup(func() { Microservice, Svc, Boundary = saved, savedSvc, savedBoundary })
	cb := lifecycleCallbacks()

	Svc, Boundary = nil, nil
	require.ErrorIs(t, cb.Starter.Preprocess(context.Background()), errNoBoundary)
	require.NoError(t, cb.Stopper.Postprocess(context.Background()), "stopping a pod with no boundary is a no-op")

	ms, _, _ := boundedService(t)
	c := &switchable{result: brokerprobe.Refused}
	b, err := newBoundary(context.Background(), ms, c)
	require.NoError(t, err)
	Boundary = b
	require.NoError(t, cb.Starter.Preprocess(context.Background()))
	require.Eventually(t, func() bool { return c.calls.Load() >= 2 }, 5*time.Second, 10*time.Millisecond,
		"the Starter runs the watcher")
	require.True(t, b.Held())
	require.NoError(t, cb.Stopper.Postprocess(context.Background()))
	require.False(t, b.Held(), "the Stopper stops the watcher")
}
