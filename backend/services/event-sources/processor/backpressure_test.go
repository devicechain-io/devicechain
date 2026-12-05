// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-sources/config"
	"github.com/devicechain-io/dc-event-sources/model"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func refuseAll(string, string) error {
	return &messaging.BackpressureError{Stream: "inst-1_inbound-events", Durable: "d", Ratio: 0.95}
}

// While the pipeline refuses, a POST within its tenant's ceiling is answered 503 with a
// Retry-After, after both stages of that ceiling were consulted: nothing is published.
// (TestHttpTenantOverItsCeilingIs429EvenWhileThePipelineRefuses pins the other half.)
func TestHttpBackpressureIsRefusedAfterTheTenantsOwnCeiling(t *testing.T) {
	metered := false
	allow := func(string, string, time.Time, bool, Origin) bool { metered = true; return true }
	charged := 0
	readings := func(_ string, _ string, _ time.Time, _ bool, _ Origin, n int) bool { charged += n; return true }
	es, dec, fail := newTestHttpSourceGated(t, allow, readings, refuseAll, config.HttpIngest{}, nil)

	rec := httptest.NewRecorder()
	es.handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/inst-1/acme/events",
		strings.NewReader(canonicalMeasurementBody)))

	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	assert.Equal(t, "10", rec.Header().Get("Retry-After"))
	assert.False(t, dec.called, "a refused request must not be published")
	assert.False(t, fail.called)
	assert.True(t, metered, "the tenant's message stage is asked before the shared gate")
	assert.Equal(t, 1, charged, "the tenant's readings are charged before the shared gate")
}

// The gate can close between the check and the publish. The publish's refusal is answered
// the same way: 503 and a Retry-After, never 202. Before, it was a bare 503.
func TestHttpPublishRefusalAnswers503WithRetryAfter(t *testing.T) {
	es, dec, _ := newTestHttpSource(t, nil)
	dec.publishErr = &messaging.BackpressureError{Stream: "s", Durable: "d", Ratio: 0.91}

	rec := httptest.NewRecorder()
	es.handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/inst-1/acme/events",
		strings.NewReader(canonicalMeasurementBody)))

	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	assert.Equal(t, "10", rec.Header().Get("Retry-After"), "a backpressure 503 must say when to retry")
	assert.True(t, dec.called)
}

func TestHttpReadingCreditRefusalAnswers429WithRetryAfter(t *testing.T) {
	es, dec, _ := newTestHttpSource(t, nil)
	dec.publishErr = fmt.Errorf("inbound writer: %w", messaging.ErrLiveReadingCredit)

	rec := httptest.NewRecorder()
	es.handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/inst-1/acme/events",
		strings.NewReader(canonicalMeasurementBody)))

	require.Equal(t, http.StatusTooManyRequests, rec.Code)
	require.Equal(t, "1", rec.Header().Get("Retry-After"))
}

// A publish that FAILED is a bare 503: it may have been stored before its acknowledgement
// was lost, so it must not read as the certain non-accept a Retry-After 503 is.
func TestHttpPublishFailureIsABare503(t *testing.T) {
	es, dec, _ := newTestHttpSource(t, nil)
	dec.publishErr = errors.New("jetstream unavailable")
	rec := httptest.NewRecorder()
	es.handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/inst-1/acme/events",
		strings.NewReader(canonicalMeasurementBody)))
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	assert.Empty(t, rec.Header().Get("Retry-After"))
}

// NEGATIVE CONTROL: an accepted event is 202 with no Retry-After.
func TestHttpAcceptedEventCarriesNoRetryAfter(t *testing.T) {
	es, dec, _ := newTestHttpSource(t, nil)
	rec := httptest.NewRecorder()
	es.handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/inst-1/acme/events",
		strings.NewReader(canonicalMeasurementBody)))
	assert.Equal(t, http.StatusAccepted, rec.Code)
	assert.Empty(t, rec.Header().Get("Retry-After"))
	assert.True(t, dec.called)
}

// A source cannot be built without the question: a nil admit would accept into a stream
// that is refusing, and nothing at the call site would show it.
func TestSourcesRefuseToBeBuiltWithoutAdmit(t *testing.T) {
	_, err := NewHttpEventSource("h", map[string]string{}, "inst-1", config.HttpIngest{},
		NewJsonDecoder(map[string]string{}), func(string, []byte) {}, nil, nil, nil, nil, nil, nil)
	require.ErrorIs(t, err, errNoAdmit)

	_, err = NewMqttEventSource("m", "cid", map[string]string{"host": "h", "port": "1883", "topic": "t"},
		nil, "", "", NewJsonDecoder(map[string]string{}),
		func(string, []byte) {},
		InlinePublisher(func(string, string, *model.UnresolvedEvent, interface{}, string) error { return nil }),
		func(string, string, []byte, error) error { return nil },
		nil, nil, nil, alwaysOwns, func(error) {})
	require.ErrorIs(t, err, errNoAdmit)
}

// An external broker's message is dropped while the pipeline refuses: paho has already
// acknowledged it, so there is no lever to make the device retry. It is metered against its
// tenant's own ceiling FIRST (a token spent on a message the gate then drops costs nothing on
// a transport with no retry), then refused by the pipeline, not queued for decode and not
// counted as received; admit counts the drop.
func TestExternalMqttDropsWhileThePipelineRefuses(t *testing.T) {
	metered := false
	allow := func(string, string, time.Time, bool, Origin) bool { metered = true; return true }
	es, received := newTestMqttSource(t, allow)
	asked := 0
	es.admit = func(string, string) error { asked++; return refuseAll("", "") }

	es.onMessage(nil, &fakeMqttMessage{topic: "inst-1/acme/events", payload: []byte(`{"device":"d1"}`)})

	assert.Equal(t, 1, asked, "the source must ask the pipeline before queueing")
	assert.Equal(t, 0, *received, "a refused message must not be counted as received")
	assert.True(t, metered, "the tenant's own ceiling is checked before the shared gate")
	assert.Len(t, es.messages, 0, "a refused message must not be queued for decode")
}

// An event whose message could not be built (sealed or marshalled) was dropped, and the
// client is told so: 500, never the 202 that read as stored. It is not the retryable 503
// and carries no Retry-After, because a retry fails identically.
func TestHttpEventDroppedAtConstructionIsA500NotA202(t *testing.T) {
	es, dec, _ := newTestHttpSource(t, nil)
	dec.publishErr = ErrEventNotBuilt
	rec := httptest.NewRecorder()
	es.handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/inst-1/acme/events",
		strings.NewReader(canonicalMeasurementBody)))
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Empty(t, rec.Header().Get("Retry-After"))
	assert.NotContains(t, rec.Body.String(), ErrEventNotBuilt.Error(), "the cause stays in the log")
	assert.True(t, dec.called)
}

func TestHttpAdmitUsesResolvedTenant(t *testing.T) {
	// Group zero refuses; group one accepts. The callback models the two gates
	// while checking the handler passes the request tenant and source.
	for _, tenant := range []string{"tenant-b", "tenant-a"} {
		t.Run(tenant, func(t *testing.T) {
			admit := func(tenant, source string) error {
				require.Equal(t, "http-test", source)
				if tenant == "tenant-b" {
					return nil
				}
				require.Equal(t, "tenant-a", tenant)
				return messaging.ErrStreamBackpressure
			}

			es, dec, _ := newTestHttpSourceAdmitting(t, nil, admit, config.HttpIngest{}, nil)
			rec := httptest.NewRecorder()
			es.handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/inst-1/"+tenant+"/events", strings.NewReader(canonicalMeasurementBody)))
			if tenant == "tenant-b" {
				require.Equal(t, http.StatusAccepted, rec.Code)
				require.True(t, dec.called)
			} else {
				require.Equal(t, http.StatusServiceUnavailable, rec.Code)
				require.Equal(t, "10", rec.Header().Get("Retry-After"))
				require.False(t, dec.called)
			}
		})
	}
}

func TestHttpUnplacedPublishRefusal(t *testing.T) {
	es, dec, fail := newTestHttpSource(t, nil)
	dec.publishErr = fmt.Errorf("placement: %w", messaging.ErrUnplacedTenant)
	rec := httptest.NewRecorder()
	es.handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/inst-1/acme/events", strings.NewReader(canonicalMeasurementBody)))
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	require.Equal(t, "10", rec.Header().Get("Retry-After"))
	require.True(t, dec.called)
	require.False(t, fail.called)
}
