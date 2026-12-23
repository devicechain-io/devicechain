// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package deadletter is the platform's one shape for "a consumer gave up on this"
// (ADR-024).
//
// # Why one stream and one envelope rather than a dead-letter twin per stream
//
// The convention already in the tree is `<base>.dead` — outbound-connectors publishes
// to `connector-dispatch.dead`, built by streams.DeadLetter. Following it for the three
// consumers that lacked an arm would have meant three more streams, and 🔴 a stream is
// not free here: every ceiling in the stream budget is RESERVED UP FRONT, so three more
// cold streams is three more MaxBytes the JetStream volume has to be sized for on every
// deployment, forever, to hold something that is empty in steady state.
//
// One stream costs one reservation. What it gives up is the ability to tell producers
// apart by subject, and that is bought back for nothing by putting the source in the
// envelope — which the read side wanted anyway, because an operator asking "what has the
// platform given up on" wants one list, not four.
//
// # What it is NOT
//
// It is not a retry queue. Nothing in the platform re-injects a dead letter today, and
// the published documentation has been corrected to stop implying otherwise: operator-
// driven replay carries a re-poisoning risk that deserves its own review, and shipping
// the word before the mechanism is how a promise becomes a claim.
//
// It is not for every failure either. A message dropped because it is unattributable —
// no parseable tenant, a forged tenant, an undecodable body — is NOT dead-lettered. Those
// are dropped where they are found, because writing them onto a tenant's dead-letter
// subject would be attributing to that tenant something that was never demonstrably
// theirs. A dead letter is work the platform ACCEPTED and then could not finish.
package deadletter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/rs/zerolog/log"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/payloadredact"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/prometheus/client_golang/prometheus"
)

// Kind names what the platform gave up on, from the point of view of someone reading a
// list of them. It is a closed vocabulary because it is a metric label and a query
// filter, and both are cardinality-bounded surfaces.
type Kind string

const (
	// KindDetectionAction is one detection's authored REACT actions — raise-alarm,
	// send-command, or a connector dispatch — that could not be dispatched.
	KindDetectionAction Kind = "detection-action"
	// KindNotification is an alarm that could not be delivered to a tenant's people
	// over any configured channel.
	KindNotification Kind = "notification"
	// KindCommandResponse is a device's reply to a command that could not be recorded
	// against that command.
	KindCommandResponse Kind = "command-response"
	// KindConnectorDispatch is an outbound send — a webhook call or a broker publish to
	// a tenant's registered connector — that the platform gave up on.
	//
	// 🔑 IT IS THE ONE KIND WHOSE ORIGINAL LIVES ELSEWHERE. Whoever writes it — the
	// connectors service's own arm, or the platform's max-delivery recorder when a
	// dispatch's deliveries ran out with no outcome — first writes the request VERBATIM to
	// connector-dispatch.dead, because a replay of an outbound send has to be
	// byte-identical and an envelope is a summary. This letter is the INDEX entry for it:
	// it puts the give-up in the one list an operator reads. So it carries no Payload —
	// the body is already durable one stream over, and storing it twice would double the
	// retention cost of the platform's noisiest error path to say the same thing. It holds
	// for both writers by construction: the connector-dispatch stream DECLARES its verbatim
	// copy (streams.Stream.VerbatimCopy), and the recorder reads that declaration.
	//
	// 🔴 SUBJECT AND SEQUENCE LOCATE THE ORIGINAL ON THE SOURCE STREAM, NOT THE COPY ON
	// THE DEAD SUBJECT, and reading them the other way sends an operator to a sequence
	// holding a different message. The copy's own sequence is not knowable to record:
	// messaging.WriteMessages returns an error and no PubAck, so nothing that writes a
	// dead letter ever learns where it landed. What joins the two is CORRELATION, which
	// the verbatim copy carries through the writer — so the pointer is "this dispatch, at
	// this position on connector-dispatch", and the copy is found by scanning the dead
	// subject for that correlation id. Both streams share the platform's 7-day age
	// limit, so the pointer is usually still good — but connector-dispatch is a HOT
	// stream carrying every dispatch and the dead sink is a COLD one carrying only the
	// give-ups, so on a busy instance the original can be discarded on the byte ceiling
	// first. That is why the verbatim copy, not the pointer, is the durable record.
	KindConnectorDispatch Kind = "connector-dispatch"
	// KindEvent is a device event — raw, captured or resolved — whose every delivery to a
	// consumer ran out with no outcome.
	KindEvent Kind = "event"
	// KindCommand is an outbound command to a device whose every delivery to a consumer ran
	// out with no outcome.
	KindCommand Kind = "command"
	// KindControlFact is a control-plane fact — a published rule set, a roster or attribute
	// update, a fence-set manifest, an entity deletion — whose every delivery ran out with
	// no outcome, so the consumer's projection may be missing it until its next reconcile.
	KindControlFact Kind = "control-fact"
)

// allKinds is the vocabulary in one place, so a reader that has to OFFER the set — the
// dcctl `--kind` filter's help, and anything else that lists it — derives it instead of
// typing it out again.
//
// 🔴 IT IS DECLARED BESIDE THE CONSTANTS FOR THE REASON EVERY LIST-OF-A-LIST IN THIS TREE
// IS. dcctl's help already carried a hand-written copy of three of these, and a
// hand-written copy of a closed set is wrong the first time the set grows: an operator is
// then told a filter value does not exist, on the one surface whose job is to help them
// find what failed. Adding a Kind above without adding it here leaves it unlistable, which
// is a visible gap rather than a silent one — but keep them together anyway.
var allKinds = []Kind{
	KindDetectionAction, KindNotification, KindCommandResponse, KindConnectorDispatch,
	KindEvent, KindCommand, KindControlFact,
}

// Kinds returns the Kind vocabulary as strings, in declaration order.
func Kinds() []string {
	out := make([]string, 0, len(allKinds))
	for _, k := range allKinds {
		out = append(out, string(k))
	}
	return out
}

// Valid reports whether k is one of the declared kinds.
//
// 🔑 MEMBERSHIP OF allKinds, NOT A THIRD HAND-COPY OF THE SAME FOUR NAMES. It is positive
// in the sense that matters — an unlisted value is false, never "assumed fine" — while
// leaving the vocabulary written down once for both the readers that OFFER it and the
// writers that are checked against it. A switch here would have been a second list to keep
// in step with the first, and a list-of-a-list is wrong the first time the set grows.
//
// Why it is checked at all: Kind is closed because it is a metric label and a query filter,
// and a value outside it is not a harmless typo. It marshals, it lands in an indexed
// column, and it is then invisible to every reader that offers the vocabulary — dcctl's
// `--kind` help among them. A record of a failure that the one surface built to find
// failures cannot show is worse than no record, because the operator sees a
// complete-looking list.
func (k Kind) Valid() bool {
	for _, declared := range allKinds {
		if k == declared {
			return true
		}
	}
	return false
}

// Reason is why it was given up on, bounded for the same reasons Kind is.
type Reason string

const (
	// ReasonExhausted means the work was retried to the redelivery cap and never
	// succeeded. It is the ordinary reason and says nothing about the cause.
	ReasonExhausted Reason = "exhausted"
	// ReasonUnprocessable means the work was accepted and then found to be something
	// this consumer can never complete, so retrying it would only burn the cap.
	ReasonUnprocessable Reason = "unprocessable"
	// ReasonShed means the work was refused on a GOVERNED CEILING rather than failing —
	// the tenant was over its rate and stayed over it for longer than the smoothing
	// budget allows.
	//
	// 🔑 IT IS ITS OWN REASON BECAUSE THE REMEDY IS DIFFERENT AND THE WORK IS NOT BROKEN.
	// Folded into ReasonExhausted it would read as "we tried and failed", sending an
	// operator to look at a destination that is perfectly healthy; folded into
	// ReasonUnprocessable it would read as poison, when it is the one reason here whose
	// letter describes work that would succeed if it were sent again.
	ReasonShed Reason = "shed"
	// ReasonNoOutcome means every delivery ran out with NO outcome recorded by the consumer:
	// the pod was stopped mid-handling, or the handler ran past its ack window, and the
	// broker gave up. It is written by the platform's max-delivery recorder, not by a
	// service's own arm, which by definition never reached a decision.
	//
	// 🔴 IT SETTLES NOTHING. The final delivery may well have done its work and lost only
	// its ack — a handler past its window commits and then acks too late — so a consumer
	// that read this letter as "the work is lost" could undo work that happened.
	ReasonNoOutcome Reason = "no-outcome"
)

// HeaderDeadReason is the message header stamped on a VERBATIM copy of a give-up (on
// connector-dispatch.dead) recording why it was given up on, so a healthy-but-shed dispatch
// is distinguishable from poison on the one shared terminal subject.
const HeaderDeadReason = "Dc-Dead-Reason"

// DeadReasonNoOutcome is HeaderDeadReason's value on a verbatim copy the max-delivery
// recorder wrote: the dispatch's deliveries ran out with no outcome recorded.
const DeadReasonNoOutcome = "no_outcome"

// Valid reports whether r is one of the declared reasons. Bounded for the same reasons
// Kind.Valid is, and written the same way: a positive switch, so a value nobody declared
// is refused on the write path rather than becoming an unfilterable row.
func (r Reason) Valid() bool {
	switch r {
	case ReasonExhausted, ReasonUnprocessable, ReasonShed, ReasonNoOutcome:
		return true
	default:
		return false
	}
}

// WorkWasAttempted reports whether the giving-up service actually ATTEMPTED this work and
// lost it, as opposed to declining it before any attempt.
//
// 🔴 IT IS A VETO, NOT A LICENCE, AND THE ASYMMETRY IS DELIBERATE. False means DO NOT SETTLE:
// the producer declined before attempting, so a consumer that marks work lost on the strength
// of the letter would be recording a loss that did not happen. True does not mean "settle" —
// it means the letter is not disqualified on this axis, and the consumer still owns the
// question of what its own Kind's letters imply.
//
// Reading Kind alone is what this exists to stop. Kind says what the work WAS; it does not
// say whether anything was lost, and treating it as though it did is how a letter recording
// a DECLINED write becomes the platform performing that write. That happened: a device's
// answer to a command the platform had returned to the queue was dead-lettered as
// unprocessable, and a consumer filtering on Kind alone stamped FAILED on a row the sweep had
// meanwhile re-dispatched — so the device's real answer to the new dispatch arrived on a
// terminal row and was discarded as late.
//
// 🔑 A KIND WHOSE DECLINED LETTERS ARE THEMSELVES GENUINE LOSSES NEEDS ITS OWN ANSWER, NOT A
// WIDER TRUE HERE. KindNotification is the worked example: an unprocessable notification would
// mean the alarm reached nobody and never will, which is exactly the letter such a consumer
// SHOULD act on — and this method would answer false for it, correctly, because the send was
// never attempted. The two questions are different, and the fix is a Kind-specific rule at that
// consumer rather than promoting a reason here, which would silently re-arm every other
// consumer. No producer emits that letter today; the next author should know the shape anyway.
//
// 🔑 A POSITIVE LIST: an explicit case per reason that returns true, and a default of
// false. A new Reason is a new way of giving up, and whether it settles anything has to be
// answered deliberately for it. Written as a skip — "everything except the ones I know
// about" — a reason nobody classified here would settle state by default, which is
// precisely the direction the defect above came from. This way an unclassified reason is
// an inert no-op at every consumer until someone decides otherwise, which is the
// recoverable direction to be wrong in.
func (r Reason) WorkWasAttempted() bool {
	switch r {
	case ReasonExhausted:
		// The work was retried to the redelivery cap and never landed, so what it
		// describes is genuinely gone and downstream state must stop reading as in flight.
		return true
	default:
		// ReasonUnprocessable and ReasonShed both describe work the producer looked at and
		// declined — nothing was attempted, so nothing is lost — and so does any reason a
		// later build adds without revisiting this. ReasonNoOutcome is here for a different
		// reason: the work may have been done (see its declaration), and a veto is the only
		// safe answer about work whose outcome nobody recorded.
		return false
	}
}

// Envelope is one dead letter. It is JSON rather than protobuf, unlike the failed-event
// envelope it sits beside, because it is written once by a handful of call sites and
// read by a store and a human — and the fields a reader needs most (which rule, which
// alarm) differ per Kind, which a schema-per-kind proto would multiply and a map does not.
type Envelope struct {
	// Kind and Reason are the two bounded axes. Together they answer "what, and why"
	// without anybody having to read Detail.
	Kind   Kind   `json:"kind"`
	Reason Reason `json:"reason"`

	// Source is the functional area that gave up. It is recorded rather than inferred
	// from Kind because the two can diverge — a kind can move service, and a dead letter
	// outlives the deploy that wrote it.
	//
	// 🔑 IT IS STAMPED BY THE SINK FROM THE PRODUCING SERVICE; PRODUCERS NEVER SET IT. A
	// Sink is built from a Producer, which takes the service's functional area once at
	// startup, and Sink.Write writes that area here unconditionally — so the Sink's value
	// wins over anything a caller put in the field. It used to be filled by hand at each
	// call site from an area field each service copied off its Microservice, and one
	// service lost the assignment in a refactor: every letter it wrote from then on had
	// no source, was refused by Validate, and was lost. There is now nothing to forget.
	Source string `json:"source"`

	// Summary is a fixed, non-interpolated sentence describing the failure class. It is
	// safe to show anywhere.
	Summary string `json:"summary"`

	// Detail is the underlying error, and 🔴 IT IS NOT ALWAYS SAFE TO SHOW. An egress
	// failure's error text can carry the status and address of a destination the caller
	// chose, which on a tenant-readable surface is an oracle. The read side decides what
	// to render; this field records what happened. Empty when there is nothing to add.
	Detail string `json:"detail,omitempty"`

	// Attempts is how many times delivery was attempted before giving up. Zero for a
	// letter written on the first look at a thing that could never succeed.
	Attempts int `json:"attempts"`

	// Subject and Sequence locate the original message on its own stream, which is the
	// only way to find it again while the stream still holds it.
	Subject  string `json:"subject,omitempty"`
	Sequence uint64 `json:"sequence,omitempty"`

	// Correlation carries the inbound correlation id through, so a dead letter can be
	// joined to the logs of the request that produced it.
	Correlation string `json:"correlation,omitempty"`

	// Reference is whatever identifies the failed work WITHIN its kind — a rule id, an
	// alarm token, a command token. One string, because a reader scanning a list wants
	// one column, and a kind that needs two can join them.
	Reference string `json:"reference,omitempty"`

	// DispatchNonce is the parsed dispatch echoed by a command response.
	// Together with Reference and Subject it survives diagnostic truncation.
	DispatchNonce string `json:"dispatchNonce,omitempty"`

	// OccurredAt is when the platform gave up, from the giving-up service's clock.
	OccurredAt time.Time `json:"occurredAt"`

	// Payload is the original message body, kept so the work can be understood — and,
	// one day, replayed. It is opaque here on purpose: this package must not need to
	// know how to decode every kind it carries.
	Payload []byte `json:"payload,omitempty"`
}

// Validate rejects an envelope that could not be read back usefully.
//
// 🔑 IT IS CALLED ON THE WRITE PATH, NOT THE READ ONE, and the difference matters. A dead
// letter is written at the moment something has already gone wrong, by a caller that is
// about to ack and forget — so a field left empty here is a record nobody can act on,
// discovered weeks later by the person the record existed for.
//
// 🔴 AN OFF-VOCABULARY Kind OR Reason IS REFUSED HERE TOO, NOT ONLY AN EMPTY ONE. Both are
// documented as closed sets because they are metric labels and query filters, but a
// non-empty check enforces neither: Kind("conector-dispatch") compiles, validates,
// marshals onto the stream and lands in an indexed column, and is then invisible to every
// reader that offers the declared set — dcctl's `--kind` filter among them. That is a
// worse outcome than refusing the write, because the operator is shown a list that looks
// complete. A misclassified Reason is worse still: Reason.WorkWasAttempted answers false
// for anything it does not recognise, so a typo'd reason silently makes a genuine loss
// non-actionable to every consumer that settles state on one.
func (e Envelope) Validate() error {
	missing := []string{}
	unknown := []string{}
	if e.Kind == "" {
		missing = append(missing, "kind")
	} else if !e.Kind.Valid() {
		unknown = append(unknown, fmt.Sprintf("kind %q", string(e.Kind)))
	}
	if e.Reason == "" {
		missing = append(missing, "reason")
	} else if !e.Reason.Valid() {
		unknown = append(unknown, fmt.Sprintf("reason %q", string(e.Reason)))
	}
	if strings.TrimSpace(e.Source) == "" {
		missing = append(missing, "source")
	}
	if strings.TrimSpace(e.Summary) == "" {
		missing = append(missing, "summary")
	}
	if e.OccurredAt.IsZero() {
		missing = append(missing, "occurredAt")
	}
	if len(missing) > 0 {
		return fmt.Errorf("refusing to write a dead letter with no %s: it would be a record of "+
			"a failure that nobody reading it could act on", strings.Join(missing, ", "))
	}
	if len(unknown) > 0 {
		return fmt.Errorf("refusing to write a dead letter with an undeclared %s: it would be a "+
			"record of a failure that no reader filtering on the declared vocabulary could find",
			strings.Join(unknown, " and "))
	}
	return nil
}

// Marshal renders an envelope for the wire, refusing an unusable one.
func Marshal(e Envelope) ([]byte, error) {
	if err := e.Validate(); err != nil {
		return nil, err
	}
	return json.Marshal(e)
}

// Unmarshal reads an envelope back. It does not Validate: a record already on the stream
// is evidence whatever its shape, and refusing to read one written by an older build
// would turn a field that was added later into a consumer that cannot start.
func Unmarshal(b []byte) (Envelope, error) {
	var e Envelope
	if err := json.Unmarshal(b, &e); err != nil {
		return Envelope{}, err
	}
	return e, nil
}

// Writer is the part of messaging.MessageWriter a sink needs. It is narrowed here so the
// sink's failure handling — which is the whole reason this type exists — can be driven by
// a test without a broker.
type Writer interface {
	WriteMessages(ctx context.Context, msgs ...messaging.Message) error
}

// writeAttempts bounds the in-process retries of a dead-letter write.
//
// 🔴 THE RETRY IS NOT OPTIMISM, IT IS THE ONLY CHANCE LEFT. Every caller of this package
// writes on the FINAL delivery — the redelivery cap is exhausted, which is why they are
// giving up — so JetStream will not redeliver the original whatever the consumer does
// with it. Leaving it unacked there does not buy another attempt; it strands the message,
// never processed and never recorded.
const writeAttempts = 3

// writeBackoff paces those attempts. Short, because the caller is holding a consumer
// goroutine while it runs and the failure it is retrying is a broker write.
const writeBackoff = 100 * time.Millisecond

// writeDeadline bounds the whole write, retries included, so a broker that accepts a
// connection and then stops answering cannot hold a consumer goroutine forever.
const writeDeadline = 30 * time.Second

// Producer is one service's identity as a writer of dead letters: the source every letter
// it writes is stamped with, and the one counter its losses are counted on.
//
// 🔑 IT IS BUILT ONCE PER PROCESS, IN THE INITIALIZE PHASE, AND EVERY SINK THE SERVICE
// USES COMES FROM IT. Two things used to be declared per service and are declared here
// instead, because each went wrong while it was a per-service copy:
//
//   - The source. Each producer filled Envelope.Source by hand from an area field it
//     copied off its Microservice, and one service's constructor lost that copy in a
//     refactor. Every letter it wrote from then on was refused by Validate and lost.
//   - The loss counter. Each service declared its own, under its own name, and the alert
//     over them enumerated the names by hand — so a service whose loss was counted under
//     a different shape was simply not in the sum, and its losses alerted nobody.
//
// Now the counter is `devicechain_<area>_dead_letter_lost_total` for every service, built
// here and nowhere else, so an alert can select every adopter by name and there is no
// list to keep. A service with two sinks shares the one counter, which is also why it
// must not be built in the NATS start callback: that callback runs on every start, and a
// second registration of the same name panics.
//
// 🔑 IT IS ALSO THE ONE PLACE THAT DECIDES WHETHER A LETTER MAY BE WRITTEN FOR A TENANT. A
// tenant that has been deleted gets none, from any of this producer's sinks or from the
// max-delivery recorder: its data is being erased, and a letter is a new record of it (see
// TenantDeleted).
type Producer struct {
	source string
	lost   prometheus.Counter

	// ms is read for the tenant-deletion gate's configuration, which is not loaded yet when
	// the producer is built.
	ms       *core.Microservice
	gateOnce sync.Once
	gate     func(string) bool
}

// NewProducer builds the producer for ms. It panics on a nil ms or a blank functional
// area: a producer with no area would stamp every letter with a source Validate refuses,
// and there is no runtime condition to handle here — it is a wiring mistake, fixed at
// startup or not at all.
//
// The counter is exported at zero from construction, so a series that has never moved
// reads as "nothing lost" rather than as absent.
func NewProducer(ms *core.Microservice) *Producer {
	if ms == nil {
		panic("deadletter: NewProducer needs the producing Microservice; it names the source " +
			"of every letter and the counter its losses are counted on")
	}
	if strings.TrimSpace(ms.FunctionalArea) == "" {
		panic("deadletter: NewProducer needs a Microservice with a functional area; every " +
			"letter it stamped would have no source, and Validate would refuse them all")
	}
	return &Producer{
		ms:     ms,
		source: ms.FunctionalArea,
		lost: ms.NewCounter(LostCounterName,
			"Dead letters this service gave up on and could NOT record: the work is gone with "+
				"no letter anywhere. Either the write failed on every attempt (the broker was "+
				"unreachable or refusing, or out of storage), or the service refused its own "+
				"letter as malformed, which is a defect in the service, or a service could not "+
				"encode a record of failure it must publish (the source is acknowledged and nothing "+
				"published says it failed, also a defect in the service), or a dead-letter reader "+
				"(the store or the command writeback) ran out of deliveries on a letter, which then "+
				"ages out of the stream possibly unstored. The pod's LOST error log line says which."),
	}
}

// LostCounterName is the name, below the service's namespace and subsystem, of the counter
// every Producer registers: it exports as devicechain_<area>_dead_letter_lost_total, which
// is what the DeadLetterWriteLost alert selects on.
const LostCounterName = "dead_letter_lost_total"

// NewSink builds a sink over w, a writer scoped to the dead-letter subject. A letter it
// cannot record is counted on this producer's dead_letter_lost_total.
//
// It panics on a nil producer or writer. A service with no dead-letter writer does not
// build a sink at all; it passes a nil *Sink to the component, which is what "disabled"
// means at every call site.
func (p *Producer) NewSink(w Writer) *Sink {
	p.mustBeBuilt("NewSink")
	if w == nil {
		panic("deadletter: NewSink needs a writer; pass a nil *Sink to disable dead-lettering")
	}
	return &Sink{writer: w, source: p.source, onLoss: func(error) { p.lost.Inc() }, deleted: p.TenantDeleted}
}

// NewIndexSink builds a sink whose loss is the CALLER'S to count, through onLoss, and is
// never counted on dead_letter_lost_total.
//
// 🔴 IT IS ONLY FOR A LETTER THAT IS A COPY OF SOMETHING ALREADY DURABLE ELSEWHERE. The
// one user is the connectors service, whose index entry points at a verbatim copy it has
// already written to its own dead subject: losing the index entry loses the listing, not
// the work, so it must not page anyone at the severity of a real loss. A producer whose
// letter IS the only record must use NewSink — choosing this one to keep its losses out
// of the critical alert would make them silent. onLoss is required, for the same reason:
// an index sink with no hook would count its losses nowhere.
func (p *Producer) NewIndexSink(w Writer, onLoss func(err error)) *Sink {
	p.mustBeBuilt("NewIndexSink")
	if w == nil {
		panic("deadletter: NewIndexSink needs a writer")
	}
	if onLoss == nil {
		panic("deadletter: NewIndexSink needs a loss hook; an index sink's losses are " +
			"counted by its caller or not at all")
	}
	return &Sink{writer: w, source: p.source, onLoss: onLoss, deleted: p.TenantDeleted}
}

// Lost counts one loss on dead_letter_lost_total, for a producer whose give-up write cannot
// go through a Sink: the connectors service's verbatim copy, which goes to its own subject as
// raw bytes, and a service's record of a failure that is not a letter at all but is lost the
// same way when it cannot be encoded. Whatever writes it, a loss is
// counted on the same series, or the alert that selects that series by name does not see it.
func (p *Producer) Lost() {
	p.mustBeBuilt("Lost")
	p.lost.Inc()
}

// TenantDeleted reports whether tenant has been through the delete door, in which case no
// letter is written for it: consumers settle an erased tenant's message without one
// (messaging.Dispose), and this is the same rule applied to every other give-up — a letter
// is a new record of a tenant whose data is being erased, whatever the failure that caused
// it. Every sink this producer builds and the max-delivery recorder ask it; it is exported
// for the give-up records that are written past a sink — a verbatim copy on a service's own
// dead-letter subject, a failed-events record — so they follow the same rule.
//
// It asks the platform's tenant-deletion gate, built on first use because the instance
// configuration it reads is loaded after the producer is built. The gate is cached and
// fails OPEN — an unconfigured gate or an unanswerable lookup reads "not deleted" — so a
// letter it lets through is stored, and swept by the purge with the rest of the tenant's
// rows. What it can never do is drop a letter for a tenant that was not deleted.
func (p *Producer) TenantDeleted(tenant string) bool {
	p.mustBeBuilt("TenantDeleted")
	p.gateOnce.Do(func() {
		infra := p.ms.InstanceConfiguration.Infrastructure
		// nil gates: the owning service reports the gate's state on its own gauge, and this
		// is the same configuration read a second time.
		peers := svcclient.NewPeers(infra, p.ms.FunctionalArea)
		p.gate = tenantLifecycleGate(peers, nil)
	})
	return p.gate != nil && p.gate(tenant)
}

// UseTenantGate makes gate the producer's tenant-deletion gate in place of the one it would
// build from the instance configuration, so a test can answer TenantDeleted without a
// user-management behind it. It takes effect only BEFORE the gate is first asked for, and
// reports whether it did: the gate is built once and never swapped, so a later call cannot
// change an answer a sink has already relied on.
func (p *Producer) UseTenantGate(gate func(string) bool) bool {
	p.mustBeBuilt("UseTenantGate")
	used := false
	p.gateOnce.Do(func() {
		p.gate = gate
		used = true
	})
	return used
}

func (p *Producer) mustBeBuilt(call string) {
	if p == nil {
		panic("deadletter: " + call + " on a nil *Producer; build one with NewProducer in " +
			"the initialize phase")
	}
}

// Sink writes dead letters to the platform's dead-letter subject for a tenant. Build one
// with Producer.NewSink (or, for an index copy only, Producer.NewIndexSink).
//
// 🔑 IT EXISTS SO THE WRITE-FAILURE HANDLING IS WRITTEN ONCE. The handling is the
// non-obvious part of an arm, it is identical at every call site, and it is the part that
// is wrong by default: the natural thing to write is "log and leave it unacked", which
// reads as "we will try again" and means "this message is now lost, silently".
type Sink struct {
	writer Writer
	// source is stamped on every letter; see Envelope.Source.
	source string
	// onLoss is called exactly once when the letter could not be recorded at all — its
	// write failed on every attempt, or it was refused before any attempt. For a sink from
	// Producer.NewSink it counts the producer's dead_letter_lost_total; the loss is counted
	// HERE rather than off the returned error, so the counter cannot drift away from the
	// condition it claims to measure.
	onLoss func(err error)
	// deleted is the producer's TenantDeleted: a letter for a deleted tenant is not written.
	// Every sink a producer builds carries it; only the max-delivery recorder's own sink
	// leaves it nil, because the recorder asks the same question itself before it writes
	// anything (the verbatim copy included).
	deleted func(string) bool
}

// detach returns a context carrying ctx's values — the TENANT, which is what scopes the
// subject — but not its cancellation, bounded instead by writeDeadline.
//
// 🔴 THE CALLER'S CONTEXT IS THE CONSUMER'S, AND IT IS CANCELLED AT SHUTDOWN. Writing the
// letter under it means a rolling restart arriving mid-arm cuts the retries — on a message
// that has exhausted its redelivery cap, so nothing will bring it back. The very moment a
// consumer is being stopped is when it is most likely to be mid-failure, so honouring
// cancellation here loses exactly the letters most worth having. The deadline is what
// keeps that from becoming "block shutdown forever" instead.
func detach(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), writeDeadline)
}

// Write records one dead letter that is NOT about a consumed message — a publish that never
// reached the bus, say. ctx must carry the tenant, which is what scopes the subject; a
// context without one is refused by the writer, fail-closed.
//
// It stamps the producer's source on e before anything else; see Envelope.Source.
//
// 🔴 IT REFUSES AN ENVELOPE CARRYING A Sequence, counted as a loss like any other refusal.
// A sequence says the letter is about a consumed message, and such a letter must go through
// WriteFor: that is where its dedup id comes from, and without it the letter and the
// platform's max-delivery recorder's letter about the same delivery would both be stored.
//
// It returns an error only when the letter could not be recorded — refused as malformed,
// or not written after every attempt — at which point the work is LOST, and the loss has
// already been counted through onLoss. A caller that ignores the error is not thereby
// hiding anything.
func (s *Sink) Write(ctx context.Context, e Envelope) error {
	if e.Sequence != 0 {
		err := errors.New("the envelope carries a stream sequence, so it is about a consumed message " +
			"and must be written with WriteFor")
		s.onLoss(err)
		return fmt.Errorf("dead letter LOST — %s was refused before any write, a defect in the "+
			"producing service: %w", e.Kind, err)
	}
	return s.write(ctx, e, "", "")
}

// WriteFor records one dead letter about msg, a message this service CONSUMED and is giving
// up on. ctx must carry the tenant, as for Write.
//
// It fills what msg already knows, so an arm cannot get it wrong:
//
//   - Kind, from the declaration of the stream msg came from (msg.Origin().Suffix; see
//     streams.Stream.DeadLetterKind). The kind of a letter is a property of the stream, not
//     a choice each arm makes, because the platform's max-delivery recorder letters the same
//     stream's abandoned deliveries and the two must agree.
//   - Subject, Sequence, Attempts and Correlation, from msg.
//   - the dedup id, OriginID(msg), which the recorder derives for the same delivery.
//
// 🔴 EACH OF THESE IS REFUSED, counted as a loss and returned, because each is a defect in
// the caller rather than a condition to handle: a preset e.Kind (a second place deciding the
// kind), a message with no Origin (not from a durable reader, so there is nothing to derive
// from), and a message from a stream declared streams.NotLettered.
func (s *Sink) WriteFor(ctx context.Context, msg messaging.Message, e Envelope) error {
	return s.writeFor(ctx, msg, e, nil)
}

// WriteForPart is WriteFor for a consumed message that yields several INDEPENDENT letters —
// REACT sheds two connector actions of one derived event, say, and each is its own record.
// Everything WriteFor fills is filled the same way, and its refusals are identical; the one
// difference is the dedup id, OriginID(msg)+".part."+part ("" when OriginID is ""). So two
// parts of one message are two letters, a redelivery of the same part collapses onto the
// first, and neither collides with the plain OriginID the max-delivery recorder and an
// in-handler arm share — a part letter never suppresses the letter about the whole message,
// nor is suppressed by it.
//
// 🔴 AN EMPTY part, OR ONE CONTAINING WHITESPACE, IS REFUSED and counted as a loss, like
// every other refusal here. An empty part would publish the id "<origin>.part." for every
// part, collapsing distinct letters into one — a silent loss on the dedup window rather than
// a harmless duplicate.
func (s *Sink) WriteForPart(ctx context.Context, msg messaging.Message, part string, e Envelope) error {
	return s.writeFor(ctx, msg, e, &part)
}

// writeFor is the one derivation behind WriteFor and WriteForPart. part is nil for a letter
// about the whole message.
func (s *Sink) writeFor(ctx context.Context, msg messaging.Message, e Envelope, part *string) error {
	o := msg.Origin()
	var refusal error
	kind := streams.DeadLetterKindFor(o.Suffix)
	switch {
	case part != nil && (*part == "" || strings.IndexFunc(*part, unicode.IsSpace) >= 0):
		refusal = fmt.Errorf("the letter part %q is empty or contains whitespace, so it cannot tell "+
			"one part of the message from another", *part)
	case e.Kind != "":
		refusal = fmt.Errorf("the envelope presets kind %q; WriteFor derives it from the stream", e.Kind)
	case kind == "":
		refusal = fmt.Errorf("the message has no origin on a declared stream (suffix %q), so no kind "+
			"or dedup id can be derived; only a message from a durable reader can be lettered with WriteFor",
			o.Suffix)
	case kind == streams.NotLettered:
		refusal = fmt.Errorf("stream %q is declared NotLettered; a give-up on it is never lettered", o.Suffix)
	}
	if refusal != nil {
		s.onLoss(refusal)
		return fmt.Errorf("dead letter LOST — refused before any write, a defect in the producing "+
			"service: %w", refusal)
	}
	e.Kind = Kind(kind)
	e.Subject = msg.Subject
	e.Sequence = o.Seq
	e.Attempts = msg.NumDelivered
	e.Correlation = msg.CorrelationID()
	id := OriginID(msg)
	if part != nil && id != "" {
		id += ".part." + *part
	}
	return s.write(ctx, e, id, o.Suffix)
}

// OriginID is the dedup id of a letter about msg: "mdl.<stream>.<consumer>.<seq>" from its
// Origin, or "" — no dedup at all — when any part is missing or the sequence is 0. An id
// built from a partial origin would collide across unrelated messages, which on a dedup
// window is a silent loss rather than a harmless duplicate.
func OriginID(msg messaging.Message) string {
	o := msg.Origin()
	return originID(o.Stream, o.Consumer, o.Seq)
}

func originID(stream, consumer string, seq uint64) string {
	if stream == "" || consumer == "" || seq == 0 {
		return ""
	}
	return fmt.Sprintf("mdl.%s.%s.%d", stream, consumer, seq)
}

// write is the one write path: validate, then retry within the detached deadline. dedupID,
// when set, is published as the letter's Nats-Msg-Id.
//
// A letter for a deleted tenant (Producer.TenantDeleted) is not written, and that is not a
// loss: nothing is counted on onLoss and nil is returned, because the record is withheld on
// purpose rather than failed. A context with no tenant is left for the writer to refuse,
// fail-closed, as before.
func (s *Sink) write(ctx context.Context, e Envelope, dedupID, suffix string) error {
	if tenant, ok := core.TenantFromContext(ctx); ok && s.deleted != nil && s.deleted(tenant) {
		log.Info().Str("tenant", tenant).Str("kind", string(e.Kind)).Str("source", s.source).
			Msg("Not dead-lettering for a deleted tenant; its data is being erased.")
		return nil
	}
	e.Payload = payloadFor(suffix, e.Kind, e.Payload)
	return s.writePrepared(ctx, e, dedupID)
}

// payloadFor is the payload a letter may keep. Classification is by the ORIGIN STREAM's
// declaration (streams.Stream.PlatformAuthored), not by the letter's kind: only a stream
// declared platform-authored keeps its payload verbatim, and anything else - an undeclared
// stream, a new one - is redacted of credential material. With no origin stream (a plain
// Write) the kind decides, and only a kind all of whose streams are platform-authored
// keeps its payload.
func payloadFor(suffix string, kind Kind, p []byte) []byte {
	if len(p) == 0 {
		return p
	}
	if suffix != "" {
		if streams.PlatformAuthoredFor(suffix) {
			return p
		}
	} else if streams.KindPlatformAuthored(string(kind)) {
		return p
	}
	return payloadredact.Redact(p, payloadredact.DiagnosticMaxBytes)
}

// writePrepared writes a letter whose payload has already been through payloadFor.
func (s *Sink) writePrepared(ctx context.Context, e Envelope, dedupID string) error {
	e.Source = s.source
	body, err := Marshal(e)
	if err != nil {
		s.onLoss(err)
		return fmt.Errorf("dead letter LOST — %s was refused before any write, a defect in "+
			"the producing service: %w", e.Kind, err)
	}
	msg := messaging.Message{Value: body, DedupID: dedupID}
	if e.Correlation != "" {
		msg = msg.WithCorrelationID(e.Correlation)
	}
	attempts, err := writeWithRetries(ctx, s.writer, msg)
	if err != nil {
		s.onLoss(err)
		return fmt.Errorf("dead letter LOST — %s could not be written in %d attempt(s) and its "+
			"source message will not redeliver: %w", e.Kind, attempts, err)
	}
	return nil
}

// writeWithRetries writes msg with the bounded retries every give-up write gets, under a
// context detached from the caller's cancellation (see detach). It reports how many attempts
// it made.
func writeWithRetries(ctx context.Context, w Writer, msg messaging.Message) (int, error) {
	wctx, cancel := detach(ctx)
	defer cancel()
	var err error
	attempts := 0
	for attempts < writeAttempts {
		attempts++
		if err = w.WriteMessages(wctx, msg); err == nil {
			return attempts, nil
		}
		if attempts < writeAttempts {
			select {
			case <-time.After(writeBackoff):
			case <-wctx.Done():
				// The deadline, not the caller's shutdown — see detach.
				attempts = writeAttempts
			}
		}
	}
	return attempts, err
}
