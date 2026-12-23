// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/devicechain-io/dc-command-delivery/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/deadletter"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/payloadredact"
	"github.com/devicechain-io/dc-microservice/storehold"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog/log"
)

// CommandDispositionWriter is the one write this consumer performs. It is declared here,
// at the point of use, rather than added to CommandDeliveryApi: the write-back needs
// exactly one method, and a narrow interface is what lets its dispositions be driven from
// a test without a database.
type CommandDispositionWriter interface {
	// MarkResponseLost drives a command to its terminal FAILED state because the
	// device's answer to it was dead-lettered, reporting whether THIS call moved it.
	MarkResponseLost(ctx context.Context, lost model.LostResponse) (bool, error)
}

// DeadLetterWriteback closes the loop between a dead letter and the record it is about.
//
// 🔴 THE GAP IT EXISTS FOR IS A RECORD THAT GOES QUIET AND THEN LIES. When a device's
// answer to a command exhausts its redelivery cap, CommandDeliveryProcessor writes a dead
// letter and acks — the correct disposition for the MESSAGE, and it leaves the COMMAND
// reading SENT with nothing left that knows better. Nothing moves it back: a redelivery
// will not come, the stranded-SENT reconciler only parks rows for a queue-mode transport,
// and a cancel does not accept SENT.
//
// 🔑 IT IS NOT "FOREVER", AND SAYING SO WOULD BE THE FIRST THING A READER CHECKED. Expiry
// does eventually reach the row: DefaultCommandTTLSeconds is positive once ApplyDefaults and Validate pass,
// and both enqueue paths stamp it when a caller supplies none, so a production command
// always has a horizon and a stuck one lapses at it. What that leaves is worse than a
// stall rather than better. Until the TTL elapses — the platform default is measured in
// DAYS — the command reads as in flight while the device has already answered; and when it
// does lapse it lands on TIMEOUT, which means "dispatched, and never answered". So the
// record's final word blames hardware that replied, and the answer it gave sits in a dead
// letter three services away. That mis-attribution is the same one PARKED was introduced
// to remove, arrived at down a different path.
//
// 🔑 IT GOES THROUGH THE BROKER RATHER THAN WRITING THE DISPOSITION AT THE DEAD-LETTER
// CALL SITE, and that is not indirection for its own sake. The reason the answer could
// not be recorded is, in the ordinary case, that the DATABASE refused the write — so a
// second database write issued from inside that same failure handler fails for the same
// reason, in the same instant, with no attempts left. Publishing the dead letter and
// consuming it back gives the write-back its OWN delivery budget, minutes later, against
// a database that has had time to come back.
//
// It reads the platform dead-letter stream, which user-management's store also consumes.
// Two durables over one stream is the ordinary JetStream arrangement (the stream is
// limits-retention, and DurableName is scoped per functional area), so each gets every
// letter and neither can consume the other's.
type DeadLetterWriteback struct {
	Microservice *core.Microservice
	reader       messaging.MessageReader
	api          CommandDispositionWriter

	// WritebackMetrics is EMBEDDED, and built ONCE in the initialize phase rather than
	// here. The write-back itself is constructed inside the NATS manager's oncreate
	// callback, which is connection-scoped and is entered again by any start retried
	// after a failed one; a counter belongs to the PROCESS, and MustRegister panics on
	// the second registration.
	*WritebackMetrics

	// readPacer spaces out retries after a failing read and ends the loop once the
	// failures stop looking transient. Built on first use by writebackPacer(), because
	// this struct is also assembled by literal in tests that never run the constructor.
	readPacer *core.ReadPacer

	// Hold keeps a dead letter unacked while the relational store cannot take writes
	// (core/storehold): settling the command it records is the very write that is failing, and
	// at the last delivery the command would otherwise read as in flight until its TTL and then
	// lapse to TIMEOUT. MarkResponseLost is idempotent. Nil holds nothing.
	Hold *storehold.Holder

	procCtx    context.Context
	procCancel context.CancelFunc
	wg         sync.WaitGroup

	lifecycle core.LifecycleManager
}

// WritebackMetrics is every Prometheus instrument the dead-letter write-back exports.
//
// It is a type of its own so it can be built in a DIFFERENT PHASE from the consumer that
// reads it. See NewWritebackMetrics.
type WritebackMetrics struct {
	// settled counts commands this consumer drove to a terminal state.
	settled prometheus.Counter
	// notAnswerable includes stale or unprovable dispatches as well as
	// commands that have left the answerable states.
	notAnswerable prometheus.Counter
	// notOurs counts letters for other kinds of work. Every producer shares one stream,
	// so most of what arrives here belongs to somebody else.
	notOurs prometheus.Counter
	// notActionable counts command-response letters this consumer deliberately leaves
	// alone: their reason says the platform DECLINED to write the answer rather than tried
	// and failed, so there is no lost outcome for MarkResponseLost to record.
	//
	// 🔑 IT IS COUNTED RATHER THAN QUIETLY ACKED BECAUSE THE REASON GATE IS FAIL-CLOSED. A
	// reason nobody has considered here lands in this bucket, and a silent bucket is how a
	// letter that SHOULD settle a command would go unnoticed — the gap this whole consumer
	// exists to close, restored without a symptom. A rising rate on an unfamiliar reason is
	// the signal to decide what that reason ought to do.
	notActionable prometheus.Counter
	// unreadable counts letters this consumer cannot act on at all — no parseable tenant,
	// a body that is not an envelope, or an envelope naming no command. They are ACKED,
	// because no redelivery makes a malformed message parse.
	unreadable prometheus.Counter
	// stranded includes legacy truncation that destroyed the dispatch evidence.
	stranded prometheus.Counter
}

// NewWritebackMetrics builds the dead-letter write-back's counters.
//
// 🔴 CALL IT FROM THE INITIALIZE PHASE, WHICH RUNS ONCE. The write-back is built inside
// the NATS manager's oncreate callback — it has to be, because it holds a reader bound
// to the connection — and that callback runs on EVERY start. A counter built there is
// registered again whenever that callback is entered again — which any start retried
// after a failed one does — and MustRegister panics on the duplicate.
func NewWritebackMetrics(ms *core.Microservice) *WritebackMetrics {
	return &WritebackMetrics{
		settled: ms.NewCounter("command_response_lost_settled_total",
			"Commands driven to a terminal state because the device's answer to them was "+
				"dead-lettered, so a command whose response the platform lost stops reading "+
				"as though it were still in flight."),
		notAnswerable: ms.NewCounter("command_response_lost_not_answerable_total",
			"Responses that did not match a SENT or PARKED command, its device and its dispatch nonce, "+
				"including legacy responses without a nonce."),
		notOurs: ms.NewCounter("command_dead_letters_not_ours_total",
			"Dead letters read from the shared stream that describe some other kind of work. "+
				"Acked and ignored — every producer writes to one stream."),
		notActionable: ms.NewCounter("command_response_lost_not_actionable_total",
			"Dead-lettered command responses this consumer left alone because their reason says "+
				"the platform declined to write the answer rather than tried and failed. Nothing "+
				"is settled: there is no lost outcome to record, and the command named may still "+
				"be live. A rising rate on a reason nobody expected is worth looking at, because "+
				"this gate is deliberately closed by default."),
		unreadable: ms.NewCounter("command_dead_letters_unreadable_total",
			"Dead letters this consumer could not act on — no parseable tenant, a body that is "+
				"not an envelope, or an envelope naming no command. Acked and counted rather "+
				"than retried, because no redelivery makes a malformed message parse."),
		stranded: ms.NewCounter("command_response_lost_unsettled_total",
			"Dead-lettered responses left unsettled after write retries ran out or a legacy "+
				"diagnostic was truncated. Check the dead letter before attributing a timeout to the device."),
	}
}

// NewDeadLetterWriteback builds the write-back over the dead-letter reader and the
// command API.
//
// 🔴 IT REFUSES A NIL DEPENDENCY RATHER THAN TOLERATING ONE. A nil-tolerant handler here
// would turn a wiring mistake into a consumer that reads every letter, writes nothing,
// and reports no error — permanently and silently, on the path whose entire job is to
// stop a record going quiet. The caller builds this inside the NatsManager's create
// callback, where the reader exists; anything wrong there must stop the service starting.
//
// metrics is built once in the initialize phase (see NewWritebackMetrics) and shared by
// every write-back this service constructs, because this constructor runs again on every
// start.
func NewDeadLetterWriteback(ms *core.Microservice, reader messaging.MessageReader,
	api CommandDispositionWriter, callbacks core.LifecycleCallbacks,
	metrics *WritebackMetrics) (*DeadLetterWriteback, error) {
	if ms == nil {
		return nil, errors.New("dead-letter write-back needs a microservice")
	}
	if reader == nil {
		return nil, errors.New("dead-letter write-back needs a dead-letter reader; without one " +
			"every command whose response was lost keeps the wrong outcome")
	}
	if api == nil {
		return nil, errors.New("dead-letter write-back needs the command API; without one it " +
			"would read every letter and write nothing")
	}
	if metrics == nil {
		return nil, errors.New("dead-letter write-back needs its metrics, built once in the " +
			"initialize phase; a nil set is not an unmeasured consumer but one that panics on " +
			"the first letter it reads")
	}
	w := &DeadLetterWriteback{
		Microservice:     ms,
		reader:           reader,
		api:              api,
		WritebackMetrics: metrics,
	}
	w.lifecycle = core.NewLifecycleManager(
		fmt.Sprintf("%s-%s", ms.FunctionalArea, "dead-letter-writeback"), w, callbacks)
	return w, nil
}

func (w *DeadLetterWriteback) Initialize(ctx context.Context) error {
	return w.lifecycle.Initialize(ctx)
}

func (w *DeadLetterWriteback) ExecuteInitialize(context.Context) error {
	w.procCtx, w.procCancel = context.WithCancel(context.Background())
	return nil
}

func (w *DeadLetterWriteback) Start(ctx context.Context) error { return w.lifecycle.Start(ctx) }

func (w *DeadLetterWriteback) ExecuteStart(context.Context) error {
	w.wg.Add(1)
	go w.loop()
	return nil
}

func (w *DeadLetterWriteback) Stop(ctx context.Context) error { return w.lifecycle.Stop(ctx) }

func (w *DeadLetterWriteback) ExecuteStop(context.Context) error {
	if w.procCancel != nil {
		w.procCancel()
	}
	w.wg.Wait()
	return nil
}

func (w *DeadLetterWriteback) Terminate(ctx context.Context) error {
	return w.lifecycle.Terminate(ctx)
}

func (w *DeadLetterWriteback) ExecuteTerminate(context.Context) error { return nil }

// loop reads dead-lettered responses until shutdown, the stream ends, or the read errors
// stop clearing.
//
// 🔴 A SILENT LOOP HERE PRODUCES WRONG DATA, NOT MISSING DATA — the same mis-attribution
// this consumer exists to remove. Every command whose answer was dead-lettered goes on
// reading SENT and terminalizes as TIMEOUT, which blames a device that replied. Stopping
// makes the fault visible as a restart instead of as a fleet of rows that each look
// individually plausible. messaging.RunConsumer ends the loop once the pacer's budget is
// spent, by which time the process has already been reported unfit.
func (w *DeadLetterWriteback) loop() {
	defer w.wg.Done()
	messaging.RunConsumer(w.procCtx, w.reader, w.writebackPacer(), func(msg messaging.Message) bool {
		w.Handle(msg)
		return true
	})
}

// writebackPacer returns the read loop's error pacer, building it on first use. It is
// touched only by the single read goroutine, which is the pacer's own contract.
//
// It is not called pacer() because CommandDeliveryProcessor, in this same package, already
// has one for the command-responses loop; two read loops in one service each keep their
// own, since a pacer holds the state of ONE unbroken run of failures.
func (w *DeadLetterWriteback) writebackPacer() *core.ReadPacer {
	if w.readPacer == nil {
		w.readPacer = core.NewReadPacer(w.Microservice, "command dead letters")
	}
	return w.readPacer
}

// Handle applies one letter's disposition to the command it is about. Exported so the
// dispositions can be driven directly from a test without a broker — the loop above adds
// nothing to them but a read.
//
// The dispositions, and the asymmetry between them:
//
//   - A letter that is not about a command response, or that cannot be made sense of, is
//     ACKED. No redelivery turns somebody else's work into ours or makes a malformed body
//     parse; leaving it unacked would only hold this durable behind it.
//   - A write that FAILS below the redelivery cap is left unacked, which buys the next
//     delivery attempt. That is a database saying no, and this consumer's whole value is
//     that it does not give up on the first refusal.
//   - A write that fails ON THE FINAL ATTEMPT leaves the command reading in flight
//     until its TTL and then lapses to TIMEOUT. It is counted and logged as the loss it
//     is, and acked, because after the
//     cap no redelivery follows and pretending otherwise is worse than saying so.
//   - A tenant whose data has been ERASED is terminal on the first look. See below.
func (w *DeadLetterWriteback) Handle(msg messaging.Message) {
	tenantCtx, tenant, ok := messaging.TenantContextFromSubject(w.procCtx, msg.Subject)
	if !ok {
		log.Warn().Str("subject", msg.Subject).
			Msg("Dropping a dead letter with no parseable tenant in its subject; its command " +
				"cannot be found without one.")
		w.unreadable.Inc()
		w.ack(msg)
		return
	}
	e, err := deadletter.Unmarshal(msg.Value)
	if err != nil {
		log.Warn().Err(err).Str("subject", msg.Subject).
			Msg("Dropping a dead letter whose body is not an envelope.")
		w.unreadable.Inc()
		w.ack(msg)
		return
	}
	// 🔑 FILTERED ON KIND, NOT ON SOURCE. Kind names the WORK — a device's reply that
	// could not be recorded against its command — and that is what decides whether a
	// command record needs settling. Source names the service that gave up, which
	// core/deadletter records precisely because the two can diverge: a kind can move
	// service, and a dead letter outlives the deploy that wrote it. Matching on the area
	// name would silently stop settling commands the day this work moved or the area was
	// renamed, and the symptom would be the original defect returning.
	if e.Kind != deadletter.KindCommandResponse {
		w.notOurs.Inc()
		w.ack(msg)
		return
	}
	// 🔴 THE REASON DECIDES WHETHER THERE IS ANYTHING TO SETTLE, AND KIND ALONE CANNOT.
	// Kind says what the work WAS; Reason says what the producer DID about it, and only a
	// reason meaning "we attempted this and lost it" leaves a command genuinely unanswerable
	// and in need of being stopped from reading as in flight. Every other reason describes a
	// write that was never attempted — the producer looked at the command and declined — so
	// the answer is not lost in the way MarkResponseLost's FAILED and its error text assert.
	//
	// 🔑 THAT AXIS IS THE VOCABULARY'S, NOT THIS CONSUMER'S, so it is asked of the
	// vocabulary. Reason.WorkWasAttempted is a positive list — an explicit case per reason
	// that settles state, and a default of false — which is what keeps a reason nobody has
	// classified from settling commands by default. Re-deriving the rule here would leave
	// the next consumer to re-derive it too, or not to.
	//
	// 🔴 SETTLING A DECLINED LETTER STAMPS FAILED ON A LIVE COMMAND. A response to a command
	// that had been returned to the queue is recorded as ReasonUnprocessable; by the time
	// this consumer reads it the sweep may have re-dispatched that command, so the row is
	// SENT again and matches the status predicate. The write lands, the command
	// reads FAILED, and the device's real answer to the new dispatch then arrives on a
	// terminal row and is dropped as late. Recording that the platform declined to write
	// must not become the platform writing.
	//
	// A letter outside the list is acked, left alone and counted, so an unexpected reason is
	// a visible no-op rather than a quiet one — the recoverable direction to be wrong in.
	if !e.Reason.WorkWasAttempted() {
		log.Info().Str("tenant", tenant).Str("command", e.Reference).Str("reason", string(e.Reason)).
			Msg("Leaving a command alone: its dead letter does not record a response the " +
				"platform attempted to write and lost, so there is nothing to settle. The " +
				"reason is on the record; an unrecognised one reaches here too.")
		w.notActionable.Inc()
		w.ack(msg)
		return
	}
	// Only the original broker subject identifies the responding device.
	responder, scoped := messaging.ParseDeviceFromScopedSubject(e.Subject, messaging.SubjectCommandResponses)
	originalTenant, _ := messaging.ParseTenantFromSubject(e.Subject)
	if !scoped || originalTenant != tenant || strings.TrimSpace(e.Reference) == "" {
		log.Warn().Str("subject", msg.Subject).Msg("Cannot bind the dead letter to a command and device.")
		w.unreadable.Inc()
		w.ack(msg)
		return
	}
	nonce := e.DispatchNonce
	if nonce == "" {
		// v1.18 carried the nonce only in the redacted body.
		response, truncated, err := legacyResponse(e.Payload)
		if truncated && (response.CommandToken != e.Reference || response.DispatchNonce == "") {
			log.Error().Str("tenant", tenant).Str("command", e.Reference).Uint64("sequence", e.Sequence).
				Msg("Cannot settle a lost response from a truncated dead letter. Check the original response.")
			w.stranded.Inc()
			w.ack(msg)
			return
		}
		if err != nil || response.CommandToken != e.Reference {
			log.Warn().Str("subject", msg.Subject).Msg("Cannot bind the dead letter to its original response.")
			w.unreadable.Inc()
			w.ack(msg)
			return
		}
		nonce = response.DispatchNonce
		if nonce == "" {
			log.Warn().Str("tenant", tenant).Str("command", e.Reference).
				Msg("Lost response has no dispatch nonce. Leaving the command unchanged.")
			w.notAnswerable.Inc()
			w.ack(msg)
			return
		}
	}
	lost := model.LostResponse{Token: e.Reference, Responder: responder, DispatchNonce: nonce}
	var settled bool
	err = w.Hold.RunCtx(w.procCtx, tenantCtx, []messaging.Message{msg}, func(c context.Context) (e2 error) {
		settled, e2 = w.api.MarkResponseLost(c, lost)
		return e2
	})
	if err != nil {
		// 🔴 A PURGED TENANT IS TERMINAL, NOT TRANSIENT. Deleting a tenant erases its
		// rows and fences further writes, so this update will be refused on every
		// remaining attempt and on every one after that. Spending the cap on it would
		// bury the letters behind it, and the "stranded" alert would fire for a command
		// that no longer exists — an operator paged to look for a record that was
		// deliberately destroyed. There is no command left to settle, so ack and move on.
		disposition := messaging.Dispose(msg, err)
		if disposition == messaging.TenantErased {
			log.Info().Str("tenant", tenant).Str("command", e.Reference).
				Msg("Skipping a dead-lettered command response for a deleted tenant; its " +
					"commands have been erased, so there is no record to settle.")
			w.notOurs.Inc()
			w.ack(msg)
			return
		}
		if disposition == messaging.Exhausted {
			// No redelivery follows. Said plainly rather than logged as a retry.
			log.Error().Err(err).Str("tenant", tenant).Str("command", e.Reference).
				Int("attempts", msg.NumDelivered).
				Msg("STRANDED a command: its response was dead-lettered and every attempt to " +
					"record that on the command failed; it will read as in flight until its TTL " +
					"and then lapse to TIMEOUT, blaming a device that answered.")
			w.stranded.Inc()
			w.ack(msg)
			return
		}
		log.Warn().Err(err).Str("tenant", tenant).Str("command", e.Reference).
			Int("attempts", msg.NumDelivered).
			Msg("Could not settle a command whose response was dead-lettered; leaving the " +
				"letter unacked for another delivery attempt.")
		return
	}
	if settled {
		log.Warn().Str("tenant", tenant).Str("command", e.Reference).
			Msg("Settled a command whose device response the platform could not record: it " +
				"is FAILED, with the reason on the record.")
		w.settled.Inc()
	} else {
		// All predicate misses are counted together:
		// see notAnswerable. Distinguishing them would take a second read of the row,
		// which is a database round trip bought to label a no-op.
		w.notAnswerable.Inc()
	}
	w.ack(msg)
}

// ack best-effort acks. A failed ack redelivers, and the write is idempotent — the
// second pass finds the command already terminal and writes nothing.
func (w *DeadLetterWriteback) ack(msg messaging.Message) {
	if err := msg.Ack(); err != nil {
		log.Warn().Err(err).Msg("Failed to ack a dead letter; a redelivery settles it idempotently.")
	}
}

// legacyResponse reads the identity from the body of a letter that has no DispatchNonce,
// and reports whether that body was truncated.
//
// A truncated body is not JSON, but it is a prefix of what payloadredact encoded: one object
// with unique, sorted keys. A top-level member that is complete before the cut is therefore
// the value the device sent, and only those are returned. commandToken and dispatchNonce sort
// before the fields that grow (error, payload), so they usually survive.
func legacyResponse(body []byte) (r responseEnvelope, truncated bool, err error) {
	if len(body) <= payloadredact.DiagnosticMaxBytes {
		err = json.Unmarshal(body, &r)
		return r, false, err
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return r, true, nil
	}
	for {
		key, err := dec.Token()
		if err != nil {
			return r, true, nil
		}
		var value any
		if dec.Decode(&value) != nil {
			return r, true, nil
		}
		text, _ := value.(string)
		switch key {
		case "commandToken":
			r.CommandToken = text
		case "dispatchNonce":
			r.DispatchNonce = text
		}
	}
}
