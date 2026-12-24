// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"fmt"
	emconfig "github.com/devicechain-io/dc-event-management/config"
	emmodel "github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/eventenvelope"
	"github.com/devicechain-io/dc-microservice/governance"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog/log"
	"strconv"
	"sync"
	"time"
)

const (
	// MESSAGE_BACKLOG_SIZE is how many read messages can wait for a writer. It is not
	// scaled with the batch size: a writer drains what is waiting and the reader refills
	// the buffer while the writer commits, so a deeper buffer would hold more messages in
	// memory without making a batch any fuller.
	MESSAGE_BACKLOG_SIZE      = 100
	FAILED_EVENT_BACKLOG_SIZE = 100 // Number of failed events that can be waiting to publish
)

// failedItem pairs a failed event with its tenant so the outbound producer can
// publish to the tenant's subject (the tenant is derived from the inbound
// subject and must travel with the event across the channel). The inbound
// message's correlation id (E15) also travels with it so the outbound failed
// event can be stamped with the same id for end-to-end tracing.
type failedItem struct {
	tenant        string
	event         resolvedevent.FailedEvent
	correlationId string
	dedupID       string
	complete      func(error)
}

// failedReportID preserves the member's existing ID. Standalone messages and
// unreadable envelopes use their subject and sequence, which also distinguishes shards.
func failedReportID(msg messaging.Message, tenant string) string {
	id := msg.MemberDedupID(messaging.DedupKindFailed, tenant)
	if id != "" || msg.StreamSeq == 0 {
		return id
	}
	return messaging.DedupKindFailed + ":" + msg.Subject + ":" + strconv.FormatUint(msg.StreamSeq, 36)
}

type EventPersistenceProcessor struct {
	Microservice         *core.Microservice
	ResolvedEventsReader messaging.MessageReader
	FailedEventsWriter   messaging.MessageWriter
	Api                  emmodel.EventManagementApi

	replayEnabled    bool
	incarnationFloor uint64
	tenantLookup     tenantLifecycleLookup

	// invalidFence reads the erasure fence for an unreadable message's tenant before its
	// report is published (see OnInvalidEvent and WithInvalidEventFence). Nil reads as a
	// fence that cannot be read, so a processor assembled without one keeps no payload.
	invalidFence func(ctx context.Context, tenant string) error

	messages chan messaging.Message
	failed   chan failedItem
	workers  []*EventPersistenceWorker
	// collector is the one token this pod's writers take turns holding while they receive a
	// batch (messaging.Collector).
	collector messaging.Collector

	// persistence sizes the writers: how many run and how many events each commits in one
	// transaction. Defaulted in the constructor by the configuration's own ApplyDefaults.
	persistence emconfig.PersistenceConfiguration

	// metrics records RED-style instrumentation (rate/errors/duration) for the
	// persist loop (ADR-022 E13) and the batch signals; shared by reference across all
	// workers.
	metrics *PersistMetrics

	// Shutdown coordination (A5): procCancel stops the read loop; the WaitGroups
	// let ExecuteStop drain senders before closing the channels they feed, so a
	// worker or the reader can never send on a closed channel at SIGTERM.
	procCtx    context.Context
	procCancel context.CancelFunc
	readerWG   sync.WaitGroup
	workerWG   sync.WaitGroup
	// fence is the shared holder of events a tenant write fence refused; stop waits for its goroutines.
	fence      *fenceHolder
	outboundWG sync.WaitGroup

	// readPacer spaces out the retries after a non-EOF read error and ends the loop once
	// the errors stop clearing. Built on first use by pacer(), because this struct is also
	// assembled by literal in tests that never run the constructor.
	readPacer *core.ReadPacer

	lifecycle core.LifecycleManager
}

// pacer returns the read loop's error pacer, building it on first use. It is touched only
// by the single read goroutine, which is the pacer's own contract.
func (eproc *EventPersistenceProcessor) pacer() *core.ReadPacer {
	if eproc.readPacer == nil {
		eproc.readPacer = core.NewReadPacer(eproc.Microservice, "resolved events")
	}
	return eproc.readPacer
}

// PersistMetrics is the persist loop's instrumentation: the per-message RED metrics every
// processing loop exports, plus what only a batching writer has to say.
type PersistMetrics struct {
	// messages is persist_messages_total, _duration_seconds and _inflight. A message is
	// in flight from when a writer takes it until its disposition, which includes the
	// time it waits for its batch to commit.
	messages *core.ProcessorMetrics
	// batchSize is persist_batch_size: events committed per transaction.
	batchSize prometheus.Observer
	// fallbacks is persist_batch_fallbacks_total: batch transactions that did not commit.
	fallbacks prometheus.Counter
	// insertFallbacks is persist_insert_fallbacks_total: batches whose plain-INSERT first pass met
	// rows already stored and were written again with ON CONFLICT.
	insertFallbacks prometheus.Counter
	// held is persist_store_held_events: events a writer is holding, unacked, because the
	// event store cannot take writes (disk full, read-only, unreachable). Zero when healthy.
	held      prometheus.Gauge
	fenceHeld prometheus.Gauge
	// rows is persist_rows_total: stored rows, which for a measurement event is one per
	// entry (derived entries included), so rows/s stays comparable between a profile with
	// calculated metrics and one without.
	rows prometheus.Counter
	// batchRows is persist_batch_rows: stored rows per committed transaction.
	batchRows prometheus.Observer
	// commitSeconds is persist_commit_duration_seconds: wall time of one committed
	// transaction, begin to COMMIT, with buckets fine enough to compare two runs.
	commitSeconds prometheus.Observer
	// collectFull is persist_collect_full_total: batches that reached MaxBatch, i.e. that
	// the collector filled without waiting out the linger. A share near 100% is a backlog.
	collectFull prometheus.Counter
	// handoffDepth is persist_handoff_depth: messages waiting in the hand-off channel when
	// a writer finished receiving. Near its capacity with full batches means the writers or
	// the database are the bound; near 0 with few full batches is a trickle, which is healthy.
	handoffDepth prometheus.Observer
}

// handoffBuckets covers the hand-off channel's depth, up to its capacity.
var handoffBuckets = []float64{0, 1, 2, 4, 8, 16, 32, 64, 100}

// collected records one received batch of n raw messages against the cap max, with depth
// messages still waiting in the hand-off channel. Nil-safe.
func (m *PersistMetrics) collected(n, max, depth int) {
	if m == nil || m.collectFull == nil {
		return
	}
	if n >= max {
		m.collectFull.Inc()
	}
	m.handoffDepth.Observe(float64(depth))
}

// holding moves the held-events gauge by n. Nil-safe.
func (m *PersistMetrics) holding(n int) {
	if m != nil && m.held != nil {
		m.held.Add(float64(n))
	}
}

// commitBuckets covers the observed range of one persist transaction, from a local commit
// to a replicated one under load. The per-message persist_duration_seconds uses the
// default buckets, whose 250ms-500ms-1s steps are too wide to tell a 20% change from noise.
var commitBuckets = []float64{.001, .002, .003, .005, .0075, .01, .015, .02, .03, .05, .075, .1, .15, .2, .3, .5, 1, 2.5}

// batchRowBuckets covers the rows one transaction can hold: MaxBatch events of any
// number of entries each.
var batchRowBuckets = []float64{1, 2, 4, 8, 16, 32, 64, 128, 256, 512, 1024, 4096}

// start marks one message in flight. Nil-safe, like everything on this type, because
// tests build workers by literal without metrics.
func (m *PersistMetrics) start() func(result string) {
	if m == nil {
		return func(string) {}
	}
	return m.messages.Start()
}

// committed records one committed transaction holding n events and rows stored rows, that
// took d from its first statement to its COMMIT.
func (m *PersistMetrics) committed(n, rows int, d time.Duration) {
	if m != nil {
		m.batchSize.Observe(float64(n))
		m.rows.Add(float64(rows))
		m.batchRows.Observe(float64(rows))
		m.commitSeconds.Observe(d.Seconds())
	}
}

// fallback records one batch transaction that did not commit.
func (m *PersistMetrics) fallback() {
	if m != nil {
		m.fallbacks.Inc()
	}
}

// insertFallback records one batch whose plain-INSERT first pass met stored rows.
func (m *PersistMetrics) insertFallback() {
	if m != nil {
		m.insertFallbacks.Inc()
	}
}

// NewPersistMetrics builds this processor's RED instrumentation.
//
// 🔴 IT IS SEPARATE FROM THE CONSTRUCTOR BECAUSE THE TWO RUN IN DIFFERENT PHASES.
// The processor is built inside the NATS manager's oncreate callback, which runs on
// EVERY start — it has to, because the processor holds a reader bound to the
// connection — while a Prometheus collector belongs to the PROCESS and may be
// registered only once, or the second registration panics. So the caller builds this in
// the INITIALIZE phase and hands the same instruments to every processor that callback
// builds.
func NewPersistMetrics(ms *core.Microservice) *PersistMetrics {
	return &PersistMetrics{
		messages: ms.NewProcessorMetrics("persist"),
		batchSize: ms.NewHistogramVec("persist_batch_size", "Events committed per persistence transaction.",
			nil, []float64{1, 2, 4, 8, 16, 32, 64}).WithLabelValues(),
		fallbacks: ms.NewCounter("persist_batch_fallbacks_total",
			"Batch transactions that did not commit, after which their events were written again."),
		insertFallbacks: ms.NewCounter("persist_insert_fallbacks_total",
			"Batches whose plain-INSERT first pass met rows already stored, and were written again with ON CONFLICT."),
		held: ms.NewGauge("persist_store_held_events",
			"Events held unacked because the event store cannot take writes (disk full, read-only, unreachable); they are written when it recovers. Zero when healthy."),
		fenceHeld: ms.NewGauge("persist_fence_conflict_held_events",
			"Events held unacknowledged behind a tenant write fence while the tenant is active or its lifecycle is unknown."),
		rows: ms.NewCounter("persist_rows_total", "Rows stored by committed persistence transactions."),
		batchRows: ms.NewHistogramVec("persist_batch_rows", "Rows stored per committed persistence transaction.",
			nil, batchRowBuckets).WithLabelValues(),
		commitSeconds: ms.NewHistogramVec("persist_commit_duration_seconds",
			"Wall time of one committed persistence transaction.",
			nil, commitBuckets).WithLabelValues(),
		collectFull: ms.NewCounter("persist_collect_full_total",
			"Batches that reached the writer's batch cap, i.e. that were filled without waiting out the linger."),
		handoffDepth: ms.NewHistogramVec("persist_handoff_depth",
			"Messages waiting in the hand-off channel when a writer finished receiving its batch.",
			nil, handoffBuckets).WithLabelValues(),
	}
}

// ProcessorOption configures an EventPersistenceProcessor.
type ProcessorOption func(*EventPersistenceProcessor)

// WithPersistenceTenantPeer supplies the uncached tenant lifecycle read after a fence refusal.
func WithPersistenceTenantPeer(peer svcclient.Seam) ProcessorOption {
	return func(eproc *EventPersistenceProcessor) {
		if peer.Client != nil {
			eproc.tenantLookup = func(ctx context.Context, tenant string) error {
				_, err := governance.ReadTenantIncarnation(ctx, peer, tenant)
				return err
			}
		}
	}
}

// TenantLookupConfigured reports whether the post-refusal tenant lifecycle read reaches the writers.
func (eproc *EventPersistenceProcessor) TenantLookupConfigured() bool {
	return eproc.tenantLookup != nil
}

// WithPersistence sizes the writers from the service's configuration. Without it the
// processor runs the configuration's defaults.
func WithPersistence(cfg emconfig.PersistenceConfiguration) ProcessorOption {
	return func(eproc *EventPersistenceProcessor) {
		eproc.persistence = cfg
	}
}

// WithInvalidEventFence gives the processor the erasure-fence read OnInvalidEvent makes before
// it reports an unreadable message: nil when no fence stands for the tenant, an error answering
// errors.Is(err, rdb.ErrTenantPurged) when one does, any other error when the fence could not
// be read. The service passes rdb.CheckTenantFence on the tenant's own database.
func WithInvalidEventFence(fence func(ctx context.Context, tenant string) error) ProcessorOption {
	return func(eproc *EventPersistenceProcessor) {
		eproc.invalidFence = fence
	}
}

// invalidFenceTimeout bounds the fence read OnInvalidEvent makes. The read runs on the writer
// that met the message, so an unreachable database can stall that writer this long per
// unreadable message, and no longer.
const invalidFenceTimeout = 2 * time.Second

// WithReplayTracking claims live receipts and preserves legacy keys for previously allocated device IDs.
func WithReplayTracking(floor uint64) ProcessorOption {
	return func(eproc *EventPersistenceProcessor) {
		eproc.replayEnabled = true
		eproc.incarnationFloor = floor
	}
}

// Create a new inbound events processor.
//
// metrics is built once in the initialize phase (see NewPersistMetrics) and shared by
// every processor this service constructs, because that callback is connection-scoped
// and the instruments are not.
func NewEventPersistenceProcessor(ms *core.Microservice, resolved messaging.MessageReader,
	failed messaging.MessageWriter, callbacks core.LifecycleCallbacks, api emmodel.EventManagementApi,
	metrics *PersistMetrics, opts ...ProcessorOption) *EventPersistenceProcessor {
	eproc := &EventPersistenceProcessor{
		Microservice:         ms,
		ResolvedEventsReader: resolved,
		FailedEventsWriter:   failed,
		Api:                  api,
		metrics:              metrics,
	}
	for _, opt := range opts {
		opt(eproc)
	}
	// The same defaulting the configuration load runs, so a processor built without the
	// option, or with a configuration assembled in code, cannot disagree with it.
	eproc.persistence.ApplyDefaults()

	// Create lifecycle manager.
	ipname := fmt.Sprintf("%s-%s", ms.FunctionalArea, "event-persist-proc")
	eproc.lifecycle = core.NewLifecycleManager(ipname, eproc, callbacks)
	return eproc
}

// marshalFailedEvent encodes a failed event for publication. It is a variable rather
// than a direct call to resolvedevent.MarshalFailedEvent so its FAILURE can be exercised.
//
// 🔴 THE BRANCH IT FEEDS IS OTHERWISE UNREACHABLE, WHICH IS HOW A BUG LIVED IN IT.
// PFailedEvent carries only scalars, so proto.Marshal has nothing to reject and the
// error return is dead in practice — and an error path no test can enter is an error
// path nobody reads carefully. This one fell through without a return and published a
// message with a nil Value; nothing could have caught that, because nothing could make
// the marshal fail. The seam is one line and it turns the branch's behaviour into a
// property the suite asserts rather than one a reviewer has to take on trust.
var marshalFailedEvent = resolvedevent.MarshalFailedEvent

// Handle case where event failed to process.
func (eproc *EventPersistenceProcessor) ProcessFailedEvent(ctx context.Context) bool {
	item, more := <-eproc.failed
	if more {
		log.Debug().Str("message", item.event.Message).Str("error", item.event.Error).Msg("received failed event")

		// Marshal event message to protobuf.
		//
		// 🔴 A FAILED MARSHAL STOPS HERE RATHER THAN FALLING THROUGH. Without the
		// return, `bytes` is nil and the publish below still happens — an empty record
		// on the failed-events subject, carrying the reason in its key and nothing a
		// reader could decode. That is worse than publishing nothing, because the only
		// signal a consumer gets is a record it cannot parse, while the line saying why
		// is on a pod's stdout. OnFailedEvent, the sibling callback that marshals the
		// resolved event, already publishes nothing in this case; this is the same
		// decision written the same way, so the two cannot disagree.
		bytes, err := marshalFailedEvent(&item.event)
		if err != nil {
			log.Error().Err(err).Msg("unable to marshal event to protobuf")
			item.complete(err)
			return false
		}

		// Create and deliver message on the failed event's tenant subject. Stamp
		// it with the inbound message's correlation id (E15) so the emitted
		// failed event can be traced back to the resolved event that triggered it.
		msg := messaging.Message{
			Key:     []byte(strconv.FormatInt(int64(item.event.Reason), 10)),
			Value:   bytes,
			DedupID: item.dedupID,
		}.WithCorrelationID(item.correlationId)
		err = eproc.FailedEventsWriter.WriteMessages(core.WithTenant(ctx, item.tenant), msg)
		eproc.FailedEventsWriter.HandleResponse(err)
		item.complete(err)
		return false
	} else {
		return true
	}
}

// Called when a message can not be unmarshaled to an event. The tenant is
// re-derived from the message subject (the worker only reaches this callback
// after confirming the subject carries a parseable tenant).
func (eproc *EventPersistenceProcessor) OnInvalidEvent(err error, msg messaging.Message, complete func(error)) {
	tenant, ok := messaging.ParseTenantFromSubject(msg.Subject)
	if !ok {
		log.Warn().Msg(fmt.Sprintf("Dropping invalid event with no parseable tenant in subject %q", msg.Subject))
		complete(nil)
		return
	}
	message, payload := "message could not be parsed", msg.Value
	// 🔴 AN ERASED TENANT'S UNREADABLE MESSAGE IS NOT ARCHIVED. Its report would be a copy of
	// the bytes on the failed-events stream, kept for the stream's retention after the purge
	// erased everything else; the database's own record of it is refused by the fence, but the
	// stream copy is not. So the fence is read here, before anything is published:
	//
	//   - fenced: nothing is published. The message is still acked by the writer (it can never
	//     be read, so redelivery cannot help) and the refusal is logged without its bytes.
	//   - unreadable fence (an outage, a timeout): the refusal is still reported, but without
	//     its payload. Keeping the bytes would need the answer the read could not give, so they
	//     are withheld, failing closed on retention.
	switch ferr := eproc.readInvalidFence(tenant); {
	case errors.Is(ferr, rdb.ErrTenantPurged):
		log.Warn().Str("correlation", msg.CorrelationID()).Uint64("streamSeq", msg.StreamSeq).
			Msg(fmt.Sprintf("Dropping an unreadable event for an erased tenant (subject %q); nothing archived", msg.Subject))
		complete(nil)
		return
	case ferr != nil:
		log.Warn().Err(ferr).Str("correlation", msg.CorrelationID()).Uint64("streamSeq", msg.StreamSeq).
			Msg(fmt.Sprintf("Reporting an unreadable event without its payload: the erasure fence for subject %q could not be read", msg.Subject))
		message, payload = "message could not be parsed; payload not retained: the tenant's erasure state could not be read", nil
	}
	if errors.Is(err, eventenvelope.ErrTenant) {
		// 🔴 AN ENVELOPE FOR ANOTHER TENANT IS NOT THIS TENANT'S TO KEEP. The report is
		// published on the SUBJECT's tenant and becomes that tenant's failed-events record, so
		// it carries none of the envelope: not its bytes (the other tenant's events) and not the
		// error, which names the tenant the envelope claimed and is shown to the subject
		// tenant's administrators. The refusal is still reported; the operator's detail is here.
		log.Warn().Err(err).Str("correlation", msg.CorrelationID()).Uint64("streamSeq", msg.StreamSeq).
			Msg(fmt.Sprintf("Refusing an event envelope whose tenant is not its subject's (%q); payload not retained", msg.Subject))
		message, payload, err = "event envelope refused: its tenant is not the subject's; payload not retained",
			nil, eventenvelope.ErrTenant
	}
	failed := resolvedevent.NewFailedEvent(uint(resolvedevent.FailureReason_Invalid), eproc.Microservice.FunctionalArea,
		message, err, payload)
	// The bytes came from the resolved stream. Upstream authority is unknown.
	failed.Provenance = &resolvedevent.PFailureProvenance{}
	eproc.failed <- failedItem{tenant: tenant, event: *failed, correlationId: msg.CorrelationID(),
		dedupID: failedReportID(msg, tenant), complete: complete}
}

// readInvalidFence is the fence read OnInvalidEvent makes for tenant, bounded by
// invalidFenceTimeout. A processor with no fence answers as an unreadable one.
func (eproc *EventPersistenceProcessor) readInvalidFence(tenant string) error {
	if eproc.invalidFence == nil {
		return errNoInvalidFence
	}
	ctx, cancel := context.WithTimeout(core.WithTenant(context.Background(), tenant), invalidFenceTimeout)
	defer cancel()
	return eproc.invalidFence(ctx, tenant)
}

// errNoInvalidFence is readInvalidFence's answer for a processor assembled without
// WithInvalidEventFence.
var errNoInvalidFence = errors.New("no erasure fence read is configured for unreadable events")

// Called when a message can not be persisted. The inbound correlation id (E15)
// is threaded through from the worker so the emitted failed event carries it.
func (eproc *EventPersistenceProcessor) OnFailedEvent(tenant string, reason uint, event resolvedevent.ResolvedEvent, perr error, correlationId, dedupID string, complete func(error)) {
	// Marshal event message to protobuf.
	bytes, err := resolvedevent.MarshalResolvedEvent(&event)
	if err != nil {
		log.Error().Err(err).Msg("unable to marshal resolved event to protobuf")
		complete(err)
	} else {
		failed := resolvedevent.NewFailedEvent(reason, eproc.Microservice.FunctionalArea,
			"event could not be processed", perr, bytes)
		if event.SenderPrincipalKind != nil {
			failed.Provenance = &resolvedevent.PFailureProvenance{Stage: resolvedevent.FailureStage_PERSISTENCE}
			failed.Provenance.BindTarget(*event.SenderPrincipalKind, event.SenderPrincipalId,
				tenant, event.SourceDeviceToken, event.DeviceIncarnation)
		}
		eproc.failed <- failedItem{tenant: tenant, event: *failed, correlationId: correlationId, dedupID: dedupID, complete: complete}
	}
}

// Initialize pool of workers for persisting events.
func (eproc *EventPersistenceProcessor) initializeEventPersistenceWorkers(ctx context.Context) {
	// Make channels and workers for distributed processing.
	eproc.messages = make(chan messaging.Message, MESSAGE_BACKLOG_SIZE)
	eproc.workers = make([]*EventPersistenceWorker, 0, eproc.persistence.Writers)
	// Workers drain in-flight persistence after the cancelable read context ends.
	workerCtx := context.WithValue(context.Background(), persistenceTenantLookupKey{}, eproc.tenantLookup)
	var fence *fenceHolder
	for w := 1; w <= eproc.persistence.Writers; w++ {
		resolver := NewEventPersistenceWorker(w, eproc.Api, eproc.messages,
			eproc.OnInvalidEvent, eproc.OnFailedEvent, eproc.metrics)
		resolver.replayEnabled = eproc.replayEnabled
		resolver.incarnationFloor = eproc.incarnationFloor
		resolver.MaxBatch = eproc.persistence.MaxBatch
		resolver.Linger = eproc.persistence.Linger()
		resolver.Halt = eproc.procCtx.Done()
		resolver.collector = &eproc.collector
		if fence == nil {
			fence = newFenceHolder(resolver)
		}
		resolver.fence = fence
		eproc.fence = fence
		eproc.workers = append(eproc.workers, resolver)
		eproc.workerWG.Add(1)
		go func(r *EventPersistenceWorker) {
			defer eproc.workerWG.Done()
			r.Process(workerCtx)
		}(resolver)
	}
	// The operator's way to confirm a setting took.
	log.Info().Int("writers", eproc.persistence.Writers).Int("max_batch", eproc.persistence.MaxBatch).
		Dur("linger", eproc.persistence.Linger()).Msg("Event persistence writers started")
}

// WriterSettings is what one started writer runs with.
type WriterSettings struct {
	MaxBatch int
	Linger   time.Duration
}

// Writers reports the writers Initialize started, one entry each, so a caller can confirm
// its configuration reached them.
func (eproc *EventPersistenceProcessor) Writers() []WriterSettings {
	out := make([]WriterSettings, 0, len(eproc.workers))
	for _, w := range eproc.workers {
		out = append(out, WriterSettings{MaxBatch: w.MaxBatch, Linger: w.Linger})
	}
	return out
}

// Initialize outbound processing.
func (eproc *EventPersistenceProcessor) initializeOutboundProcessing(ctx context.Context) {
	eproc.failed = make(chan failedItem, FAILED_EVENT_BACKLOG_SIZE)
}

// Initialize component.
func (eproc *EventPersistenceProcessor) Initialize(ctx context.Context) error {
	return eproc.lifecycle.Initialize(ctx)
}

// Lifecycle callback that runs initialization logic.
func (eproc *EventPersistenceProcessor) ExecuteInitialize(ctx context.Context) error {
	// Derive the cancelable context the read loop runs under (E10/A5).
	eproc.procCtx, eproc.procCancel = context.WithCancel(ctx)

	// Initialize pool of event resolvers.
	eproc.initializeEventPersistenceWorkers(ctx)

	// Initialize outbound processing channels.
	eproc.initializeOutboundProcessing(ctx)
	return nil
}

// Start component.
func (eproc *EventPersistenceProcessor) Start(ctx context.Context) error {
	return eproc.lifecycle.Start(ctx)
}

// readLoop drains the resolved-events stream into the persistence workers until the context
// is cancelled, the reader reports EOF, or a run of non-EOF read errors outlasts the pacer's
// budget — at which point the pacer has already ended the process, because a persistence
// loop that cannot read is silently losing the tail of every tenant's history, and a restart
// is the remedy for most of what causes it.
func (eproc *EventPersistenceProcessor) readLoop(ctx context.Context) {
	messaging.RunConsumer(ctx, eproc.ResolvedEventsReader, eproc.pacer(), func(msg messaging.Message) bool {
		return eproc.handOff(ctx, msg)
	})
}

// handOff gives one resolved event to the persistence workers, and reports whether the read
// loop should carry on. It abandons the handoff on shutdown so the loop can exit instead of
// blocking on a full channel (A5). The message is unacked at that point, so it is redelivered
// after restart.
func (eproc *EventPersistenceProcessor) handOff(ctx context.Context, msg messaging.Message) bool {
	select {
	case eproc.messages <- msg:
		return true
	case <-ctx.Done():
		return false
	}
}

// Lifecycle callback that runs startup logic.
func (eproc *EventPersistenceProcessor) ExecuteStart(ctx context.Context) error {
	// Processing loop for failed events (drains until the failed channel closes).
	eproc.outboundWG.Add(1)
	go func() {
		defer eproc.outboundWG.Done()
		for {
			eof := eproc.ProcessFailedEvent(ctx)
			if eof {
				break
			}
		}
	}()
	// Processing loop for inbound messages (runs under the cancelable context so
	// ExecuteStop can stop it before the channels are closed).
	eproc.readerWG.Add(1)
	go func() {
		defer eproc.readerWG.Done()
		eproc.readLoop(eproc.procCtx)
	}()
	return nil
}

// Stop component.
func (eproc *EventPersistenceProcessor) Stop(ctx context.Context) error {
	return eproc.lifecycle.Stop(ctx)
}

// Lifecycle callback that runs shutdown logic. It unwinds the pipeline in
// dependency order so no goroutine ever sends on a closed channel (A5): stop the
// reader, then close the channel it feeds, then wait for the workers it feeds
// before closing the channel they feed, then wait for the outbound loop.
func (eproc *EventPersistenceProcessor) ExecuteStop(context.Context) error {
	if eproc.procCancel != nil {
		eproc.procCancel()
	}
	eproc.readerWG.Wait()   // reader stopped: no more sends to messages
	close(eproc.messages)   //
	eproc.workerWG.Wait()   // workers drained + exited: no more sends to failed
	if eproc.fence != nil { // the fence holder reports to failed too: it ends before the channel closes
		eproc.fence.goroutines.Wait()
	}
	close(eproc.failed)     //
	eproc.outboundWG.Wait() // outbound loop drained + exited
	return nil
}

// Terminate component.
func (eproc *EventPersistenceProcessor) Terminate(ctx context.Context) error {
	return eproc.lifecycle.Terminate(ctx)
}

// Lifecycle callback that runs termination logic.
func (eproc *EventPersistenceProcessor) ExecuteTerminate(context.Context) error {
	return nil
}
