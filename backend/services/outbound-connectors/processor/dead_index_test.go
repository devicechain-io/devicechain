// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/deadletter"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
)

// testProducer is the service's dead-letter producer over a Microservice literal: its counter is
// built unregistered, so any number of consumers can be built in one test binary.
func testProducer() *deadletter.Producer {
	return deadletter.NewProducer(&core.Microservice{FunctionalArea: "outbound-connectors"})
}

// registeredProducer is the producer over a Microservice with a registry, for a test that reads
// the loss counter back by the name it EXPORTS under — the name the alert selects on.
func registeredProducer() (*deadletter.Producer, *prometheus.Registry) {
	ms := &core.Microservice{InstanceId: "test", FunctionalArea: "outbound-connectors"}
	reg := prometheus.NewRegistry()
	ms.UseMetricsRegistry(reg)
	return deadletter.NewProducer(ms), reg
}

const connectorsLost = "devicechain_outboundconnectors_dead_letter_lost_total"

type recoveringDeadWriter struct {
	fakeWriter
	ack         *countingAcker
	attempts    int
	acksAtWrite int
}

func (w *recoveringDeadWriter) WriteMessages(ctx context.Context, msgs ...messaging.Message) error {
	w.attempts++
	if w.attempts <= 2 {
		return context.DeadlineExceeded
	}
	w.acksAtWrite = w.ack.n
	return w.fakeWriter.WriteMessages(ctx, msgs...)
}

func TestFinalDeliveryRetriesDeadLetterWriteBeforeAck(t *testing.T) {
	producer, reg := registeredProducer()
	ack := &countingAcker{}
	dead := &recoveringDeadWriter{ack: ack}
	e := NewExecutor(NewSecretResolver(&fakeSecretStore{}), nil, loopbackGuard(), 5*time.Second)
	c := NewDispatchConsumer(&fakeReader{}, dead, nil, producer, e, nil, 5*time.Second, nil, 1,
		nil, core.NewReadPacer(nil, "test"))
	msg := messaging.NewConsumedMessage(dispatchSubject, []byte("{ \"kind\": \"httpCall\" }\n"), messaging.MaxDeliver, nil, ack)

	c.deadLetter(core.WithTenant(context.Background(), "acme"), msg, "rule-7", "httpCall", outcomeDead)

	require.Equal(t, 3, dead.attempts)
	copies := dead.written()
	require.Len(t, copies, 1)
	require.Equal(t, msg.Value, copies[0].Value)
	require.Zero(t, dead.acksAtWrite, "the source was acked before the copy was stored")
	require.Equal(t, 1, ack.n)
	require.Zero(t, gatheredCounter(t, reg, connectorsLost))
}

// gatheredCounter reads a plain counter off reg by its full exported name.
func gatheredCounter(t *testing.T, reg *prometheus.Registry, name string) float64 {
	t.Helper()
	families, err := reg.Gather()
	if err != nil {
		t.Fatalf("gathering the registry: %v", err)
	}
	for _, f := range families {
		if f.GetName() == name {
			return f.GetMetric()[0].GetCounter().GetValue()
		}
	}
	t.Fatalf("the registry exports no %s", name)
	return 0
}

// newIndexingConsumer builds a consumer wired to both terminal writers, so a give-up can be observed
// on this service's own subject AND in the platform's dead-letter list.
func newIndexingConsumer(dead, index messaging.MessageWriter) *DispatchConsumer {
	e := NewExecutor(NewSecretResolver(&fakeSecretStore{}), nil, loopbackGuard(), 5*time.Second)
	return NewDispatchConsumer(&fakeReader{}, dead, index, testProducer(), e, nil, 5*time.Second, nil, 1, nil, core.NewReadPacer(nil, "test"))
}

// withDispatchOrigin makes msg attributable the way the connector-dispatch durable reader does:
// the index entry's kind and dedup id are derived from it (deadletter.Sink.WriteFor).
func withDispatchOrigin(msg messaging.Message, seq uint64) messaging.Message {
	return msg.WithOrigin(messaging.Origin{Suffix: streams.ConnectorDispatch,
		Stream: "inst_connector-dispatch", Consumer: "inst_outbound-connectors_connector-dispatch", Seq: seq})
}

func indexEnvelope(t *testing.T, w *fakeWriter) deadletter.Envelope {
	t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.messages) != 1 {
		t.Fatalf("index writer saw %d messages, want exactly 1", len(w.messages))
	}
	e, err := deadletter.Unmarshal(w.messages[0].Value)
	if err != nil {
		t.Fatalf("index entry is not a dead-letter envelope: %v", err)
	}
	return e
}

// 🔴 THE GAP: a dispatch written to connector-dispatch.dead was invisible to the operator surface,
// because that subject has no reader and no store. This asserts the give-up now also lands in the
// platform's one list.
func TestGiveUpIsIndexedOnThePlatformDeadLetterStream(t *testing.T) {
	dead, index := &fakeWriter{}, &fakeWriter{}
	c := newIndexingConsumer(dead, index)
	tctx := core.WithTenant(context.Background(), "tenant-a")
	msg := withDispatchOrigin(messaging.Message{
		Subject: messaging.ScopedSubject("inst", "tenant-a", "connector-dispatch"),
		Value:   []byte(`{"kind":"httpCall"}`), NumDelivered: messaging.MaxDeliver, StreamSeq: 41,
	}.WithCorrelationID("corr-9"), 41)

	c.deadLetter(tctx, msg, "rule-7", "httpCall", outcomeDead)

	dead.mu.Lock()
	verbatim := len(dead.messages)
	dead.mu.Unlock()
	if verbatim != 1 {
		t.Fatalf("the verbatim terminal write did not happen (%d messages); the index must never "+
			"displace it", verbatim)
	}
	e := indexEnvelope(t, index)
	if e.Kind != deadletter.KindConnectorDispatch {
		t.Fatalf("index kind = %q, want %q", e.Kind, deadletter.KindConnectorDispatch)
	}
	if e.Source != "outbound-connectors" {
		t.Fatalf("index source = %q, want %q", e.Source, "outbound-connectors")
	}
	// 🔑 SUBJECT AND SEQUENCE ARE THE ORIGINAL'S COORDINATES ON THE SOURCE STREAM — the consumed
	// message's own — and NOT the copy's on connector-dispatch.dead, whose position nothing here
	// can know (the write returns no PubAck). Losing them turns the index entry into a note that
	// something failed with no way to find what.
	if e.Subject != msg.Subject || e.Sequence != msg.StreamSeq {
		t.Fatalf("index locates the original at %q/%d, want %q/%d",
			e.Subject, e.Sequence, msg.Subject, msg.StreamSeq)
	}
	// 🔴 AND THE JOIN ONTO THE DEAD SUBJECT IS THE CORRELATION, which is the only field the
	// verbatim copy and this record share. Without it the copy is unfindable: an operator reading
	// subject/sequence as the copy's address lands on a different message.
	if e.Correlation != "corr-9" {
		t.Fatalf("index correlation = %q, want %q — it is what joins this record to the verbatim "+
			"copy on the dead subject", e.Correlation, "corr-9")
	}
	// ...and the verbatim copy really does carry the same id, or the join has one end only.
	dead.mu.Lock()
	copied := dead.messages[0].CorrelationID()
	dead.mu.Unlock()
	if copied != "corr-9" {
		t.Fatalf("the verbatim copy carries correlation %q, want %q; without it the index entry "+
			"names a message that cannot be found on the dead subject", copied, "corr-9")
	}
	// 🔑 BOTH CARRY THE ID THE PLATFORM'S MAX-DELIVERY RECORDER DERIVES FOR THIS DELIVERY, so a
	// give-up this arm records after overrunning its ack window — when the recorder has already
	// written the copy and the index entry — is stored once on each stream, not twice.
	const originID = "mdl.inst_connector-dispatch.inst_outbound-connectors_connector-dispatch.41"
	dead.mu.Lock()
	copyID := dead.messages[0].DedupID
	dead.mu.Unlock()
	index.mu.Lock()
	indexID := index.messages[0].DedupID
	index.mu.Unlock()
	if copyID != originID || indexID != originID {
		t.Fatalf("dedup ids: copy %q, index %q; want both %q", copyID, indexID, originID)
	}
	// 🔑 THE REFERENCE IDENTIFIES THE WORK WITHIN ITS KIND, which for a connector dispatch
	// is the rule that drove it — the thing an operator can act on. The action alone would
	// be a category rather than an identifier, and every give-up would look the same in
	// the list.
	if e.Reference != "rule-7" {
		t.Fatalf("index reference = %q, want the rule that drove the dispatch", e.Reference)
	}
	if len(e.Payload) != 0 {
		t.Fatal("the index entry carried the request body; the verbatim copy is already durable on " +
			"the connector-dispatch dead subject, and storing it twice doubles this path's retention")
	}
	// The tenant is what scopes the subject the index is written to; without it the real writer
	// refuses, fail-closed.
	index.mu.Lock()
	tenant := index.tenants[0]
	index.mu.Unlock()
	if tenant != "tenant-a" {
		t.Fatalf("index written under tenant %q, want tenant-a", tenant)
	}
}

// 🔑 A SHED DISPATCH IS NOT A FAILURE, and the reason vocabulary has to say so. Reported as
// "exhausted" it sends an operator to inspect a healthy destination; as "unprocessable" it calls
// replayable work poison.
func TestIndexReasonDistinguishesAShedFromAFailure(t *testing.T) {
	for outcome, want := range map[string]deadletter.Reason{
		outcomeDead:        deadletter.ReasonExhausted,
		outcomeRateLimited: deadletter.ReasonShed,
		outcomeUnsupported: deadletter.ReasonUnprocessable,
		outcomeInvalid:     deadletter.ReasonUnprocessable,
		outcomeBlocked:     deadletter.ReasonUnprocessable,
	} {
		if got := indexReasonFor(outcome); got != want {
			t.Errorf("indexReasonFor(%q) = %q, want %q", outcome, got, want)
		}
	}
}

// 🔴 ReasonExhausted IS NOT A NEUTRAL VALUE. It is the one reason for which
// deadletter.Reason.WorkWasAttempted answers true, which is what tells a consumer of the platform
// dead-letter list that it may SETTLE state on the letter. So mapping an outcome onto it is a claim
// that this service attempted the send and lost it, and every outcome here has to earn that claim.
//
// outcomeBlocked is the case that makes the difference concrete: the egress boundary refused the
// destination before a byte was written, so nothing was attempted — it is well-formed work aimed
// somewhere it must not go, not work that failed.
func TestOnlyAnExhaustedSendClaimsTheWorkWasAttempted(t *testing.T) {
	// Every terminal outcome that reaches index(): the rate shed and the redelivery-cap case from
	// Handle, plus the executor's terminal verdicts.
	for outcome, attempted := range map[string]bool{
		outcomeDead:        true,
		outcomeRateLimited: false,
		outcomeUnsupported: false,
		outcomeInvalid:     false,
		outcomeBlocked:     false,
	} {
		if got := indexReasonFor(outcome).WorkWasAttempted(); got != attempted {
			t.Errorf("outcome %q indexes as %q, whose WorkWasAttempted() is %v, want %v — a "+
				"consumer settles state on exactly this answer", outcome,
				indexReasonFor(outcome), got, attempted)
		}
	}

	// 🔴 AND THE DEFAULT CLAIMS NOTHING. An outcome added later without revisiting the mapping must
	// not assert an attempt on the strength of nobody having thought about it; that is the skip-list
	// shape WorkWasAttempted's own contract forbids.
	later := indexReasonFor("something-added-later")
	if later.WorkWasAttempted() {
		t.Errorf("an unclassified outcome indexes as %q, which claims the send was attempted and "+
			"lost; an outcome nobody has classified must be inert", later)
	}
	if !later.Valid() {
		t.Errorf("an unclassified outcome indexes as %q, which is not in the declared reason "+
			"vocabulary, so the envelope would be refused on the write path", later)
	}
}

// 🔴 THE DETAIL MUST NOT CARRY THE ENDPOINT'S OWN ERROR TEXT. A send failure's message names the
// status and address of a destination the tenant chose, and this record is read across tenants —
// which is the status-class oracle the egress boundary closed.
func TestIndexDetailIsTheBoundedOutcomeLabel(t *testing.T) {
	dead, index := &fakeWriter{}, &fakeWriter{}
	c := newIndexingConsumer(dead, index)
	tctx := core.WithTenant(context.Background(), "tenant-a")

	c.deadLetter(tctx, withDispatchOrigin(messaging.Message{
		Subject: messaging.ScopedSubject("inst", "tenant-a", "connector-dispatch"),
		Value:   []byte(`{}`), NumDelivered: messaging.MaxDeliver,
	}, 3), "rule-7", "httpCall", outcomeRateLimited)

	// Both halves are bounded enums, so neither can carry an endpoint's own error text.
	if e := indexEnvelope(t, index); e.Detail != "httpCall/"+outcomeRateLimited {
		t.Fatalf("index detail = %q, want the bounded action/outcome labels", e.Detail)
	}
}

// 🔑 THE INDEX IS BEST-EFFORT, AND THAT MUST NOT COST THE TERMINAL RECORD. The authoritative copy is
// already durable when the index is attempted, so an index failure loses the operator's VIEW of a
// give-up, not the give-up. Blocking the ack on it would trade a durable terminal record for a
// redelivery of a dispatch already abandoned — a duplicate outbound call bought with a log line.
func TestAFailedIndexWriteStillAcksTheTerminalMessage(t *testing.T) {
	dead := &fakeWriter{}
	index := &fakeWriter{fail: context.DeadlineExceeded}
	c := newIndexingConsumer(dead, index)
	tctx := core.WithTenant(context.Background(), "tenant-a")

	acked := &countingAcker{}
	msg := withDispatchOrigin(messaging.NewConsumedMessage(
		messaging.ScopedSubject("inst", "tenant-a", "connector-dispatch"),
		[]byte(`{}`), messaging.MaxDeliver, nil, acked), 5)

	c.deadLetter(tctx, msg, "rule-7", "httpCall", outcomeDead)

	if acked.n != 1 {
		t.Fatalf("acks = %d, want 1; a failed index write must not strand a dispatch that was "+
			"already durably dead-lettered", acked.n)
	}
}

type countingAcker struct{ n int }

func (a *countingAcker) Ack() error { a.n++; return nil }

// orderRecordingAcker is a countingAcker that also records how much the index writer had
// taken AT THE MOMENT OF THE ACK, which is the only way to observe an ordering from the
// outside: both writes happen, so counting them afterwards cannot tell which came first.
type orderRecordingAcker struct {
	index        *fakeWriter
	n            int
	indexedAtAck int
}

func (a *orderRecordingAcker) Ack() error {
	a.n++
	a.index.mu.Lock()
	a.indexedAtAck = len(a.index.messages)
	a.index.mu.Unlock()
	return nil
}

// 🔴 THE ACK COMES BEFORE THE INDEX, AND UNTIL NOW ONLY A COMMENT SAID SO. The ordering is
// deliberate: the index is best-effort and its sink retries on its own deadline, so running
// it FIRST would put a bounded-but-slow broker write between "durably dead-lettered" and
// "stops redelivering" — and a pod dying in that window redelivers a dispatch that was
// already terminal, which for an outbound connector is a duplicate call to a tenant's
// endpoint. Swapping the two lines is a one-character-looking edit that no other assertion
// in this package can see, because both writes still happen and both counts still match.
func TestTheGiveUpIsAckedBeforeTheIndexIsWritten(t *testing.T) {
	dead, index := &fakeWriter{}, &fakeWriter{}
	c := newIndexingConsumer(dead, index)
	acker := &orderRecordingAcker{index: index}
	msg := withDispatchOrigin(messaging.NewConsumedMessage(
		messaging.ScopedSubject("inst", "tenant-a", "connector-dispatch"),
		[]byte(`{}`), messaging.MaxDeliver, nil, acker), 6)

	c.deadLetter(core.WithTenant(context.Background(), "tenant-a"), msg, "rule-7", "httpCall", outcomeDead)

	if acker.n != 1 {
		t.Fatalf("acks = %d, want 1; with no ack this proves nothing about what precedes one", acker.n)
	}
	if acker.indexedAtAck != 0 {
		t.Errorf("the index writer had already taken %d message(s) when the ack ran; the index "+
			"must follow the ack, or a slow index write holds a terminal dispatch open for "+
			"redelivery", acker.indexedAtAck)
	}
	// The counterweight: "nothing indexed before the ack" is also true of an index that
	// never runs, which would pass the assertion above while losing the operator's view.
	index.mu.Lock()
	defer index.mu.Unlock()
	if len(index.messages) != 1 {
		t.Fatalf("index writes = %d, want 1; ordering is only worth asserting about a write "+
			"that happens", len(index.messages))
	}
}

// An unconfigured index writer must not panic the worker. It is reachable only from a test-built
// consumer today, but the nil check is what keeps that true rather than a comment saying so.
func TestIndexIsANoOpWhenUnconfigured(t *testing.T) {
	dead := &fakeWriter{}
	c := newTestConsumer(dead, &fakeSecretStore{})
	c.deadLetter(core.WithTenant(context.Background(), "tenant-a"), messaging.Message{
		Subject: messaging.ScopedSubject("inst", "tenant-a", "connector-dispatch"),
		Value:   []byte(`{}`), NumDelivered: messaging.MaxDeliver,
	}, "rule-7", "httpCall", outcomeDead)

	dead.mu.Lock()
	defer dead.mu.Unlock()
	if len(dead.messages) != 1 {
		t.Fatalf("the verbatim terminal write did not happen (%d messages)", len(dead.messages))
	}
}

// 🔴 A DISPATCH LOST ON ITS FINAL DELIVERY IS COUNTED ON THE SERIES THE ALERT READS. The verbatim
// copy goes to this service's own subject as raw bytes, so it cannot go through a dead-letter sink —
// and for as long as its loss was recorded only as a connector_dispatch_total outcome, the alert over
// every other service's losses did not see this one. The branch now moves the producer's
// dead_letter_lost_total, read here by its exported name.
func TestAFinalDeliveryThatCannotBeDeadLetteredIsCountedAsLost(t *testing.T) {
	producer, reg := registeredProducer()
	dead := &fakeWriter{fail: context.DeadlineExceeded}
	index := &fakeWriter{}
	e := NewExecutor(NewSecretResolver(&fakeSecretStore{}), nil, loopbackGuard(), 5*time.Second)
	c := NewDispatchConsumer(&fakeReader{}, dead, index, producer, e, nil, 5*time.Second, nil, 1,
		nil, core.NewReadPacer(nil, "test"))
	acked := &countingAcker{}
	msg := withDispatchOrigin(messaging.NewConsumedMessage(
		messaging.ScopedSubject("inst", "tenant-a", "connector-dispatch"),
		[]byte(`{}`), messaging.MaxDeliver, nil, acked), 5)

	if got := gatheredCounter(t, reg, connectorsLost); got != 0 {
		t.Fatalf("%s = %v before anything was lost, want 0", connectorsLost, got)
	}
	c.deadLetter(core.WithTenant(context.Background(), "tenant-a"), msg, "rule-7", "httpCall", outcomeDead)

	if got := gatheredCounter(t, reg, connectorsLost); got != 1 {
		t.Fatalf("%s = %v after a dispatch lost on its final delivery, want 1", connectorsLost, got)
	}
	if acked.n != 1 {
		t.Fatalf("acks = %d, want 1: no redelivery follows the final one", acked.n)
	}
	index.mu.Lock()
	defer index.mu.Unlock()
	if len(index.messages) != 0 {
		t.Fatalf("an index entry was written for a dispatch that has no verbatim copy to point at")
	}
}

// Below the cap a failed write is NOT a loss: JetStream will redeliver, and the next attempt
// dead-letters it. Counting it would page an operator for a message that is still in flight.
func TestABelowTheCapWriteFailureIsNotCountedAsLost(t *testing.T) {
	producer, reg := registeredProducer()
	dead := &fakeWriter{fail: context.DeadlineExceeded}
	e := NewExecutor(NewSecretResolver(&fakeSecretStore{}), nil, loopbackGuard(), 5*time.Second)
	c := NewDispatchConsumer(&fakeReader{}, dead, nil, producer, e, nil, 5*time.Second, nil, 1,
		nil, core.NewReadPacer(nil, "test"))
	msg := messaging.NewConsumedMessage(
		messaging.ScopedSubject("inst", "tenant-a", "connector-dispatch"),
		[]byte(`{}`), 1, nil, &countingAcker{})

	c.deadLetter(core.WithTenant(context.Background(), "tenant-a"), msg, "rule-7", "httpCall", outcomeDead)

	if got := gatheredCounter(t, reg, connectorsLost); got != 0 {
		t.Fatalf("%s = %v for a write that will be retried on redelivery, want 0", connectorsLost, got)
	}
}

// 🔴 AN INDEX ENTRY THAT CANNOT BE WRITTEN IS NOT A LOSS OF WORK, and must not page as one: the
// verbatim copy is already durable. It is counted as a disposition, never on dead_letter_lost_total.
func TestAFailedIndexWriteIsNotCountedAsLost(t *testing.T) {
	producer, reg := registeredProducer()
	index := &fakeWriter{fail: context.DeadlineExceeded}
	e := NewExecutor(NewSecretResolver(&fakeSecretStore{}), nil, loopbackGuard(), 5*time.Second)
	c := NewDispatchConsumer(&fakeReader{}, &fakeWriter{}, index, producer, e, nil, 5*time.Second, nil,
		1, nil, core.NewReadPacer(nil, "test"))
	msg := withDispatchOrigin(messaging.NewConsumedMessage(
		messaging.ScopedSubject("inst", "tenant-a", "connector-dispatch"),
		[]byte(`{}`), messaging.MaxDeliver, nil, &countingAcker{}), 7)

	c.deadLetter(core.WithTenant(context.Background(), "tenant-a"), msg, "rule-7", "httpCall", outcomeDead)

	if got := gatheredCounter(t, reg, connectorsLost); got != 0 {
		t.Fatalf("%s = %v for a lost INDEX entry, want 0: the dispatch itself is durable",
			connectorsLost, got)
	}
}

// The producer is refused rather than defaulted, like the read pacer: a consumer without one would
// record a lost dispatch only as a label no alert reads.
func TestAConsumerCannotBeBuiltWithoutADeadLetterProducer(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("NewDispatchConsumer accepted a nil dead-letter producer")
		}
	}()
	NewDispatchConsumer(&fakeReader{}, &fakeWriter{}, nil, nil, nil, nil, 0, nil, 1, nil,
		core.NewReadPacer(nil, "test"))
}
