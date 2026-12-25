// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/devicechain-io/dc-event-sources/model"
	core "github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/readingquota"
	"github.com/devicechain-io/dc-microservice/tracing"
)

// recordingAck stands in for the broker's acknowledgement of a consumed message.
// There is no Nak: a transient failure is retried by leaving the message UNACKED
// (acks stays 0), so acks==0 is how a test asserts "left for AckWait-paced
// redelivery" — the disposition the messaging layer no longer lets a consumer nak
// away (ADR-030).
type recordingAck struct {
	mu     sync.Mutex
	acks   int
	ackErr error
}

func (a *recordingAck) Ack() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.acks++
	return a.ackErr
}

func (a *recordingAck) counts() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.acks
}

// settled blocks until the message has been acked, so a test never races the decode
// worker. Returns false on timeout, which reads as "the message was left unacked" —
// either a deliberate AckWait-paced retry or a defect, which the caller distinguishes.
func (a *recordingAck) settled(t *testing.T) bool {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if acks := a.counts(); acks > 0 {
			return true
		}
		time.Sleep(time.Millisecond)
	}
	return false
}

// captureHarness wires a GatewayJetStreamSource to controllable callbacks.
type captureHarness struct {
	source     *GatewayJetStreamSource
	publishErr error
	failedErr  error
	// failedHold, when set before the pipeline starts, holds every failed-decode publish until it is
	// closed: a failed-decode stream that has stopped answering.
	failedHold chan struct{}

	mu          sync.Mutex
	published   int
	failedCalls int
	// failedReasons records the error each failed-decode call was handed, in order.
	failedReasons []error
	lastSeq       uint64
	received      int
	allowResult   bool
	// redeliveries records the redelivery flag the source passed on each admission
	// call, in order. It is what pins that the source REPORTS a redelivery rather
	// than acting on one itself — the decision moved into the gate, so the source's
	// remaining obligation is to describe the message accurately.
	redeliveries []bool
	// gate, when set, replaces the flat allowResult so a test can drive the real
	// per-tenant limiter and observe what admission actually depends on. Set it
	// before the first handle call.
	gate RateGate
	// readings, when set, is the reading stage the decode workers ask; nil admits every
	// charge. readingCalls records what the workers passed it, in order.
	readings     ReadingGate
	readingCalls []readingCall
	// events records every event the source handed its publish callback, in order.
	events []*model.UnresolvedEvent
	// settles counts the publishes whose done has RETURNED — so the settler has run,
	// and a test may assert what it did (or did not do) to the message.
	settles        int
	spendOnPublish bool
}

// readingCall is one call a decode worker made to the reading stage.
type readingCall struct {
	tenant     string
	sentAt     time.Time
	redelivery bool
	origin     Origin
	readings   int
}

// readingGate is the reading stage the harness's source is built with: it records the call
// and defers to readings, admitting when that is unset.
func (h *captureHarness) readingGate(_ string, tenant string, sentAt time.Time, redelivery bool, origin Origin, n int) bool {
	h.mu.Lock()
	h.readingCalls = append(h.readingCalls, readingCall{tenant, sentAt, redelivery, origin, n})
	gate := h.readings
	h.mu.Unlock()
	if gate == nil {
		return true
	}
	return gate("gw-test", tenant, sentAt, redelivery, origin, n)
}

// harnessWriter is the harness's inbound-events writer: every publish is answered at
// once with the harness's publishErr, on the submitting goroutine, which the source's
// one submitter makes a single goroutine.
type harnessWriter struct{ h *captureHarness }

func (w harnessWriter) Publish(_ context.Context, _ messaging.Message, done func(error)) {
	w.h.mu.Lock()
	err := w.h.publishErr
	if w.h.spendOnPublish && !errors.Is(err, messaging.ErrStreamBackpressure) {
		event := w.h.events[len(w.h.events)-1]
		if event.LiveReadingCredit != nil {
			if debitErr := event.LiveReadingCredit(); debitErr != nil {
				err = debitErr
			}
		}
	}
	w.h.mu.Unlock()
	done(err)
	w.h.mu.Lock()
	w.h.settles++
	w.h.mu.Unlock()
}
func (w harnessWriter) Fail(err error, done func(error)) { done(err) }
func (harnessWriter) Draining()                          {}
func (harnessWriter) Close()                             {}

// quiesce waits until n publishes have settled and every poison route they started has
// returned, so an assertion that something did NOT happen is taken after the code that
// could have done it ran, not before.
func (h *captureHarness) quiesce(t *testing.T, n int) {
	t.Helper()
	require.Eventually(t, func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.settles >= n
	}, 2*time.Second, time.Millisecond, "the publish was never settled")
	h.source.poison.running.Wait()
}

func newCaptureHarness(t *testing.T) *captureHarness {
	t.Helper()
	return newCaptureHarnessWith(t, nil)
}

// newCaptureHarnessWith builds the harness, letting configure act on the source BEFORE its
// pipeline starts (the workers copy their settings at that moment).
func newCaptureHarnessWith(t *testing.T, configure func(*GatewayJetStreamSource)) *captureHarness {
	t.Helper()
	h := &captureHarness{allowResult: true}
	h.source = NewGatewayJetStreamSource(nil, "gw-test", NewJsonDecoder(map[string]string{}),
		func(string, []byte) {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.received++
		},
		func(_ string, tenant string, event *model.UnresolvedEvent, payload interface{}, id string) (context.Context, messaging.Message, bool) {
			h.mu.Lock()
			event.Payload = payload // as main's inboundEventMessage does, so a test can marshal the event
			h.published++
			h.lastSeq = captureSeqOf(id)
			h.events = append(h.events, event)
			h.mu.Unlock()
			return core.WithTenant(context.Background(), tenant), messaging.Message{Value: []byte(event.Device)}, true
		},
		func(_ string, _ string, _ []byte, err error) error {
			h.mu.Lock()
			hold := h.failedHold
			h.mu.Unlock()
			if hold != nil {
				<-hold
			}
			h.mu.Lock()
			h.failedCalls++
			h.failedReasons = append(h.failedReasons, err)
			h.mu.Unlock()
			return h.failedErr
		},
		func(src string, tenant string, sentAt time.Time, redelivery bool, origin Origin) bool {
			h.mu.Lock()
			h.redeliveries = append(h.redeliveries, redelivery)
			h.mu.Unlock()
			if h.gate != nil {
				return h.gate(src, tenant, sentAt, redelivery, origin)
			}
			// 🔴 THE STUB HONOURS THE REDELIVERY EXEMPTION, because the real gate does.
			// allowResult models an exhausted rate ceiling, and the real meter admits a
			// redelivery without consulting the bucket at all. A stub that refused one
			// anyway would not be a stricter test — it would be a DIFFERENT gate, and
			// the test would measure the stub.
			if redelivery {
				return true
			}
			return h.allowResult
		}, h.readingGate, harnessMeter())

	// Start only the publish pipeline, through the code ExecuteStart runs; the read loop
	// is bypassed so tests drive handle directly with the exact message they mean to
	// exercise.
	h.source.SetWriter(harnessWriter{h})
	if configure != nil {
		configure(h.source)
	}
	h.source.startPipeline(2)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		require.True(t, h.source.stopPipeline(ctx), "the harness pipeline did not stop")
	})
	return h
}

func (h *captureHarness) counts() (published, failed, received int, seq uint64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.published, h.failedCalls, h.received, h.lastSeq
}

// publishedEvents returns every event handed to the publish callback so far.
func (h *captureHarness) publishedEvents() []*model.UnresolvedEvent {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]*model.UnresolvedEvent(nil), h.events...)
}

// flags returns the redelivery flag the source passed on each admission call.
func (h *captureHarness) flags() []bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]bool(nil), h.redeliveries...)
}

const captureSubject = "inst-1.acme.devices.sensor-001.events"

func capturedMsg(subject string, body string, numDelivered int, seq uint64, ack messaging.Acknowledger) messaging.Message {
	m := messaging.NewConsumedMessage(subject, []byte(body), numDelivered, nil, ack)
	m.StreamSeq = seq
	return m
}

// capturedMsgAt is capturedMsg with the broker append time the message would
// carry — the time the device SENT it, which is what admission is metered on.
func capturedMsgAt(subject string, body string, seq uint64, appendTime time.Time,
	ack messaging.Acknowledger) messaging.Message {
	m := capturedMsg(subject, body, 1, seq, ack)
	m.AppendTime = appendTime
	return m
}

// validEvent is the CANONICAL location body, and it is worth being pedantic about
// because the version it replaced was not valid at all.
//
// It used to put latitude/longitude/elevation at the ENVELOPE top level as JSON
// numbers. That is wrong twice over: coordinates belong under payload.entries[],
// and every field is a string (a bare number fails the whole decode). The old form
// decoded SUCCESSFULLY into a payload with zero entries, so every test below
// exercised transport, ack and redelivery semantics against a location event
// carrying no location — and would have kept passing if the entire coordinate
// path were deleted. The decoder now rejects it, which is what makes this fixture
// a specification rather than a decoration.
//
// It is dated two hours before the run, not on a fixed day: these messages are decoded at
// their real receipt time, and the platform refuses a reading more than 366 days older than
// that, so a fixed date would fail every test below a year after it was written.
var validEvent = `{"device":"sensor-001","eventType":"Location","occurredTime":"` + recentFixtureTime + `",` +
	`"payload":{"entries":[{"latitude":"33.74900000","longitude":"-84.38800000","elevation":"320.5"}]}}`

// recentFixtureTime is two hours before the test binary started, to the second: recent, and
// apart from the hour-old receipt times the tests below stamp, so a reported time and a
// receipt time cannot be mistaken for each other.
var recentFixtureTime = time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second).Format(time.RFC3339)

// reportedFixtureTime is recentFixtureTime as the instant validEvent reports.
func reportedFixtureTime(t *testing.T) time.Time {
	t.Helper()
	at, err := time.Parse(time.RFC3339, recentFixtureTime)
	require.NoError(t, err)
	return at.UTC()
}

// ============================ THE ACK TRAP ============================
//
// Every deliberate DROP must acknowledge the capture stream. Under the previous
// MQTT source these were bare returns and that was correct, because paho had
// already auto-acked before the callback ran. Consuming a durable stream inverts
// it: an unacked message is REDELIVERED, so a fail-closed drop that merely
// returns becomes an infinite redelivery loop — the same message, dropped for the
// same reason, forever, with nothing logged because each pass works as designed.
//
// This is the defect reviews walk past, because every one of these returns is
// individually and obviously correct. So it is asserted per drop reason, not once.
func TestEveryDeliberateDropAcknowledgesTheCaptureStream(t *testing.T) {
	cases := []struct {
		name    string
		subject string
		body    string
		setup   func(*captureHarness)
	}{
		{
			name:    "no parseable tenant in the subject",
			subject: "inst-1",
			body:    validEvent,
		},
		{
			name:    "tenant fails the token grammar",
			subject: "inst-1.not a valid tenant.devices.sensor-001.events",
			body:    validEvent,
		},
		{
			name:    "over the tenant ingest rate limit",
			subject: captureSubject,
			body:    validEvent,
			setup:   func(h *captureHarness) { h.allowResult = false },
		},
		{
			name:    "over the tenant ingest ceiling in readings",
			subject: captureSubject,
			body:    validEvent,
			setup: func(h *captureHarness) {
				h.readings = func(string, string, time.Time, bool, Origin, int) bool { return false }
			},
		},
		{
			name:    "payload cannot be decoded",
			subject: captureSubject,
			body:    `{"this is not": `,
		},
		{
			name:    "payload claims a device the transport did not authorize",
			subject: captureSubject,
			body: `{"device":"someone-else","eventType":"Location","occurredTime":"` + recentFixtureTime + `",` +
				`"payload":{"entries":[{"latitude":"33.74900000","longitude":"-84.38800000","elevation":"320.5"}]}}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newCaptureHarness(t)
			if tc.setup != nil {
				tc.setup(h)
			}
			ack := &recordingAck{}
			h.source.handle(capturedMsg(tc.subject, tc.body, 1, 7, ack))

			require.True(t, ack.settled(t),
				"the message was neither acked nor naked: it stays unacknowledged until AckWait "+
					"expires and is then redelivered, forever")
			acks := ack.counts()
			require.Equal(t, 1, acks,
				"a deliberate drop MUST ack; leaving it unacked redelivers the same message to be "+
					"dropped identically, forever, at fetch rate — the ACK TRAP")
		})
	}
}

// A message that IS wanted must not be acknowledged until the publish durably
// succeeded. Acking earlier is precisely the defect ADR-030 removes: the previous
// source acked from an in-memory channel, so anything in flight at SIGKILL was
// lost after the device had been told it was safe.
func TestASuccessfulPublishIsAckedAndCarriesTheCaptureSequence(t *testing.T) {
	h := newCaptureHarness(t)
	ack := &recordingAck{}
	h.source.handle(capturedMsg(captureSubject, validEvent, 1, 4242, ack))

	require.True(t, ack.settled(t), "message never settled")
	acks := ack.counts()
	require.Equal(t, 1, acks)

	published, failed, received, seq := h.counts()
	require.Equal(t, 1, published)
	require.Zero(t, failed)
	require.Equal(t, 1, received, "a message that clears the gate is counted as inbound exactly once")
	require.Equal(t, uint64(4242), seq,
		"the capture sequence must reach the publisher: it is the dedup id, and a zero one "+
			"silently disables dedup with every other test still green")
}

// A publish failure must NOT be acked — that is the whole point of consuming a
// durable stream. It must instead be left unacked so AckWait (60s) paces the retry,
// making MaxDeliver span five minutes rather than the ~1.4ms an immediate nak would
// burn (all five attempts arrive within one RTT each), which would exhaust the fuse
// INSIDE the very downstream outage the capture stream exists to ride out.
//
// The absence of a nak is now guaranteed structurally — the messaging layer exposes
// no Nak (ADR-030) — so what this test still owns is the other half: that a failed
// publish is NOT acked, i.e. never silently dropped.
func TestAPublishFailureIsLeftUnackedForAckWaitPacedRedelivery(t *testing.T) {
	h := newCaptureHarness(t)
	h.publishErr = errors.New("jetstream unavailable")
	ack := &recordingAck{}
	h.source.handle(capturedMsg(captureSubject, validEvent, 1, 9, ack))

	// Wait for the publish to settle, then assert nothing was acked.
	h.quiesce(t, 1)

	acks := ack.counts()
	require.Zero(t, acks,
		"acking a message whose publish FAILED discards it silently — the exact loss ADR-030 removes")
}

// After MaxDeliver attempts the message is poison, not unlucky. It must be routed
// to failed-decode and acked, or it is redelivered until the broker gives up and
// the diagnostic is lost with it — the drop trap one level down.
func TestAPoisonMessageIsDeadLetteredAndAckedAtMaxDeliver(t *testing.T) {
	h := newCaptureHarness(t)
	h.publishErr = errors.New("permanently unpublishable")
	ack := &recordingAck{}
	h.source.handle(capturedMsg(captureSubject, validEvent, messaging.MaxDeliver, 11, ack))

	require.True(t, ack.settled(t), "message never settled")
	acks := ack.counts()
	require.Equal(t, 1, acks, "a poison message must be acked once dead-lettered, or it redelivers forever")

	_, failed, _, _ := h.counts()
	require.Equal(t, 1, failed, "the payload must reach failed-decode before being acked, or it is lost silently")
}

func TestUnplacedCaptureIsHeldAtMaxDeliver(t *testing.T) {
	for _, unplaced := range []bool{true, false} {
		t.Run(fmt.Sprint(unplaced), func(t *testing.T) {
			counter := prometheus.NewCounter(prometheus.CounterOpts{Name: "placement_unavailable"})
			h := newCaptureHarnessWith(t, func(s *GatewayJetStreamSource) {
				s.UsePlacementUnavailableCounter(counter)
				s.UsePlacementCheck(func(string) error { return messaging.ErrUnplacedTenant })
				s.finalHoldBeat, s.finalHoldPoll = 5*time.Millisecond, 5*time.Millisecond
			})
			h.publishErr = errors.New("plain publish failure")
			if unplaced {
				h.publishErr = fmt.Errorf("forward: %w", messaging.ErrUnplacedTenant)
			}
			ack := &progressAck{}
			h.source.handle(capturedMsg(captureSubject, validEvent, messaging.MaxDeliver, 11, ack))
			h.quiesce(t, 1)
			_, failed, _, _ := h.counts()
			if unplaced {
				require.Eventually(t, func() bool { return ack.beats.Load() >= 3 }, time.Second, time.Millisecond)
				require.Zero(t, failed)
				require.Zero(t, ack.counts())
				require.Equal(t, 1.0, testutil.ToFloat64(counter))
			} else {
				require.Equal(t, 1, failed)
				require.Equal(t, 1, ack.counts())
				require.Zero(t, testutil.ToFloat64(counter))
			}
		})
	}
}

// If even the dead-letter route fails, the message must be left UNACKED. Losing
// it loudly later — when the broker's own MaxDeliver terminates it — beats
// discarding it silently now.
func TestAPoisonMessageIsNotAckedWhenDeadLetteringAlsoFails(t *testing.T) {
	h := newCaptureHarness(t)
	h.publishErr = errors.New("permanently unpublishable")
	h.failedErr = errors.New("failed-decode stream unavailable")
	ack := &recordingAck{}
	h.source.handle(capturedMsg(captureSubject, validEvent, messaging.MaxDeliver, 12, ack))

	// Wait for the route to have run; the assertion is that NOTHING was acked.
	h.quiesce(t, 1)
	_, failed, _, _ := h.counts()
	require.Equal(t, 1, failed, "dead-letter route was never attempted")
	acks := ack.counts()
	require.Zero(t, acks,
		"acking after the dead-letter route failed discards the payload with no record anywhere")
}

// A shed message must not be counted as inbound. The gate is metered before the
// arrival counter so a rate-limited message is not counted as both received and
// shed, matching the HTTP path.
func TestAShedMessageIsNotCountedAsInbound(t *testing.T) {
	h := newCaptureHarness(t)
	h.allowResult = false
	ack := &recordingAck{}
	h.source.handle(capturedMsg(captureSubject, validEvent, 1, 3, ack))

	require.True(t, ack.settled(t))
	published, _, received, _ := h.counts()
	require.Zero(t, received, "a shed message must not also be counted as an inbound arrival")
	require.Zero(t, published)
}

// The device token must come from the SUBJECT, since that is the broker-verified
// identity — a device is granted only its own subject — and it is what
// checkDeviceMatchesTransport compares the payload against.
func TestDeviceAndTenantAreDerivedFromTheCaptureSubject(t *testing.T) {
	require.Equal(t, "sensor-001", deviceFromSubject(captureSubject))
	tenant, ok := tenantFromSubject(captureSubject)
	require.True(t, ok)
	require.Equal(t, "acme", tenant)

	// Shapes that are not the device-events subject carry no device identity. "" means
	// "the transport carried none", not "no check needed".
	require.Empty(t, deviceFromSubject("inst-1.acme.inbound-events"))
	require.Empty(t, deviceFromSubject("inst-1.acme.device-commands.sensor-001"))
	require.Empty(t, deviceFromSubject("inst-1.acme.devices.sensor-001.telemetry"))
}

// The command-plane exclusion moved from a DENYLIST into the capture stream's own
// subject filter, and that is a strictly stronger guarantee: a denylist can only
// exclude what it has been told to name, and this one named two internal suffixes
// while staying silent about the rest — which is how the gateway came to
// re-ingest its own traffic and meter tenants twice.
//
// Asserting it against the real filter, rather than against a list, is what makes
// a newly-added internal subject covered automatically.
func TestCaptureStreamFilterCannotMatchInternalSubjects(t *testing.T) {
	filter := messaging.DeviceEventsWildcard("inst-1")
	require.Equal(t, "inst-1.*.devices.*.events", filter)

	for _, subject := range []string{
		"inst-1.acme.device-commands.sensor-001",
		"inst-1.acme.command-responses",
		"inst-1.acme.inbound-events",
		"inst-1.acme.failed-decode",
		"inst-1.acme.resolved-events",
		"inst-1.acme.connector-dispatch.dead",
	} {
		require.False(t, subjectMatchesFilter(filter, subject),
			"internal subject %q matches the capture filter; it would be ingested as device "+
				"telemetry and metered against the tenant", subject)
	}
	require.True(t, subjectMatchesFilter(filter, captureSubject),
		"the capture filter must match real device telemetry")
}

// subjectMatchesFilter implements NATS subject matching for the "*" wildcard,
// which is all the capture filter uses. It is a test-local check of OUR shape
// arithmetic; that the BROKER agrees is the job of the interop pin (slice I6).
func subjectMatchesFilter(filter, subject string) bool {
	f, s := splitSubject(filter), splitSubject(subject)
	if len(f) != len(s) {
		return false
	}
	for i := range f {
		if f[i] != "*" && f[i] != s[i] {
			return false
		}
	}
	return true
}

func splitSubject(s string) []string {
	out := []string{}
	start := 0
	for i := 0; i <= len(s); i++ {
		if i == len(s) || s[i] == '.' {
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	return out
}

// The read loop must exit on context cancellation rather than spinning, and must
// not treat cancellation as a message-level failure.
func TestReadLoopStopsOnContextCancellation(t *testing.T) {
	h := newCaptureHarness(t)
	reader := &blockingReader{}
	h.source.reader = reader

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { h.source.readLoop(ctx, make(chan struct{})); close(done) }()
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("read loop did not stop on context cancellation")
	}
}

// blockingReader returns only when its context is cancelled.
type blockingReader struct{}

func (r *blockingReader) ReadMessage(ctx context.Context) (messaging.Message, error) {
	<-ctx.Done()
	return messaging.Message{}, ctx.Err()
}

func (r *blockingReader) HandleResponse(error) {}

// ==================== DRAIN ADMISSION (ADR-030 I4) ====================
//
// These exercise the gate through a REAL core.TenantRateLimiter rather than a
// stubbed allow, because the defect I4 fixes is not in the gate's plumbing — the
// plumbing was always correct — but in WHICH CLOCK the bucket is fed. A stubbed
// gate cannot see the difference, which is exactly why the original design walked
// past it.

// backlogHarness wires the capture source to a real per-tenant limiter at the
// given ceiling, and reports how many messages the gate admitted.
func backlogHarness(t *testing.T, rps float64, burst int) *captureHarness {
	t.Helper()
	h := newCaptureHarness(t)
	limiter := core.NewTenantRateLimiter(core.StaticCeiling(rps, burst))
	h.gate = func(_ string, tenant string, sentAt time.Time, redelivery bool, _ Origin) bool {
		return limiter.AllowAt(tenant, sentAt)
	}
	return h
}

// frozenBacklogHarness freezes the limiter's clock so elapsed wall time cannot
// earn tokens. At 100/s, a 1000-message loop accrues one token per 10ms; on a
// loaded host or under -race it can earn more than the 2 spare tokens the old
// bound allowed, failing for reasons unrelated to the metering behaviour.
func frozenBacklogHarness(t *testing.T, rps float64, burst int) *captureHarness {
	t.Helper()
	frozen := time.Now()
	h := newCaptureHarness(t)
	limiter := core.NewTenantRateLimiter(core.StaticCeiling(rps, burst),
		core.WithClock(func() time.Time { return frozen }))
	h.gate = func(_ string, tenant string, sentAt time.Time, _ bool, _ Origin) bool {
		return limiter.AllowAt(tenant, sentAt)
	}
	return h
}

// drain feeds count messages whose send times are `spacing` apart ending an hour
// ago — a backlog that accumulated during an outage and is now arriving all at
// once — and returns how many the gate admitted.
func drain(t *testing.T, h *captureHarness, count int, spacing time.Duration) int {
	t.Helper()
	base := time.Now().Add(-time.Hour)
	for i := 0; i < count; i++ {
		h.source.handle(capturedMsgAt(captureSubject, validEvent, uint64(i+1),
			base.Add(time.Duration(i)*spacing), &recordingAck{}))
	}
	_, _, received, _ := h.counts()
	return received
}

// THE I4 PROPERTY: a tenant who sent at or below their ceiling loses nothing to
// the gate, no matter how far behind the drain is.
//
// This is the whole point of the capture stream. The broker PUBACKed every one of
// these messages — it told the device they were safe — so shedding them on the way
// back up would make the durability guarantee false in exactly the situation the
// guarantee exists for. Metered on ARRIVAL all 1000 land in the same instant and
// ~990 are shed; metered on SEND time they replay against the timeline the tenant
// actually produced them on.
//
// Mutation-checked: reverting AllowAt to Allow (metering at now) drops this from
// 1000 to 10 — the burst and nothing else.
func TestRecoveredBacklogAtTheCeilingIsAdmittedInFull(t *testing.T) {
	const count = 1000
	h := backlogHarness(t, 100, 10)

	// Exactly the ceiling: 100/s == one message every 10ms.
	admitted := drain(t, h, count, 10*time.Millisecond)

	require.Equal(t, count, admitted,
		"a compliant tenant's recovered backlog must not be shed; the broker already PUBACKed it")
}

// THE COUNTERWEIGHT, and the reason this slice gives nothing away.
//
// Admitting the backlog would be trivial to achieve by weakening the gate, and a
// test suite that only pinned the property above would be satisfied by exactly
// that mistake. So: the same drain, from a tenant who genuinely sent at 10x their
// ceiling, must still be shed — and shed by the amount the LIVE path would have
// shed, not merely by some amount. A tenant cannot buy extra throughput by
// arranging to be replayed.
func TestRecoveredBacklogAboveTheCeilingIsStillShed(t *testing.T) {
	const count = 1000
	const rps, burst = 100.0, 10

	// 10x the ceiling: 1000/s == one message every 1ms.
	const spacing = time.Millisecond
	drained := drain(t, backlogHarness(t, rps, burst), count, spacing)

	// What the same traffic costs live: the burst, plus the ceiling applied across
	// the span the messages were actually sent over. That span is (count-1)*spacing,
	// not count*spacing — the first message is sent at the start of the window and
	// accrues nothing. Derived rather than hardcoded, so this stays a statement about
	// the ceiling instead of a number tuned until it matched.
	span := time.Duration(count-1) * spacing
	wantLive := burst + int(rps*span.Seconds())
	require.InDelta(t, wantLive, drained, 1,
		"an over-ceiling backlog must be shed to the same volume the live path would admit")
	require.Less(t, drained, count/2, "an over-ceiling tenant must not be admitted wholesale")
}

// A message with no broker metadata (AppendTime zero) must degrade to metering at
// now — the pre-I4 behaviour — rather than to unmetered. Getting this backwards
// would turn a metadata gap into a free pass past the tenant's ceiling.
// The clock is frozen because a wall-clock loop earns one token per 10ms at
// 100/s, and the old bound had about 20ms of slack. Treating zero append time as
// unmetered would still admit all 1000 messages, so this test still discriminates.
func TestCapturedMessageWithNoAppendTimeIsStillMetered(t *testing.T) {
	// See frozenBacklogHarness for why elapsed wall time must not earn tokens.
	h := frozenBacklogHarness(t, 100, 10)

	for i := 0; i < 1000; i++ {
		h.source.handle(capturedMsgAt(captureSubject, validEvent, uint64(i+1),
			time.Time{}, &recordingAck{}))
	}
	_, _, admitted, _ := h.counts()

	require.LessOrEqual(t, admitted, 10,
		"a message with no send time must meter at now, not bypass the ceiling")
}

// A broker whose clock runs fast must not be able to mint tokens by stamping
// messages as sent in the future. The send time is clamped to now, so a future
// append time buys at most the burst that was already available.
func TestFutureAppendTimeCannotMintTokens(t *testing.T) {
	// See frozenBacklogHarness for why elapsed wall time must not earn tokens.
	h := frozenBacklogHarness(t, 100, 10)

	// ADVANCING through the future, not a constant future time. A constant one
	// accrues nothing after the first call with or without the clamp, so it cannot
	// distinguish the two implementations — this test used one and passed against a
	// build with the clamp deleted.
	future := time.Now().Add(24 * time.Hour)
	for i := 0; i < 1000; i++ {
		h.source.handle(capturedMsgAt(captureSubject, validEvent, uint64(i+1),
			future.Add(time.Duration(i)*time.Second), &recordingAck{}))
	}
	_, _, admitted, _ := h.counts()

	require.LessOrEqual(t, admitted, 10,
		"a future send time must be clamped to now, not accrue a day's worth of tokens")
}

// Starting the source without a capture reader must fail startup with a message
// that names the problem, rather than segfaulting the process.
//
// This is a REGRESSION PIN, and the regression it pins shipped. The reader used to
// be a constructor argument, so the service passed a package-level variable that
// is not populated until a later lifecycle phase — it was always nil — and the
// source looked correctly wired right up until the read loop dereferenced it on a
// goroutine and killed the pod with a bare SIGSEGV on its first startup.
//
// Every unit test passed throughout, because the tests drive handle() directly and
// never run the read loop, and the wiring itself lives in main.go, which no test
// runs. So this asserts the one thing that was actually checkable: that the source
// refuses to start unwired, at the point of consumption.
func TestStartingWithoutACaptureReaderFailsLoudly(t *testing.T) {
	source := NewGatewayJetStreamSource(nil, "gw-unwired", NewJsonDecoder(map[string]string{}),
		func(string, []byte) {},
		func(string, string, *model.UnresolvedEvent, interface{}, string) (context.Context, messaging.Message, bool) {
			return nil, messaging.Message{}, false
		},
		func(string, string, []byte, error) error { return nil },
		nil, admitAllReadings, nil)
	// The writer IS wired, so the refusal this reaches is the reader's, whichever order
	// the two checks run in.
	source.SetWriter(harnessWriter{&captureHarness{}})

	// Driven through the real lifecycle, in the order the service uses it: sources
	// are Initialized in one phase and Started in a later one, and it is exactly
	// that gap the reader has to be supplied across.
	ctx := context.Background()
	require.NoError(t, source.Initialize(ctx))

	err := source.Start(ctx)

	require.Error(t, err, "an unwired source started successfully; the nil reader would panic the read loop")
	require.Contains(t, err.Error(), "without a capture-stream reader",
		"the error must name the missing dependency: a bare nil-deref names neither the source nor the reader")
}

// A REDELIVERY MUST NOT BE RE-METERED. Admission was paid on the first delivery;
// charging it again turns a transient downstream failure into permanent loss.
//
// The sequence this pins: a message is admitted, its publish to inbound-events
// fails transiently, the settler correctly leaves it UNACKED, and 60s later the
// broker redelivers it. If the gate meters it a second time it can be shed — and a
// shed message is ack-DROPPED, so telemetry the broker already PUBACKed is gone.
// The window where this bites is exactly the one the capture stream exists for: a
// post-outage drain runs the tenant's bucket at the ceiling, so the redelivery of a
// failed publish arrives precisely when there is no token to pay with.
//
// It also removes the only way a non-monotonic send time can reach the backlog
// limiter. Stream order is monotonic in AppendTime; DELIVERY order is not, because
// a redelivery carries an older AppendTime than messages already admitted. Feeding
// that to the bucket rewinds its mark and re-accrues on the next forward jump —
// the same minting the two-limiter split was introduced to close.
// 🔴 WHERE THIS TEST'S SUBJECT MOVED TO, AND WHY. The exemption used to be a
// condition on this source's own call site. It is now a flag the source PASSES, and
// the meter honours it — because the call site skipped the whole admission gate, and
// so also skipped the tenant-deleted refusal composed in front of it once that
// arrived. See RateGate's doc.
//
// So this test now pins two things that are still this source's job: that a
// redelivery is REPORTED as one, and that it still reaches the publisher. The
// exemption itself is pinned against a real limiter in TestARedeliveryIsNotMetered.
func TestARedeliveryIsNotMeteredASecondTime(t *testing.T) {
	h := newCaptureHarness(t)
	// The gate refuses everything it meters: the tenant's bucket is empty, mid-drain.
	h.allowResult = false

	ack := &recordingAck{}
	// NumDelivered 2 => the broker is redelivering; admission was paid on delivery 1.
	h.source.handle(capturedMsg(captureSubject, validEvent, 2, 99, ack))

	require.True(t, ack.settled(t), "message never settled")
	require.Equal(t, []bool{true}, h.flags(),
		"the source must tell the gate this is a redelivery; if it reports a first "+
			"delivery the meter charges it again")
	published, _, _, _ := h.counts()
	require.Equal(t, 1, published,
		"a redelivery was re-metered and shed; it had already been admitted, so this is "+
			"permanent loss of a message the broker PUBACKed — the at-least-once hole")

	acks := ack.counts()
	require.Equal(t, 1, acks, "a successfully republished redelivery must be acked")
}

// 🔴 THE REFUSAL THAT THE OLD CALL-SITE SKIP SILENTLY DISABLED. A redelivery must
// still be consulted against the gate, so a tenant deleted between delivery 1 and the
// retry has that retry refused rather than written into a purge already in progress.
//
// It drives the REAL composed gate rather than the harness stub, because the stub is
// the thing the old code's behaviour was hidden behind: a stub that answers on its own
// cannot show that the lifecycle layer was reached.
func TestADeletedTenantsRedeliveryIsStillRefused(t *testing.T) {
	h := newCaptureHarness(t)
	h.gate = RefuseDeletedTenants(
		func(tenant string) bool { return true }, // this tenant has been deleted
		NewRateGate(core.NewTenantRateLimiter(core.StaticCeiling(1000, 1000)),
			core.NewTenantRateLimiter(core.StaticCeiling(1000, 1000)),
			core.NewTenantRateLimiter(core.StaticCeiling(1000, 1000)),
			core.NewTenantRateLimiter(core.StaticCeiling(1000, 1000)), nil),
		nil)

	ack := &recordingAck{}
	h.source.handle(capturedMsg(captureSubject, validEvent, 2, 99, ack))

	require.True(t, ack.settled(t), "message never settled")
	published, _, _, _ := h.counts()
	require.Zero(t, published,
		"a deleted tenant's redelivery was admitted — the purge is sweeping underneath it")
	require.Equal(t, 1, ack.counts(), "a refused message is a deliberate drop and must ack")
}

// The counterweight to the test above: with the tenant LIVE, the same redelivery
// through the same real gate is admitted. Without this, refusing everything would
// satisfy the case above and stop the capture source entirely.
func TestALiveTenantsRedeliveryIsStillAdmitted(t *testing.T) {
	h := newCaptureHarness(t)
	h.gate = RefuseDeletedTenants(
		func(tenant string) bool { return false }, // live
		NewRateGate(core.NewTenantRateLimiter(core.StaticCeiling(1000, 1000)),
			core.NewTenantRateLimiter(core.StaticCeiling(1000, 1000)),
			core.NewTenantRateLimiter(core.StaticCeiling(1000, 1000)),
			core.NewTenantRateLimiter(core.StaticCeiling(1000, 1000)), nil),
		nil)

	ack := &recordingAck{}
	h.source.handle(capturedMsg(captureSubject, validEvent, 2, 99, ack))

	require.True(t, ack.settled(t), "message never settled")
	published, _, _, _ := h.counts()
	require.Equal(t, 1, published, "a live tenant's redelivery must still be published")
}

// 🔴 A MESSAGE WITH NO DELIVERY COUNT IS A FIRST DELIVERY, NOT A REDELIVERY.
//
// The broker reports NumDelivered as 0 when consumer metadata is unavailable, and the
// predicate on the admission call has to read that as "meter it" — the degrade
// direction this source commits to everywhere else is over-shedding, never unmetered.
//
// This exists because `!= 1` survived as a mutant: it reads as an equally plausible
// "not the first delivery" to anyone editing the line later, and under it a
// metadata-less message flags as a redelivery and is admitted UNMETERED, straight past
// the tenant's ingest ceiling. Nothing else in the suite drives handle with 0, so
// nothing else can tell the two predicates apart.
func TestAMessageWithNoDeliveryCountIsMetered(t *testing.T) {
	h := newCaptureHarness(t)
	h.allowResult = false

	ack := &recordingAck{}
	h.source.handle(capturedMsg(captureSubject, validEvent, 0, 101, ack))

	require.True(t, ack.settled(t), "message never settled")
	require.Equal(t, []bool{false}, h.flags(),
		"a message whose delivery count is unavailable must be reported as a FIRST "+
			"delivery; reported as a redelivery it is exempt from the ceiling entirely")
	published, _, _, _ := h.counts()
	require.Zero(t, published, "an unmetered admission got past the tenant's ingest ceiling")
}

// The counterweight: a FIRST delivery is still metered. Without this, "skip the
// gate on redelivery" could be implemented as "skip the gate", and the ADR-023
// ceiling would be unenforced with every rate-limit test still passing.
func TestAFirstDeliveryIsStillMetered(t *testing.T) {
	h := newCaptureHarness(t)
	h.allowResult = false

	ack := &recordingAck{}
	h.source.handle(capturedMsg(captureSubject, validEvent, 1, 100, ack))

	require.True(t, ack.settled(t), "message never settled")
	published, _, _, _ := h.counts()
	require.Zero(t, published, "a first delivery over the ceiling must be shed, not admitted")
	acks := ack.counts()
	require.Equal(t, 1, acks, "a shed message is a deliberate drop and must ack")
}

// A capture-stream message is device-originated, so a traceparent in its headers is untrusted: the
// ingest span is a new local root that LINKS to it, never adopts its trace id, sampled flag or
// tracestate.
func TestCaptureTraceContextIsLinkedNeverAdopted(t *testing.T) {
	const remoteTrace = "0af7651916cd43dd8448eb211c80319c"
	headers := map[string]string{
		"traceparent": "00-" + remoteTrace + "-b7ad6b7169203331-01",
		"tracestate":  "vendor=" + strings.Repeat("x", 200),
	}
	run := func(t *testing.T, sampler sdktrace.Sampler) (trace.SpanContext, []sdktrace.ReadOnlySpan) {
		exporter := tracetest.NewInMemoryExporter()
		tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter), sdktrace.WithSampler(sampler))
		t.Cleanup(tracing.Install(tp))
		h := newCaptureHarness(t)
		ack := &recordingAck{}
		m := capturedMsg(captureSubject, validEvent, 1, 77, ack)
		m.Headers = headers
		// Guard the fixture: the tracestate must be valid, so extraction keeps it and only the edge drops it.
		remote := trace.SpanContextFromContext(m.TraceContext())
		require.True(t, remote.IsSampled() && remote.TraceState().Len() == 1, "fixture traceparent/tracestate must parse")
		h.source.handle(m)
		require.True(t, ack.settled(t), "message never settled")
		events := h.publishedEvents()
		require.Len(t, events, 1)
		require.NotNil(t, events[0].TraceContext)
		// The ingest span ends just after the message settles.
		if _, ok := sampler.(interface{ Description() string }); ok && sampler.Description() == sdktrace.AlwaysSample().Description() {
			require.Eventually(t, func() bool { return len(exporter.GetSpans()) == 1 }, 5*time.Second, 5*time.Millisecond)
		}
		return trace.SpanContextFromContext(events[0].TraceContext), exporter.GetSpans().Snapshots()
	}

	t.Run("ratio 0 records nothing and adopts nothing", func(t *testing.T) {
		sc, spans := run(t, sdktrace.ParentBased(sdktrace.TraceIDRatioBased(0)))
		require.False(t, sc.IsSampled(), "a device chose sampling")
		require.NotEqual(t, remoteTrace, sc.TraceID().String(), "the device's trace id was adopted")
		require.Zero(t, sc.TraceState().Len(), "the device's tracestate was propagated")
		require.Empty(t, spans)
	})
	t.Run("ratio 1 is a root span with one link", func(t *testing.T) {
		sc, spans := run(t, sdktrace.AlwaysSample())
		require.NotEqual(t, remoteTrace, sc.TraceID().String())
		require.Zero(t, sc.TraceState().Len())
		require.Len(t, spans, 1)
		require.False(t, spans[0].Parent().IsValid(), "the ingest span must be a new root")
		require.Len(t, spans[0].Links(), 1)
		require.Equal(t, remoteTrace, spans[0].Links()[0].SpanContext.TraceID().String())
		require.Zero(t, spans[0].Links()[0].SpanContext.TraceState().Len())
	})
}

// With tracing off the capture path attaches nothing: no span, no trace context on the event.
func TestCaptureTracingDisabledLeavesTheEventUntraced(t *testing.T) {
	h := newCaptureHarness(t)
	ack := &recordingAck{}
	m := capturedMsg(captureSubject, validEvent, 1, 78, ack)
	m.Headers = map[string]string{"traceparent": "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01"}
	h.source.handle(m)
	require.True(t, ack.settled(t), "message never settled")
	events := h.publishedEvents()
	require.Len(t, events, 1)
	require.Nil(t, events[0].TraceContext)
}

// progressAck is a recordingAck that also counts InProgress, the beat that keeps a held
// delivery from expiring.
type progressAck struct {
	recordingAck
	beats atomic.Int64
}

func (a *progressAck) InProgress() error {
	a.beats.Add(1)
	return nil
}

// 🔴 A FINAL delivery refused for placement cannot be redelivered: the broker's MaxDeliver is
// spent, so leaving it unacked hands it to the max-delivery recorder, which letters the capture
// WITHOUT its payload and removes it from the work queue. Placement is not about the message,
// so it is HELD instead: kept alive with InProgress while placement is unavailable, and run
// again in-process once placement is back, then acked on a durable publish. Never sent to
// failed-decode.
func TestFinalDeliveryRefusedForPlacementIsHeldAndRecovered(t *testing.T) {
	var placed atomic.Bool
	h := newCaptureHarnessWith(t, func(s *GatewayJetStreamSource) {
		s.UsePlacementCheck(func(tenant string) error {
			if tenant != "acme" {
				return fmt.Errorf("unexpected tenant %q", tenant)
			}
			if !placed.Load() {
				return fmt.Errorf("check: %w", messaging.ErrUnplacedTenant)
			}
			return nil
		})
		s.finalHoldBeat, s.finalHoldPoll = 5*time.Millisecond, 5*time.Millisecond
	})
	h.mu.Lock()
	h.publishErr = fmt.Errorf("forward: %w", messaging.ErrUnplacedTenant)
	h.mu.Unlock()
	ack := &progressAck{}
	h.source.handle(capturedMsg(captureSubject, validEvent, messaging.MaxDeliver, 21, ack))
	h.quiesce(t, 1)

	// Held: beaten, not acked, not routed to failed-decode, while placement stays unavailable.
	require.Eventually(t, func() bool { return ack.beats.Load() >= 3 }, 2*time.Second, time.Millisecond,
		"a held final delivery must be kept alive with InProgress, or the broker exhausts it")
	_, failed, _, _ := h.counts()
	require.Zero(t, failed, "a placement refusal is not poison")
	require.Zero(t, ack.counts(), "nothing was stored, so nothing may be acked")

	// Placement comes back: the message is run again and acked once its publish lands.
	h.mu.Lock()
	h.publishErr = nil
	h.mu.Unlock()
	placed.Store(true)
	require.Eventually(t, func() bool { return ack.counts() == 1 }, 2*time.Second, time.Millisecond,
		"a held final delivery must be recovered once placement is available")
	_, failed, _, _ = h.counts()
	require.Zero(t, failed)
	beats := ack.beats.Load()
	time.Sleep(30 * time.Millisecond)
	require.Equal(t, beats, ack.beats.Load(), "a recovered message is no longer beaten")
	require.Equal(t, 1, ack.counts(), "acked exactly once")
}

func TestCaptureWithoutMountedCapabilitySettlesOnFirstDelivery(t *testing.T) {
	h := newCaptureHarnessWith(t, func(src *GatewayJetStreamSource) {
		src.UseLiveReadingCredits(func(string, string, int) error {
			return readingquota.ErrPermission
		}, nil)
	})
	h.mu.Lock()
	h.spendOnPublish = true
	h.mu.Unlock()
	ack := &recordingAck{}
	h.source.handle(capturedMsgAt(captureSubject, measurementWith(""), 42, time.Now(), ack))
	h.quiesce(t, 1)
	require.Eventually(t, func() bool { return ack.counts() == 1 }, time.Second, time.Millisecond,
		"the first delivery must be acknowledged after its durable terminal route")
	_, failed, _, _ := h.counts()
	require.Equal(t, 1, failed)
}

func TestCaptureRedeliverySpendsOnlyWhenThePriorAttemptDidNot(t *testing.T) {
	for _, first := range []struct {
		name   string
		err    error
		credit bool
		spent  int
	}{
		{"credit refusal", nil, false, 0},
		{"stream backpressure", messaging.ErrStreamBackpressure, true, 0},
		{"ambiguous send", errors.New("ack lost"), true, 1},
	} {
		t.Run(first.name, func(t *testing.T) {
			allowed, spent := first.credit, 0
			h := newCaptureHarnessWith(t, func(src *GatewayJetStreamSource) {
				src.UseLiveReadingCredits(func(string, string, int) error {
					if !allowed {
						return messaging.ErrLiveReadingCredit
					}
					spent++
					return nil
				}, nil)
			})
			h.mu.Lock()
			h.spendOnPublish = true
			h.publishErr = first.err
			h.mu.Unlock()
			at := time.Now()
			ack := &recordingAck{}
			msg := capturedMsgAt(captureSubject, measurementWith(""), 42, at, ack)
			h.source.handle(msg)
			h.quiesce(t, 1)
			require.Zero(t, ack.counts())
			require.Equal(t, first.spent, spent)

			h.mu.Lock()
			h.publishErr = nil
			allowed = true
			h.mu.Unlock()
			msg.NumDelivered = 2
			h.source.handle(msg)
			h.quiesce(t, 2)
			require.Equal(t, 1, ack.counts())
			require.Equal(t, 1, spent)
		})
	}
}

// The receipt time is the broker's, never when the message is processed (the append time here is
// long past). A forwarded copy was received when the forwarder says it was accepted, not when the forwarder
// wrote it: a reading of a replaced unit that waited in a backlog must not look newer than the
// swap. Only an earlier time counts.
func TestAForwardedCopyIsReceivedWhenItWasFirstAccepted(t *testing.T) {
	wrote := time.Date(2026, 4, 1, 12, 2, 0, 0, time.UTC)
	for name, c := range map[string]struct {
		stated string
		want   time.Time
	}{
		"waited two minutes":  {wrote.Add(-2 * time.Minute).Format(time.RFC3339Nano), wrote.Add(-2 * time.Minute)},
		"states a later time": {wrote.Add(time.Hour).Format(time.RFC3339Nano), wrote},
		"unreadable":          {"soon", wrote},
		"delayed in the stream, read at its append time": {"", wrote},
	} {
		t.Run(name, func(t *testing.T) {
			h := newCaptureHarness(t)
			ack := &recordingAck{}
			m := capturedMsgAt(hotSubject, validEvent, 1, wrote, ack)
			if c.stated != "" {
				m.Headers = map[string]string{messaging.HeaderDeviceAcceptedAt: c.stated}
			}
			h.source.handle(m)
			require.True(t, ack.settled(t))
			h.mu.Lock()
			defer h.mu.Unlock()
			require.Len(t, h.events, 1)
			require.True(t, c.want.Equal(h.events[0].ProcessedTime), "ProcessedTime %s, want %s", h.events[0].ProcessedTime, c.want)
		})
	}
}
