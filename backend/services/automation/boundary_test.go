// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strconv"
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
	natsserver "github.com/nats-io/nats-server/v2/server"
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
// counted. The pod serves that count before it exits (TestAnOpenBrokerAtStartIsScrapeableBeforeTheAreaExits).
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
// pre-seeded at zero, so each exists from the first scrape (the open-broker alert reads the
// counter's value over a window, never increase(): prometheusrule-automation.yaml).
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
	shortRefusal(t, nil)

	err := initializeAndStart(t, context.Background())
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

// initializeAndStart runs the pod's initialization and then its start step, as the lifecycle does:
// the open-broker refusal is decided by the first and served by the second (so its HTTP server is
// built on the start path). It clears the decision when the test ends.
func initializeAndStart(t *testing.T, ctx context.Context) error {
	t.Helper()
	t.Cleanup(func() { brokerOpenAtStart = false })
	if err := afterMicroserviceInitialized(ctx); err != nil {
		return err
	}
	return lifecycleCallbacks().Starter.Preprocess(ctx)
}

// shortRefusal makes the pod's refusal serve on a port the operating system picks, for a hold a
// test can spend, telling serving (when set) where it is.
func shortRefusal(t *testing.T, serving func(addr string)) {
	t.Helper()
	saved := openBrokerRefusal
	t.Cleanup(func() { openBrokerRefusal = saved })
	openBrokerRefusal = refusal{port: 0, hold: 50 * time.Millisecond, serving: serving}
}

// 🔴 AN OPEN BROKER AT START IS SCRAPEABLE BEFORE THE AREA EXITS. The broker here is a real
// nats-server with no authentication. The area's own initialization finds it open, and before it
// returns its refusal it serves the operations endpoint: /metrics carries the admission, so the
// AutomationBrokerAcceptedAnonymousClient alert can see it, while /readyz and /startupz keep the pod
// out of its endpoints and its startup probe failing. The refusal itself is unchanged, nothing was
// built, and the port is gone once it returns.
func TestAnOpenBrokerAtStartIsScrapeableBeforeTheAreaExits(t *testing.T) {
	addr := startOpenRealBroker(t)
	saved, savedSvc, savedBoundary := Microservice, Svc, Boundary
	t.Cleanup(func() { Microservice, Svc, Boundary = saved, savedSvc, savedBoundary })

	ms := &core.Microservice{FunctionalArea: area}
	ms.UseMetricsRegistry(prometheus.NewRegistry())
	ms.InstanceConfiguration.Infrastructure.Nats = mscfg.NatsConfiguration{Hostname: addr.IP.String(), Port: uint32(addr.Port)}
	Microservice, Svc, Boundary = ms, nil, nil
	serving := make(chan string, 1)
	shortRefusal(t, func(a string) { serving <- a })
	openBrokerRefusal.hold = time.Minute // ended by the context, below

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	refused := make(chan error, 1)
	go func() { refused <- initializeAndStart(t, ctx) }()

	var ops string
	select {
	case ops = <-serving:
	case err := <-refused:
		t.Fatalf("the area refused without serving its operations port first (err=%v)", err)
	case <-time.After(20 * time.Second):
		t.Fatal("the operations port was never served")
	}
	get := func(path string) (int, string) {
		resp, err := http.Get("http://" + ops + path)
		require.NoError(t, err, "GET %s", path)
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		return resp.StatusCode, string(body)
	}
	code, metrics := get("/metrics")
	require.Equal(t, http.StatusOK, code)
	require.Contains(t, metrics, `devicechain_automation_broker_probe_total{result="open"} 1`)
	code, _ = get("/readyz")
	require.Equal(t, http.StatusServiceUnavailable, code, "a refusing pod is never ready")
	code, _ = get("/startupz")
	require.Equal(t, http.StatusServiceUnavailable, code, "a refusing pod never passes its startup probe")
	select {
	case err := <-refused:
		t.Fatalf("the refusal returned while it was being scraped (err=%v)", err)
	default:
	}

	cancel()
	select {
	case err := <-refused:
		require.ErrorIs(t, err, errBrokerOpenAtStart)
	case <-time.After(20 * time.Second):
		t.Fatal("the refusal did not end with its context")
	}
	require.Nil(t, Svc, "a service was built on an open broker")
	require.Nil(t, Boundary)
	_, err := http.Get("http://" + ops + "/metrics")
	require.Error(t, err, "the operations port outlived the refusal")
}

// The hold ends by itself: a refusal nobody cancels still refuses, once the hold is spent.
func TestTheOpenBrokerRefusalEndsAfterItsHold(t *testing.T) {
	ms := &core.Microservice{FunctionalArea: area}
	ms.UseMetricsRegistry(prometheus.NewRegistry())
	r := refusal{port: 0, hold: 200 * time.Millisecond}
	began := time.Now()
	require.ErrorIs(t, r.refuse(context.Background(), ms), errBrokerOpenAtStart)
	require.GreaterOrEqual(t, time.Since(began), r.hold, "the refusal did not hold")
}

// A port that cannot be bound still refuses to start, and says both things.
func TestAnOpenBrokerRefusalThatCannotServeStillRefuses(t *testing.T) {
	ln, err := net.Listen("tcp", ":0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	ms := &core.Microservice{FunctionalArea: area}
	ms.UseMetricsRegistry(prometheus.NewRegistry())
	r := refusal{port: int32(ln.Addr().(*net.TCPAddr).Port), hold: time.Minute}
	err = r.refuse(context.Background(), ms)
	require.ErrorIs(t, err, errBrokerOpenAtStart)
	require.ErrorContains(t, err, "operations port could not serve")
}

// The pod's hold outlasts one scrape at Prometheus's default interval, so the admission is read
// at least once per start, and ends inside the startup probe's budget in values.yaml, so the
// container ends on its own refusal rather than the kubelet's.
func TestTheOpenBrokerRefusalOutlastsAScrapeAndNotTheStartupProbe(t *testing.T) {
	require.Equal(t, int32(core.OpsPort), openBrokerRefusal.port, "the pod refuses on the port the ServiceMonitor scrapes")
	require.Equal(t, openBrokerRefusalHold, openBrokerRefusal.hold)
	require.Nil(t, openBrokerRefusal.serving)
	require.Greater(t, openBrokerRefusalHold, time.Minute)

	raw, err := os.ReadFile("../../../deploy/helm/devicechain/values.yaml")
	require.NoError(t, err)
	m := regexp.MustCompile(`(?m)^startupProbe:\r?\n  periodSeconds: (\d+)\r?\n  failureThreshold: (\d+)`).FindSubmatch(raw)
	require.NotNil(t, m, "values.yaml no longer has the startupProbe block this reads")
	period, err := strconv.Atoi(string(m[1]))
	require.NoError(t, err)
	threshold, err := strconv.Atoi(string(m[2]))
	require.NoError(t, err)
	budget := time.Duration(period*threshold) * time.Second
	require.Less(t, openBrokerRefusalHold, budget, "the kubelet would end the refusal before its hold")
}

// startOpenRealBroker is an embedded nats-server with no authentication: it admits a client that
// presents nothing.
func startOpenRealBroker(t *testing.T) *net.TCPAddr {
	t.Helper()
	srv, err := natsserver.NewServer(&natsserver.Options{Host: "127.0.0.1", Port: -1, NoLog: true, NoSigs: true})
	require.NoError(t, err)
	go srv.Start()
	require.True(t, srv.ReadyForConnections(5*time.Second), "embedded nats server not ready")
	t.Cleanup(func() {
		srv.Shutdown()
		srv.WaitForShutdown()
	})
	return srv.Addr().(*net.TCPAddr)
}
