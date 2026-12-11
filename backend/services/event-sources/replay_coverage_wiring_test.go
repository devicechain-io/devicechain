// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-sources/config"
	"github.com/devicechain-io/dc-event-sources/coverage"
	"github.com/devicechain-io/dc-event-sources/model"
	"github.com/devicechain-io/dc-event-sources/processor"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/readingquota"
	rc "github.com/devicechain-io/dc-microservice/replaycoverage"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
)

type orderLedger struct {
	mu       sync.Mutex
	log      *[]string
	censused []string
	err      error
	onDepart func()
}

func (l *orderLedger) Depart(_ context.Context, tenant string) (int64, error) {
	if l.onDepart != nil {
		l.onDepart()
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	*l.log = append(*l.log, "depart:"+tenant)
	return 1, nil
}

func (l *orderLedger) Census(_ context.Context, tenant string, routes []rc.Route) (int64, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	*l.log = append(*l.log, "census:"+tenant)
	if l.err != nil {
		return 0, l.err
	}
	l.censused = append(l.censused, tenant)
	return 1, nil
}

func (l *orderLedger) InvalidateStream(_ context.Context, tenant, stream string) (int64, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	*l.log = append(*l.log, "stream:"+tenant+":"+stream)
	return 1, nil
}

type listTenants []string

func (l listTenants) TenantTokens(context.Context) ([]string, error) { return l, nil }

type startRecorder struct {
	core.LifecycleComponent
	id  string
	log *[]string
}

func (s startRecorder) Start(context.Context) error {
	*s.log = append(*s.log, "start:"+s.id)
	return nil
}

func swapStartState(t *testing.T) {
	t.Helper()
	savedSources, savedHooks, savedNew, savedUse := EventSources, CoverageHooks, newCoverageHooks, useRecreateHook
	savedMS := Microservice
	Microservice = &core.Microservice{InstanceId: "inst-1", FunctionalArea: "event-sources"}
	Microservice.UseMetricsRegistry(prometheus.NewRegistry())
	t.Cleanup(func() {
		stopReplayCoverage()
		EventSources, CoverageHooks, newCoverageHooks, useRecreateHook = savedSources, savedHooks, savedNew, savedUse
		Microservice = savedMS
	})
	installed = nil
	useRecreateHook = func(hook messaging.RecreateHook) { installed = hook }
}

// installed is the recreate hook startEventSources handed the broker manager.
var installed messaging.RecreateHook

// THE CENSUS GATES THE START. With replay active the ledger hears this process's route set for
// every tenant before any source serves a byte; otherwise a proof made against the configuration
// this rollout replaced would go on counting while the new one is served.
func TestEventSourcesStartOnlyAfterTheCensus(t *testing.T) {
	swapStartState(t)
	var log []string
	ledger := &orderLedger{log: &log}
	newCoverageHooks = func() *coverage.Hooks {
		return coverage.NewWithLedger(ledger, listTenants{"acme", "globex"}, CoverageRoutes)
	}
	EventSources = []core.LifecycleComponent{startRecorder{id: "http1", log: &log}, startRecorder{id: "mqtt1", log: &log}}

	require.NoError(t, startEventSources(context.Background()))
	// The tenants are censused concurrently; every census comes before any start.
	require.ElementsMatch(t, []string{"census:acme", "census:globex"}, log[:2])
	require.Equal(t, []string{"start:http1", "start:mqtt1"}, log[2:])

	// The capture stream's migration invalidates the stream for every tenant before it recreates it.
	require.NotNil(t, installed, "no recreate hook was installed")
	log = nil
	require.NoError(t, installed(context.Background(), "inst-1-device-events-capture"))
	require.Equal(t, []string{"stream:acme:inst-1-device-events-capture", "stream:globex:inst-1-device-events-capture"}, log)
}

// A LEDGER THAT CANNOT BE REACHED NEVER TAKES INGEST DOWN. A census the ledger does not confirm
// leaves the sources to start and the service to run; the tenant is blocked for replay on this
// replica until the renewal pass confirms a census.
func TestAFailedCensusStillStartsTheSources(t *testing.T) {
	swapStartState(t)
	var log []string
	ledger := &orderLedger{log: &log, err: errors.New("ledger unavailable")}
	newCoverageHooks = func() *coverage.Hooks {
		return coverage.NewWithLedger(ledger, listTenants{"acme"}, CoverageRoutes)
	}
	EventSources = []core.LifecycleComponent{startRecorder{id: "http1", log: &log}}

	require.NoError(t, startEventSources(context.Background()), "a ledger failure stopped the service")
	require.Equal(t, []string{"census:acme", "start:http1"}, log)
	require.True(t, CoverageHooks.Blocked("acme"), "a tenant with no confirmed census was reported covered")
}

func TestLapsedReplayCoverageDoesNotInterruptIngest(t *testing.T) {
	swapStartState(t)
	gate := core.NewReadinessGate()
	gate.MarkReadyWithoutAuthSurface()
	Microservice.RegisterProbes(gate)
	start := time.Now().UTC()
	var age atomic.Int64
	var log []string
	ledger := &orderLedger{log: &log}
	newCoverageHooks = func() *coverage.Hooks {
		return coverage.NewWithLedger(ledger, listTenants{"acme"}, nil,
			coverage.WithClock(func() time.Time { return start.Add(time.Duration(age.Load())) }))
	}
	decoded := make(chan string, 2)
	source, err := processor.NewHttpEventSource("coverage-test", nil, Microservice.InstanceId, config.HttpIngest{},
		processor.NewJsonDecoder(nil), func(string, []byte) {},
		func(_ string, tenant string, _ *model.UnresolvedEvent, _ interface{}, _ string) error {
			decoded <- tenant
			return nil
		},
		func(string, string, []byte, error) error { return nil }, nil,
		func(string, string, time.Time, bool, processor.Origin, int) bool { return true },
		func(string, string) error { return nil }, nil)
	require.NoError(t, err)
	source.Port = 0
	require.NoError(t, source.Initialize(t.Context()))
	EventSources = []core.LifecycleComponent{source}
	require.NoError(t, startEventSources(t.Context()))
	t.Cleanup(func() {
		stopReplayCoverage()
		require.NoError(t, source.Stop(context.Background()))
	})
	ledger.mu.Lock()
	ledger.err = errors.New("ledger unavailable")
	ledger.mu.Unlock()

	probe := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		Microservice.OpsMux().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec
	}
	client := &http.Client{Timeout: 5 * time.Second}
	ingest := func() {
		resp, err := client.Post("http://"+source.Addr()+"/inst-1/acme/events", "application/json",
			strings.NewReader(`{"device":"sensor-001","eventType":"Measurement","payload":{"entries":[{"measurements":{"t":"1"}}]}}`))
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, http.StatusAccepted, resp.StatusCode)
		select {
		case tenant := <-decoded:
			require.Equal(t, "acme", tenant)
		case <-time.After(5 * time.Second):
			t.Fatal("accepted event never reached the decoded-event publisher")
		}
	}

	age.Store(int64(rc.ReplicaLease - time.Nanosecond))
	require.False(t, CoverageHooks.Blocked("acme"), "coverage lapsed before its lease")
	ingest()

	// Coverage lapses at the lease, and only replay may notice: liveness, readiness and ingest hold.
	age.Store(int64(rc.ReplicaLease))
	require.True(t, CoverageHooks.Blocked("acme"), "coverage outlived its lease")
	require.Equal(t, http.StatusOK, probe("/healthz").Code)
	require.Equal(t, http.StatusOK, probe("/readyz").Code)
	ingest()
}

// WHILE REPLAY IS LOCKED nothing changes: the coverage settings are ignored, there are no hooks,
// no tenant is listed, and the sources start exactly as they did before the hooks existed.
func TestReplayLockedMeansNoCoverageHooks(t *testing.T) {
	swapStartState(t)
	savedMs, savedClient := Microservice, coverageClient
	t.Cleanup(func() { Microservice, coverageClient = savedMs, savedClient })
	Microservice = &core.Microservice{InstanceId: "inst-1"}
	Microservice.InstanceConfiguration.Infrastructure.Messaging.FailedEventReplay = true
	t.Setenv(rc.EnvEndpoint, "https://ledger:8443")
	t.Setenv(rc.EnvIdentityDir, t.TempDir())

	require.NoError(t, loadReplayCoverage())
	require.Nil(t, coverageClient)
	require.Nil(t, newCoverageHooks())

	var log []string
	EventSources = []core.LifecycleComponent{startRecorder{id: "http1", log: &log}}
	require.NoError(t, startEventSources(context.Background()))
	require.Nil(t, CoverageHooks)
	require.Nil(t, coverageCancel, "a locked instance ran the census pass")
	require.Nil(t, installed, "a locked instance installed a recreate hook")
	require.Equal(t, []string{"start:http1"}, log)
	stopReplayCoverage()
	departReplayCoverage(context.Background())
}

func coverageClassesOf(routes []rc.Route) map[string]rc.Class {
	out := map[string]rc.Class{}
	for _, r := range routes {
		out[r.Key] = r.Class
	}
	return out
}

// CLASSIFICATION, through the wiring that builds the routes: each route is declared with the
// class of what was actually wired, every one bypassable.
func TestBuildEventSourcesDeclaresEveryRouteWithItsClass(t *testing.T) {
	sealingFixture(t)
	savedConfig, savedSources, savedMs := Configuration, EventSources, Microservice
	savedUndecoded, savedPublisher, savedRoutes := integrationUndecoded, readingPublisher, CoverageRoutes
	savedExternal, savedGateway, savedStore := ExternalPublishers, GatewaySource, StoreSource
	t.Cleanup(func() {
		Configuration, EventSources, Microservice = savedConfig, savedSources, savedMs
		integrationUndecoded, readingPublisher, CoverageRoutes = savedUndecoded, savedPublisher, savedRoutes
		ExternalPublishers, GatewaySource, StoreSource = savedExternal, savedGateway, savedStore
	})
	Microservice = &core.Microservice{InstanceId: "inst-1", FunctionalArea: "event-sources"}
	Microservice.InstanceConfiguration.Infrastructure = integrationInfra()
	Microservice.InstanceConfiguration.Infrastructure.Nats.Hostname = "nats"
	Microservice.InstanceConfiguration.Infrastructure.Nats.Auth.CalloutIssuerPublic = "AcalloutissuerpublicPlaceholder"
	Microservice.UseMetricsRegistry(prometheus.NewRegistry())
	initializeMetrics()
	Configuration = &config.EventSourcesConfiguration{
		HttpIngest: config.HttpIngest{DeviceUplinks: true},
		EventSources: []config.EventSource{
			{Id: "gw", Type: processor.TYPE_MQTT, Configuration: map[string]string{"host": "nats", "port": "1883"},
				Decoder: config.EventDecoder{Type: processor.DECODER_TYPE_JSON}},
			{Id: "ext", Type: processor.TYPE_MQTT, Configuration: map[string]string{"host": "customer-broker", "port": "1883"},
				Decoder: config.EventDecoder{Type: processor.DECODER_TYPE_JSON}},
			{Id: "web", Type: config.SourceTypeHttp, Configuration: map[string]string{"port": "8081"},
				Decoder: config.EventDecoder{Type: processor.DECODER_TYPE_JSON}},
			// An operator's id is free text; its keys must still be valid ledger keys.
			{Id: "plant west", Type: config.SourceTypeHttp, Configuration: map[string]string{"port": "8082"},
				Decoder: config.EventDecoder{Type: processor.DECODER_TYPE_JSON}},
		},
	}
	Configuration.ApplyDefaults()
	buildTestRateLimiters(t)
	build := func() map[string]rc.Class {
		require.NoError(t, buildEventSources(svcclient.NewPeers(Microservice.InstanceConfiguration.Infrastructure, "event-sources")))
		for _, r := range CoverageRoutes {
			require.True(t, r.Bypassable, "%s: every event-sources route comes from mounted configuration", r.Key)
			require.Equal(t, rc.OwnerEventSources, r.Owner)
			require.NoError(t, r.Validate())
		}
		return coverageClassesOf(CoverageRoutes)
	}

	readingPublisher = &readingquota.Publisher{}
	require.Equal(t, map[string]rc.Class{
		"capture/gw":                    rc.ClassAssertedCapture,
		"mqtt-store/gw":                 rc.ClassDeviceMQTT,
		"capture-uplink/gw":             rc.ClassRawUplink,
		"external-mqtt/ext":             rc.ClassExternalMQTT,
		"http/web":                      rc.ClassBoundHTTP,
		"http-integration/web":          rc.ClassIntegration,
		"http-uplink/web":               rc.ClassRawUplink,
		"http/plant:20west":             rc.ClassBoundHTTP,
		"http-integration/plant:20west": rc.ClassIntegration,
		"http-uplink/plant:20west":      rc.ClassRawUplink,
	}, build())

	// A broker that asserts no publisher (no device auth callout) confines nobody: the capture
	// and the message store are unasserted.
	Microservice.InstanceConfiguration.Infrastructure.Nats.Auth.CalloutIssuerPublic = ""
	classes := build()
	require.Equal(t, rc.ClassUnassertedCapture, classes["capture/gw"])
	require.Equal(t, rc.ClassUnassertedCapture, classes["mqtt-store/gw"])
	require.Equal(t, rc.ClassBoundHTTP, classes["http/web"])
	Microservice.InstanceConfiguration.Infrastructure.Nats.Auth.CalloutIssuerPublic = "AcalloutissuerpublicPlaceholder"

	// Without a reading-quota capability no route charges the budget, whatever its shape.
	readingPublisher = nil
	require.Equal(t, map[string]rc.Class{
		"capture/gw":                    rc.ClassNoSourceCapability,
		"mqtt-store/gw":                 rc.ClassNoSourceCapability,
		"capture-uplink/gw":             rc.ClassRawUplink,
		"external-mqtt/ext":             rc.ClassExternalMQTT,
		"http/web":                      rc.ClassNoSourceCapability,
		"http-integration/web":          rc.ClassIntegration,
		"http-uplink/web":               rc.ClassRawUplink,
		"http/plant:20west":             rc.ClassNoSourceCapability,
		"http-integration/plant:20west": rc.ClassIntegration,
		"http-uplink/plant:20west":      rc.ClassRawUplink,
	}, build())

	// A route that is not wired is not declared.
	Configuration.HttpIngest.DeviceUplinks = false
	Microservice.InstanceConfiguration.Infrastructure.DeviceManagement.Hostname = ""
	classes = build()
	for _, key := range []string{"capture-uplink/gw", "http-uplink/web", "http-integration/web"} {
		require.NotContains(t, classes, key)
	}
}

// NO LEDGER CALL ON THE INGEST PATH. The hooks run on route changes only (startup, a new tenant,
// a stream recreate); nothing a message passes through may reach the coverage client.
func TestTheIngestPathNeverReachesTheCoverageLedger(t *testing.T) {
	for _, dir := range []string{"processor", "adapter", "integration", "credcheck", "model", "presence", "proto"} {
		entries, err := os.ReadDir(dir)
		require.NoError(t, err)
		for _, e := range entries {
			if !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
				continue
			}
			f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, e.Name()), nil, parser.ImportsOnly)
			require.NoError(t, err)
			for _, imp := range f.Imports {
				path, _ := strconv.Unquote(imp.Path.Value)
				require.False(t, slices.Contains([]string{
					"github.com/devicechain-io/dc-microservice/replaycoverage",
					"github.com/devicechain-io/dc-event-sources/coverage",
				}, path), "%s/%s imports %s: the ingest path must not call the coverage ledger", dir, e.Name(), path)
			}
		}
	}
	// In main, only the wiring file and buildEventSources' declarations name the package.
	for _, name := range []string{"onEventDecoded", "inboundEventMessage", "admitInbound", "publishInbound", "writeInbound"} {
		require.NotContains(t, functionSource(t, "main.go", name), "Coverage", "%s touches coverage", name)
	}
}

func functionSource(t *testing.T, file, name string) string {
	t.Helper()
	src, err := os.ReadFile(file)
	require.NoError(t, err)
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, file, src, 0)
	require.NoError(t, err)
	for _, d := range f.Decls {
		if fd, ok := d.(*ast.FuncDecl); ok && fd.Name.Name == name {
			return string(src[fset.Position(fd.Pos()).Offset:fset.Position(fd.End()).Offset])
		}
	}
	t.Fatalf("function %s not found in %s", name, file)
	return ""
}

type stalledDeparture struct{ orderLedger }

func (l *stalledDeparture) Depart(ctx context.Context, _ string) (int64, error) {
	<-ctx.Done()
	return 0, ctx.Err()
}

// THE DEPARTURE LEAVES THE BROKER TEARDOWN ITS SHARE. A ledger that does not answer holds the
// departure for at most half of what the shutdown has left, so the broker manager still stops
// before the teardown's deadline; a replica that could not depart is only held until its lease
// runs out. The answering ledger above (TestServiceStopClosesTheExternalWritersBeforeTheBrokerStops)
// is the control.
func TestAStalledDepartureLeavesTheShutdownItsBudget(t *testing.T) {
	saved := CoverageHooks
	t.Cleanup(func() { CoverageHooks = saved })
	var log []string
	ledger := &stalledDeparture{orderLedger{log: &log}}
	CoverageHooks = coverage.NewWithLedger(ledger, listTenants{"acme", "globex"}, nil)
	require.NoError(t, CoverageHooks.Census(context.Background(), 0))

	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	start := time.Now()
	departReplayCoverage(ctx)
	took := time.Since(start)
	require.Less(t, took, 300*time.Millisecond, "the departure took %s of a 400ms shutdown", took)
	require.NoError(t, ctx.Err(), "the departure spent the whole shutdown budget")

	// Without a deadline it is bounded by coverageDepartBound; an already-ended shutdown skips it.
	done, stop := context.WithCancel(context.Background())
	stop()
	start = time.Now()
	departReplayCoverage(done)
	require.Less(t, time.Since(start), 50*time.Millisecond)
}

// An instance with failed-event replay turned off loads no coverage client, even once replay
// can be activated and whatever is mounted: event-management serves no coverage listener there,
// and the sources must not wait on a census nothing answers.
func TestReplayTurnedOffLoadsNoCoverageClient(t *testing.T) {
	swapStartState(t)
	savedMs, savedClient, savedLoad := Microservice, coverageClient, loadActivatedCoverageClient
	t.Cleanup(func() { Microservice, coverageClient, loadActivatedCoverageClient = savedMs, savedClient, savedLoad })
	Microservice = &core.Microservice{InstanceId: "inst-1"}
	t.Setenv(rc.EnvEndpoint, "https://ledger:8443")
	t.Setenv(rc.EnvIdentityDir, t.TempDir())
	loads := 0
	loadActivatedCoverageClient = func(string) (*rc.Client, error) {
		loads++
		return &rc.Client{}, nil
	}

	require.NoError(t, loadReplayCoverage())
	require.Zero(t, loads, "an instance with replay turned off reached the client loader")
	require.Nil(t, coverageClient)

	var log []string
	EventSources = []core.LifecycleComponent{startRecorder{id: "http1", log: &log}}
	require.NoError(t, startEventSources(context.Background()))
	require.Nil(t, CoverageHooks)
	require.Equal(t, []string{"start:http1"}, log)

	// Control: with replay turned on, the loader is reached and its client kept.
	Microservice.InstanceConfiguration.Infrastructure.Messaging.FailedEventReplay = true
	require.NoError(t, loadReplayCoverage())
	require.Equal(t, 1, loads)
	require.NotNil(t, coverageClient)
	coverageClient = nil
}
