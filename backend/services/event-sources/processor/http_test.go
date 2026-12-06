// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-sources/config"
	"github.com/devicechain-io/dc-event-sources/credcheck"
	"github.com/devicechain-io/dc-event-sources/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newTestHttpSource builds an HTTP event source over a real JSON decoder with
// capturing callbacks, returning the source plus pointers to what the callbacks
// observed. allow is the rate-limit gate; a nil allow leaves ingest unmetered.
func newTestHttpSource(t *testing.T, allow RateGate) (*HttpEventSource, *capturedDecode, *capturedFailure) {
	t.Helper()
	return newTestHttpSourceWithIngest(t, allow, config.HttpIngest{}, nil)
}

// newTestHttpSourceWithIngest is newTestHttpSource with the device-facing listener
// bounds and the early-close accounting spelled out, for the tests that drive them.
func newTestHttpSourceWithIngest(t *testing.T, allow RateGate, ingest config.HttpIngest,
	earlyClose func(string)) (*HttpEventSource, *capturedDecode, *capturedFailure) {
	t.Helper()
	return newTestHttpSourceAdmitting(t, allow, admitAll, ingest, earlyClose)
}

// admitAll is an ingest pipeline that is always accepting.
func admitAll(string, string) error { return nil }

// newTestHttpSourceAdmitting is newTestHttpSourceWithIngest with the backpressure question
// spelled out, for the tests that drive a refusal.
func newTestHttpSourceAdmitting(t *testing.T, allow RateGate, admit func(string, string) error, ingest config.HttpIngest,
	earlyClose func(string)) (*HttpEventSource, *capturedDecode, *capturedFailure) {
	t.Helper()
	return newTestHttpSourceGated(t, allow, admitAllReadings, admit, ingest, earlyClose)
}

// newTestHttpSourceGated is newTestHttpSourceAdmitting with the reading stage spelled out,
// for the tests that drive it.
func newTestHttpSourceGated(t *testing.T, allow RateGate, readings ReadingGate, admit func(string, string) error,
	ingest config.HttpIngest, earlyClose func(string)) (*HttpEventSource, *capturedDecode, *capturedFailure) {
	t.Helper()
	dec := &capturedDecode{}
	fail := &capturedFailure{}
	es, err := NewHttpEventSource("http-test", map[string]string{}, "inst-1", ingest,
		NewJsonDecoder(map[string]string{}),
		func(string, []byte) {},
		func(source string, tenant string, event *model.UnresolvedEvent, payload interface{}, dedupID string) error {
			dec.called = true
			dec.tenant = tenant
			dec.event = event
			dec.dedupID = dedupID
			return dec.publishErr
		},
		func(source string, tenant string, raw []byte, err error) error {
			fail.called = true
			fail.tenant = tenant
			fail.err = err
			return nil
		},
		allow, readings, admit, earlyClose)
	assert.NoError(t, err)
	return es, dec, fail
}

type capturedDecode struct {
	called  bool
	tenant  string
	event   *model.UnresolvedEvent
	dedupID string
	// publishErr is returned to the source as the publish outcome, so a test can
	// exercise what the handler tells the CLIENT when the event never reached the
	// stream.
	publishErr error
}

type capturedFailure struct {
	called bool
	tenant string
	err    error
}

// canonicalMeasurementBody is the wire shape the published contract specifies:
// entries under "payload", values as strings.
//
// Every body in this file was FLAT until the decoder was made to fail closed —
// measurements directly under "payload" with no entries wrapper — which decoded to
// zero entries and persisted nothing. That made the test named DecodeSuccess assert
// 202 for a body that stored none of its data, the exact silent success this
// transport's other tests exist to prevent. Hoisting it to one constant is
// deliberate: three copies is how the wrong shape survived three chances to be
// noticed.
const canonicalMeasurementBody = `{"device":"sensor-001","eventType":"Measurement",` +
	`"payload":{"entries":[{"measurements":{"temp":"21.5"}}]}}`

// A well-formed measurement event posted to /{instanceId}/{tenant}/events is
// decoded, the tenant is taken from the path, and the response is 202 Accepted.
func TestHttpEventSource_DecodeSuccess(t *testing.T) {
	es, dec, fail := newTestHttpSource(t, nil)

	body := canonicalMeasurementBody
	req := httptest.NewRequest(http.MethodPost, "/inst-1/acme/events", strings.NewReader(body))
	rec := httptest.NewRecorder()
	es.handler().ServeHTTP(rec, req)

	assert.Equal(t, http.StatusAccepted, rec.Code)
	assert.True(t, dec.called, "decoded callback should fire")
	assert.False(t, fail.called, "failed callback should not fire")
	assert.Equal(t, "acme", dec.tenant)
	assert.Equal(t, "sensor-001", dec.event.Device)
	assert.Equal(t, eventtype.Measurement, dec.event.EventType)
}

type httpQuotaTestVerifier func(context.Context, string, credcheck.Presented) credcheck.Verdict

func (v httpQuotaTestVerifier) Verify(ctx context.Context, tenant string, p credcheck.Presented) credcheck.Verdict {
	return v(ctx, tenant, p)
}

func TestHttpEventSource_QuotaRequiresAnAuthoritativeBinding(t *testing.T) {
	asserted := `{"credentialType":"token","credentialId":"sensor-credential",` + canonicalMeasurementBody[1:]
	verifier := func(verdict credcheck.Verdict) CredentialVerifier {
		return httpQuotaTestVerifier(func(_ context.Context, _ string, _ credcheck.Presented) credcheck.Verdict {
			return verdict
		})
	}
	for _, tc := range []struct {
		name    string
		body    string
		binding CredentialVerifier
		status  int
	}{
		{"device-management unavailable or stale", asserted, verifier(credcheck.Unknown), http.StatusServiceUnavailable},
		{"service auth unconfigured", asserted, nil, http.StatusServiceUnavailable},
		{"no credential assertion", canonicalMeasurementBody, verifier(credcheck.Accepted), http.StatusUnauthorized},
		{"credential rejected", asserted, verifier(credcheck.Rejected), http.StatusUnauthorized},
		{"verified live reading", asserted, verifier(credcheck.Accepted), http.StatusAccepted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			es, dec, _ := newTestHttpSource(t, nil)
			spent := 0
			es.UseLiveReadingCredits(func(tenant, scope string, n int) error {
				require.Equal(t, "acme", tenant)
				require.Equal(t, "http-test", scope)
				spent += n
				return nil
			}, tc.binding)
			rec := httptest.NewRecorder()
			es.handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/inst-1/acme/events", strings.NewReader(tc.body)))
			require.Equal(t, tc.status, rec.Code, rec.Body.String())
			if tc.status == http.StatusAccepted {
				require.True(t, dec.called)
				require.NotNil(t, dec.event.LiveReadingCredit)
				require.NoError(t, dec.event.LiveReadingCredit())
				require.Equal(t, 1, spent)
			} else {
				require.False(t, dec.called, "the live reading must not publish without a verified binding")
				require.Zero(t, spent)
			}
		})
	}
}

// A well-formed event whose PUBLISH fails must not be answered 202.
//
// 202 means accepted, and returning it for an event that never reached the
// stream told the caller its data was safe when it had been dropped — the same
// silent loss ADR-030 removes from the MQTT path, on the one transport that can
// actually say otherwise. A client that retries on 5xx now loses nothing.
//
// HTTP carries no capture sequence, so it also publishes no dedup id: there is no
// broker redelivery on this path to deduplicate.
func TestHttpEventSource_PublishFailureIsNotReportedAsAccepted(t *testing.T) {
	es, dec, fail := newTestHttpSource(t, nil)
	dec.publishErr = errors.New("jetstream unavailable")

	body := canonicalMeasurementBody
	req := httptest.NewRequest(http.MethodPost, "/inst-1/acme/events", strings.NewReader(body))
	rec := httptest.NewRecorder()
	es.handler().ServeHTTP(rec, req)

	assert.Equal(t, http.StatusServiceUnavailable, rec.Code,
		"an event that never reached the stream must not be reported as accepted")
	assert.True(t, dec.called, "the publish should have been attempted")
	assert.False(t, fail.called, "a publish failure is not a decode failure")
	assert.Empty(t, dec.dedupID, "HTTP has no capture sequence, so it must publish no dedup id")
}

// A body that cannot be decoded routes to the failed callback (with the path
// tenant) and returns 400.
func TestHttpEventSource_DecodeFailure(t *testing.T) {
	es, dec, fail := newTestHttpSource(t, nil)

	req := httptest.NewRequest(http.MethodPost, "/inst-1/acme/events", strings.NewReader("not json"))
	rec := httptest.NewRecorder()
	es.handler().ServeHTTP(rec, req)

	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.True(t, fail.called, "failed callback should fire")
	assert.False(t, dec.called, "decoded callback should not fire")
	assert.Equal(t, "acme", fail.tenant)
}

// A request with no tenant segment does not match the route (405/404), and
// neither callback fires.
func TestHttpEventSource_MissingTenant(t *testing.T) {
	es, dec, fail := newTestHttpSource(t, nil)

	req := httptest.NewRequest(http.MethodPost, "/inst-1//events", strings.NewReader(`{}`))
	rec := httptest.NewRecorder()
	es.handler().ServeHTTP(rec, req)

	assert.NotEqual(t, http.StatusAccepted, rec.Code)
	assert.False(t, dec.called)
	assert.False(t, fail.called)
}

// A request whose tenant is over its ingest rate limit is shed with 429 before
// the body is decoded — neither callback fires.
func TestHttpEventSource_RateLimited(t *testing.T) {
	es, dec, fail := newTestHttpSource(t, func(string, string, time.Time, bool, Origin) bool { return false })

	body := canonicalMeasurementBody
	req := httptest.NewRequest(http.MethodPost, "/inst-1/acme/events", strings.NewReader(body))
	rec := httptest.NewRecorder()
	es.handler().ServeHTTP(rec, req)

	assert.Equal(t, http.StatusTooManyRequests, rec.Code)
	assert.False(t, dec.called, "decoded callback should not fire when shed")
	assert.False(t, fail.called, "failed callback should not fire when shed")
}

// A wrong method on the route is rejected (the route is POST-only).
func TestHttpEventSource_WrongMethod(t *testing.T) {
	es, _, _ := newTestHttpSource(t, nil)

	req := httptest.NewRequest(http.MethodGet, "/inst-1/acme/events", nil)
	rec := httptest.NewRecorder()
	es.handler().ServeHTTP(rec, req)

	assert.Equal(t, http.StatusMethodNotAllowed, rec.Code)
}

// The configured port is parsed; an invalid port fails construction.
func TestNewHttpEventSource_Port(t *testing.T) {
	newSource := func(cfg map[string]string) (*HttpEventSource, error) {
		return NewHttpEventSource("http-test", cfg, "inst-1", config.HttpIngest{},
			NewJsonDecoder(map[string]string{}),
			func(string, []byte) {}, nil, nil, nil, admitAllReadings, admitAll, nil)
	}

	es, err := newSource(map[string]string{"port": "9000"})
	assert.NoError(t, err)
	assert.Equal(t, 9000, es.Port)

	_, err = newSource(map[string]string{"port": "abc"})
	assert.Error(t, err)

	// A number outside the TCP port range is a configuration error, refused at
	// construction rather than carried as far as the bind.
	_, err = newSource(map[string]string{"port": "70000"})
	assert.Error(t, err)

	// 0 is IN range and is refused anyway: net.Listen reads it as "any free port", so
	// the source would bind an ephemeral port, start successfully, log a healthy
	// address and ingest nothing a device could be told to reach.
	_, err = newSource(map[string]string{"port": "0"})
	if assert.Error(t, err, "a device-facing listener must never be configured on port 0") {
		assert.Contains(t, err.Error(), "any free port")
	}

	// Absent port falls back to the default — NOT to 0, which is the value the
	// refusal above exists for.
	es, err = newSource(map[string]string{})
	assert.NoError(t, err)
	assert.Equal(t, DEFAULT_HTTP_PORT, es.Port)

	// An empty value is the same case as an absent key, and neither is 0.
	es, err = newSource(map[string]string{"port": ""})
	assert.NoError(t, err)
	assert.Equal(t, DEFAULT_HTTP_PORT, es.Port)
}

// postCanonicalEvent posts the canonical measurement body to a listening source over a
// REAL TCP connection, which is what lets a test tell "serving" from "reported that it
// is serving". It returns the status code, or the transport error when nothing answered.
//
// The address comes from the bound listener rather than from the configured port,
// because the tests that use it bind port 0 and let the operating system choose.
//
// Its client keeps the connection alive, so a test that stops a source and posts to the
// same address again wants postCanonicalEventWithoutKeepAlive instead.
func postCanonicalEvent(addr string) (int, error) {
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return 0, fmt.Errorf("splitting listener address %q: %w", addr, err)
	}
	url := fmt.Sprintf("http://127.0.0.1:%s/inst-1/acme/events", port)
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Post(url, "application/json", strings.NewReader(canonicalMeasurementBody))
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode, nil
}

// A port that cannot be bound FAILS THE START, and the failure names the address.
//
// The bind used to happen inside the serve goroutine, where its error could only be
// logged: the start returned nil regardless, the lifecycle recorded a started source,
// and HTTP ingest was simply absent with nothing in the component's state to say so.
//
// 🔴 Every assertion below runs on the test goroutine. An assertion made inside the
// serve goroutine would be a silent pass, because FailNow's runtime.Goexit unwinds only
// the goroutine it runs on — which is the same property that made the original defect
// invisible.
func TestHttpEventSource_StartFailsWhenPortIsAlreadyBound(t *testing.T) {
	es, _, _ := newTestHttpSource(t, nil)

	// Hold the port the source is about to ask for. Both listeners bind the wildcard
	// address, so this is the same addr:port pair and the second bind is refused.
	blocker, err := net.Listen("tcp", ":0")
	require.NoError(t, err)
	defer blocker.Close()
	es.Port = blocker.Addr().(*net.TCPAddr).Port

	ctx := context.Background()
	require.NoError(t, es.Initialize(ctx))

	err = es.Start(ctx)
	if assert.Error(t, err, "a start whose port cannot be bound must fail, not report success") {
		assert.Contains(t, err.Error(), fmt.Sprintf(":%d", es.Port),
			"the failure must name the address that could not be bound")
	}
	assert.Nil(t, es.server, "a failed start must retain no server")
	assert.Equal(t, core.Initialized, es.lifecycle.State,
		"a failed start must not leave the source reading as Started")
}

// A second entry into the start phase ends with a source that actually serves.
//
// The server used to be built once, in ExecuteInitialize, and net/http latches its
// shutting-down flag permanently — so the second Serve returned ErrServerClosed
// immediately, inside a goroutine that filtered that error out as a clean stop. The
// source reported a successful start and served nothing, which is why this test posts a
// real event rather than inspecting state.
//
// 🔴 IT DRIVES ExecuteStart/ExecuteStop, NOT Start/Stop, AND THAT IS THE POINT RATHER
// THAN A CONVENIENCE. It used to go through the manager, on the premise that a start
// after a stop was a permitted sequence. It is not one any more — the lifecycle refuses
// a start from Stopped — but the property this pins did not go with it: ExecuteStart is
// still entered a second time by a start RETRIED after a failed one, with the previous
// attempt's latched server still in the field, and that is exactly the condition the
// silent failure needs. Driving the Execute methods is what that retry looks like from
// the component's side; its sibling in core/graphql (TestRestartDoesNotPanic) is written
// the same way for the same reason.
//
// 🔴 THE REBUILD IS NAMED BY IDENTITY AND PROVED BY AN ACCEPTED EVENT, NEVER BY ADDRESS.
// An earlier version required the rebuilt source to report a different address from the
// first. Two correct ephemeral binds may land on the same port once the first listener
// is closed, and a production restart always does, because it binds its configured port
// again — so that check failed correct rebuilds and forbade the only restart a pod
// performs. The same-port row is that production shape, and the only row a stop that
// leaves its listener open cannot pass: its rebind fails with "address already in use",
// where an ephemeral restart simply lands elsewhere. (The freed port is inside the
// kernel's ephemeral range, so a concurrently running test can also take it in the
// moment between stop and rebind; that fails loudly, and no retry is added because a
// retry would hide the leak.)
//
// 🔴 BOTH POSTS GO WITHOUT KEEP-ALIVE. A pooled connection to 127.0.0.1:P from the first
// POST is keyed by the same host:port the same-port row posts to again, and a POST
// written onto that connection before the client has seen the stop's close is not
// retried — it fails as EOF against a source that is serving correctly.
func TestHttpEventSource_SecondStartRebuildsTheServerAndServes(t *testing.T) {
	for _, tc := range []struct {
		name     string
		samePort bool
	}{
		{"on a fresh ephemeral port", false},
		{"on the port the first start bound, as a production restart does", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			es, dec, _ := newTestHttpSource(t, nil)
			es.Port = 0 // let the OS choose, so the test needs no fixed port

			ctx := context.Background()
			require.NoError(t, es.Initialize(ctx))
			// Stops whichever server is current when the subtest ends, so a require that
			// fails between a start and its stop does not leave a bound listener open for
			// the rest of the package run. ExecuteStop on a stopped source is a no-op.
			t.Cleanup(func() { _ = es.ExecuteStop(ctx) })

			require.NoError(t, es.ExecuteStart(ctx))
			require.NotNil(t, es.server)
			code, err := postCanonicalEventWithoutKeepAlive(es.server.Addr())
			require.NoError(t, err)
			require.Equal(t, http.StatusAccepted, code)
			require.True(t, dec.called)

			// Captured before the stop, which drops the reference.
			firstServer := es.server
			first := es.server.Addr()
			require.NoError(t, es.ExecuteStop(ctx))
			dec.called = false

			if tc.samePort {
				_, p, err := net.SplitHostPort(first)
				require.NoError(t, err)
				es.Port, err = strconv.Atoi(p)
				require.NoError(t, err)
				require.Positive(t, es.Port, "the first start must have bound a real port")
			}
			require.NoError(t, es.ExecuteStart(ctx), "a second entry into the start phase must succeed")
			require.NotNil(t, es.server, "the second entry must build a server")
			addr := es.server.Addr()
			assert.NotEmpty(t, addr, "the rebuilt source must be bound to something")
			assert.NotSame(t, firstServer, es.server,
				"ExecuteStart kept the stopped server instead of building a new one")
			if tc.samePort {
				assert.Equal(t, first, addr, "the rebuilt source must bind the port it was given")
			}

			code, err = postCanonicalEventWithoutKeepAlive(addr)
			assert.NoError(t, err, "the rebuilt source must answer on the address it reports")
			assert.Equal(t, http.StatusAccepted, code, "the rebuilt source must still accept events")
			assert.True(t, dec.called, "the rebuilt source must hand the event to the pipeline")

			require.NoError(t, es.ExecuteStop(ctx))
		})
	}
}

// A stop that arrives on a source which was initialized but never started is a no-op.
// Initialized is on the permitted set for stop so that a component whose start failed
// halfway is still torn down, and the server is built only by a successful start — so
// this path meets a nil server and must not panic.
func TestHttpEventSource_StopWithoutStart(t *testing.T) {
	es, _, _ := newTestHttpSource(t, nil)

	ctx := context.Background()
	require.NoError(t, es.Initialize(ctx))
	assert.NoError(t, es.Stop(ctx))
}
