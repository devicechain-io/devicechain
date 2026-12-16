// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-processing/connectorwire"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/deadletter"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-outbound-connectors/connectorspec"
	"github.com/devicechain-io/dc-outbound-connectors/model"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// newTestConsumer builds a consumer whose executor sends to an httptest server (or nil for cases
// that never execute), with egress rate limiting OFF (nil limiter). ms is nil so metrics are
// nil-safe no-ops.
func newTestConsumer(dead messaging.MessageWriter, store *fakeSecretStore) *DispatchConsumer {
	e := NewExecutor(NewSecretResolver(store), nil, loopbackGuard(), 5*time.Second)
	return NewDispatchConsumer(&fakeReader{}, dead, nil, testProducer(), e, nil, 5*time.Second, nil, 1, nil, core.NewReadPacer(nil, "test"))
}

// newTestConsumerWithRate builds a consumer with an egress rate limiter and wait budget, to exercise
// the SD-3 rate gate.
func newTestConsumerWithRate(dead messaging.MessageWriter, store *fakeSecretStore, rate *core.TenantRateLimiter, waitBudget time.Duration) *DispatchConsumer {
	e := NewExecutor(NewSecretResolver(store), nil, loopbackGuard(), 5*time.Second)
	return NewDispatchConsumer(&fakeReader{}, dead, nil, testProducer(), e, rate, waitBudget, nil, 1, nil, core.NewReadPacer(nil, "test"))
}

// newTestConsumerWithGate builds a consumer carrying the ADR-077 lifecycle gate, with egress rate
// limiting off so the gate is the only thing that can refuse.
//
// It goes through the REAL constructor, which is what makes the lifecycle tests below cover the
// plumbing as well as the branch: assigning the field by struct literal instead would leave
// `tenantDeleted: tenantDeleted` deletable from NewDispatchConsumer with the whole suite still green.
func newTestConsumerWithGate(dead messaging.MessageWriter, store *fakeSecretStore, tenantDeleted func(string) bool) *DispatchConsumer {
	e := NewExecutor(NewSecretResolver(store), nil, loopbackGuard(), 5*time.Second)
	return NewDispatchConsumer(&fakeReader{}, dead, nil, testProducer(), e, nil, 5*time.Second, tenantDeleted, 1, nil, core.NewReadPacer(nil, "test"))
}

// countingServer is an httptest server that records how many outbound sends actually reached it.
//
// The lifecycle tests assert on THIS rather than on the ack flag, because the property under test is
// not "the message was disposed of correctly" — it is "nothing left the platform". Those are
// different claims, and only one of them is the reason this gate exists.
func countingServer(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(200)
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

func wireMsg(t *testing.T, subject string, numDelivered int, req *connectorwire.ConnectorDispatchRequest, ack messaging.Acknowledger) messaging.Message {
	t.Helper()
	b, err := connectorwire.MarshalConnectorDispatchRequest(req)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return messaging.NewConsumedMessage(subject, b, numDelivered, nil, ack)
}

const dispatchSubject = "inst.acme.connector-dispatch"

// TestHandleSuccessAcks executes a good httpCall and acks it, with no dead-letter.
func TestHandleSuccessAcks(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) }))
	defer srv.Close()
	dead := &fakeWriter{}
	c := newTestConsumer(dead, &fakeSecretStore{})
	ack := &fakeAck{}
	msg := wireMsg(t, dispatchSubject, 1, &connectorwire.ConnectorDispatchRequest{
		Kind: connectorwire.ConnectorKindHTTPCall, Tenant: "acme",
		HTTPCall: &connectorwire.HTTPCallDispatch{URL: srv.URL}}, ack)

	c.handle(context.Background(), msg)
	if !ack.acked {
		t.Fatalf("want acked, got acked=%v", ack.acked)
	}
	if len(dead.written()) != 0 {
		t.Fatalf("a successful send must not dead-letter")
	}
}

// TestHandleNoTenantDropped drops a message whose subject carries no parseable tenant.
func TestHandleNoTenantDropped(t *testing.T) {
	dead := &fakeWriter{}
	c := newTestConsumer(dead, &fakeSecretStore{})
	ack := &fakeAck{}
	c.handle(context.Background(), messaging.NewConsumedMessage("no-tenant", []byte("{}"), 1, nil, ack))
	if !ack.acked || len(dead.written()) != 0 {
		t.Fatalf("no-tenant poison should be dropped (acked), got acked=%v dead=%d", ack.acked, len(dead.written()))
	}
}

// TestHandleUndecodableDropped drops an undecodable body.
func TestHandleUndecodableDropped(t *testing.T) {
	dead := &fakeWriter{}
	c := newTestConsumer(dead, &fakeSecretStore{})
	ack := &fakeAck{}
	c.handle(context.Background(), messaging.NewConsumedMessage(dispatchSubject, []byte("{bad"), 1, nil, ack))
	if !ack.acked || len(dead.written()) != 0 {
		t.Fatalf("undecodable poison should be dropped (acked), got acked=%v dead=%d", ack.acked, len(dead.written()))
	}
}

// TestHandleStructurallyInvalidDropped drops a decodable but structurally-invalid dispatch (a kind
// with no matching variant — the forged-projection shape).
func TestHandleStructurallyInvalidDropped(t *testing.T) {
	dead := &fakeWriter{}
	c := newTestConsumer(dead, &fakeSecretStore{})
	ack := &fakeAck{}
	// httpCall kind with no HTTPCall config: connectorwire.Validate rejects it.
	msg := wireMsg(t, dispatchSubject, 1, &connectorwire.ConnectorDispatchRequest{
		Kind: connectorwire.ConnectorKindHTTPCall, Tenant: "acme"}, ack)
	c.handle(context.Background(), msg)
	if !ack.acked || len(dead.written()) != 0 {
		t.Fatalf("structurally-invalid poison should be dropped (acked), got acked=%v dead=%d", ack.acked, len(dead.written()))
	}
}

// TestHandleTenantMismatchDropped drops a message whose payload tenant disagrees with its subject.
func TestHandleTenantMismatchDropped(t *testing.T) {
	for _, kind := range []string{connectorwire.ConnectorKindHTTPCall, connectorwire.ConnectorKindPublish} {
		t.Run(kind, func(t *testing.T) {
			checkRejectedTenant(t, kind, "acme", "globex")
		})
	}
}

// TestAMalformedTenantIsDroppedWithoutConsultingTheGate pins the gate's UPPER bound, which the
// before-the-rate-wait test does not: that one proves the gate is not too late, this one proves it
// is not too early.
//
// The subject tenant is grammar-validated (ADR-042) before anything is allowed to key state by it,
// and the gate keys a resolver cache — one entry and one user-management query per distinct value.
// Hoisted above that validation, a malformed multi-KB subject segment (reachable with broker write
// access, the same threat the validation itself defends) would seed unbounded cache cardinality and
// a query storm. Nothing else in this file would notice the hoist.
func TestAMalformedTenantIsDroppedWithoutConsultingTheGate(t *testing.T) {
	for name, tenant := range map[string]string{"malformed": "bad tenant!", "oversized": strings.Repeat("a", 4096)} {
		t.Run(name, func(t *testing.T) {
			require.Error(t, core.ValidateToken(tenant))
			checkRejectedTenant(t, connectorwire.ConnectorKindHTTPCall, tenant, tenant)
		})
	}
}

func checkRejectedTenant(t *testing.T, kind, subjectTenant, payloadTenant string) {
	t.Helper()
	e, api, receipts, _, db := receiptExecutor(t)
	tenants := []string{"acme", "globex"}
	for _, tenant := range tenants {
		ctx := core.WithTenant(context.Background(), tenant)
		password := tenant + "-password"
		cfg := fmt.Sprintf(`{"urls":["tcp://%s:1883"],"topic":%q,"username":"u"}`, tenant, tenant)
		_, err := api.CreateConnector(ctx, &model.ConnectorCreateRequest{Token: "pager", Type: "mqtt", Config: cfg, Secret: &password})
		require.NoError(t, err)
		_, err = api.PublishConnector(ctx, "pager", nil, nil, "author", nil)
		require.NoError(t, err)
	}
	var queries, gates, sends int
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:lookup", func(tx *gorm.DB) {
		if tx.Statement.Table == "connectors" || tx.Statement.Table == "connector_versions" {
			queries++
		}
	}))
	store := &fakeSecretStore{values: map[string][]byte{connectorwire.HTTPCredentialSecretName("hooks/auth"): []byte("token")}}
	e.secrets = NewSecretResolver(store)
	e.client.Transport = receiptTransport(func(r *http.Request) (*http.Response, error) {
		sends++
		require.Equal(t, "Bearer token", r.Header.Get("Authorization"))
		return &http.Response{StatusCode: http.StatusNoContent, Body: http.NoBody}, nil
	})
	e.send = func(ctx context.Context, target connectorspec.Target, _ []byte, _ string) error {
		sends++
		tenant, _ := core.TenantFromContext(ctx)
		mqtt := target.(connectorspec.MQTTTarget)
		require.Equal(t, tenant, mqtt.Topic)
		require.Equal(t, tenant+"-password", mqtt.Password)
		return nil
	}
	dead, index := &fakeWriter{}, &fakeWriter{}
	var rateLookups int
	rate := core.NewTenantRateLimiter(func(tenant string) core.TenantCeiling {
		rateLookups++
		return core.StaticCeiling(1000, 10)(tenant)
	})
	outcomes := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_dispatch_total"}, []string{"action", "outcome"})
	c := NewDispatchConsumer(&fakeReader{}, dead, index, testProducer(), e, rate, time.Second,
		func(string) bool { gates++; return false }, 1, &DispatchMetrics{dispatched: outcomes}, core.NewReadPacer(nil, "test"))
	deliver := func(subject, payload string) {
		req := requestFor(kind)
		req.Tenant = payload
		if req.HTTPCall != nil {
			req.HTTPCall.SecretRef = "hooks/auth"
		}
		require.NoError(t, req.Validate())
		ack := &countingAcker{}
		c.handle(context.Background(), wireMsg(t, "inst."+subject+".connector-dispatch", 1, req, ack))
		require.Equal(t, 1, ack.n)
		require.Empty(t, dead.written())
		require.Empty(t, index.written())
		receipts.Flush(context.Background())
	}

	deliver(subjectTenant, payloadTenant)
	require.Zero(t, gates, "poison reached lifecycle admission")
	require.Zero(t, queries)
	require.Zero(t, store.resolveCalls())
	require.Zero(t, sends)
	var count int
	require.NoError(t, db.Raw("SELECT count(*) FROM tenant_usage_connector_receipts").Scan(&count).Error)
	require.Zero(t, count)
	action := kind
	if subjectTenant == payloadTenant {
		action = actionUnknown
	}
	require.Equal(t, 1.0, testutil.ToFloat64(outcomes.WithLabelValues(action, outcomeInvalid)))
	require.Zero(t, rateLookups)

	for i, tenant := range tenants {
		deliver(tenant, tenant)
		require.Equal(t, i+1, sends)
		require.Equal(t, 1, receiptRows(t, db, tenant, "idem-1"))
	}
	require.Equal(t, 2, gates)
}

// TestHandleTransientLeftUnackedBelowCap leaves a transient failure below the redelivery cap UNACKED
// (AckWait-paced retry, never an immediate nak that would burn MaxDeliver in ~1.4ms; no dead-letter).
func TestHandleTransientLeftUnackedBelowCap(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) }))
	defer srv.Close()
	dead := &fakeWriter{}
	c := newTestConsumer(dead, &fakeSecretStore{})
	ack := &fakeAck{}
	msg := wireMsg(t, dispatchSubject, 1, &connectorwire.ConnectorDispatchRequest{
		Kind: connectorwire.ConnectorKindHTTPCall, Tenant: "acme",
		HTTPCall: &connectorwire.HTTPCallDispatch{URL: srv.URL}}, ack)
	c.handle(context.Background(), msg)
	if ack.acked {
		t.Fatalf("transient below cap should be left unacked (AckWait retry), not acked: acked=%v", ack.acked)
	}
	if len(dead.written()) != 0 {
		t.Fatalf("must not dead-letter below the cap")
	}
}

// TestHandleTransientDeadLettersAtCap dead-letters (and acks) a transient failure once the redelivery
// cap is exhausted.
func TestHandleTransientDeadLettersAtCap(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) }))
	defer srv.Close()
	dead := &fakeWriter{}
	c := newTestConsumer(dead, &fakeSecretStore{})
	ack := &fakeAck{}
	msg := wireMsg(t, dispatchSubject, messaging.MaxDeliver, &connectorwire.ConnectorDispatchRequest{
		Kind: connectorwire.ConnectorKindHTTPCall, Tenant: "acme",
		HTTPCall: &connectorwire.HTTPCallDispatch{URL: srv.URL}}, ack)
	c.handle(context.Background(), msg)
	if !ack.acked {
		t.Fatalf("at the cap the message should be acked after dead-lettering, got acked=%v", ack.acked)
	}
	w := dead.written()
	if len(w) != 1 {
		t.Fatalf("want 1 dead-lettered message, got %d", len(w))
	}
	if dead.tenants[0] != "acme" {
		t.Fatalf("dead-letter must be scoped to the tenant, got %q", dead.tenants[0])
	}
}

// The verbatim copy on connector-dispatch.dead is written by this service's own writer, not by a
// dead-letter sink, so it must ask the producer's tenant-deletion rule itself. A tenant deleted
// while its dispatch was being retried — the admission gate still read it live — gets no copy at
// the cap: nothing written, acked, counted tenant_deleted. The live row is the control: the same
// dispatch at the same cap IS copied, so the deleted row cannot pass on a path that writes nothing.
func TestAGiveUpWritesNoCopyForATenantTheProducerKnowsIsDeleted(t *testing.T) {
	for _, tc := range []struct {
		name    string
		deleted bool
		copies  int
		outcome string
	}{
		{"deleted tenant", true, 0, outcomeTenantDeleted},
		{"control: live tenant", false, 1, outcomeDead},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) }))
			defer srv.Close()
			producer := deadletter.NewProducer(&core.Microservice{FunctionalArea: "outbound-connectors"})
			deleted := tc.deleted
			if !producer.UseTenantGate(func(tenant string) bool { return deleted && tenant == "acme" }) {
				t.Fatal("the producer's tenant gate was already built")
			}
			vec := prometheus.NewCounterVec(
				prometheus.CounterOpts{Name: "test_connector_dispatch_total"}, []string{"action", "outcome"})
			dead := &fakeWriter{}
			e := NewExecutor(NewSecretResolver(&fakeSecretStore{}), nil, loopbackGuard(), 5*time.Second)
			// The admission gate reads every tenant live, as it would before it learned of the
			// deletion.
			c := NewDispatchConsumer(&fakeReader{}, dead, nil, producer, e, nil, 5*time.Second,
				func(string) bool { return false }, 1, nil, core.NewReadPacer(nil, "test"))
			c.metrics = &DispatchMetrics{dispatched: vec}
			ack := &fakeAck{}
			c.handle(context.Background(), wireMsg(t, dispatchSubject, messaging.MaxDeliver,
				&connectorwire.ConnectorDispatchRequest{Kind: connectorwire.ConnectorKindHTTPCall, Tenant: "acme",
					HTTPCall: &connectorwire.HTTPCallDispatch{URL: srv.URL}}, ack))

			if got := len(dead.written()); got != tc.copies {
				t.Errorf("wrote %d copies to the dead-letter subject; want %d", got, tc.copies)
			}
			if !ack.acked {
				t.Error("the final delivery was not acked")
			}
			if got := testutil.ToFloat64(vec.WithLabelValues(connectorwire.ConnectorKindHTTPCall, tc.outcome)); got != 1 {
				t.Errorf("connector_dispatch_total{outcome=%q} = %v; want 1", tc.outcome, got)
			}
		})
	}
}

// TestHandleUnsupportedDeadLetters dead-letters (and acks) a publish dispatch this build cannot run.
func TestHandleUnsupportedDeadLetters(t *testing.T) {
	dead := &fakeWriter{}
	c := newTestConsumer(dead, &fakeSecretStore{})
	ack := &fakeAck{}
	msg := wireMsg(t, dispatchSubject, 1, &connectorwire.ConnectorDispatchRequest{
		Kind: connectorwire.ConnectorKindPublish, Tenant: "acme",
		Publish: &connectorwire.PublishDispatch{ConnectorRef: "kafka-main"}}, ack)
	c.handle(context.Background(), msg)
	if !ack.acked || len(dead.written()) != 1 {
		t.Fatalf("unsupported publish should dead-letter + ack, got acked=%v dead=%d", ack.acked, len(dead.written()))
	}
}

// TestHandleDeadLetterWriteFailureLeftUnackedBelowCap does NOT ack (avoids silent loss) when the
// dead-letter write fails BELOW the redelivery cap — the message is left unacked so JetStream
// redelivers (after AckWait) and dead-lettering is retried on the next attempt.
func TestHandleDeadLetterWriteFailureLeftUnackedBelowCap(t *testing.T) {
	dead := &fakeWriter{fail: context.DeadlineExceeded}
	c := newTestConsumer(dead, &fakeSecretStore{})
	ack := &fakeAck{}
	msg := wireMsg(t, dispatchSubject, 1, &connectorwire.ConnectorDispatchRequest{
		Kind: connectorwire.ConnectorKindPublish, Tenant: "acme",
		Publish: &connectorwire.PublishDispatch{ConnectorRef: "kafka-main"}}, ack)
	c.handle(context.Background(), msg)
	if ack.acked {
		t.Fatalf("below the cap a failed dead-letter write must be left unacked (retry later), got acked=%v", ack.acked)
	}
}

// TestHandleDeadLetterWriteFailureAtCapAcksAsLoss records an explicit LOSS (and acks, since no
// redelivery will follow) rather than leaving it unacked, which JetStream would not redeliver past
// the cap — the message must never be stranded forever.
func TestHandleDeadLetterWriteFailureAtCapAcksAsLoss(t *testing.T) {
	dead := &fakeWriter{fail: context.DeadlineExceeded}
	c := newTestConsumer(dead, &fakeSecretStore{})
	ack := &fakeAck{}
	msg := wireMsg(t, dispatchSubject, messaging.MaxDeliver, &connectorwire.ConnectorDispatchRequest{
		Kind: connectorwire.ConnectorKindPublish, Tenant: "acme",
		Publish: &connectorwire.PublishDispatch{ConnectorRef: "kafka-main"}}, ack)
	c.handle(context.Background(), msg)
	if !ack.acked {
		t.Fatalf("at the cap a failed dead-letter write must ack-as-loss (leaving it unacked would strand it), got acked=%v", ack.acked)
	}
}

// TestHandleMalformedTenantDropped drops (as poison) a dispatch whose subject tenant is present but
// not a valid token, before it can seed a rate-limiter bucket keyed by the malformed value.
func TestHandleMalformedTenantDropped(t *testing.T) {
	dead := &fakeWriter{}
	c := newTestConsumer(dead, &fakeSecretStore{})
	ack := &fakeAck{}
	// A subject whose tenant segment contains an illegal token character.
	c.handle(context.Background(), messaging.NewConsumedMessage("inst.bad tenant!.connector-dispatch", []byte("{}"), 1, nil, ack))
	if !ack.acked {
		t.Fatalf("a malformed-tenant dispatch must be dropped (acked), got acked=%v", ack.acked)
	}
	if len(dead.written()) != 0 {
		t.Fatalf("a malformed-tenant poison drop must not dead-letter")
	}
}

// TestHandleRateAdmitSends admits a dispatch under a generous rate ceiling and delivers it (the
// limiter present but never the bottleneck).
func TestHandleRateAdmitSends(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) }))
	defer srv.Close()
	rl := core.NewTenantRateLimiter(core.StaticCeiling(1000, 1000))
	dead := &fakeWriter{}
	c := newTestConsumerWithRate(dead, &fakeSecretStore{}, rl, 5*time.Second)
	ack := &fakeAck{}
	msg := wireMsg(t, dispatchSubject, 1, &connectorwire.ConnectorDispatchRequest{
		Kind: connectorwire.ConnectorKindHTTPCall, Tenant: "acme",
		HTTPCall: &connectorwire.HTTPCallDispatch{URL: srv.URL}}, ack)

	c.handle(context.Background(), msg)
	if !ack.acked {
		t.Fatalf("an admitted dispatch must send + ack, got acked=%v", ack.acked)
	}
	if len(dead.written()) != 0 {
		t.Fatalf("an admitted dispatch must not dead-letter")
	}
}

// TestHandleRateShedDeadLetters sheds a dispatch whose tenant cannot get a token within the wait
// budget: it is dead-lettered (not left for redelivery, so no poison-cap churn) and acked. The rate gate returns
// before the executor, so no outbound send occurs (the URL is unreachable, proving it is never
// dialed).
func TestHandleRateShedDeadLetters(t *testing.T) {
	// 1 burst token, next token ~1000s away; drain the burst so the dispatch under test cannot get one.
	rl := core.NewTenantRateLimiter(core.StaticCeiling(0.001, 1))
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	_ = rl.Wait(ctx, "acme")
	cancel()

	dead := &fakeWriter{}
	c := newTestConsumerWithRate(dead, &fakeSecretStore{}, rl, 40*time.Millisecond)
	ack := &fakeAck{}
	msg := wireMsg(t, dispatchSubject, 1, &connectorwire.ConnectorDispatchRequest{
		Kind: connectorwire.ConnectorKindHTTPCall, Tenant: "acme",
		HTTPCall: &connectorwire.HTTPCallDispatch{URL: "http://127.0.0.1:0/never-dialed"}}, ack)

	start := time.Now()
	c.handle(context.Background(), msg)
	if time.Since(start) > time.Second {
		t.Fatalf("shed should be fast (bounded by the wait budget), took %v", time.Since(start))
	}
	if !ack.acked {
		t.Fatalf("a rate-shed dispatch must be acked after dead-letter (never left for redelivery, to avoid poison-cap churn), got acked=%v", ack.acked)
	}
	if len(dead.written()) != 1 {
		t.Fatalf("a rate-shed dispatch must be written to the dead-letter subject once, got %d", len(dead.written()))
	}
}

// TestACeilingThatAdmitsNothingIsShedNotRetried pins the disposition of a refusal that is not a
// budget timeout: a ceiling with a burst of 0 refuses every token outright, forever. That is a shed
// (dead-lettered as rate_limited and acked), NOT a transient failure: leaving it unacked would spend
// every one of the message's deliveries on a refusal no redelivery can change, and churn the poison
// cap the rate gate promises never to touch.
func TestACeilingThatAdmitsNothingIsShedNotRetried(t *testing.T) {
	rl := core.NewTenantRateLimiter(core.StaticCeiling(1000, 0))
	srv, hits := countingServer(t)

	dead := &fakeWriter{}
	c := newTestConsumerWithRate(dead, &fakeSecretStore{}, rl, 40*time.Millisecond)
	ack := &fakeAck{}
	c.handle(context.Background(), httpDispatch(t, srv.URL, ack)) // first delivery: far below the cap

	if hits.Load() != 0 {
		t.Fatalf("a refused dispatch must not be sent, endpoint saw %d requests", hits.Load())
	}
	if !ack.acked {
		t.Fatal("a ceiling that admits nothing is a shed: the dispatch must be dead-lettered and acked, " +
			"not left unacked to redeliver against a refusal no redelivery can change")
	}
	w := dead.written()
	if len(w) != 1 {
		t.Fatalf("want exactly one dead letter, got %d", len(w))
	}
	if got := w[0].Headers[deadletter.HeaderDeadReason]; got != outcomeRateLimited {
		t.Fatalf("dead reason = %q, want %q (a rate refusal, not a send failure)", got, outcomeRateLimited)
	}
}

func TestHandleAbandonsRateWaitOnShutdown(t *testing.T) {
	srv, hits := countingServer(t)
	dead, index := &fakeWriter{}, &fakeWriter{}
	rate := core.NewTenantRateLimiter(core.StaticCeiling(1000, 1))
	e := NewExecutor(NewSecretResolver(&fakeSecretStore{}), nil, loopbackGuard(), 5*time.Second)
	c := NewDispatchConsumer(&fakeReader{}, dead, index, testProducer(), e, rate, time.Second, nil, 1,
		nil, core.NewReadPacer(nil, "test"))
	outcomes := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_connector_dispatch_total"}, []string{"action", "outcome"})
	c.metrics = &DispatchMetrics{dispatched: outcomes}
	procCtx, stop := context.WithCancel(context.Background())
	stop()
	c.procCtx = procCtx
	ack := &countingAcker{}

	c.handle(context.Background(), withDispatchOrigin(httpDispatch(t, srv.URL, ack), 5))

	require.Zero(t, hits.Load())
	require.Zero(t, ack.n)
	require.Empty(t, dead.written())
	require.Empty(t, index.written())
	require.Zero(t, testutil.ToFloat64(outcomes.WithLabelValues(connectorwire.ConnectorKindHTTPCall, outcomeRateLimited)))
}

// httpDispatch is a well-formed httpCall dispatch for tenant "acme" pointed at url. Every lifecycle
// test below sends exactly this, so the only variable across them is the gate's answer.
func httpDispatch(t *testing.T, url string, ack messaging.Acknowledger) messaging.Message {
	t.Helper()
	return wireMsg(t, dispatchSubject, 1, &connectorwire.ConnectorDispatchRequest{
		Kind: connectorwire.ConnectorKindHTTPCall, Tenant: "acme", RuleID: "r1",
		HTTPCall: &connectorwire.HTTPCallDispatch{URL: url}}, ack)
}

// TestHandleDeletedTenantIsRefusedWithoutSending is the point of the gate: a dispatch for a tenant
// that has been deleted must not reach the endpoint.
//
// It asserts on the endpoint's own hit count rather than on the disposition, because this is the one
// refusal in the service whose failure is irreversible. Every other thing a deleted tenant can leave
// behind is data on our disks that the sweep reclaims on a later pass; a dispatch that gets out is a
// request that has already landed on somebody else's server, and no purge of ours can reach it.
func TestHandleDeletedTenantIsRefusedWithoutSending(t *testing.T) {
	srv, hits := countingServer(t)
	dead := &fakeWriter{}
	c := newTestConsumerWithGate(dead, &fakeSecretStore{}, func(string) bool { return true })
	ack := &fakeAck{}

	c.handle(context.Background(), httpDispatch(t, srv.URL, ack))

	if got := hits.Load(); got != 0 {
		t.Fatalf("a deleted tenant's dispatch reached the endpoint %d time(s); nothing may leave the platform for a deleted tenant", got)
	}
	if !ack.acked {
		t.Fatalf("a refused dispatch must be acked so it stops redelivering, got acked=%v", ack.acked)
	}
}

// TestHandleLiveTenantIsStillDispatched is the counterweight, and without it every assertion above is
// satisfied by a gate that refuses everything — which would be a total outbound outage passing as a
// working feature.
func TestHandleLiveTenantIsStillDispatched(t *testing.T) {
	srv, hits := countingServer(t)
	dead := &fakeWriter{}
	c := newTestConsumerWithGate(dead, &fakeSecretStore{}, func(string) bool { return false })
	ack := &fakeAck{}

	c.handle(context.Background(), httpDispatch(t, srv.URL, ack))

	if got := hits.Load(); got != 1 {
		t.Fatalf("a live tenant's dispatch must still be sent; endpoint saw %d request(s)", got)
	}
	if !ack.acked {
		t.Fatalf("a delivered dispatch must be acked, got acked=%v", ack.acked)
	}
}

// TestHandleUnconfiguredGateAdmits pins the fail-open default. NewTenantLifecycleGateFor returns nil on
// an instance with no user-management endpoint configured, and this service must then behave exactly
// as it did before the gate existed rather than panic on the nil call or refuse everything.
func TestHandleUnconfiguredGateAdmits(t *testing.T) {
	srv, hits := countingServer(t)
	dead := &fakeWriter{}
	c := newTestConsumerWithGate(dead, &fakeSecretStore{}, nil)
	ack := &fakeAck{}

	c.handle(context.Background(), httpDispatch(t, srv.URL, ack))

	if got := hits.Load(); got != 1 {
		t.Fatalf("an unconfigured gate must admit (fail open); endpoint saw %d request(s)", got)
	}
}

// TestTheLifecycleGateIsAskedAboutTheSubjectTenant pins WHICH tenant the gate is asked about.
//
// A gate handed the wrong string still refuses and still admits, so every test above passes with the
// argument wrong — and the failure it would hide is the bad one: asking about a constant, or about a
// field that is empty on some dispatch kinds, silently gates nothing at all.
func TestTheLifecycleGateIsAskedAboutTheSubjectTenant(t *testing.T) {
	srv, _ := countingServer(t)
	var asked []string
	dead := &fakeWriter{}
	c := newTestConsumerWithGate(dead, &fakeSecretStore{}, func(tenant string) bool {
		asked = append(asked, tenant)
		return false
	})

	c.handle(context.Background(), httpDispatch(t, srv.URL, &fakeAck{}))

	if len(asked) != 1 || asked[0] != "acme" {
		t.Fatalf("the gate must be asked exactly once about the dispatch's own tenant, got %v", asked)
	}
}

// TestHandleDeletedTenantIsRefusedBeforeTheRateWait pins the gate's POSITION relative to the rate
// gate, which is a correctness property and not a micro-optimization.
//
// The rate gate dead-letters what it sheds, onto {instance}.{tenant}.connector-dispatch.dead — a
// TENANT-SCOPED subject, i.e. inside the namespace the purge is reclaiming. The broker store's next
// pass would erase those messages and report rows erased, and a store that erases rows loses its
// clean-since, restarting the settle window the purge cannot complete without. So a deleted tenant
// whose dispatches were rate-shed rather than refused would hold its own purge open for as long as
// its backlog took to drain.
//
// The two orderings are told apart by whether anything was written to the dead-letter subject, not by
// timing: the limiter here has no token to give, so if the rate gate ran first this would dead-letter.
func TestHandleDeletedTenantIsRefusedBeforeTheRateWait(t *testing.T) {
	// 1 burst token, next token ~1000s away; drain the burst so the dispatch under test cannot get one.
	rl := core.NewTenantRateLimiter(core.StaticCeiling(0.001, 1))
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	_ = rl.Wait(ctx, "acme")
	cancel()

	srv, hits := countingServer(t)
	dead := &fakeWriter{}
	e := NewExecutor(NewSecretResolver(&fakeSecretStore{}), nil, loopbackGuard(), 5*time.Second)
	c := NewDispatchConsumer(&fakeReader{}, dead, nil, testProducer(), e, rl, 40*time.Millisecond,
		func(string) bool { return true }, 1, nil, core.NewReadPacer(nil, "test"))
	ack := &fakeAck{}

	c.handle(context.Background(), httpDispatch(t, srv.URL, ack))

	if len(dead.written()) != 0 {
		t.Fatalf("refusing a deleted tenant must write NOTHING to its own dead-letter subject (it would "+
			"restart the purge's settle window); wrote %d", len(dead.written()))
	}
	if got := hits.Load(); got != 0 {
		t.Fatalf("a deleted tenant's dispatch reached the endpoint %d time(s)", got)
	}
	if !ack.acked {
		t.Fatalf("a refused dispatch must be acked, got acked=%v", ack.acked)
	}
}

// TestHandleRateShedBelowCapLeftUnackedOnDeadLetterWriteFailure confirms the shed reuses the terminal
// dead-letter path: below the redelivery cap, a dead-letter WRITE failure leaves the message unacked
// for a later (AckWait-paced) retry rather than stranding the shed message.
func TestHandleRateShedBelowCapLeftUnackedOnDeadLetterWriteFailure(t *testing.T) {
	rl := core.NewTenantRateLimiter(core.StaticCeiling(0.001, 1))
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	_ = rl.Wait(ctx, "acme")
	cancel()

	dead := &fakeWriter{fail: context.DeadlineExceeded}
	c := newTestConsumerWithRate(dead, &fakeSecretStore{}, rl, 40*time.Millisecond)
	ack := &fakeAck{}
	msg := wireMsg(t, dispatchSubject, 1, &connectorwire.ConnectorDispatchRequest{
		Kind: connectorwire.ConnectorKindHTTPCall, Tenant: "acme",
		HTTPCall: &connectorwire.HTTPCallDispatch{URL: "http://127.0.0.1:0/never-dialed"}}, ack)

	c.handle(context.Background(), msg)
	if ack.acked {
		t.Fatalf("below the cap a failed dead-letter write on a shed must be left unacked to retry, got acked=%v", ack.acked)
	}
}

// TestTheRefusalIsRecordedAsTenantDeleted asserts the metric OUTCOME, not just that the message was
// disposed of.
//
// It earns its place because the design nominates that counter as the operator's only signal: the
// refusal logs at Debug precisely so a wholesale tenant deletion cannot flood the log, which leaves
// connector_dispatch_total{outcome="tenant_deleted"} as the one place a refusal is visible. A
// refusal recorded as "sent" would tell an operator a deleted tenant's dispatches were DELIVERED —
// the exact opposite of what happened — and every other assertion in this file would stay green.
//
// The counter is built here rather than through NewDispatchMetrics(ms) because that path registers
// into the global Prometheus registry, where a second construction in this package panics.
func TestTheRefusalIsRecordedAsTenantDeleted(t *testing.T) {
	srv, _ := countingServer(t)
	vec := prometheus.NewCounterVec(
		prometheus.CounterOpts{Name: "test_connector_dispatch_total"}, []string{"action", "outcome"})
	dead := &fakeWriter{}
	c := newTestConsumerWithGate(dead, &fakeSecretStore{}, func(string) bool { return true })
	c.metrics = &DispatchMetrics{dispatched: vec}

	c.handle(context.Background(), httpDispatch(t, srv.URL, &fakeAck{}))

	if got := testutil.ToFloat64(vec.WithLabelValues(connectorwire.ConnectorKindHTTPCall, outcomeTenantDeleted)); got != 1 {
		t.Fatalf("a refusal must be counted as %q for its own action; got %v", outcomeTenantDeleted, got)
	}
	if got := testutil.ToFloat64(vec.WithLabelValues(connectorwire.ConnectorKindHTTPCall, outcomeSent)); got != 0 {
		t.Fatalf("a refusal must never be counted as %q — that reads as delivered; got %v", outcomeSent, got)
	}
}
