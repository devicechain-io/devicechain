// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/streams"
)

// The COMMAND-PLANE subject suffixes, re-exported from the single stream
// declaration in core/streams so transport call sites can name them without
// reaching past the messaging layer. They are aliases, not copies: a rename in
// the declaration breaks the build here rather than leaving a stale literal that
// silently stops matching.
const (
	// SubjectDeviceCommands carries persisted commands OUT to devices. It is
	// PER-DEVICE: the concrete subject carries the target device's token as a final
	// segment, "{instance}.{tenant}.device-commands.{deviceToken}", so the broker
	// grant can confine a device to its own commands. See DeviceScopedSubject.
	SubjectDeviceCommands = streams.DeviceCommands
	// SubjectCommandResponses carries a device's response to a command back IN. Like
	// SubjectDeviceCommands it is PER-DEVICE — "{instance}.{tenant}.command-responses.
	// {deviceToken}" — because the broker grant confines a device to its own subject,
	// which makes the token the one AUTHENTICATED statement of who answered. One
	// consumer still reads them all; see the declaration in core/streams for why the
	// identity cannot live in the payload instead.
	SubjectCommandResponses = streams.CommandResponses
	// SubjectDeviceDesired carries desired state DOWN to a device, and
	// SubjectDeviceReports carries a device's reports UP. Both are PER-DEVICE exactly as
	// SubjectDeviceCommands is ("{instance}.{tenant}.device-desired.{deviceToken}"), and
	// device-management publishes the first and consumes the second.
	SubjectDeviceDesired = streams.DeviceDesired
	SubjectDeviceReports = streams.DeviceReports
)

// IsPerDeviceSuffix reports whether a suffix addresses an individual device.
//
// The answer comes from the stream declaration rather than a set kept here,
// because the STREAM shape and the PUBLISH shape are decided in different places
// — the stream at ensureStream, the subject at write time. Deriving both from one
// declaration is what stops them disagreeing, which would show up as publishes
// silently landing in no stream at all.
func IsPerDeviceSuffix(suffix string) bool {
	return streams.IsPerDevice(suffix)
}

// DeviceScopedSubject builds the concrete per-device subject a command is
// published to: "{instance}.{tenant}.{suffix}.{deviceToken}".
func DeviceScopedSubject(instanceId, tenant, suffix, deviceToken string) string {
	return fmt.Sprintf("%s.%s.%s.%s", instanceId, tenant, suffix, deviceToken)
}

// ConcreteSubjectFor builds the concrete subject a declared stream's producer
// publishes to, dispatching on the stream's shape.
//
// It exists because callers were reconstructing this by hand — "ScopedSubject,
// unless IsPerDeviceSuffix, then DeviceScopedSubject" — which is a copy of the
// shape arithmetic that does not fail when a new shape appears; it just quietly
// returns a subject the stream does not have. Both subject-disjointness tests
// were doing exactly that, and both would have gone on passing about a fiction
// when the capture stream landed. One constructor means a new shape breaks the
// build at every site instead.
//
// deviceToken is used only by the shapes that carry one.
func ConcreteSubjectFor(instanceId, tenant, suffix, deviceToken string) string {
	switch streams.ShapeOf(suffix) {
	case streams.ShapeGatewayDesired:
		// Inventory checks use a representative pair. Purges must cover every
		// gateway, including children that have moved to another gateway.
		gateway := "gw-" + deviceToken
		if deviceToken == "*" {
			gateway = "*"
		}
		return GatewayDesiredSubject(instanceId, tenant, gateway, deviceToken)
	case streams.ShapeTenantDevice:
		return DeviceScopedSubject(instanceId, tenant, suffix, deviceToken)
	case streams.ShapeDeviceEvents:
		return DeviceEventsSubject(instanceId, tenant, deviceToken)
	default:
		return ScopedSubject(instanceId, tenant, suffix)
	}
}

// TenantSubjectFilter is the subject pattern matching every message ONE TENANT has on a
// declared stream — the filter a tenant-scoped purge hands JetStream (ADR-077).
//
// It goes through ConcreteSubjectFor rather than restating the shape arithmetic, for the
// reason that function's own doc gives: a hand-built filter does not fail when a new shape
// appears, it quietly matches nothing, and "purged 0 messages" is indistinguishable from
// "there were none". A filter that is wrong in that direction leaves a deleted tenant's
// messages on the broker for a successor at a reused token to receive.
//
// Wildcard every device token, including both the gateway and its child.
func TenantSubjectFilter(instanceId, tenant, suffix string) string {
	return ConcreteSubjectFor(instanceId, tenant, suffix, "*")
}

// TenantSubjectFilters is every filter a tenant-scoped purge hands JetStream for one stream:
// TenantSubjectFilter, and for the device-events capture stream also the tenant's gateway
// subjects, which a purge of the device shape alone would leave on the broker.
func TenantSubjectFilters(instanceId, tenant, suffix string) []string {
	filters := []string{TenantSubjectFilter(instanceId, tenant, suffix)}
	if streams.ShapeOf(suffix) == streams.ShapeDeviceEvents {
		filters = append(filters,
			fmt.Sprintf("%s.%s.%s.*.%s.*.%s", instanceId, tenant, SegmentGateways, SegmentDevices, SegmentEvents),
			fmt.Sprintf("%s.%s.%s.*.%s", instanceId, tenant, SegmentDevices, SegmentUplink))
	}
	return filters
}

// StreamSubject is the subject pattern a suffix's stream captures, per its
// declared shape. A tenant-scoped suffix captures "{instance}.*.{suffix}"; a
// per-device one captures an extra level, "{instance}.*.{suffix}.*", so every
// device's subject falls inside one stream while each device is granted only its
// own; a device-events CAPTURE stream captures the inbound telemetry shape,
// "{instance}.*.devices.*.events", where the suffix names the stream but appears
// nowhere in the subject.
//
// It PANICS for an advisory-shaped suffix, which captures a LIST of subjects outside the
// instance's tree (see StreamSubjects) and so has no single pattern to return. Nothing
// reads such a stream through a subject — only the max-delivery recorder reads it, by
// exact filter — so a caller reaching here with one is a wiring defect.
func StreamSubject(instanceId, suffix string) string {
	switch streams.ShapeOf(suffix) {
	case streams.ShapeGatewayDesired:
		return GatewayDesiredWildcard(instanceId)
	case streams.ShapeTenantDevice:
		return WildcardSubject(instanceId, suffix) + ".*"
	case streams.ShapeDeviceEvents:
		panic(fmt.Sprintf("messaging: %q captures two subjects (a device's own and a gateway's); use StreamSubjects", suffix))
	case streams.ShapeAdvisory:
		panic(fmt.Sprintf("messaging: %q is an advisory capture with no single subject; use StreamSubjects", suffix))
	default:
		return WildcardSubject(instanceId, suffix)
	}
}

// StreamSubjects is the list of subjects a suffix's stream captures. For every shape but
// one it is StreamSubject's single pattern. For the advisory shape it is one subject per
// captured declared stream of this instance (streams.MaxDeliveriesCaptured): the broker's max-delivery advisory for any
// durable on that stream, "$JS.EVENT.ADVISORY.CONSUMER.MAX_DELIVERIES.<stream>.*".
//
// Per stream rather than one wildcard, because the instance prefix sits INSIDE the stream
// name token and a NATS wildcard matches only whole tokens: the only single pattern that
// would do is every stream on the broker, which captures other instances' advisories into
// this one's work queue.
func StreamSubjects(instanceId, suffix string) []string {
	return StreamSubjectsWith(instanceId, suffix, false)
}

// StreamSubjectsWith is StreamSubjects for an instance that may have opted in to raw device
// payloads; only the device-events capture stream's list depends on it. The advisory
// shape excludes streams whose MaxDeliveriesUncaptured reason is non-empty, preserving
// the subject list earlier releases verify exactly during rolling upgrades.
func StreamSubjectsWith(instanceId, suffix string, uplinks bool) []string {
	if streams.ShapeOf(suffix) == streams.ShapeDeviceEvents {
		return DeviceEventsSubjectsWith(instanceId, uplinks)
	}
	if streams.ShapeOf(suffix) != streams.ShapeAdvisory {
		return []string{StreamSubject(instanceId, suffix)}
	}
	out := make([]string, 0, len(streams.All))
	for _, s := range streams.All {
		if !streams.MaxDeliveriesCaptured(s.Suffix) {
			continue
		}
		out = append(out, AdvisorySubject(StreamName(instanceId, s.Suffix), "*"))
	}
	return out
}

// maxDeliveriesAdvisoryPrefix is where nats-server publishes a durable's max-delivery
// advisory, followed by ".<stream>.<durable>".
const maxDeliveriesAdvisoryPrefix = "$JS.EVENT.ADVISORY.CONSUMER.MAX_DELIVERIES"

// AdvisorySubject is the subject of the broker's max-delivery advisory for one durable:
// "$JS.EVENT.ADVISORY.CONSUMER.MAX_DELIVERIES.<stream>.<durable>". Stream and durable names
// are single tokens here (StreamName and DurableName sanitize the dots out), which is what
// lets the subject be split back into the two.
func AdvisorySubject(stream, durable string) string {
	return maxDeliveriesAdvisoryPrefix + "." + stream + "." + durable
}

// Origin locates a CONSUMED message: which declared stream it came from, through which
// durable, and at what sequence. The durable reader sets it on every message it hands out;
// it is the zero Origin on produced and synthetic messages.
//
// 🔑 IT IS WHAT A DEAD LETTER ABOUT THE MESSAGE IS DERIVED FROM, and that is why it rides
// the message instead of being passed alongside. A letter's kind is declared per stream
// (core/streams), and its dedup id is (stream, durable, sequence): two writers of a letter
// about one delivery — a service's own arm and the platform's max-delivery recorder — land
// ONCE only if both derive those from the same place. The arm reads them here; the
// recorder reads them from the broker's advisory, which names the same three.
type Origin struct {
	// Suffix is the declared stream suffix (core/streams).
	Suffix string
	// Stream and Consumer are the JetStream stream and durable names.
	Stream   string
	Consumer string
	// Seq is the message's stream sequence, 0 when the broker metadata was unavailable.
	Seq uint64
}

// Origin returns where a consumed message came from; see Origin.
func (m Message) Origin() Origin {
	return m.origin
}

// WithOrigin returns a copy of m carrying o. Readers set the origin directly; this is for a
// test that builds a consumed message by hand and needs it to be attributable.
func (m Message) WithOrigin(o Origin) Message {
	m.origin = o
	return m
}

// WithSendCheck attaches a check that decides, once the message's turn has come and directly before the
// first send, whether it still goes out. When check fails nothing is sent and its error is returned.
func (m Message) WithSendCheck(check func() error) Message {
	m.sendCheck = check
	return m
}

func (m Message) checkSend() error {
	if m.sendCheck == nil {
		return nil
	}
	return m.sendCheck()
}

// Message is a transport-neutral message envelope used by producers and
// consumers across services. It replaces the previous direct dependency on
// segmentio/kafka-go's Message type.
//
//   - On publish, the subject is always derived from the tenant in context
//     ("{instance}.{tenant}.{suffix}", fail-closed); the Subject field is not
//     read by the writer.
//   - On delivery, Subject is the concrete subject the message was published to,
//     carrying the tenant as its second dot-segment (see ParseTenantFromSubject).
//
// Key is retained for producer-side fidelity (it was the Kafka partition key);
// it is currently producer-local and not transmitted, since no consumer reads it.
//
// NumDelivered is the JetStream delivery attempt count for a consumed message
// (1 on first delivery); it is 0 for produced or synthetic (unit-test) messages.
// Consumers use it to bound redelivery before routing a poison message to the
// dead-letter path (see MaxDeliver).
//
// A consumed message also carries an opaque acknowledger (set by the reader) so
// the consumer can Ack it only after the message has been durably handled.
// Produced and synthetic messages carry none, so Ack is a no-op on them — tests
// and producers need not change.
//
// There is deliberately NO Nak: a transient handling failure is retried by simply
// NOT acking, which lets the consumer's AckWait (60s) pace redelivery so MaxDeliver
// spans minutes. An explicit Nak asks the broker to redeliver IMMEDIATELY (~1 RTT),
// which turns MaxDeliver into a ~1.4ms fuse that blows INSIDE any downstream outage
// and dead-letters the whole flow — the platform-wide bug this type no longer lets a
// consumer wire. The reference disposition, with the full rationale, is the settler
// in event-sources' gateway_jetstream.go (ADR-030).
type Message struct {
	sendCheck func() error
	// QueuedAt is local admission time for an async publish with an upstream
	// queue (external MQTT). Never derive it from a device or broker timestamp.
	QueuedAt time.Time `json:"-"`

	Subject      string
	Key          []byte
	Value        []byte
	NumDelivered int
	// StreamSeq is the JetStream stream sequence of a consumed message — a durable,
	// gapless, monotonically-increasing position in the stream. It is the stable id a
	// checkpointing consumer (the event-processing DETECT engine, ADR-051) needs to
	// dedup already-applied events after a restart-and-replay: the engine records the
	// highest applied StreamSeq in its committed snapshot and drops any redelivery at
	// or below it. It is 0 for produced/synthetic messages and for a consumed message
	// whose broker metadata is unavailable (non-JetStream), so consumers that don't
	// checkpoint are unaffected.
	StreamSeq uint64
	// StreamGeneration is the creation time of the stream that delivered this
	// message. It travels with buffered messages and envelope members.
	StreamGeneration time.Time
	// NumPending is how many messages the broker still had queued for this consumer, not yet
	// delivered, when it delivered this one (the JetStream delivery metadata). Zero means the reader
	// was caught up as of this delivery. It is meaningful only on a message read through a durable
	// consumer that also carries an AppendTime; the by-sequence replay readers do not know it and
	// leave it zero. The ingest gate's lag estimate uses it to tell a reader that is current from one
	// working through a backlog.
	NumPending uint64
	// AppendTime is the broker's timestamp for when a consumed message was written
	// to the stream — server-assigned, never supplied by the publisher. For the
	// ingest capture stream (ADR-030) the write happens before the device is
	// PUBACKed, so it marks when the message REACHED the platform, not when we got
	// round to reading it.
	//
	// That distinction only matters when a consumer is behind, and then it matters
	// a great deal: a per-tenant rate gate fed arrival time meters how fast WE are
	// draining, so a recovered backlog — which drains at fetch speed by definition —
	// looks like one enormous burst and is shed, discarding messages the device was
	// already told were safe. Fed this instead, the same backlog is metered against
	// the timeline it was actually produced on (core.TenantRateLimiter.AllowAt).
	//
	// It is the zero time for produced/synthetic messages and for a consumed message
	// whose broker metadata is unavailable (non-JetStream), which AllowAt reads as
	// "now" — the correct default for any path that is not replaying a backlog.
	AppendTime time.Time
	// DedupID, when non-empty, is published as the JetStream "Nats-Msg-Id" header,
	// making the write idempotent within the target stream's DuplicateWindow: a
	// second publish carrying an id already seen is acknowledged as success and
	// stored ONCE (ADR-030 amendment).
	//
	// Two properties of the mechanism decide how an id may be built, and both have
	// already produced defects here. It is STREAM-scoped, not tenant-scoped, so an
	// id that is not unique across tenants makes one tenant's message suppress
	// another's — a silent, unrecoverable loss that is worse than the duplicate it
	// was meant to prevent. And it dedups only what it can RECOGNIZE, so an id that
	// is not byte-identical across a redelivery of the same message silently does
	// nothing at all. An id must therefore be both tenant-scoped and derived only
	// from values that survive a redelivery unchanged.
	//
	// On a message CONSUMED from the MQTT gateway's message store (NewMqttMessageStoreReader)
	// the reader has already set it: the id the message's forward is published under,
	// MqttMessageStoreDedupID from the message's tenant, the epoch of the store incarnation it
	// was stored in and its sequence. Only the reader can name that epoch (see
	// mqttStoreView.epochOf); where it cannot show it, it leaves the id empty, and the cost is
	// a possible duplicate, never a suppressed message.
	//
	// It is 0-cost when unset: no header, no dedup, and the stream's window is
	// irrelevant. That is the correct posture for a producer whose duplicates are
	// prevented some other way — the HTTP ingest path has no broker redelivery at
	// all, so it sets none.
	DedupID string
	// BypassBackpressure lets this message through a writer whose stream is applying
	// backpressure (see ErrStreamBackpressure). A batch is admitted only if every message
	// in it carries the flag.
	//
	// It is for a presence transition — a device connected, disconnected, its node died —
	// published by a producer that has no durable retry: a refused one is simply gone, and
	// the device reads as connected (or not) until something else repairs it. They are
	// admitted into the margin the gate keeps below the stream's ceiling. That margin is also
	// what DiscardOld backstops, so this is not a promise the message survives a stream that
	// fills anyway; it is a promise the gate does not drop it.
	//
	// 🔴 NOTHING BOUNDS HOW MANY ARE ADMITTED. There is one per transition, not per reading,
	// but devices decide how often they transition: a fleet reconnecting in a loop (MQTT
	// connects, Sparkplug births and deaths, LwM2M registrations) can fill the margin, and then
	// DiscardOld evicts unread messages as it did before the gate existed.
	//
	// 🔴 NEVER SET IT ON TELEMETRY. A reading admitted past a closed gate is exactly the
	// message that would push an unread one out.
	BypassBackpressure bool
	// Headers carries transport metadata across the pipeline (E15). Today it holds
	// the correlation id used to follow a message through event-sources ->
	// device-management -> event-management/device-state. It is transmitted via
	// NATS message headers by the writer and populated from them by the reader.
	Headers map[string]string

	onAck func()
	ack   Acknowledger
	// origin is where a consumed message came from; see Origin.
	origin Origin
	// slot is this message's claim on a capacity reader's pool (ReaderWithCapacity), and
	// carries the time it was fetched. Nil for every message a capacity reader did not
	// produce, which is what makes AckDeadline zero and Release a no-op on them.
	slot *slot
	// member is set on a message that stands for one member of an event envelope; see
	// SplitEnvelope.
	member *memberInfo
	// split is set on a message read from inbound-events that is a member republished alone
	// out of an envelope; see HeaderRetry.
	split *splitOrigin
	// Trace state (see tracing.go): reader/producer-side, nil when tracing is off.
	traceContext context.Context
	traceMembers []TraceMember
}

// AckDeadline is when the broker will redeliver this message if it has not been acked: its
// fetch time plus the AckWait its durable was created with. It is the budget a worker making
// a slow send should measure from — the broker's clock started at fetch, not at dequeue.
//
// 🔴 IT IS THE ZERO TIME UNLESS THE MESSAGE CAME FROM A CAPACITY READER. A reader that fetches
// full batches hands a message out an unknown time after its clock started, and stamping one
// would invite a consumer to re-base a budget onto a number that does not describe its queue.
// Zero is the honest answer there, and WithAckDeadline and AckDeadlineFrom treat it as "none".
func (m Message) AckDeadline() time.Time {
	if m.slot == nil {
		return time.Time{}
	}
	return m.slot.getDeadline()
}

// Release returns this message's capacity slot, so its reader can fetch another. It is
// idempotent, a no-op on a message without a slot, and a no-op once the slot's AckWait has run
// out (the reader already took it back). Ack releases on its own and Process releases when the
// worker returns, so a consumer rarely calls this directly.
func (m Message) Release() {
	if m.slot != nil {
		m.slot.release()
	}
}

// HeaderCorrelationID is the message-header key for the correlation id that ties
// together every message derived from one originating event (E15).
//
// It is short because it rides EVERY message the platform publishes: on the device path it
// is stored on every replica and delivered to every consumer of both the inbound and the
// resolved event, so each byte of the key is paid about six times per event. It was
// "Dc-Correlation-Id"; the 11 bytes saved are TestCorrelationHeaderIsCompact.
//
// Nothing reads the old key. A message published under it and consumed by a later build
// reads as carrying no correlation id, and gets a fresh one at its next hop: the cost is a
// broken log trail for the messages in flight across one upgrade, and the id is used for
// nothing but that trail.
const HeaderCorrelationID = "Dc-Cid"

// CorrelationID returns the message's correlation id, or "" when none is set.
func (m Message) CorrelationID() string {
	if m.Headers == nil {
		return ""
	}
	return m.Headers[HeaderCorrelationID]
}

// WithCorrelationID returns a copy of the message carrying id as its correlation
// id, so a producer can propagate the id from the message that triggered it onto
// the messages it emits. The headers map is copied so the original is untouched.
func (m Message) WithCorrelationID(id string) Message {
	headers := make(map[string]string, len(m.Headers)+1)
	for k, v := range m.Headers {
		headers[k] = v
	}
	headers[HeaderCorrelationID] = id
	m.Headers = headers
	return m
}

// Acknowledger is the transport-neutral ack handle threaded onto a consumed
// Message. The NATS reader implements it over the underlying *nats.Msg; it is
// kept off the public surface so the envelope stays transport-neutral and so a
// MessageReader can be mocked without one.
type Acknowledger interface {
	Ack() error
}

// NewConsumedMessage builds a consumed message carrying its delivery count,
// headers, and ack handle. Only message readers construct these; producers and
// tests use the plain struct literal (no acknowledger, so Ack is a no-op).
func NewConsumedMessage(subject string, value []byte, numDelivered int, headers map[string]string, ack Acknowledger) Message {
	return Message{Subject: subject, Value: value, NumDelivered: numDelivered, Headers: headers, ack: ack}
}

// Ack acknowledges that the message has been durably handled so it is not
// redelivered. It is a no-op when the message carries no acknowledger (a
// produced or synthetic message), so producers and unit tests are unaffected.
//
// On a message from a capacity reader it sends the ack and THEN returns the message's slot —
// whether or not the ack send errored. A failed ack leaves the message to be redelivered,
// and holding the slot until then would protect nothing: the redelivery is a new delivery
// with a slot of its own.
func (m Message) Ack() error {
	defer m.Release()
	if m.onAck != nil {
		m.onAck()
	}
	if m.ack == nil {
		return nil
	}
	return m.ack.Ack()
}

// NakWithDelay releases the local reader slot and asks the broker to redeliver.
func (m Message) NakWithDelay(delay time.Duration) error {
	defer m.Release()
	if n, ok := m.ack.(interface{ NakWithDelay(time.Duration) error }); ok {
		return n.NakWithDelay(delay)
	}
	return errors.New("message delivery does not support a delayed negative acknowledgement")
}

// progressAcknowledger is the optional half of an Acknowledger that can tell the broker a
// message is still being worked on, restarting its ack-wait clock without settling it.
type progressAcknowledger interface {
	InProgress() error
}

// CanProgress reports whether InProgress reaches the broker for this message: only then can a
// consumer hold it past its ack-wait. A produced or synthetic message, or one from a reader without
// a progress acknowledger, cannot be held, and InProgress on it is a no-op.
func (m Message) CanProgress() bool {
	_, ok := m.ack.(progressAcknowledger)
	return ok
}

// InProgress tells the broker the message is still being processed, which restarts its ack-wait
// so a slow handler is not redelivered the message it is still holding. It settles nothing: the
// message must still be acked (or left to redeliver). It is a no-op, reporting nil, on a message
// whose acknowledger cannot do it (a produced or synthetic message, or a reader without one).
func (m Message) InProgress() error {
	if p, ok := m.ack.(progressAcknowledger); ok {
		if err := p.InProgress(); err != nil {
			return err
		}
		// The broker's ack-wait restarted: so did this message's capacity slot's.
		if m.slot != nil {
			m.slot.extend()
		}
	}
	return nil
}

// ErrConcurrentRead is returned by ReadMessage when a second goroutine calls it
// while a first call is still in flight on the same reader. It is a programming
// error, not a transport condition: a caller cannot retry its way out of it, and it
// is deliberately NOT io.EOF, so a read loop that hits it logs rather than silently
// shutting itself down.
//
// It stays loud without being a spin: a loop paced by a core.ReadPacer logs it, backs off,
// and — since this error never clears on its own — runs out the pacer's budget and ends the
// process non-zero. That is a louder report than a log line per microsecond was, and unlike
// that one it survives contact with the log pipeline.
var ErrConcurrentRead = errors.New("messaging: ReadMessage is not safe for concurrent use; one goroutine per reader")

// MessageReader is the consumer-side abstraction (kept small for unit testing).
type MessageReader interface {
	// ReadMessage returns the next message, blocking until one is available, the
	// context is cancelled, or the stream ends (io.EOF).
	//
	// 🔴 ONE GOROUTINE PER READER. A reader buffers a fetched batch and hands it out
	// one message at a time, so two concurrent calls would race that buffer and can
	// deliver the same message twice or drop a batch. The NATS implementation REFUSES
	// the second caller with ErrConcurrentRead rather than serializing it, because
	// serializing removes the race but not the defect: two goroutines sharing one
	// durable would still split its deliveries between them, each acking messages the
	// other never saw. Fan out AFTER the read (hand the Message to a worker pool, as
	// notification-management does), not by sharing the reader.
	//
	// SEQUENTIAL use from different goroutines is fine and is done in the tree: a
	// startup goroutine may drain a reader to head and then hand it to the consumer
	// goroutine that reads it from then on. Only overlapping calls are refused.
	ReadMessage(ctx context.Context) (Message, error)
	HandleResponse(err error)
}

// TermBoundReader is implemented by a reader whose SUBSCRIPTION belongs to a
// leadership term rather than to the process. A Class-3 operator binds its readers
// when a term starts and unbinds them when it ends, which is what stops a pull
// request issued under the old term from being served after a successor has taken
// over: the NATS connection is process-wide and buffers across a reconnect, so the
// reply inbox is the only thing that can withhold consent.
//
// The two halves are deliberately asymmetric — see BindTerm and UnbindTerm on the
// NATS implementation for why the bind belongs at term START and never at term end.
//
// Unlike ReadMessage these two ARE safe to call from a goroutine other than the one
// reading the reader — which is the only way they can be used, since the term build
// and teardown do not run on the read loop. The implementation serializes them
// against each other and against the read loop's own self-heal re-bind, and a bind
// that loses that race to an UnbindTerm is refused rather than being allowed to
// restore the interest the unbind just withdrew.
type TermBoundReader interface {
	BindTerm() error
	UnbindTerm() error
}

// ReplayReader is a bounded, strictly-ordered read of a stream from a start
// sequence up to the head captured when it was opened. Read returns each message in
// ascending stream-sequence order and then io.EOF once the head has been delivered.
//
// It exists for the DETECT engine's restart replay (ADR-051): a durable consumer's
// post-crash redelivery is NOT ordered — a message held in Ack Pending past AckWait
// can be overtaken by a newer delivery — which would let the engine's idempotent
// "seq <= lastSeq" guard permanently discard a never-applied event. Replaying by
// sequence, in order, from the committed snapshot up to the head is what makes
// restart-and-replay correct. Kept transport-neutral so the consumer can be tested
// without a broker. Close releases the underlying ephemeral consumer.
type ReplayReader interface {
	Read(ctx context.Context) (Message, error)
	Close() error
}

// MessageWriter is the producer-side abstraction (kept small for unit testing).
//
// ctx supplies the tenant and a deadline, nothing else. Each publish waits at most
// until the earlier of ctx's deadline and 5 s. Cancelling ctx without a deadline does
// not cut it short; an expired deadline returns context.DeadlineExceeded; the 5 s
// ceiling returns nats.ErrTimeout.
type MessageWriter interface {
	WriteMessages(ctx context.Context, msgs ...Message) error
	// WriteToDevice publishes to a PER-DEVICE subject
	// ("{instance}.{tenant}.{suffix}.{deviceToken}") rather than the tenant-wide one,
	// so the broker grant can confine a device to its own messages instead of relying
	// on every device to filter correctly.
	//
	// It is a separate method rather than a field on Message so the compiler finds
	// every caller if the addressing changes again, and so a per-device suffix cannot
	// be published to by the tenant-wide path by omission.
	WriteToDevice(ctx context.Context, deviceToken string, msgs ...Message) error
	HandleResponse(err error)
}

// OrderedWriter publishes to one stream with several publishes awaiting the broker's
// acknowledgement at once, and reports every outcome IN THE ORDER IT WAS SUBMITTED, on one
// goroutine the writer owns. It is for a hot producer that must act on each outcome — ack a
// source, latch a failure — and must not do so concurrently. Build one with
// NatsManager.NewOrderedWriter.
//
// ctx supplies the tenant and a deadline, as for MessageWriter: each publish waits at most
// until the earlier of ctx's deadline and 5 s, measured from when it is SENT; cancelling ctx
// without a deadline does not cut it short; an expired deadline sends nothing and reports
// context.DeadlineExceeded; the 5 s ceiling reports nats.ErrTimeout. The deadline bounds the
// publish, not the wait for room in the window: Publish can block for a slot for longer than
// ctx allows, until an earlier publish settles.
//
// Contract:
//   - ONE goroutine submits (Publish and Fail). Overlapping calls panic: the order outcomes
//     are reported in IS the order of the calls, and two submitters have none.
//   - done is called exactly once per submission, on the writer's goroutine, after every done
//     submitted before it has returned. It receives nil ONLY after the broker's PubAck —
//     which a publish carrying a Message.DedupID the stream has already stored also gets.
//   - done must be quick and must not call Publish or Fail (the writer's goroutine would wait
//     on a slot only it can free).
//   - Publish blocks while the window is full; it never returns an error.
//   - After a publish the broker failed or did not answer, the writer backs off (500 ms,
//     doubling to 2 s, reset by the first success) before freeing that slot, and until a
//     publish succeeds it lets ONE new publish at a time into the window. Failures of
//     publishes sent before the backoff ended — a whole window failed together by a
//     reconnect — belong to that backoff: they are reported as they settle, without waiting
//     again. So a failing stream is consumed at one publish per backoff, no faster than a
//     synchronous writer retries (plus, once per outage, what was already in flight) — until
//     Draining is called.
//   - Close is called once, after the last Publish or Fail has returned, and returns once
//     every done has run. Publish or Fail after Close panics.
type OrderedWriter interface {
	Publish(ctx context.Context, msg Message, done func(error))
	// Fail submits an outcome decided without publishing (for example a message that could not
	// be encoded), so it reaches done in order with everything else. err must be non-nil: a
	// success without a PubAck is exactly what this type exists to make impossible.
	Fail(err error, done func(error))
	// Draining says the submitter has stopped taking new work and is only handing over what
	// it already holds. From then on a failure is not backed off, a backoff in progress ends
	// and the window is no longer held down to one publish: the backoff exists to slow the consumption of a backlog, and once nothing more
	// is being consumed it would only hold a shutdown past its budget. It may be called from
	// any goroutine, more than once.
	Draining()
	Close()
}

// AsyncWriter is OrderedWriter for MANY submitters: the writer a hot ingest path uses when
// several goroutines publish and none of them may wait a PubAck apiece. Build one with
// NatsManager.NewAsyncWriter.
//
// Contract:
//   - Submit and Settle are safe for concurrent use.
//   - ORDER IS PER SUBMITTING GOROUTINE, AND NOTHING MORE. A Submit that RETURNED before
//     another was called is ahead of it: on the stream, and in when its done runs. In
//     practice that is one goroutine's call order. Calls of different goroutines interleave
//     arbitrarily, so there is NO per-key (per-device, per-edge-node) order across
//     goroutines: a caller that needs one key's messages in order must submit that key's
//     messages from one goroutine, or serialise them itself, as a serial MQTT receive
//     goroutine does.
//   - done runs exactly once per Submit, nil ONLY after every message of the call was
//     PubAcked, else the first piece's error to fail. It normally runs on the writer's
//     goroutine, in the order above. A call the writer never took, because the writer is
//     closed (or closes while the call waits for room) or ctx ended while it waited, gets
//     done(ErrAsyncWriterClosed) or done(ctx.Err()) on the caller's goroutine before Submit
//     returns, which can be before the outcomes of that goroutine's earlier calls. done must
//     be quick and must not call Submit or Settle.
//   - A multi-message call is NOT atomic. Its pieces are published in order, several at once.
//     When one fails, the pieces not yet sent are not sent, but those already in flight
//     cannot be recalled, and any of them may be stored. So a failed call may have stored a
//     subset of its pieces, including later pieces without an earlier one. Make every piece
//     stand alone and give each its own Message.DedupID, so that resubmitting the whole call
//     stores each piece exactly once.
//   - Submit blocks while the window is full, until the writer takes the call, ctx ends or
//     the writer closes. ctx also bounds the publish itself, as for OrderedWriter.Publish.
//   - A call is refused whole, in order, with a *BackpressureError when the writer was built
//     to refuse, the gate is closed and any message lacks Message.BypassBackpressure. The
//     gate is read once per call, as its first piece is sent, which is what MessageWriter
//     does: a gate that closes after that admits the rest of THAT call and nothing later.
//   - Settle waits for every Submit that returned before it was called to have had its done
//     run. It does not close the writer: it is the barrier a lease holder drains with before
//     releasing, and the writer stays usable. ctx bounds the wait only; a cancelled Settle
//     returns ctx.Err() and abandons nothing that was already submitted.
//   - Retry is the caller's, from a goroutine of its own: the writer never retries (a retry
//     is a reorder, and publish options would break the dedup reasoning on Message.DedupID).
//   - Close releases every call still waiting to be taken (done(ErrAsyncWriterClosed)),
//     settles every call the writer took, ends failure backoff and stops. It does not take a
//     context: it returns only once no done is left to run, which a deadline would break.
//     The wait is bounded by the publish ceiling (5 s): the publishes in flight run their
//     ceilings concurrently, and the call in progress waits at most one ceiling for room per
//     piece. With single-message calls that is about 5 s, inside any shutdown budget the
//     chart grants. A drain bounded by the CALLER, before a lease is released, is Settle(ctx).
//     Submit after Close publishes nothing and calls done(ErrAsyncWriterClosed); Settle
//     returns it.
type AsyncWriter interface {
	Submit(ctx context.Context, msgs []Message, done func(error))
	Settle(ctx context.Context) error
	// Draining ends failure backoff; see OrderedWriter.Draining.
	Draining()
	Close()
}

// ParseTenantFromSubject extracts the tenant id from a messaging subject built
// as "{instanceId}.{tenantId}.{suffix}" (and the ADR-006/ADR-048 MQTT mapping
// "{instanceId}.{tenant}.devices.{token}.events" — the tenant is the second
// segment in both). It returns the second dot-segment and true on a match, or ("", false)
// when the subject does not have at least three non-empty leading segments. Used
// by ingest consumers to derive a per-message tenant for WithTenant.
func ParseTenantFromSubject(subject string) (string, bool) {
	parts := strings.SplitN(subject, ".", 3)
	if len(parts) < 3 {
		return "", false
	}
	if parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return "", false
	}
	return parts[1], true
}

// ParseDeviceFromScopedSubject recovers the device token from a per-device subject
// "{instance}.{tenant}.{suffix}.{deviceToken}" — the inverse of DeviceScopedSubject —
// checking that the suffix is the one expected. It returns ("", false) for any other
// shape, which means "this subject carries no device identity", never "no check needed".
//
// 🔴 THE TOKEN IT RETURNS IS AUTHENTICATED, AND THAT IS THE WHOLE REASON THIS EXISTS.
// A device's signed grant permits publishing to its OWN subject and no other, so the
// broker has already refused anyone else before the message reaches a consumer. A
// device token read out of the PAYLOAD would carry no such guarantee — a device that
// wants to answer for its neighbour simply writes the neighbour's token in the JSON.
// The subject is the only field on the wire the device does not get to choose.
//
// The suffix is passed rather than assumed so that a subject from a different stream
// cannot be misread as this one's. Callers subscribed through StreamSubject already
// have the shape guaranteed by their filter; this is the second, local check, in the
// same spirit as the tenant grammar check that sits beside every subject splice.
func ParseDeviceFromScopedSubject(subject, suffix string) (string, bool) {
	parts := strings.Split(subject, ".")
	if len(parts) != deviceScopedSegmentCount {
		return "", false
	}
	for _, p := range parts {
		if p == "" {
			return "", false
		}
	}
	if parts[deviceScopedSuffixIndex] != suffix {
		return "", false
	}
	return parts[deviceScopedTokenIndex], true
}

// The segment layout of a per-device subject, "{instance}.{tenant}.{suffix}.{device}".
// Named rather than written as literals for the same reason the device-events indices
// are: the constructor and the parser are inverses, and two hand-counted offsets are
// how a pair like that drifts apart.
const (
	deviceScopedSegmentCount = 4
	deviceScopedSuffixIndex  = 2
	deviceScopedTokenIndex   = 3
)

// TenantContextFromSubject derives the tenant from a scoped subject (see
// ParseTenantFromSubject) and returns a tenant-scoped context together with the
// tenant id. ok is false when no tenant is parseable, in which case the caller
// must NOT process the message (fail-closed). Used by ingest consumers so the
// per-message tenant flows into the tenant-scope DB callbacks and can also be
// threaded onto downstream produced messages.
func TenantContextFromSubject(ctx context.Context, subject string) (context.Context, string, bool) {
	tenant, ok := ParseTenantFromSubject(subject)
	if !ok {
		return ctx, "", false
	}
	return core.WithTenant(ctx, tenant), tenant, true
}

// ScopedSubject builds the fully-scoped publish subject for a tenant:
// "{instanceId}.{tenant}.{suffix}".
//
// Concatenated rather than formatted: it is built for every publish.
func ScopedSubject(instanceId, tenant, suffix string) string {
	return instanceId + "." + tenant + "." + suffix
}

// WildcardSubject builds the cross-tenant subscribe filter for the shared
// (single pod-set per instance) microservice model: "{instanceId}.*.{suffix}".
// One consumer receives every tenant's messages for the suffix and derives the
// per-message tenant from the delivered subject.
func WildcardSubject(instanceId, suffix string) string {
	return fmt.Sprintf("%s.*.%s", instanceId, suffix)
}

// The device-events subject is the ONE subject a device may publish telemetry to:
// "{instance}.{tenant}.devices.{deviceToken}.events" (MQTT topic
// "{instance}/{tenant}/devices/{deviceToken}/events").
//
// Its shape is declared here, once, because three places must agree on it and they
// live in different modules: the broker grant that confines a device to its own
// topic (core/natsauth), the gateway subscription that ingests telemetry
// (event-sources), and the parser that recovers the device token from a delivered
// topic (event-sources/processor). They previously carried three independent
// copies of the literals, and the copies drifted — see DeviceEventsWildcard.
const (
	// SegmentDevices and SegmentEvents bracket the device token, which is what
	// makes the shape distinguishable from every internal subject: no suffix in
	// streams.All is named "devices", so nothing internal can match this pattern.
	//
	// They are declared in core/streams and re-exported here. The capture stream
	// (streams.DeviceEventsCapture) became a fourth agreeing party to this shape,
	// and its declaration is upstream of this package — so the literals moved to
	// the leaf, which is the only place all four can reach without a cycle.
	SegmentDevices = streams.SegmentDevices
	SegmentEvents  = streams.SegmentEvents
	SegmentUplink  = streams.SegmentUplink

	// Segment count and the position of each fixed segment within a well-formed
	// device events subject/topic: {instance}/{tenant}/devices/{token}/events.
	DeviceEventsSegmentCount = 5
	DeviceEventsDevicesIndex = 2
	DeviceEventsTokenIndex   = 3
	DeviceEventsEventsIndex  = 4
)

// DeviceEventsSubject builds the concrete subject a single device publishes its
// telemetry to. The broker grant is minted from this, so a device is confined to
// exactly the subject this returns.
func DeviceEventsSubject(instanceId, tenant, deviceToken string) string {
	return fmt.Sprintf("%s.%s.%s.%s.%s", instanceId, tenant, SegmentDevices, deviceToken, SegmentEvents)
}

// DeviceEventsWildcard is the subject pattern covering every device's telemetry
// for an instance: "{instance}.*.devices.*.events".
//
// This is deliberately NARROW, and the narrowness is the point. The gateway
// subscription used to be "{instance}.*.>", which also covered the subjects
// event-sources itself publishes to ("{instance}.{tenant}.inbound-events",
// ".failed-decode", …). The service therefore received its own internal traffic
// back, metered it a SECOND time against the publishing tenant's ingest bucket,
// failed to decode it as device telemetry, and dead-lettered it — so a tenant
// configured for 1000 msg/s got roughly 600 with no burst at all, and the
// failed-decode stream filled with internal envelopes.
//
// The earlier fix denylisted the two command-plane suffixes it knew about, which
// closed that instance and left the class: every other internal suffix was still
// caught. Matching the grant exactly is what closes the class — an internal
// subject cannot be granted to a device, so it cannot be ingested as telemetry.
func DeviceEventsWildcard(instanceId string) string {
	return fmt.Sprintf("%s.*.%s.*.%s", instanceId, SegmentDevices, SegmentEvents)
}

// DeviceUplinkSubject builds the concrete subject a single device publishes its own raw payload
// to: "{instance}.{tenant}.devices.{deviceToken}.uplink" (MQTT topic
// "{instance}/{tenant}/devices/{deviceToken}/uplink"). A sibling of DeviceEventsSubject: the broker
// grant confines a device to exactly the subject this returns, and only when the operator has opted
// in.
func DeviceUplinkSubject(instanceId, tenant, deviceToken string) string {
	return fmt.Sprintf("%s.%s.%s.%s.%s", instanceId, tenant, SegmentDevices, deviceToken, SegmentUplink)
}

// DeviceUplinkWildcard is the pattern covering every device's raw-payload subject for an instance:
// "{instance}.*.devices.*.uplink". It is the third subject the device-events capture stream stores
// once the operator has opted in (DeviceEventsSubjectsWith).
func DeviceUplinkWildcard(instanceId string) string {
	return fmt.Sprintf("%s.*.%s.*.%s", instanceId, SegmentDevices, SegmentUplink)
}

// ParseDeviceUplinkSubject recovers the device a captured raw-payload subject speaks for. It is a
// separate parser from ParseDeviceEventsSubject, which stays fixed to the events leaf, so a caller
// that does not know the uplink leaf can never mistake one for telemetry. ok is false for any other
// shape and for an empty token.
func ParseDeviceUplinkSubject(subject string) (device string, ok bool) {
	parts := strings.Split(subject, ".")
	if len(parts) == DeviceEventsSegmentCount && parts[DeviceEventsDevicesIndex] == SegmentDevices &&
		parts[DeviceEventsEventsIndex] == SegmentUplink && parts[DeviceEventsTokenIndex] != "" {
		return parts[DeviceEventsTokenIndex], true
	}
	return "", false
}

// The GATEWAY shape (see streams.SegmentGateways): a gateway device publishes for a child
// device on its OWN namespace,
// "{instance}.{tenant}.gateways.{gateway}.devices.{child}.{leaf}" (MQTT topic
// "{instance}/{tenant}/gateways/{gateway}/devices/{child}/{leaf}"), so the broker-asserted
// identity (the gateway the grant was minted for) and the subject-named child travel together.
const (
	SegmentGateways  = streams.SegmentGateways
	SegmentNotices   = streams.SegmentNotices
	SegmentAccepts   = streams.SegmentAccepts
	SegmentResponses = streams.SegmentResponses
	SegmentReports   = streams.SegmentReports
	SegmentCommands  = streams.SegmentCommands
	// SegmentUnusedCommands is granted so that an agent up to v2.0 still connects; nothing is sent there.
	SegmentUnusedCommands = streams.SegmentUnusedCommands
	SegmentDesired        = streams.SegmentDesired

	// Segment count and the position of each segment within a well-formed gateway subject:
	// {instance}.{tenant}.gateways.{gateway}.devices.{child}.{leaf}.
	GatewaySegmentCount    = 7
	GatewayGatewaysIndex   = 2
	GatewayTokenIndex      = 3
	GatewayDevicesIndex    = 4
	GatewayChildIndex      = 5
	GatewayLeafIndex       = 6
	GatewayNoticesSegments = 5
)

// GatewayDeviceSubject builds the subject a gateway uses for one child and one leaf
// (events, responses, reports for the uplink; commands, desired for the downlink).
func GatewayDeviceSubject(instanceId, tenant, gateway, child, leaf string) string {
	return fmt.Sprintf("%s.%s.%s.%s.%s.%s.%s", instanceId, tenant, SegmentGateways, gateway, SegmentDevices, child, leaf)
}

// GatewayEventsSubject is the subject a gateway publishes a child's telemetry to.
func GatewayEventsSubject(instanceId, tenant, gateway, child string) string {
	return GatewayDeviceSubject(instanceId, tenant, gateway, child, SegmentEvents)
}

// GatewayEventsWildcard is the pattern covering every gateway's child telemetry for an
// instance: "{instance}.*.gateways.*.devices.*.events". It is the second subject the
// device-events capture stream stores (DeviceEventsSubjects).
func GatewayEventsWildcard(instanceId string) string {
	return fmt.Sprintf("%s.*.%s.*.%s.*.%s", instanceId, SegmentGateways, SegmentDevices, SegmentEvents)
}

// GatewayLeafWildcard is one gateway's pattern over every child for a leaf:
// "{instance}.{tenant}.gateways.{gateway}.devices.*.{leaf}". The device grant is built from
// it, which is what makes the grant constant-size however many children a gateway has.
func GatewayLeafWildcard(instanceId, tenant, gateway, leaf string) string {
	return GatewayDeviceSubject(instanceId, tenant, gateway, "*", leaf)
}

// GatewayNoticesSubject is the subject the platform tells a gateway about a refused publish
// on: "{instance}.{tenant}.gateways.{gateway}.notices". The gateway is granted a subscription
// to its own and nothing else.
func GatewayNoticesSubject(instanceId, tenant, gateway string) string {
	return fmt.Sprintf("%s.%s.%s.%s.%s", instanceId, tenant, SegmentGateways, gateway, SegmentNotices)
}

// GatewayNoticesWildcard is the pattern over every gateway's notices subject in an instance,
// which the one area that publishes notices is granted: "{instance}.*.gateways.*.notices".
func GatewayNoticesWildcard(instanceId string) string {
	return fmt.Sprintf("%s.*.%s.*.%s", instanceId, SegmentGateways, SegmentNotices)
}

// GatewayAcceptsSubject is the subject the platform tells a gateway which of its events it has
// durably accepted on: "{instance}.{tenant}.gateways.{gateway}.accepts". It is a subject of
// its own, not a shape on the notices subject, because a gateway agent that predates it reads
// every message on its notices subject as a refusal: an acceptance sent there would be counted
// as one. The gateway is granted a subscription to its own and nothing else.
func GatewayAcceptsSubject(instanceId, tenant, gateway string) string {
	return fmt.Sprintf("%s.%s.%s.%s.%s", instanceId, tenant, SegmentGateways, gateway, SegmentAccepts)
}

// GatewayAcceptsWildcard is the pattern over every gateway's accepts subject in an instance,
// which the one area that publishes acceptances is granted: "{instance}.*.gateways.*.accepts".
func GatewayAcceptsWildcard(instanceId string) string {
	return fmt.Sprintf("%s.*.%s.*.%s", instanceId, SegmentGateways, SegmentAccepts)
}

// DeviceEventsSubjects is every subject the device-events capture stream stores on an instance
// that has NOT opted in to raw device payloads: a device's own telemetry and a gateway's telemetry
// for its children. It is byte-for-byte the list every earlier build declared.
func DeviceEventsSubjects(instanceId string) []string {
	return DeviceEventsSubjectsWith(instanceId, false)
}

// DeviceEventsSubjectsWith is the same list for an instance that may have opted in
// (infrastructure.nats.mqttDeviceUplinks): with it, the stream also stores a device's own raw
// payload (the uplink leaf). The stream's subjects, its reader's hand-out and the message-store
// forwarding all come from this one list.
//
// 🔴 THE UPLINK SUBJECT IS DECLARED ONLY WHEN THE OPERATOR OPTS IN. A service compares the
// stream's subjects with its own expectation and refuses to start on a difference, and the
// pre-upgrade hook is what writes them, so a list that always carried the new subject would make
// an old pod that restarts mid-roll exit with a drift error even with the setting off. Off, the
// stream is the one every earlier build declared and old pods are unaffected; turning the
// setting on goes through an upgrade (and so the hook), which is when the subject is added.
func DeviceEventsSubjectsWith(instanceId string, uplinks bool) []string {
	subjects := []string{DeviceEventsWildcard(instanceId), GatewayEventsWildcard(instanceId)}
	if uplinks {
		subjects = append(subjects, DeviceUplinkWildcard(instanceId))
	}
	return subjects
}

// ParseDeviceEventsSubject recovers who a captured telemetry subject speaks for. For a
// device's own subject gateway is empty and device is the publisher; for a gateway subject
// gateway is the broker-asserted publisher and device the child the subject names. ok is
// false for any other shape, so a caller cannot take a token from a subject that is not one
// of the two the capture stream stores.
func ParseDeviceEventsSubject(subject string) (gateway, device string, ok bool) {
	parts := strings.Split(subject, ".")
	switch len(parts) {
	case DeviceEventsSegmentCount:
		if parts[DeviceEventsDevicesIndex] == SegmentDevices && parts[DeviceEventsEventsIndex] == SegmentEvents &&
			parts[DeviceEventsTokenIndex] != "" {
			return "", parts[DeviceEventsTokenIndex], true
		}
	case GatewaySegmentCount:
		if parts[GatewayGatewaysIndex] == SegmentGateways && parts[GatewayDevicesIndex] == SegmentDevices &&
			parts[GatewayLeafIndex] == SegmentEvents && parts[GatewayTokenIndex] != "" && parts[GatewayChildIndex] != "" {
			return parts[GatewayTokenIndex], parts[GatewayChildIndex], true
		}
	}
	return "", "", false
}

// MqttMsgsSubject is the subject the broker's MQTT gateway stores a QoS 1 publish under
// when the publish is addressed to subject: the gateway's own "$MQTT.msgs." prefix in front
// of it. A permission that names a device subject must name this form too, because a client
// that may publish to "$MQTT.msgs.{subject}" reaches the same stream and the same readers.
func MqttMsgsSubject(subject string) string {
	return mqttMsgsSubjectPrefix + subject
}

// SubjectToMqttTopic maps a NATS subject (or subject pattern) to the MQTT topic
// the NATS MQTT gateway exposes it as: "." becomes "/", and the NATS wildcards
// "*" and ">" become their MQTT equivalents "+" and "#".
//
// The gateway subscribes over MQTT while every other producer and consumer speaks
// subjects, so a topic literal written by hand would be a fourth copy of the shape
// with no compiler or test tying it to the other three. Deriving it instead means
// the subscription cannot drift from the grant.
//
// PRECONDITION: no segment may itself contain "." or "/". This is a simplified
// mapping, not the gateway's full codec — the server also escapes a literal "."
// inside an MQTT topic level as "//", which this does not reproduce. Every segment
// used here is an instance id, tenant or device token, all constrained to
// [A-Za-z0-9][A-Za-z0-9_-]* by core.ValidateToken, so the escape case cannot
// arise. Do not reach for this on operator- or device-supplied strings.
func SubjectToMqttTopic(subject string) string {
	return strings.NewReplacer(".", "/", "*", "+", ">", "#").Replace(subject)
}

// JetStream stream and durable-consumer names share the subject token space but
// disallow ".", "*", ">", "/", "\\" and whitespace. sanitizeName replaces any
// such character with "_" so an instance id / suffix can seed a valid name.
func sanitizeName(name string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case '.', '*', '>', '/', '\\', ' ', '\t', '\n':
			return '_'
		default:
			return r
		}
	}, name)
}

// StreamName is the per-suffix JetStream stream name for an instance. The stream
// captures every tenant's subjects for that suffix (see WildcardSubject).
func StreamName(instanceId, suffix string) string {
	return sanitizeName(fmt.Sprintf("%s_%s", instanceId, suffix))
}

// DurableName is the durable pull-consumer name. It is scoped to the instance,
// functional area and suffix but NOT the tenant: in the shared model one durable
// consumer drains all tenants' messages (multiple pods of the same functional
// area share it and NATS distributes messages across them).
func DurableName(instanceId, functionalArea, suffix string) string {
	return sanitizeName(fmt.Sprintf("%s_%s_%s", instanceId, functionalArea, suffix))
}

// CaptureDurableName is the durable the device-events capture reader uses: the ordinary name
// (DurableName) with an "_unfiltered" tail, created with no broker filter (see NewReader).
//
// 🔴 THE NEW NAME IS WHAT MAKES A ROLLING UPGRADE STICK. event-sources rolls with one pod of the
// previous build still running beside the new one. Under the old name the new pod would recreate
// the durable unfiltered, the old pod's next fetch would fail on the deleted consumer, and its
// re-bind (create, then move the filter onto its list in place) would put the filter list back:
// after the roll the durable is filtered again, slow once behind, and nothing reports it. Under a
// name the old build does not know, it cannot touch this durable at all, and a work queue refuses
// the overlapping filtered durable it tries to create under its own name while this one exists,
// so the old pod retries until it is gone. The reader deletes the old-named durable every time it
// binds (retireLegacyCaptureDurable).
//
// Going back to a build before this one needs this durable deleted first, by hand: that build
// creates the old name with its filter list, which the work queue refuses while this durable
// exists. Nothing is lost by deleting it; the stream keeps every message until it is acked.
//
// Dashboards and alert selectors match on the name, so anything that names the capture durable
// must know this form (and, across an upgrade, the old one).
func CaptureDurableName(instanceId, functionalArea, suffix string) string {
	return DurableName(instanceId, functionalArea, suffix) + captureDurableTail
}

// captureDurableTail ends the capture reader's durable name; see CaptureDurableName.
const captureDurableTail = "_unfiltered"

// ReaderDurableName is the name of the durable an area's ordinary (explicit-ack) reader of suffix
// binds: CaptureDurableName for the device-events capture, DurableName for every other stream.
func ReaderDurableName(instanceId, functionalArea, suffix string) string {
	if streams.ShapeOf(suffix) == streams.ShapeDeviceEvents {
		return CaptureDurableName(instanceId, functionalArea, suffix)
	}
	return DurableName(instanceId, functionalArea, suffix)
}

// ParseGatewayChildSubject recovers who a gateway-shape subject carrying leaf speaks for:
// the gateway whose namespace it is in and the child device it names. It is the downlink
// counterpart of ParseDeviceEventsSubject (which is fixed to the events leaf): a gateway
// reads the commands and desired leaves addressed to its children, and the child must come
// from the SUBJECT, which the broker's grant confined to this gateway, never from a body.
// ok is false for any other shape, an empty token, or a different leaf.
func ParseGatewayChildSubject(subject, leaf string) (gateway, child string, ok bool) {
	parts := strings.Split(subject, ".")
	if len(parts) != GatewaySegmentCount {
		return "", "", false
	}
	if parts[GatewayGatewaysIndex] != SegmentGateways || parts[GatewayDevicesIndex] != SegmentDevices ||
		parts[GatewayLeafIndex] != leaf || parts[GatewayTokenIndex] == "" || parts[GatewayChildIndex] == "" {
		return "", "", false
	}
	return parts[GatewayTokenIndex], parts[GatewayChildIndex], true
}

// GroupSuffix names a shard group's suffix. Group zero preserves the existing wire names.
func GroupSuffix(suffix string, group int) string {
	if group < 0 {
		panic("messaging: negative shard group")
	}
	if group == 0 {
		return suffix
	}
	return suffix + "-g" + strconv.Itoa(group)
}

// WithAckCallback returns a copy whose Ack calls callback once, before attempting
// the transport ack (including a failed ack). All message metadata, transport
// capabilities, origin and capacity ownership are preserved. The original is
// unchanged. Copies share the callback's once; existing callbacks are retained.
func (m Message) WithAckCallback(callback func()) Message {
	if callback == nil {
		return m
	}
	previous := m.onAck
	m.onAck = sync.OnceFunc(func() {
		if previous != nil {
			previous()
		}
		callback()
	})
	return m
}
