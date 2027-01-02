// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/eventenvelope"
	"github.com/devicechain-io/dc-microservice/streams"
	nats "github.com/nats-io/nats.go"
	"github.com/nats-io/nuid"
	"github.com/rs/zerolog/log"
)

const (
	// streamMaxAge bounds how long undelivered/retained messages live in a
	// JetStream stream. Mirrors a Kafka retention window; durable consumers
	// track their own position independently.
	streamMaxAge = streams.StreamMaxAge

	// fetchTimeout bounds a single pull-consumer Fetch so an idle reader can
	// periodically check for shutdown instead of blocking forever.
	fetchTimeout = 1 * time.Second

	// fetchBatch is how many messages a single Fetch pulls. Batching amortizes
	// the request-reply round trip across many messages so consume throughput is
	// not capped at ~one RTT per message (ADR-022 review B1). Messages are then
	// handed to the caller one per ReadMessage from an internal buffer. The whole
	// batch starts its AckWait timer at fetch, so a plain reader relies on its
	// consumer clearing a batch well inside AckWait — true of the fast, in-process
	// handlers that read full batches, and NOT true of a consumer whose workers make
	// slow external sends. Those read through ReaderWithCapacity instead, which asks
	// for no more than its free worker slots (at most fetchBatch) so nothing it
	// fetches waits in a queue while the broker's clock runs (capacity.go).
	fetchBatch = 64

	// AckWait is how long JetStream waits for an ack before redelivering a
	// message. It must comfortably exceed the time a fetched batch takes to clear
	// the worker pipeline (worst-case per-message DB persist latency * batch /
	// workers) so a slow-but-succeeding message is not redelivered underneath the
	// worker (ADR-022 review A4).
	//
	// 🔑 EXPORTED BECAUSE CALLERS MUST SIZE AGAINST IT, AND UNTIL NOW THEY DID SO BY
	// COPYING THE NUMBER. It is how long the broker will sit on an in-flight message
	// before handing it to someone else, so any caller reasoning about "how long could
	// this still be in flight?" needs it — command-delivery derives its stranded-SENT
	// grace period from it, and outbound-connectors and event-processing already size
	// their send budgets against it in PROSE. A duplicated literal drifts silently,
	// because nothing fails when the two disagree; the readings just quietly stop
	// meaning what they say.
	//
	// ⚠️ It is NOT a knob. Every durable reader gets this value, and consumerConfig's
	// fields are compared against an existing durable on AddConsumer — so changing it
	// makes a non-fresh cluster crash-loop on startup rather than reconfigure. Read it,
	// derive from it, do not try to vary it per consumer.
	//
	// The number itself is declared in core/streams (ConsumerAckWaitSeconds) so that a
	// stream's dedup window can be derived from it in that import-free leaf. This is still
	// the one name every caller reads.
	AckWait = time.Duration(streams.ConsumerAckWaitSeconds) * time.Second

	// MaxDeliver bounds redelivery of a poison message: after this many delivery
	// attempts the broker stops redelivering, and consumers route the message to
	// their dead-letter path (failed-events) on the final attempt rather than
	// looping forever (ADR-022 review A4). Consumers compare Message.NumDelivered
	// against this.
	//
	// 🔴 THIS IS ONE NUMBER FOR THE WHOLE PLATFORM, DELIBERATELY, AND MAKING IT VARY
	// IS A BIGGER CHANGE THAN IT LOOKS. Per-consumer or per-tier retry tuning is the
	// obvious next idea here — streams.Tier is right there, and a "cold" stream
	// plausibly wants a different retry budget from a "hot" one. It was considered and
	// declined, for two independent reasons, and the second is the one with teeth.
	//
	//  1. The server FREEZES a durable's config. Every field consumerConfig sets is
	//     compared on AddConsumer, so varying one by tier does not reconfigure an
	//     existing durable — it makes AddConsumer reject it and crash-loops startup on
	//     any cluster that is not brand new. Whatever the tuning was worth, it is not
	//     worth being a fresh-bring-up-only change to a running platform. (AckWait's
	//     own comment says the same thing in more detail.)
	//
	//  2. Terminal-delivery decisions share this cap through Dispose and FinalDelivery.
	//     The caller ledgers and raw-comparison guard in core/test enforce that shared
	//     spelling. If a consumer's
	//     actual MaxDeliver came from a tier while its arm kept comparing against this
	//     package constant, the two would disagree — and the failure is silent in both
	//     directions. Too low a constant dead-letters and acks a message the broker
	//     would still have retried (a message lost to a transient outage). Too high a
	//     constant means the arm never fires: the broker stops redelivering at ITS
	//     limit and the arm's letter — the one carrying the handler's own error — is
	//     never written; only the max-delivery recorder's "no outcome" letter records
	//     it (recorder.go), which misreports a failure as an abandonment. Neither shows
	//     up in the test estate, because every test of those arms constructs the
	//     delivery count by hand rather than getting it from a broker.
	//
	// So the rule is: the consumer's view of its own retry budget and the consumer
	// CONFIG must come from one place. Today they do, because there is exactly one
	// place — this constant. Anyone introducing per-consumer or per-tier tuning owns
	// making that still true by construction (a value carried ON the Message, or on a
	// handle the arm already holds), not by remembering to update call sites.
	// TestEveryStreamGetsTheSameRetryContract fails if the divergence is ever
	// introduced silently.
	//
	// The number itself is declared in core/streams (ConsumerMaxDeliver) so that a
	// stream's dedup window can be derived from it in that import-free leaf. This is still
	// the one name every caller reads.
	MaxDeliver = streams.ConsumerMaxDeliver

	// readerMaxAckPending pins the consumer's max in-flight unacked messages. It
	// matches the value the legacy PullSubscribe path set implicitly (its delivery
	// channel capacity, SubChanLen) so AddConsumer stays idempotent against durables
	// an older build created, and so freshly-created and upgraded-in-place consumers
	// do not silently diverge (an unset value would default to 1000 on the server).
	readerMaxAckPending = 65536

	// ReaderMaxAckPending is the maximum number of unacknowledged messages per reader consumer.
	ReaderMaxAckPending = readerMaxAckPending

	// rebindBackoffMin/Max bound the self-heal retry when a reader's durable consumer
	// goes away (e.g. deleted by an older pod's Unsubscribe during a rolling update).
	// The reader re-binds with capped exponential backoff so a persistent failure does
	// not busy-loop the way a bare Fetch-error retry would.
	rebindBackoffMin = 500 * time.Millisecond
	rebindBackoffMax = 5 * time.Second

	// livenessProbeAfterTimeouts is how many consecutive empty (timed-out) fetches
	// trigger a consumer-existence probe. A deleted consumer does not always surface
	// as an explicit error on the next fetch — depending on broker/timing it can look
	// like an ordinary empty fetch — so a reader that has gone quiet cheaply confirms
	// its durable still exists (one ConsumerInfo call per ~this-many idle seconds) and
	// re-binds if it has vanished, rather than idling silently on a dead consumer.
	livenessProbeAfterTimeouts = 5

	// liveBuffer bounds a live subscription's in-flight buffer. A fan-out live
	// feed (SubscribeLive) prefers dropping under a slow client to stalling the
	// shared pipeline, so a full buffer drops (NATS slow-consumer) rather than
	// applying backpressure — history is served by the queries, not this feed.
	liveBuffer = 256
)

// natsAck adapts a JetStream *nats.Msg to the transport-neutral Acknowledger so
// the ack handle can ride the Message envelope to the worker that ultimately
// handles it (ADR-022 review A3: ack only after the message is durably handled).
type natsAck struct{ nm *nats.Msg }

func (a natsAck) Ack() error { return a.nm.Ack() }

func (a natsAck) NakWithDelay(delay time.Duration) error { return a.nm.NakWithDelay(delay) }

// InProgress restarts the message's ack-wait without acknowledging it.
func (a natsAck) InProgress() error { return a.nm.InProgress() }

// NatsManager manages the lifecycle of NATS JetStream interactions for a
// microservice. It mirrors the former KafkaManager's lifecycle shape so the
// service mains change minimally.
type NatsManager struct {
	liveHubs sync.Map // key string -> lazy *LiveHub[T]; see SharedLiveHub

	Microservice *core.Microservice

	// admin makes this manager the BROKER ADMINISTRATOR's: the one holder of the right to
	// create, reconfigure and delete streams and buckets (admin.go). Every other manager over
	// a deployed microservice only verifies them.
	admin bool
	// allowCeilingShrink lifts the refusal to lower a per-event stream's ceiling below what it
	// holds (shrinkRefusal). Only the administrator reads it.
	allowCeilingShrink bool
	// optionalStreams is what EnableOptionalStreams set; only the administrator's reconcile reads it.
	optionalStreams []string
	// reconciled, when set, is told what each reconcile did (admin.go).
	reconciled func(kind, name, action string)

	oncreate func(*NatsManager) error
	// runCtx is the context ExecuteStart (or, before it, ExecuteInitialize) was handed,
	// kept until ExecuteStop so the stream and consumer provisioning that oncreate (and
	// any later lazy constructor) reaches can be abandoned by the caller's cancellation
	// instead of riding a context nobody can cancel. KV buckets are not covered: the
	// client's KeyValue and CreateKeyValue take no context. See opContext.
	runMu  sync.Mutex
	runCtx context.Context
	runEnd context.CancelFunc

	nc *nats.Conn
	js nats.JetStreamContext
	// Only streams that refuse reconnect buffering need the second connection.
	deviceMu sync.Mutex
	device   *deviceLink
	// Shared by the connection and its in-process publish windows. Tests
	// can shorten the limit and step the wall clock before initialization.
	outage outagePolicy
	// connectWait overrides connectWaitTimeout when positive. Only tests set it, so
	// that a broker that never answers can be shown to fail initialization without
	// waiting out the production minute.
	connectWait time.Duration
	// readers is appended and read under streamMu, because the metrics sampler reads it
	// (via trackedDurables) for the per-durable unread-loss series while it runs, and
	// ExecuteStop reads it (via readersSnapshot) while that sampler may not have joined.
	readers   []*natsReader
	lifecycle core.LifecycleManager

	// streamNames is the set of streams this service has ensured (deduped), guarded
	// by streamMu because SubscribeLive can ensure a stream at runtime while the
	// metrics sampler reads the set. The sampler polls each for fill (ADR-023).
	// bucketNames is the parallel set of KV buckets, held separately because they
	// get replication metrics only (streamMetrics.sample explains why). sinkStreams is
	// the subset of streamNames declared as sinks (isSinkStream), recorded when the
	// stream is ensured because that is where its suffix is known; nil until the first.
	// routingFrozen prevents sharding configuration changes after the first handle.
	// Like shards, it is guarded by streamMu.
	routingFrozen   bool
	shards          *streamShards // guarded by streamMu
	routingSnapshot atomic.Pointer[streamRouting]
	streamMu        sync.Mutex
	streamNames     []string
	sinkStreams     map[string]bool
	bucketNames     []string
	// identityBucketNames is the KV buckets opened in the identity account, sampled through
	// that account's own JetStream context. Guarded by streamMu.
	identityBucketNames []string
	// identityLogin is the password for the identity account, set by UseIdentityLogin before
	// Initialize; identity is the open connection to the account, nil unless the instance has one
	// and this manager holds its login. See identity.go.
	identityLogin *string
	identity      *identityLink
	// retentionPending tracks, by suffix, streams found holding an older retention
	// than declared, which core/streams permits to be drained and recreated; see
	// retention_migration.go. Guarded by streamMu.
	retentionPending map[string]pendingRetention
	// retentionDrainBound and retentionDrainPoll override the drain wait's bound and poll
	// interval when non-zero; production leaves them zero.
	retentionDrainBound, retentionDrainPoll, retentionAddBackoff time.Duration
	metrics                                                      *streamMetrics
	samplerWg                                                    sync.WaitGroup

	// samplerCancel ends the metrics sampler. It is a CancelFunc rather than a plain
	// signalling channel because closing a channel only tells the loop to stop at its
	// next turn — it does nothing about the StreamInfo call the loop is INSIDE, and
	// against an unreachable broker that call is where all the time goes. The context
	// it cancels is threaded into those calls (nats.Context), so cancelling aborts the
	// request in flight rather than waiting for it to time out on its own.
	//
	// nil means no sampler is running, which is what ExecuteStart's re-entry guard
	// reads and what ExecuteStop restores.
	//
	// 🔴 The CANCEL FUNC is stored, not the context: a context belongs in a parameter,
	// and the sampler's is passed to the goroutine that uses it.
	samplerCancel context.CancelFunc

	// closeRequested distinguishes a connection this manager closed from one that died,
	// and it belongs to ONE connection: nc's, set alongside it when ExecuteInitialize
	// publishes the connection. nil when nc is nil, or when a test built the manager
	// around a connection it dialled itself — closeConn tolerates that.
	//
	// The ClosedHandler cannot tell the two apart on its own — nc.LastError() is nil
	// for both a deliberate Close and several terminal states — and the difference
	// decides two things. The log LEVEL: a close we asked for is the expected end of a
	// pod's life, and logging it as the terminal ERROR would put that line into every
	// service's logs on every rolling update, node drain and scale-down, which is
	// precisely how the one loud signal here stops meaning anything. And LIVENESS: a
	// close we did not ask for marks the process not live (core.Microservice.
	// MarkNotLive), so /healthz fails and the kubelet restarts the pod. Classifying an
	// orderly stop's close as unrequested would therefore restart every pod on its way
	// out; classifying a dead connection as requested would leave a mute pod Live.
	//
	// 🔴 SET IT BEFORE ANYTHING THAT CAN CLOSE THE CONNECTION: closeConn and the Drain
	// in drainAndWait are the only two places this package closes one, and both do. The
	// handler runs on the client's callback goroutine and reads the flag when it runs,
	// so a flag set after the Close has already raced it. And only on a connection that
	// is still OPEN: set on one that has already closed, it relabels that close — whose
	// handler may still be queued — as requested, and liveness never fails for it.
	//
	// 🔑 PER CONNECTION, NOT PER MANAGER, deliberately. It used to be a manager-wide
	// "shutting down" flag that was never reset. The closes ExecuteInitialize makes when
	// a startup is abandoned are requested too, and setting a never-reset manager-wide
	// flag there would make the verdict a property of the manager's history: every later
	// connection's unrequested close would read as orderly and liveness could never
	// fail. The handler captures the pointer for its own connection, so the answer is
	// always about the connection that closed. Atomic because the handler reads it on
	// the client's callback goroutine while the lifecycle goroutine sets it.
	closeRequested *atomic.Bool

	// warnedClamp edge-triggers the replica-clamp warning. Touched only from the
	// single sampler goroutine, like streamMetrics.warned.
	warnedClamp bool

	// observedClustering is the broker topology last READ from a CONNECTED connection
	// (clusteringUnknown until one has been): what the replica clamp answers while the
	// connection is between servers. See replicaClampClustering.
	observedClustering atomic.Int32

	// connectedServer remembers the broker URL, because the disconnect callback
	// cannot ask for it. nats.Conn.ConnectedUrl() returns "" for any status other
	// than CONNECTED, and by the time DisconnectErrHandler runs the status has
	// already flipped — so reading it there yields an empty string every time,
	// which is exactly the field an operator needs to know WHICH server was lost.
	connectedServer atomic.Value

	// writeStalled is set by the connection's stall closer (BrokerLivenessOptions) when it
	// closes a connection whose write made no progress, and taken by the
	// DisconnectErrHandler that nats.go calls after it. The handler is the ONE place a dead
	// connection is counted: when a stalled write and a stale ping race to give up the same
	// connection, nats.go reports whichever reached the lock first, and counting at both
	// sites would count one death twice.
	//
	// It is ALSO dropped by the connect and reconnect handlers. A stall can close a
	// connection that never became the live one (its CONNECT, or the reconnect's flush of
	// buffered publishes), and nats.go calls no DisconnectErrHandler for that one, so the
	// flag would otherwise survive to the next, unrelated disconnect (a broker rolling
	// restart, say) and label it a write death, counting it and firing
	// BrokerConnectionDiedSilently. nats.go queues every one of these callbacks on ONE
	// ordered queue, so by the time a (re)connect handler runs, the disconnect handler of
	// the connection before has already taken any flag that was its own. What is left is
	// the residual race the ordering does not cover: a NEW connection whose write stalls
	// for a whole write timeout before its own reconnect handler has been dispatched loses
	// its label (it is then reported by the ping, or as an ordinary disconnect), which
	// under-reports a death rather than inventing one.
	writeStalled atomic.Bool

	// onReconnect holds what to run each time the connection comes back after a drop. See
	// OnReconnect.
	reconnectMu sync.Mutex
	onReconnect []func()

	// caches own delayed evictions that must run while the connection is still live.
	cacheMu sync.Mutex
	caches  []*Cache

	// ackWaitOverride is the test seam behind SetAckWaitForTesting. Zero in production,
	// where ackWait() answers the AckWait constant. Read it through ackWait(), never
	// directly: the durable's configured AckWait and the AckDeadline a capacity reader
	// stamps on each message must be the SAME number, and ackWait() is the one place
	// both read it from.
	ackWaitOverride time.Duration

	// recordBuild builds this manager's max-delivery handler; RecordMaxDeliveries sets it in
	// the initialize phase, and ExecuteStart refuses to start readers without it. recorder is
	// the durable on the capture stream, recorderCancel ends its loop and recorderWg joins it.
	// All three are touched only on the lifecycle goroutine; recorderCancel nil means no
	// recorder is running (the same re-entry guard the sampler uses). See recorder.go.
	recordBuild    func(*NatsManager) (MaxDeliveryFunc, error)
	finalRepairs   map[string]func(context.Context, MaxDelivery) error
	recorder       *natsReader
	recorderRetry  *natsReader
	recorderCancel context.CancelFunc
	recorderWg     sync.WaitGroup

	// bp is this manager's backpressure gates (backpressure.go), built on first use by
	// backpressure() under bpOnce, so a manager assembled as a struct literal gates too.
	bpOnce sync.Once
	bp     *backpressureGates

	// affState is this manager's leader affinity (affinity.go), built on first use by aff()
	// under affOnce, for the same reason as bp.
	affOnce  sync.Once
	affState *affinity

	// mqttViewState is this manager's look at the MQTT gateway's message store
	// (mqtt_failclosed_view.go), built on first use under mqttViewOnce, like bp.
	mqttViewOnce  sync.Once
	mqttViewState *mqttStoreView
	// mqttLockKV is the locks bucket the fail-closed pass writes under, opened on first use
	// under mqttLockMu. mqttClock is the lease's clock, nil (time.Now) outside tests.
	mqttLockMu sync.Mutex
	mqttLockKV nats.KeyValue
	mqttClock  func() time.Time

	// mqttStoreWriterMode is fixed before reconciliation and reader construction.
	mqttStoreWriterMode MqttStoreWriterMode

	// mqttPassHook, when set, is called by a fail-closed pass at the named point ("decided":
	// a write decided on from a read without the lock, before taking it; "locked": holding the
	// lock, the store just read again; "store-created": the store just created, before its
	// durables). A test seam for interleaving two passes, and for publishing into the moment
	// between creating a store and finishing it.
	mqttPassHook func(point string)
	// mqttFinish is how long a release's finish has been held by an unsettled cluster
	// (mqtt_failclosed_held.go).
	mqttFinish mqttFinishHold
	// storeReaders are the readers over the message store (NewMqttMessageStoreReader),
	// kept apart from readers: they are built at runtime, after the recorder and the sampler
	// have taken their list, and their durables are the fail-closed pass's, not this area's.
	// ExecuteStop releases their subscriptions with the rest. Guarded by streamMu.
	storeReaders []*natsReader
	// mqttSkipped counts the messages readers acked and skipped because the other copy of the
	// same device publish is the one forwarded (skipHandOut); read by tests.
	mqttSkipped atomic.Uint64
}

// SetAckWaitForTesting sets the AckWait this manager configures on the durables it
// creates AND measures AckDeadline from — one value, read by both. Production never
// calls it; AckWait stays a const, for the reasons its own comment gives.
//
// It exists because the defect a capacity reader closes — a message held in the
// process past the broker's redelivery clock — takes AckWait to reproduce, and a
// sixty-second clock per test case is a test nobody runs.
//
// 🔴 IT PANICS IF ANY READER ALREADY EXISTS. A durable's AckWait is frozen on the
// server at creation, so changing the value afterwards would leave the broker timing
// one number while the readers measure another — exactly the disagreement the single
// accessor exists to rule out.
//
// It takes a test's T for its Helper method alone, through an interface of that one method,
// so production code in this package does not import the testing package — which would
// link it into every service binary.
func (nmgr *NatsManager) SetAckWaitForTesting(tb interface{ Helper() }, d time.Duration) {
	tb.Helper()
	if len(nmgr.readers) > 0 {
		panic("messaging: SetAckWaitForTesting after a reader was created; a durable's AckWait is frozen at creation")
	}
	if d <= 0 {
		panic("messaging: SetAckWaitForTesting needs a positive duration")
	}
	nmgr.ackWaitOverride = d
}

// ackWait is the AckWait this manager's durables are configured with and its capacity
// readers measure AckDeadline from: the test override when one is set, else AckWait.
func (nmgr *NatsManager) ackWait() time.Duration {
	if nmgr.ackWaitOverride > 0 {
		return nmgr.ackWaitOverride
	}
	return AckWait
}

// NewNatsManager creates a new NATS manager. oncreate is invoked on Start to
// instantiate the service's readers/writers (mirrors KafkaManager).
//
// 🔴 THIS CALLBACK IS CONNECTION-SCOPED. CONSTRUCT ONLY PER-CONNECTION OBJECTS IN IT.
// Readers and writers are bound to this manager's connection and to the consumers its
// stop tears down; the callback exists so that whatever holds them is built where the
// connection is. Anything that registers with a PROCESS-scoped registry is a different
// lifetime and belongs in the INITIALIZE phase, which is where the process's own
// singletons are made. Concretely:
//
//   - Prometheus collectors. promauto registers on the Microservice's own registry and
//     a duplicate registration PANICS. Build them in the service's initialize hook and
//     pass them into whatever this callback constructs.
//   - http.ServeMux patterns. ServeMux.Handle panics on a duplicate pattern.
//
// ⚠️ THE REASON IS SCOPE, NOT CALL COUNT — AND READ THAT BEFORE CONCLUDING THE RULE IS
// OBSOLETE. This comment used to justify itself with "a start after a stop is a
// supported sequence, so the callback runs twice". That sequence no longer exists:
// core/core/lifecycle.go refuses a start from Stopped, because nothing re-dialled the
// connection the stop drained and the second start failed on a closed one after
// spending a full retry budget. What did NOT go away is that ExecuteStart is not
// structurally single-entry — the lifecycle's transition restores the previous state
// when any step fails, so a start that fails leaves the component Initialized and
// startable again with whatever the attempt already built still built, and a caller
// that retries runs this callback a second time.
//
// Nothing retries a start today, and that is the argument FOR the discipline rather
// than against it: a collector moved onto the start path sits one caller away from a
// panic that takes the process down, and nothing driving the real lifecycle would
// reach it. That is why each service pins it by driving the two CONSTRUCTIONS directly
// instead — see any of the restart_metrics_test.go files.
//
// The name of the function passed here is no guide to any of this: a service's is
// conventionally createNatsComponents, which reads like initialize-phase work. The
// phase a function runs in is a property of its caller.
func NewNatsManager(ms *core.Microservice, callbacks core.LifecycleCallbacks,
	oncreate func(*NatsManager) error) *NatsManager {
	nmgr := &NatsManager{
		Microservice: ms,
		oncreate:     oncreate,
		readers:      make([]*natsReader, 0),
		metrics:      newStreamMetrics(ms),
	}
	nmgr.metrics.engaged.bind(nmgr)
	name := fmt.Sprintf("%s-%s", ms.FunctionalArea, "nats")
	nmgr.lifecycle = core.NewLifecycleManager(name, nmgr, callbacks)
	return nmgr
}

// Conn exposes the underlying NATS connection for core (non-JetStream)
// request/reply patterns such as the ADR-025 auth-callout responder. It is nil
// until ExecuteInitialize has connected.
func (nmgr *NatsManager) Conn() *nats.Conn {
	return nmgr.nc
}

// NatsUrl returns the NATS connection url from instance configuration.
func (nmgr *NatsManager) NatsUrl() string {
	cfg := nmgr.Microservice.InstanceConfiguration.Infrastructure.Nats
	return fmt.Sprintf("nats://%s:%d", cfg.Hostname, cfg.Port)
}

// desiredStreamReplicas returns the CONFIGURED JetStream replica count (defaulting
// to 1 when unset) — what the operator asked for, which is not necessarily what the
// broker can deliver. Callers creating or reconciling a stream or bucket want
// effectiveStreamReplicas instead.
func (nmgr *NatsManager) desiredStreamReplicas() int {
	r := int(nmgr.Microservice.InstanceConfiguration.Infrastructure.Nats.StreamReplicas)
	if r < 1 {
		return 1
	}
	return r
}

// effectiveStreamReplicas is the replica count actually used to create and
// reconcile streams and KV buckets: the configured count, clamped to what the
// connected broker can satisfy.
//
// The clamp exists because the two halves of an HA deployment live in different
// tools and can therefore disagree. streamReplicas is a helm-rendered instance-config
// value; whether JetStream is CLUSTERED at all is an infrastructure property of the
// NATS StatefulSet (tofu var.ha / nats_cluster_replicas). Nothing structurally
// prevents an operator — or a partial edit, or a values file copied between
// instances — from raising one without the other.
//
// What makes that worth code rather than a comment is the failure it produces.
// Asking an UNCLUSTERED broker for more than one replica is not a degraded
// configuration that limps: nats-server rejects every stream creation outright
// (JSStreamReplicasNotSupportedErr), which RetryInfraConnect converts into a
// crashloop. That would take down every stream-creating area AND user-management,
// which is KV-only and is therefore auth and JWKS for the entire platform — a
// total outage, caused by a single number being too high in a document nobody
// re-read. The blast radius is wildly out of proportion to the mistake.
//
// So the runtime posture here is deliberately NOT the fail-closed one used for
// config elsewhere: clamp, and shout. Availability is preserved, and the thing
// that is refused is the CLAIM of high availability, not the platform.
//
// Be precise about what does and does not catch this earlier, because the lenient
// posture is only defensible if something else is strict. dcctl DOES run the
// config's own Validate against the rendered chart before installing
// (bootstrap/helm.go, validateRenderedInstanceConfig), which rejects a replica
// count that is even or above the server maximum. But that is everything decidable
// from the config DOCUMENT, and this mismatch is not in the document — it is
// between the document and the broker. dcctl closes that gap for its own path:
// `--ha` sets both halves from one value, and a preflight between the infra apply
// and the helm install compares this replica factor against the server count the
// infrastructure actually reported (bootstrap/ha.go). What it cannot cover is a
// chart installed by hand, or against a broker dcctl did not provision — so this
// clamp and the desired-vs-actual gauges remain the last line, and they are the
// only line for a direct `helm install`.
//
// Note the limitation, because it decides what a green startup here does and does
// not prove: this reads clustered-NESS, not peer count. A 3-node cluster running
// on one surviving node reports a cluster name and passes this check, then fails
// the creation with JSClusterNoPeersError. That case is handled at the create/update
// call site, which treats a replica-only failure as non-fatal. Neither is a
// substitute for asserting replication from StreamInfo against a running cluster
// (the A0 Check A suite) — a service that starts clean has not demonstrated that
// anything is replicated.
func (nmgr *NatsManager) effectiveStreamReplicas() int {
	desired := nmgr.desiredStreamReplicas()
	clustered, known := nmgr.replicaClampClustering()
	if !known {
		// Nothing has been observed, so nothing is clamped: an unknown topology is not
		// evidence of an unclustered one. Initialize records an observation once the
		// connection is up, so this is a manager that has never been connected; a broker
		// that really cannot replicate refuses the create rather than storing it at R1.
		return desired
	}
	return clampReplicas(desired, clustered)
}

// The values of observedClustering.
const (
	clusteringUnknown int32 = iota
	clusteringSingle
	clusteringClustered
)

// replicaClampClustering is the broker topology the replica clamp decides on: read live
// while the connection is CONNECTED, and otherwise the answer last read while it was.
// known is false only before any connected read.
//
// 🔴 NOT brokerIsClustered, which answers "not clustered" for a connection that is merely
// not connected RIGHT NOW. That is right for what wants the live state (the sampler's
// jetstream_broker_clustered gauge, the leader-affinity incident check), and it was wrong
// here: the v1.8.0-rc.1 upgrade drill saw a pod whose connection was between servers for
// three seconds of a rolling broker restart log that the 3-node broker was "NOT clustered"
// and that every stream and bucket was being created at one replica. Every create reads
// this clamp (newStreamConfig, the KV create, the MQTT fail-closed store and the signature
// its holders compare), and a create issued while disconnected is not refused: the
// client's reconnect buffer holds it and delivers it to the next server, so it lands on
// the healthy cluster at R1 and stays there until something raises it (the administrator's
// next pass, or for the identity buckets and the MQTT store, the next pass of their owner).
//
// This is NOT the cache the comment on brokerIsClustered warns against. That cache held
// an answer taken before the connection had reached any broker, so "not reached yet" was
// pinned as "not clustered". Here a disconnected, still-dialling or draining connection
// records nothing: only a CONNECTED read is kept, and every connected read replaces it, so
// a broker scaled up or down is read as it is the moment the connection is back.
func (nmgr *NatsManager) replicaClampClustering() (clustered, known bool) {
	if nc := nmgr.nc; nc != nil {
		// ConnectedClusterName reads "" for any status other than CONNECTED, so an empty
		// name is a single-server broker only if the connection was CONNECTED on both sides
		// of the read, and on the same connection (no reconnect in between). Status, not
		// IsConnected: IsConnected is also true while draining, when the name reads "".
		before, wasConnected := nc.Stats().Reconnects, nc.Status() == nats.CONNECTED
		clustered := nc.ConnectedClusterName() != ""
		if clustered || (wasConnected && nc.Status() == nats.CONNECTED && nc.Stats().Reconnects == before) {
			observed := clusteringSingle
			if clustered {
				observed = clusteringClustered
			}
			nmgr.observedClustering.Store(observed)
			return clustered, true
		}
	}
	switch nmgr.observedClustering.Load() {
	case clusteringClustered:
		return true, true
	case clusteringSingle:
		return false, true
	}
	return false, false
}

// clampReplicas is the clamp arithmetic, split out from the connection state so the
// decision table can be tested without a broker while brokerIsClustered is tested
// against real ones.
func clampReplicas(desired int, clustered bool) int {
	if desired <= 1 || clustered {
		return desired
	}
	return 1
}

// brokerIsClustered reports whether the broker this manager is connected to RIGHT
// NOW is part of a cluster: false whenever the connection is not CONNECTED. The
// replica clamp does not read it (see replicaClampClustering); the live readers are
// the sampler's jetstream_broker_clustered gauge and the leader-affinity check.
//
// WHERE THE SAFETY ACTUALLY COMES FROM, because an earlier version of this
// comment got it wrong: it is ConnectedClusterName() itself, which returns "" for
// a nil receiver AND for any status other than CONNECTED. The explicit
// nil/IsConnected gate below is therefore REDUNDANT — deleting it changes no
// behaviour and no test — and it is kept only as belt-and-braces against a future
// nats.go relaxing that guarantee. What is load-bearing is that this is read LIVE
// on every call rather than cached, and getting THAT wrong is a regression
// rather than a missed improvement. Under nats.RetryOnFailedConnect — which
// ExecuteInitialize sets — nats.Connect returns a non-nil connection and a NIL
// error even when no broker is reachable: it hands back a stub in RECONNECTING
// state and dials in the background. ConnectedClusterName reports "" for any
// status other than CONNECTED. So a probe taken once at connect cannot distinguish
// "this broker is not clustered" from "I have not reached the broker yet", and on
// any ordinary bring-up where a pod starts before NATS is accepting connections —
// a helm upgrade rolling the NATS StatefulSet alongside the Deployments, a node
// drain, a cold start — it answers the second question with the first answer.
// This package already documents that library behaviour, in
// lifecycle_durability_test.go.
//
// Caching the answer would then pin an entire process to a false negative, and
// every stream and bucket it creates — dc_leases included — would be single-replica
// on a perfectly healthy three-node cluster, while the warning sent the operator to
// the one lever they had already set correctly. That is precisely the false-HA state
// this workstream exists to eliminate, reintroduced by the code meant to close it.
//
// Reading live instead is self-correcting and needs no invalidation. (The replica
// clamp keeps the last CONNECTED read across a disconnect, which is not this cache: see
// replicaClampClustering.) It also handles the reverse
// order — raising streamReplicas before scaling the NATS cluster — without a
// reconnect hook, because the next pod roll simply reads the truth.
func (nmgr *NatsManager) brokerIsClustered() bool {
	if nmgr.nc == nil || !nmgr.nc.IsConnected() {
		return false
	}
	return nmgr.nc.ConnectedClusterName() != ""
}

// reportReplicaClamp logs the desired-vs-effective mismatch once at connect, naming
// BOTH levers. Naming both is the whole value of the message: the operator who sees
// it has set one of them, and the fix is always the other one — a message that
// named only the config key would send them to the file they already edited.
// reportReplicaClamp shouts once if the configured replica factor is being
// clamped away, i.e. this instance thinks it is HA and is not.
//
// 🔴 IT MUST NOT RUN AT CONNECT TIME. Under RetryOnFailedConnect, nats.Connect
// returns a non-nil connection and a nil error while it is still dialling, and
// nc.JetStream() does no I/O. ExecuteInitialize now refuses to finish until the
// connection is CONNECTED, but a one-shot read there still answers for a single
// instant, and the connection can drop in the next one. Whenever IsConnected() is
// false, brokerIsClustered() reads false for a broker that is
// merely NOT YET REACHABLE, and a correctly configured 3-node instance gets told
// its broker is not clustered and it is not highly available, pointing the
// operator at the one lever they already set right.
//
// That is the SAME false-negative the clamp itself was fixed for, one layer over:
// a cold start where NATS and the services race, a node drain, a helm upgrade
// that rolls the NATS StatefulSet alongside the Deployments. So it is called from
// the metrics sampler instead, which runs after oncreate and therefore after the
// connection has been used, and which re-evaluates on every tick — so the message
// also stops once the situation is fixed, rather than being a one-shot at boot.
//
// warnedClamp keeps it edge-triggered: once per transition into the clamped
// state, not every 30 seconds.
func (nmgr *NatsManager) reportReplicaClamp() {
	desired := nmgr.desiredStreamReplicas()
	effective := nmgr.effectiveStreamReplicas()
	if desired == effective {
		if nmgr.warnedClamp {
			nmgr.warnedClamp = false
			log.Info().Int("replicas", desired).
				Msg("The broker now satisfies the configured JetStream replica factor; " +
					"streams and buckets created from here are replicated as configured. " +
					"Anything created while clamped stays at one replica until a restart " +
					"reconciles it upward")
		}
		return
	}
	if nmgr.warnedClamp {
		return
	}
	nmgr.warnedClamp = true
	log.Warn().Int("desired", desired).Int("effective", effective).
		Msg("This instance is configured for replicated JetStream streams and KV buckets but the broker is " +
			"NOT clustered, so every stream and bucket is being created UNREPLICATED. This instance is not " +
			"highly available. Both halves must be raised together: " +
			"instance.config.infrastructure.nats.streamReplicas (helm) sets the replica count, and tofu " +
			"var.ha / nats_cluster_replicas sizes the NATS server cluster that makes it possible. " +
			"Streams are being created at 1 replica rather than failing, so the platform stays up")
}

// streamBounds are the platform ceilings applied to every per-suffix stream
// (ADR-023): total on-disk bytes, total message count, and single-message size.
type streamBounds struct {
	maxBytes   int64
	maxMsgs    int64
	maxMsgSize int32
}

// streamBounds reads the configured ceilings for a suffix, coercing any
// non-positive value to the platform default so a stream is never created
// UNLIMITED (0 in a StreamConfig means unlimited to JetStream). ApplyDefaults
// normally does this at config load; this is belt-and-suspenders for a
// manually-built config in tests.
//
// The byte ceiling is per-SUFFIX (hot vs control-plane, see
// config.StreamMaxBytesFor) rather than per-caller. That distinction is
// load-bearing: a suffix's stream is created by whichever of its writer or
// reader starts first, and those live in DIFFERENT services. If the bound came
// from the call site, two services could disagree about the same stream and each
// restart would UpdateStream it back and forth — and per ensureStream, shrinking
// a ceiling makes DiscardOld evict the overflow immediately. Keying on the suffix
// makes every service compute the same answer, which is what keeps the reconcile
// idempotent.
func (nmgr *NatsManager) streamBounds(suffix string) streamBounds {
	c := nmgr.Microservice.InstanceConfiguration.Infrastructure.Nats
	b := streamBounds{maxBytes: c.StreamMaxBytesFor(suffix), maxMsgs: c.StreamMaxMsgsFor(suffix), maxMsgSize: c.StreamMaxMsgSize}
	if b.maxMsgs <= 0 {
		b.maxMsgs = config.DefaultStreamMaxMsgs
	}
	if b.maxMsgSize <= 0 {
		b.maxMsgSize = config.DefaultStreamMaxMsgSize
	}
	return b
}

// applyStreamBounds copies the desired ceilings onto cfg and reports whether any
// of them changed, so ensureStream issues an UpdateStream only on real drift. It
// is a pure function to keep the reconcile decision unit-testable without a broker.
func applyStreamBounds(cfg *nats.StreamConfig, b streamBounds) bool {
	changed := cfg.MaxBytes != b.maxBytes || cfg.MaxMsgs != b.maxMsgs || cfg.MaxMsgSize != b.maxMsgSize
	cfg.MaxBytes = b.maxBytes
	cfg.MaxMsgs = b.maxMsgs
	cfg.MaxMsgSize = b.maxMsgSize
	return changed
}

// applyStreamSubjects reconciles the subjects an existing stream captures to the
// shape the current build expects, reporting whether anything changed.
//
// This exists because a subject shape can CHANGE between releases — device-commands
// went from tenant-scoped to per-device — and a stream created by an older build
// keeps its original subject list forever otherwise. The failure that causes is
// silent and asymmetric: a FRESH install creates the stream with the new subject and
// works, while every EXISTING cluster keeps the old one, so publishes match no
// stream and commands stop being delivered with nothing in the logs to say why. A
// green upgrade on a fresh cluster proves nothing about an existing one.
//
// Reconciling is safe for messages already stored: JetStream keeps them, they simply
// stop being matched by a filter that no longer covers them. It is deliberately a
// full replacement rather than a union — carrying the old subject forward is how the
// tenant-wide command subject would have survived the very change that removed it.
func applyStreamSubjects(cfg *nats.StreamConfig, subjects []string) bool {
	if slices.Equal(cfg.Subjects, subjects) {
		return false
	}
	cfg.Subjects = subjects
	return true
}

// applyStreamDuplicateWindow reconciles a stream's dedup window to what
// core/streams declares, reporting whether it changed.
//
// The zero check is the whole point, and it is not a micro-optimization. A suffix
// that declares NO window must leave the broker's setting alone rather than write
// 0 into it: those are different statements, and conflating them means every
// service that ensures the stream would fight over it — one build reconciling a
// window on, the next reconciling it back off, an UpdateStream per pod per
// restart forever. Reconciling only a DECLARED window makes the operation
// idempotent across pods, which is the property ensureStream depends on.
func applyStreamDuplicateWindow(cfg *nats.StreamConfig, window time.Duration) bool {
	if window == 0 || cfg.Duplicates == window {
		return false
	}
	cfg.Duplicates = window
	return true
}

// applyStreamDiscard reconciles an existing stream's discard policy to DiscardOld, the one
// every declared stream is created with, reporting whether it changed.
//
// 🔴 A DISCARD-NEW STREAM LOSES THE SAME MESSAGES WITH NOTHING TO SAY SO. The obvious
// "fail closed" edit to a full stream is to make it refuse rather than evict, and it is wrong
// for the streams here: on the device-events capture stream the broker's MQTT gateway
// PUBACKs the device whether or not this stream stores the message (see
// streams.DeviceEventsCapture), so a refusal reaches no one and the NEWEST message is dropped
// after its PUBACK, where DiscardOld drops the oldest unread one and the capture durable
// counts it (JetStreamDurableLostUnread). On the Limits streams a full stream is mostly a
// week of history its readers have already read, and refusing on that is an outage; the
// platform's own backpressure (backpressure.go) is what refuses there, and it assumes the
// broker discards old. So a stream someone edited out of band (`nats stream edit --discard
// new`, the follow-up a reader of the alert might reasonably try) is put back, the way an
// out-of-band ceiling is. JetStream allows the policy to change in place.
//
// The per-subject flag goes with it. `--discard-per-subject` is only valid on a discard-new
// stream (nats-server checkStreamCfg: "discard new per subject requires discard new policy to
// be set"), so restoring discard-old while leaving it set makes the UpdateStream invalid, and
// the reconcile would fail the service's start on every retry instead of putting it back.
func applyStreamDiscard(cfg *nats.StreamConfig) bool {
	if cfg.Discard == nats.DiscardOld && !cfg.DiscardNewPerSubject {
		return false
	}
	cfg.Discard = nats.DiscardOld
	cfg.DiscardNewPerSubject = false
	return true
}

// applyStreamAllowDirect turns direct gets on for a stream declared to answer them (the streams
// read by sequence), reporting whether it changed. It never turns them off: a stream that does not
// declare it is left as the broker has it.
func applyStreamAllowDirect(cfg *nats.StreamConfig, suffix string) bool {
	if !streams.AllowDirectFor(suffix) || cfg.AllowDirect {
		return false
	}
	cfg.AllowDirect = true
	return true
}

// applyStreamNoCrossing removes what makes a stream store under a subject it does not capture:
// sources, a subject transform and a republish. It reports whether it changed anything, and
// whether the stream is a mirror (which cannot be undone by an update).
func applyStreamNoCrossing(cfg *nats.StreamConfig) (changed, mirror bool) {
	if cfg.Mirror != nil {
		return false, true
	}
	if len(cfg.Sources) > 0 {
		cfg.Sources, changed = nil, true
	}
	if cfg.SubjectTransform != nil {
		cfg.SubjectTransform, changed = nil, true
	}
	if cfg.RePublish != nil {
		cfg.RePublish, changed = nil, true
	}
	return changed, false
}

// applyStreamReplicas reconciles a stream's replica factor UPWARD only, reporting
// whether it changed and whether a downward change was refused.
//
// Upward is the direction that fixes things and the only one a starting pod is
// entitled to take. Without it, replication is set at CREATE time and nowhere else,
// which produces the asymmetry this file has been bitten by twice already: a fresh
// install comes up correctly replicated while every existing cluster silently keeps
// the single-replica streams it was born with, looking healthy and reporting
// nothing. An HA migration that only works on clusters that did not need it is not
// an HA migration.
//
// Downward is refused, and that refusal is doing real work rather than being
// conservative for its own sake. nats-server executes a scale-down with no safety
// check at all: it drops RAFT peers and remaps every durable consumer's group. The
// actor requesting it here would be a pod that just started, acting on config it
// happens to have been handed — and the ordinary mechanism that hands a pod older
// config is `helm rollback`, which an operator reaches for to make things SAFER.
// Rolling back an unrelated bad release must not quietly de-replicate the platform
// as a side effect. Scale-down stays a deliberate operator action (`nats stream
// update`), not something inferred from a deployment artifact.
//
// A 0 in an existing config means "unspecified", which JetStream treats as 1; it is
// normalized so an old stream created before the field was set is seen as the single
// replica it actually is, rather than as an incomparable zero.
func applyStreamReplicas(cfg *nats.StreamConfig, desired int) (changed, refusedDownward bool) {
	current := cfg.Replicas
	if current < 1 {
		current = 1
	}
	if desired == current {
		return false, false
	}
	if desired < current {
		return false, true
	}
	cfg.Replicas = desired
	return true, false
}

// setRunContext makes a context derived from ctx the one provisioning runs under,
// cancelling any it replaces.
func (nmgr *NatsManager) setRunContext(ctx context.Context) {
	runCtx, runEnd := context.WithCancel(ctx)
	nmgr.runMu.Lock()
	defer nmgr.runMu.Unlock()
	if nmgr.runEnd != nil {
		nmgr.runEnd()
	}
	nmgr.runCtx, nmgr.runEnd = runCtx, runEnd
}

// endRunContext cancels the context provisioning runs under. It stays set, cancelled,
// so a constructor called after the stop fails with the cancellation (see opContext).
func (nmgr *NatsManager) endRunContext() {
	nmgr.runMu.Lock()
	defer nmgr.runMu.Unlock()
	if nmgr.runEnd != nil {
		nmgr.runEnd()
	}
}

// opContext is the context broker provisioning runs under: the one ExecuteStart was
// handed (or, before Start, the one ExecuteInitialize was), cancelled by ExecuteStop and
// ExecuteTerminate too. oncreate takes only the manager, so this is how
// the caller's context reaches stream provisioning (ensureStream, behind NewWriter,
// NewReader, NewOrderedWriter, NewAsyncWriter and the recorder) and consumer
// provisioning (a reader's bind, including its self-heal re-bind) without a signature
// change at every service. It covers constructors called AFTER start as well, such as
// event-sources building the MQTT store forwarders from its watch: they provision under
// the live context, and once ExecuteStop has cancelled it they fail with that
// cancellation instead of provisioning for a manager that is going away.
//
// Provisioning BEFORE Start is a production path, not only a test one: lwm2m-ingest and
// sparkplug-ingest build their writers in their initialize callback, after the dial,
// because oncreate does not run until Start. ExecuteInitialize therefore sets the
// context too, so a shutdown during that initialize also abandons the retry.
//
// A manager that was never initialized has no such context and gets
// context.Background(). That is not a stub standing in for a missing answer: in
// production a manager cannot provision anything before Initialize has dialled, so the
// only callers here are tests that build the manager as a struct literal and drive a
// constructor directly, with no caller context to honour. Each call is still bounded by
// the client's request wait and ensureStream's retry budget.
func (nmgr *NatsManager) opContext() context.Context {
	nmgr.runMu.Lock()
	defer nmgr.runMu.Unlock()
	if nmgr.runCtx != nil {
		return nmgr.runCtx
	}
	return context.Background()
}

// ensureStream creates the per-suffix stream if it does not already exist, and
// reconciles its size ceilings and subjects if it does. The stream captures every
// tenant's subjects for the suffix, so a single stream backs both the scoped
// producers and the shared wildcard consumer.
func (nmgr *NatsManager) ensureStream(suffix string) (string, error) {
	nmgr.freezeStreamRouting()
	name, err := nmgr.ensureSingleStream(suffix)
	if err != nil {
		return "", err
	}
	sharding := nmgr.streamSharding()
	if sharding.selects(suffix) {
		for g := 1; g < sharding.cfg.Count; g++ {
			if _, err := nmgr.ensureSingleStream(GroupSuffix(suffix, g)); err != nil {
				return "", err
			}
		}
	}
	return name, nil
}

func (nmgr *NatsManager) ensureSingleStream(suffix string) (string, error) {
	base := nmgr.declaredSuffix(suffix)
	// Refuse a suffix core/streams does not declare. This is the guard that makes
	// the disk budget trustworthy: JetStream reserves each stream's MaxBytes UP
	// FRONT, so a stream nobody declared reserves real disk that the budget never
	// counted — and the budget is what keeps the broker from crashlooping with
	// "insufficient storage resources available" on a fresh bring-up.
	//
	// Failing here is deliberately loud and early. The alternative is what used to
	// happen: the stream is created, works fine in a dev cluster, and the shortfall
	// only appears as a crashloop on an install whose PV was sized from the budget.
	if !streams.IsDeclared(base) {
		return "", fmt.Errorf("stream suffix %q is not declared in core/streams: "+
			"add it to streams.All (with its disk tier) so the reservation budget accounts for it", suffix)
	}
	if err := nmgr.requireAdmin(base); err != nil {
		return "", err
	}
	if !nmgr.mayReconcile() {
		return nmgr.verifyStream(suffix)
	}
	name := StreamName(nmgr.Microservice.InstanceId, suffix)
	bounds := nmgr.streamBounds(base)
	subjects := nmgr.streamSubjects(suffix)
	retention := retentionPolicy(streams.RetentionFor(base))
	dupWindow := time.Duration(streams.DuplicateWindowSecondsFor(base)) * time.Second
	// Retry on connection/server errors so a few seconds of NATS lag on a cluster
	// restart degrades into a retry rather than a crash-loop (A6). A stream that
	// does not yet exist (ErrStreamNotFound) is the normal first-run case and is
	// handled by creating it, not retried.
	//
	// The retry runs under opContext, so cancelling the context ExecuteStart was handed
	// (shutdown, or a start the caller gave up on) ends it at once rather than after the
	// full retry budget, and the JetStream calls inside carry the same context so one
	// stalled in flight is abandoned too.
	ctx := nmgr.opContext()
	var refused error
	err := core.RetryInfraConnect(ctx, "nats jetstream", func(ctx context.Context) error {
		info, err := nmgr.js.StreamInfo(name, nats.Context(ctx))
		if err == nil {
			// The stream exists — an older build (or an earlier ceiling) may have left
			// it unbounded, so reconcile in place. UpdateStream touches the byte/msg
			// ceilings, the captured subjects, the dedup window, the discard policy
			// (applyStreamDiscard) and the replica factor on the existing config,
			// leaving storage and retention untouched. Config
			// is the source of truth: an out-of-band tune (e.g. a raised MaxBytes set
			// via the nats CLI) is intentionally reverted to the config value on the
			// next restart — and shrinking a ceiling below current usage makes
			// DiscardOld immediately evict the overflow. Change the bound via config,
			// not out-of-band, to avoid that.
			//
			// On concurrency: the bounds, subject and window reconciles are idempotent
			// by construction — every pod computes the same desired value from the same
			// shared config, so concurrent updates converge and no advisory lock is
			// needed. The replica reconcile is NOT obviously in that class, because a
			// replica change is a RAFT peer-set reconfiguration rather than a config
			// write, and up to four services ensure some of these streams. It is left
			// unlocked deliberately and provisionally: the only lock available here is
			// the KV-backed DistributedLock, and taking it from inside the reconcile
			// path is not possible — NewDistributedLock calls KeyValueStore, which
			// calls reconcileKvBucket, which is this same path. Whether concurrent
			// upward updates need coordination at all is unmeasured; it is what A0's
			// Check C exists to settle, by rolling every service simultaneously during
			// the lift. If that shows contention, the coordination has to come from
			// somewhere outside this call path.
			// Retention is the one property a reconcile will not move. JetStream refuses to
			// change it on an existing stream, and it decides what an ack MEANS — under a
			// work queue it deletes the message — so a stream carrying the wrong one is
			// refused loudly here rather than run on with semantics nobody declared. Pre-GA
			// the remedy is a recreate.
			if info.Config.Retention != retention && streams.RecreatesOnRetentionChange(base) &&
				info.Config.Retention == nats.LimitsPolicy && retention == nats.WorkQueuePolicy {
				// The ONE declared migration (core/streams RecreateOnRetentionChange): the stream
				// keeps running as it is, so its reader can drain it, and MigratePendingRetention
				// then recreates it. Nothing else reaches here: any other stream, and any other
				// pair of retentions, is refused below.
				nmgr.notePendingRetention(suffix, name)
				log.Warn().Str("stream", name).Str("have", info.Config.Retention.String()).
					Str("want", retention.String()).
					Msg("Stream holds an older retention than declared; it will be drained and recreated once its backlog is empty")
			} else if info.Config.Retention != retention {
				// Not returned as the op's error: no retry can fix it, so it ends the retry
				// loop at once and is returned after it.
				refused = fmt.Errorf("stream %s exists with retention %s, but core/streams "+
					"declares %s; JetStream cannot change a stream's retention in place, so it has to be "+
					"deleted and recreated", name, info.Config.Retention, retention)
				return nil
			}
			cfg := info.Config
			if msg := shrinkRefusal(base, name, info.Config, bounds, info.State); msg != "" && !nmgr.allowCeilingShrink {
				refused = errors.New(msg)
				return nil
			}
			placementChanged := applyGroupPlacement(&cfg, nmgr.groupPlacement(suffix))
			boundsChanged := applyStreamBounds(&cfg, bounds)
			subjectsChanged := applyStreamSubjects(&cfg, subjects)
			dupChanged := applyStreamDuplicateWindow(&cfg, dupWindow)
			had := cfg.Discard
			discardChanged := applyStreamDiscard(&cfg)
			// A stream that stores under a subject it does not capture is how a message is forged
			// into another stream's namespace; none of ours has sources, a transform or a
			// republish, so any found is put back, and a mirror (which JetStream cannot undo in
			// place) is refused.
			directChanged := applyStreamAllowDirect(&cfg, base)
			crossChanged, isMirror := applyStreamNoCrossing(&cfg)
			if isMirror {
				refused = fmt.Errorf("stream %s is a mirror, which no declared stream is and JetStream cannot "+
					"change in place; delete it so it is created as declared", name)
				return nil
			}
			if discardChanged {
				log.Warn().Str("stream", name).Str("have", had.String()).Str("want", cfg.Discard.String()).
					Msg("Stream was set to discard new messages when full; restoring discard-old. A refused " +
						"store on the device-events capture stream reaches no device, so discard-new loses the " +
						"newest events with nothing counting them")
			}
			if placementChanged || boundsChanged || subjectsChanged || dupChanged || discardChanged || crossChanged || directChanged {
				if _, err := nmgr.js.UpdateStream(&cfg, nats.Context(ctx)); err != nil {
					return err
				}
				nmgr.noteReconciled("stream", name, "updated")
				log.Info().Str("stream", name).Int64("maxBytes", bounds.maxBytes).
					Int64("maxMsgs", bounds.maxMsgs).Int32("maxMsgSize", bounds.maxMsgSize).
					Strs("subjects", cfg.Subjects).Bool("subjectsChanged", subjectsChanged).
					Dur("duplicateWindow", cfg.Duplicates).Bool("duplicateWindowChanged", dupChanged).
					Msg("Reconciled JetStream stream configuration")
			}
			// The replica factor is reconciled as its OWN update, and a failure here is
			// warned rather than returned. Two reasons, and both are about not letting
			// an availability improvement cause an availability regression.
			//
			// First, this is the one field whose update can fail for a reason that is
			// transient and expected during exactly the operation A0 enables: scaling
			// the NATS cluster and raising streamReplicas are two separate acts, so
			// mid-scale the broker reports a cluster name (so the clamp passes) while
			// having too few peers to place the new replicas, and rejects with
			// JSClusterNoPeersError. Returning that error would burn RetryInfraConnect
			// and then crashloop every stream-ensuring service until the cluster is
			// whole — turning a partially-completed HA rollout into an outage, which is
			// the opposite of the point. The KV path already treats the identical
			// failure as warn-and-continue.
			//
			// Second, fusing it into the update above would let a failed replica lift
			// block a subject or ceiling reconcile that would have succeeded on its own.
			// Those reconciles fix data-path correctness (a stream that captures the
			// wrong subjects drops messages); replication is a durability improvement
			// that can wait for the next restart. The lower-stakes change must not be
			// able to veto the higher-stakes one.
			//
			// 🔴 PASS cfg, NOT info.Config. cfg is the POST-update configuration;
			// info.Config is the snapshot taken before the update above. Because the
			// replica reconcile issues its own UpdateStream from whatever config it is
			// handed, passing the stale one writes the OLD ceilings and subjects back
			// over the reconcile that just succeeded — silently, and after its success
			// has already been logged. That is worse than the veto this split exists to
			// prevent: a veto at least leaves the stream alone. The KV path avoids the
			// same hazard by re-reading StreamInfo (kv.go); here the fresh config is
			// already in hand.
			nmgr.reconcileStreamReplicas(name, cfg)
			if !(placementChanged || boundsChanged || subjectsChanged || dupChanged || discardChanged || crossChanged || directChanged) {
				nmgr.noteReconciled("stream", name, "unchanged")
			}
			return nil
		} else if !errors.Is(err, nats.ErrStreamNotFound) {
			return err
		}
		cfg := nmgr.newStreamConfig(suffix)
		if streams.RecreatesOnRetentionChange(base) {
			// A stream that may have had a predecessor (see retention_migration.go) never
			// starts at 1: its sequence is the basis of a dedup id.
			cfg.FirstSeq = captureFirstSeq()
		}
		if _, err := nmgr.js.AddStream(cfg, nats.Context(ctx)); err != nil {
			return err
		}
		nmgr.noteReconciled("stream", name, "created")
		log.Info().Str("stream", name).Int64("maxBytes", bounds.maxBytes).
			Int64("maxMsgs", bounds.maxMsgs).Int32("maxMsgSize", bounds.maxMsgSize).
			Str("retention", retention.String()).Msg("Created JetStream stream")
		return nil
	})
	if err == nil {
		err = refused
	}
	if err != nil {
		return "", err
	}
	nmgr.trackStream(name, base)
	return name, nil
}

// retentionPolicy is the JetStream retention a declared Retention creates. A value this
// does not know panics: a retention nobody mapped must not quietly become Limits, which is
// the policy under which an ack deletes nothing.
func retentionPolicy(r streams.Retention) nats.RetentionPolicy {
	switch r {
	case streams.RetentionLimits:
		return nats.LimitsPolicy
	case streams.RetentionWorkQueue:
		return nats.WorkQueuePolicy
	}
	panic(fmt.Sprintf("messaging: no JetStream retention for streams.Retention %d", r))
}

// reconcileStreamReplicas applies the replica factor to an existing stream as an
// isolated, best-effort update. Shared by ensureStream and reconcileKvBucket so a
// bucket and a message stream cannot drift apart in how they handle the same
// operation — they are the same object to JetStream, and the KV path had the
// lenient posture first.
func (nmgr *NatsManager) reconcileStreamReplicas(name string, current nats.StreamConfig) {
	nmgr.reconcileStreamReplicasOn(nmgr.js, name, current)
}

// reconcileStreamReplicasOn is reconcileStreamReplicas against the JetStream context of the
// account the stream lives in.
func (nmgr *NatsManager) reconcileStreamReplicasOn(js nats.JetStreamContext, name string, current nats.StreamConfig) {
	desired := nmgr.desiredStreamReplicas()
	effective := nmgr.effectiveStreamReplicas()
	cfg := current
	changed, refusedDownward := applyStreamReplicas(&cfg, effective)
	if refusedDownward {
		// Log BOTH numbers. Logging only the clamped one under the name "configured"
		// is actively harmful here: when the clamp is engaged, an existing correctly
		// replicated stream reports "you configured 1" — which is false — attached to
		// advice to scale it down, which would de-replicate a healthy cluster.
		log.Warn().Str("stream", name).Int("current", current.Replicas).
			Int("configured", desired).Int("effective", effective).
			Msg("Stream or bucket has MORE replicas than this instance is configured for; leaving it " +
				"alone. A starting pod does not de-replicate — that drops RAFT peers and remaps every " +
				"durable consumer, and the usual way a pod is handed older config is a rollback of some " +
				"unrelated release. If `effective` is below `configured` the broker simply is not " +
				"clustered right now and nothing should be scaled down. Otherwise scale down " +
				"deliberately with `nats stream update`")
		return
	}
	if !changed {
		return
	}
	if _, err := js.UpdateStream(&cfg); err != nil {
		log.Warn().Err(err).Str("stream", name).Int("from", current.Replicas).Int("to", effective).
			Msg("Could not raise the replica factor; it stays as-is until the next startup. This is " +
				"expected while the NATS cluster is still scaling — the broker reports a cluster but " +
				"cannot yet place the new replicas. The jetstream_replicas_desired/actual gauges will " +
				"disagree until it succeeds")
		return
	}
	log.Info().Str("stream", name).Int("from", current.Replicas).Int("to", effective).
		Msg("Raised the replica factor on an existing stream or bucket")
}

// trackStream records a stream this service has ensured, so the metrics sampler
// polls it, and whether it is declared a sink. Deduped and mutex-guarded because
// SubscribeLive can ensure a stream at runtime concurrently with the sampler reading
// the set.
func (nmgr *NatsManager) trackStream(name, suffix string) {
	nmgr.streamMu.Lock()
	defer nmgr.streamMu.Unlock()
	if isSinkStream(suffix) {
		if nmgr.sinkStreams == nil {
			nmgr.sinkStreams = map[string]bool{}
		}
		nmgr.sinkStreams[name] = true
	}
	for _, n := range nmgr.streamNames {
		if n == name {
			return
		}
	}
	nmgr.streamNames = append(nmgr.streamNames, name)
}

// trackedStreams returns a snapshot of the ensured stream names for the sampler.
func (nmgr *NatsManager) trackedStreams() []string {
	nmgr.streamMu.Lock()
	defer nmgr.streamMu.Unlock()
	return append([]string(nil), nmgr.streamNames...)
}

// trackedSinks returns a snapshot of the ensured streams declared as sinks.
func (nmgr *NatsManager) trackedSinks() map[string]bool {
	nmgr.streamMu.Lock()
	defer nmgr.streamMu.Unlock()
	return maps.Clone(nmgr.sinkStreams)
}

// trackedDurables returns a snapshot of the durables this service's readers consume,
// for the sampler's per-durable unread-loss and backlog series, each marked with whether
// it gates its stream (see consumerUnreadRatio). Read under streamMu because it is
// written under it (NewReader) while the sampler runs on its own goroutine. Deduped:
// two readers on one suffix share one durable, and it is one cursor to sample.
func (nmgr *NatsManager) trackedDurables() []durableRef {
	nmgr.streamMu.Lock()
	defer nmgr.streamMu.Unlock()
	out := make([]durableRef, 0, len(nmgr.readers))
	seen := make(map[durableRef]bool, len(nmgr.readers))
	for _, r := range nmgr.readers {
		d := durableRef{stream: r.stream, durable: r.durable,
			gates: gatesItsStream(r.suffix, nmgr.Microservice.FunctionalArea)}
		if !seen[d] {
			seen[d] = true
			out = append(out, d)
		}
	}
	return out
}

// readersSnapshot returns a copy of the readers this service created, read under
// streamMu for the same reason as trackedDurables.
func (nmgr *NatsManager) readersSnapshot() []*natsReader {
	nmgr.streamMu.Lock()
	defer nmgr.streamMu.Unlock()
	return append([]*natsReader(nil), nmgr.readers...)
}

// trackKvBucket records a KV bucket this service has opened, by the name of the
// stream backing it, so the sampler can report its replication.
//
// Buckets are tracked separately from streams rather than added to streamNames
// because the two get different metrics — see streamMetrics.sample for why folding
// them together would turn a correctly-working bounded cache into a firing alert.
func (nmgr *NatsManager) trackKvBucket(bucket string) {
	name := kvStreamPrefix + bucket
	nmgr.streamMu.Lock()
	defer nmgr.streamMu.Unlock()
	for _, n := range nmgr.bucketNames {
		if n == name {
			return
		}
	}
	nmgr.bucketNames = append(nmgr.bucketNames, name)
}

// trackedBuckets returns a snapshot of the opened KV bucket stream names.
func (nmgr *NatsManager) trackedBuckets() []string {
	nmgr.streamMu.Lock()
	defer nmgr.streamMu.Unlock()
	return append([]string(nil), nmgr.bucketNames...)
}

// runStreamMetrics samples every ensured stream's fill, every stream's and bucket's
// replication, and every reader durable's unread loss, on a fixed cadence until
// stopped — so the ceilings' DiscardOld eviction (ADR-023), the messages it removed
// before a reader got to them, and a stream that is not actually replicated (ADR-020
// A0) are observable rather than silent. It re-snapshots the tracked sets each tick to
// pick up anything a runtime SubscribeLive ensured after startup.
//
// ctx ends the sampler, and it ends it in two places rather than one: the select
// below, which is the loop's turn, and inside sample, which is where an unreachable
// broker actually parks. Only the second one bounds a stop issued while a sample is
// in flight.
func (nmgr *NatsManager) runStreamMetrics(ctx context.Context) {
	defer nmgr.samplerWg.Done()
	ticker := time.NewTicker(streamMetricsSampleInterval)
	defer ticker.Stop()
	// Seed promptly, don't wait a full interval.
	nmgr.sampleNow(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			nmgr.sampleNow(ctx)
		}
	}
}

// sampleNow is one pass of the sampler: the replica-clamp report, then every tracked
// stream, bucket and reader durable. It is the loop body above, named once so the seed and the tick
// cannot drift apart, and so a test can drive exactly the pass production runs.
//
// The pass ends with leader affinity (affinity.go), which reads what the pass just fetched
// rather than asking the broker again.
func (nmgr *NatsManager) sampleNow(ctx context.Context) {
	nmgr.reportReplicaClamp()
	seen := newSampleSeen()
	nmgr.metrics.sample(ctx, nmgr.js, nmgr.trackedStreams(), nmgr.trackedSinks(), nmgr.trackedBuckets(),
		nmgr.trackedDurables(), nmgr.desiredStreamReplicas(), nmgr.brokerIsClustered(), seen)
	nmgr.sampleIdentity(ctx, seen)
	nmgr.aff().afterSample(ctx, seen)
}

// ----------------
// Writer (producer)
// ----------------

// natsWriter publishes to a per-suffix subject, deriving the tenant-scoped
// subject from context at write time (fail-closed when no tenant is present).
type natsWriter struct {
	// Capture the link so the SHADOW barrier and both send paths agree.
	device *deviceLink
	nmgr   *NatsManager
	suffix string
	// gate is the stream's backpressure gate, nil for a stream that applies none. The writer
	// counts what it publishes against it, so the gate is measured on volume as well as on
	// its timer (gateState.notePublished).
	gate *gateState
}

// NewWriter creates a producer for the given subject suffix. The stream backing
// the suffix is created if needed. The returned writer builds the fully-scoped
// subject ("{instance}.{tenant}.{suffix}") per message from the tenant in
// context.
func (nmgr *NatsManager) NewWriter(suffix string) (MessageWriter, error) {
	nmgr.freezeStreamRouting()
	if err := nmgr.refuseUnroutedWrite(suffix); err != nil {
		return nil, err
	}
	if err := nmgr.requireWriter(suffix); err != nil {
		return nil, err
	}
	if _, err := nmgr.ensureStream(suffix); err != nil {
		return nil, err
	}
	w := &natsWriter{nmgr: nmgr, suffix: suffix}
	if streams.DeviceReconnectFor(suffix) == streams.RefuseOnReconnect {
		link, err := nmgr.devicePublisher()
		if err != nil {
			return nil, err
		}
		w.device = link
	}
	nmgr.initRoutedPublish(suffix, publishModeSync)
	// A writer to a stream that applies backpressure is refused while a gating reader is far
	// behind (backpressure.go); registering measures the stream once now, so the writer is
	// not born refusing. Its refused counter exists at 0 from here, for the reason
	// initDurable gives.
	if streams.AppliesBackpressure(suffix) {
		w.gate = nmgr.registerWriterBackpressure(suffix)
		nmgr.metrics.initRefused(StreamName(nmgr.Microservice.InstanceId, suffix))
	}
	log.Info().Str("suffix", suffix).Msg("Added new NATS writer")
	return w, nil
}

// WriteMessages publishes each message to the writer's tenant-scoped subject.
// The tenant is taken from context and is the single source of the subject
// (fail-closed): a write with no tenant in context is rejected rather than
// published unscoped. All messages in one call share the caller's tenant, so
// the subject is derived once.
//
// The tenant is validated against the global token grammar (ADR-042) before it is
// spliced into the subject — the universal belt-and-suspenders behind ADR-025's
// broker grant. Every producer's tenant flows through here, and some of it
// originates from device-controlled addressing (an event-source derives it from an
// MQTT topic / HTTP path). A tenant carrying "." / "*" / ">" would shift subject
// segments or inject a cross-tenant wildcard, so a malformed tenant is rejected
// here rather than published to a corrupted subject. Legitimate tenants always
// pass: the same grammar is enforced when a tenant is created.
//
// Each publish waits at most until the earlier of ctx's deadline and publishWait;
// cancelling ctx without a deadline does not cut it short (see publishContext).
func (w *natsWriter) WriteMessages(ctx context.Context, msgs ...Message) error {
	if err := refuseTenantWide(w.suffix); err != nil {
		return err
	}
	return w.publish(ctx, "", nil, msgs...)
}

// refuseTenantWide reports why suffix cannot be published to on its tenant-wide subject, or
// nil when it can. Both writers ask it — WriteMessages per call, NewOrderedWriter once at
// construction — so the two cannot disagree about which streams have a publish path.
func refuseTenantWide(suffix string) error {
	// A per-device suffix has no meaningful tenant-wide subject: publishing there
	// would land outside the stream (which captures one more level) and, if it
	// somehow matched, would broadcast one device's message to every device. Refuse
	// rather than let the addressing be decided by which method a caller happened to
	// reach for.
	if streams.ShapeOf(suffix) == streams.ShapeGatewayDesired {
		return fmt.Errorf("messaging: %q requires a gateway and child", suffix)
	}
	if IsPerDeviceSuffix(suffix) {
		return fmt.Errorf("messaging: %q is a per-device subject; use WriteToDevice", suffix)
	}
	// A capture stream's producer is the DEVICE, via the broker's MQTT gateway
	// (ADR-030 amendment). Its suffix appears in no subject, so publishing here
	// would address "{instance}.{tenant}.{suffix}" — a subject that matches no
	// stream, which JetStream reports as a publish error only because the stream
	// lookup fails, and which a caller ignoring the error would lose silently.
	// Refuse it outright: there is no correct way to write to this stream.
	if streams.ShapeOf(suffix) == streams.ShapeDeviceEvents {
		return fmt.Errorf("messaging: %q is a device-events capture stream written by the broker's "+
			"MQTT gateway, not by the platform; it has no publish path", suffix)
	}
	// The same for the advisory capture: its producer is nats-server itself, and its
	// subjects are the broker's, not a tenant's.
	if streams.ShapeOf(suffix) == streams.ShapeAdvisory {
		return fmt.Errorf("messaging: %q captures the broker's own advisories; it has no publish path", suffix)
	}
	return nil
}

// WriteToDevice publishes to the per-device subject for deviceToken, under the same
// deadline rule as WriteMessages. A desired push waits up to five seconds
// for its device turn unless the caller cancels the wait.
func (w *natsWriter) WriteToDevice(ctx context.Context, deviceToken string, msgs ...Message) error {
	return w.writeToDevice(ctx, deviceToken, nil, msgs...)
}

func (w *natsWriter) writeToDevice(ctx context.Context, deviceToken string, barrier *PublishBarrier, msgs ...Message) error {
	if !IsPerDeviceSuffix(w.suffix) {
		return fmt.Errorf("messaging: %q has no per-device publisher", w.suffix)
	}
	if deviceToken == "" {
		return fmt.Errorf("messaging: refusing to publish a device-scoped message with no device token")
	}
	// The device token is spliced into the subject, so it gets the same grammar
	// check the tenant does: a token carrying "." / "*" / ">" would shift subject
	// levels and could address messages outside its own device (ADR-042 / ADR-025).
	token := deviceToken
	if w.suffix == SubjectDeviceReports {
		// The forwarders copy a report onto the subject it came in on, which after a hardware
		// replacement may name the unit as well (DeviceReportSegment).
		if device, _, ok := ParseDeviceReportSegment(deviceToken); ok {
			token = device
		}
	}
	if err := core.ValidateToken(token); err != nil {
		return fmt.Errorf("messaging: refusing to publish to a subject for an invalid device token: %w", err)
	}
	return w.publish(ctx, deviceToken, barrier, msgs...)
}

// tenantSubject is the subject a publish from ctx addresses: the tenant's subject for
// suffix, or deviceToken's under it when one is given. It fails closed on a missing or
// malformed tenant. Both writers build their subjects here.
func (nmgr *NatsManager) tenantSubject(ctx context.Context, suffix string, deviceToken string) (string, error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return "", core.ErrNoTenant
	}
	if err := core.ValidateToken(tenant); err != nil {
		return "", fmt.Errorf("messaging: refusing to publish to a subject for an invalid tenant: %w", err)
	}
	var err error
	suffix, err = nmgr.tenantSuffix(tenant, suffix)
	if err != nil {
		return "", err
	}
	if deviceToken != "" {
		return DeviceScopedSubject(nmgr.Microservice.InstanceId, tenant, suffix, deviceToken), nil
	}
	return ScopedSubject(nmgr.Microservice.InstanceId, tenant, suffix), nil
}

// natsMsg builds the wire message for m on subject: its value plus headers — the
// correlation id (generated when the producer did not propagate one), the dedup id, and the
// caller's own headers. Key is not transmitted (see Message). Both writers build their
// messages here, so a header rule cannot hold for one and not the other.
func natsMsg(subject string, m Message) *nats.Msg {
	nm := &nats.Msg{Subject: subject, Data: m.Value, Header: nats.Header{}}
	// Carry the correlation id, generating one when the producer did not
	// propagate it, so any message can be followed across the pipeline (E15).
	// A nuid (22 characters: a random per-process prefix plus a sequence, so unique across
	// processes) rather than a uuid (36, plus a crypto/rand read per publish): the header is
	// stored at the stream replication factor and delivered to every consumer. Every consumer
	// treats the id as an opaque string; nothing parses it.
	cid := m.CorrelationID()
	if cid == "" {
		cid = nuid.Next()
	}
	nm.Header.Set(HeaderCorrelationID, cid)
	// The dedup id goes on before the caller's own headers are copied, and the
	// copy skips it, so a producer cannot set Nats-Msg-Id by hand through the
	// Headers map and bypass the reasoning on Message.DedupID.
	if m.DedupID != "" {
		nm.Header.Set(nats.MsgIdHdr, m.DedupID)
	}
	for k, v := range m.Headers {
		if k != HeaderCorrelationID && k != nats.MsgIdHdr {
			nm.Header.Set(k, v)
		}
	}
	return nm
}

// publish resolves the subject and writes. An empty deviceToken means the
// tenant-scoped subject.
func (w *natsWriter) publish(ctx context.Context, deviceToken string, barrier *PublishBarrier, msgs ...Message) error {
	subject, err := w.nmgr.tenantSubject(ctx, w.suffix, deviceToken)
	if err != nil {
		return err
	}
	return w.publishSubject(ctx, subject, barrier, msgs...)
}

func (w *natsWriter) publishSubject(ctx context.Context, subject string, barrier *PublishBarrier, msgs ...Message) error {
	// After the tenant check, so a publish with no tenant still fails as the tenant error it
	// is, not as a retryable refusal. The whole call is refused or none of it is: a batch the
	// gate cut in half would leave the caller unable to say which part landed.
	if err := w.nmgr.publishBackpressure(ctx, w.suffix); err != nil && !bypassesBackpressure(msgs) {
		w.nmgr.countRoutedRefused(ctx, w.suffix, len(msgs))
		return err
	}
	for i := range msgs {
		// Start a fresh send budget after the bounded wait, even if we
		// bypass the turn. Both paths capture the barrier at the request.
		var release func()
		if w.device != nil && (w.suffix == streams.DeviceDesired || w.suffix == streams.GatewayDesired) {
			// Sync and enable can offer the same immutable OTA assignment
			// concurrently. Keep other desired writers strictly serialized.
			var offer string
			if w.nmgr.area() == "update-management" {
				offer = string(msgs[i].Value)
			}
			var err error
			release, err = w.device.takeDesiredTurn(ctx, subject, offer)
			if err != nil {
				return err
			}
		}
		nm, spans := startPublishMessage(ctx, subject, w.suffix, msgs[i])
		// A fresh ceiling for each message: a batch is not one publish, and the
		// ceiling bounds how long ONE unanswered request is waited on.
		pctx, callerBound, cancel := publishContext(ctx)
		// Belt-and-braces: nats.go's request path also checks ctx.Err() before it
		// sends, so this is not the only guard that an already-expired caller
		// deadline publishes nothing; it states the rule here instead of relying
		// on the client's internals alone.
		err := pctx.Err()
		if err == nil {
			err = msgs[i].checkSend()
		}
		if err == nil {
			// Timed around the request alone (and its in-process re-sends), success or
			// failure: a publish the expired-deadline guard above never sent is not a
			// publish, and counting it would put a zero-latency sample into the fastest
			// bucket.
			start := time.Now()
			err = w.publishOne(pctx, nm, barrier)
			w.nmgr.metrics.observePublish(w.nmgr.publishMetricSuffix(subject, w.suffix), publishModeSync, time.Since(start))
			if err == nil {
				// Subject, headers and data, as sent (wireSize: nats.Msg.Size, counted
				// rather than encoded): the headers natsMsg always sets can be most of a
				// small event's record, and counting the data alone would measure a
				// byte-bound stream of small events far less often than
				// backpressureKickShare says.
				w.nmgr.noteRoutedPublish(ctx, w.suffix, wireSize(nm))
			}
		}
		cancel()
		if release != nil {
			release()
		}
		finishPublish(spans, err)
		if err != nil && !callerBound && errors.Is(err, context.DeadlineExceeded) {
			if errors.Is(err, ErrDevicePublishUnavailable) || errors.Is(err, nats.ErrDisconnected) {
				return errors.Join(nats.ErrTimeout, err)
			}
			// Our ceiling fired, not the caller's deadline, which has not passed:
			// report it as the broker timeout it has always been.
			err = nats.ErrTimeout
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// publishOne sends nm and waits for its PubAck under pctx, re-sending it while the broker
// answers that its id is still in process (duplicateInProcess). The re-sends are of the same
// message and go before the next message of the call, so a call's order is kept.
func (w *natsWriter) publishOne(pctx context.Context, nm *nats.Msg, barrier *PublishBarrier) error {
	js := w.nmgr.js
	if link := w.device; link != nil {
		if !link.connectedOnce() {
			// Don't make a whole sweep wait a dial timeout per device.
			if w.suffix == streams.DeviceCommands && link.dialFailed.Load() {
				return ErrDevicePublishUnavailable
			}
			select {
			case <-link.ready:
			case <-link.stop:
				return nats.ErrConnectionClosed
			case <-pctx.Done():
				return errors.Join(ErrDevicePublishUnavailable, pctx.Err())
			}
		}
		js = link.js
	}
	deadline, _ := pctx.Deadline() // publishContext always sets one
	var delay time.Duration
	for {
		if link := w.device; link != nil {
			// Avoid creating pending requests during a known outage. The
			// buffer limit covers disconnects after this observation.
			if !link.nc.IsConnected() {
				if w.suffix == streams.DeviceCommands {
					if delay != 0 {
						return nats.ErrDisconnected // an earlier attempt reached the broker
					}
					return ErrDevicePublishUnavailable
				}
				if err := waitForConnected(pctx, link.nc, publishWait); err != nil {
					return errors.Join(ErrDevicePublishUnavailable, err)
				}
			}
			if err := pctx.Err(); err != nil {
				return err
			}
			// Capture after the turn and dial, immediately before the request.
			// A socket change during PublishMsg makes this proof permanently
			// unprovable. Never replace it after a possibly transmitted attempt.
			if barrier != nil && delay == 0 {
				*barrier = PublishBarrier{conn: link.nc, reconnects: link.nc.Stats().Reconnects}
			}
		}
		_, err := js.PublishMsg(nm, nats.Context(pctx))
		if w.device != nil && delay == 0 {
			// These refusals happen under the client lock before enqueue.
			if barrier != nil && (errors.Is(err, nats.ErrReconnectBufExceeded) ||
				errors.Is(err, nats.ErrMaxPayload) || errors.Is(err, nats.ErrConnectionDraining) ||
				errors.Is(err, nats.ErrHeadersNotSupported) || errors.Is(err, nats.ErrBadSubject)) {
				*barrier = PublishBarrier{}
			}
			if errors.Is(err, nats.ErrReconnectBufExceeded) {
				if w.suffix == streams.DeviceCommands {
					return ErrDevicePublishUnavailable
				}
				continue
			}
		}
		if !duplicateInProcess(err) {
			return err
		}
		var again bool
		if delay, again = waitToResendInProcess(delay, deadline); !again {
			return err
		}
	}
}

// publishWait is the per-publish ceiling. Every publish waited exactly this long
// when the JetStream context was built with no options (nats.go's defaultRequestWait);
// it is named because it is now applied here, not inherited.
const publishWait = 5 * time.Second

// publishContext bounds ONE publish by the earlier of the caller's deadline and
// publishWait, carrying ctx's values but NOT its cancellation. callerBound reports
// whether the caller's deadline is the one in force.
//
// The deadline is the only thing a publish reads from its caller's context. A
// cancellation without a deadline is ignored on purpose: the drain stage of a
// shutdown and the post-commit publishers run on a root or request context that is
// already cancelled by the time they publish, and honouring that would drop — on
// every rolling restart — messages whose source was already acked. One rule here,
// rather than an audit of every caller's context.
func publishContext(ctx context.Context) (pctx context.Context, callerBound bool, cancel context.CancelFunc) {
	ceiling := time.Now().Add(publishWait)
	if d, ok := ctx.Deadline(); ok && d.Before(ceiling) {
		ceiling, callerBound = d, true
	}
	pctx, cancel = context.WithDeadline(context.WithoutCancel(ctx), ceiling)
	return pctx, callerBound, cancel
}

// jsErrCodeDuplicateMsgIdInProcess is the JetStream error code (HTTP 409) a replicated stream
// answers a publish with when a message carrying the same Nats-Msg-Id has been proposed and
// not yet committed: nats-server's JSStreamDuplicateMessageConflict, "duplicate message id is
// in process" (the same code in 2.15.1, which the chart runs, and in 2.14.4). nats.go names no
// constant for it and returns it as a plain *nats.APIError, so the code is matched here. The
// code belongs to this error alone, so the description is not part of the match.
const jsErrCodeDuplicateMsgIdInProcess nats.ErrorCode = 10158

const (
	// inProcessRetryStart is the first wait before re-sending a publish whose id was in
	// process. The proposal it races commits, or is dropped, in about a replication round
	// trip, so the first re-send is soon.
	inProcessRetryStart = 10 * time.Millisecond
	// inProcessRetryMax caps the doubling. The re-sends stop at the publish's own deadline.
	inProcessRetryMax = 250 * time.Millisecond
)

// duplicateInProcess reports whether err is the broker saying a publish's id is still in
// process: another publish under the same id is being replicated and its outcome is not yet
// known.
//
// 🔴 IT IS NOT A FAILED PUBLISH, AND MUST NOT BE REPORTED AS ONE. It is what a re-publish that
// races its own original gets: the replacement for a pod that died between publishing and
// hearing the PubAck, two replicas emitting the same presence transition. The id resolves
// within a replication round trip — to a duplicate PubAck when the original commits (the
// message is stored, once), or to a stored one when the original was dropped. Reported as a
// failure instead, it leaves a source unacked for an AckWait and spends one of its
// deliveries, starts the ordered writer's failure backoff, and counts as lost an event the
// broker holds. Both writers re-send until the id resolves or the publish's deadline passes.
func duplicateInProcess(err error) bool {
	var apiErr *nats.APIError
	return errors.As(err, &apiErr) && apiErr.ErrorCode == jsErrCodeDuplicateMsgIdInProcess
}

// waitToResendInProcess waits before the next re-send of a publish whose id was in process
// and reports true, or reports false at once when that wait would reach deadline: the publish
// is then reported with the in-process error it last got. delay is the wait before the
// previous re-send, 0 before the first; next is what to pass on the following call.
func waitToResendInProcess(delay time.Duration, deadline time.Time) (next time.Duration, again bool) {
	next = inProcessRetryStart
	if delay > 0 {
		next = min(2*delay, inProcessRetryMax)
	}
	if !time.Now().Add(next).Before(deadline) {
		return next, false
	}
	time.Sleep(next)
	return next, true
}

// HandleResponse logs the result of a write operation.
//
// A backpressure refusal is not logged: the gate logs its own close and open, and
// jetstream_publish_refused_total counts every refused message, so a line per refused event
// would only bury the transition that explains them.
func (w *natsWriter) HandleResponse(err error) {
	if errors.Is(err, ErrStreamBackpressure) {
		return
	}
	if err != nil {
		log.Error().Err(err).Str("suffix", w.suffix).Msg("nats write operation failed")
	} else if log.Debug().Enabled() {
		log.Debug().Str("suffix", w.suffix).Msg("nats write operation successful")
	}
}

// ----------------
// Reader (consumer)
// ----------------

// natsReader is a durable pull-consumer over the cross-tenant wildcard subject
// for a suffix. The shared microservice consumes all tenants' messages here and
// derives the per-message tenant from the delivered subject.
type natsReader struct {
	shardGroup *int
	nmgr       *NatsManager
	suffix     string
	stream     string
	subject    string
	durable    string
	// filters, when set, replaces subject as the durable's filter with an exact LIST of
	// subjects (FilterSubjects), and subject is then empty. Only the max-delivery recorder
	// has one: its filter is the advisory subject of each of its area's own durables, which
	// no single pattern expresses. Sorted, so a comparison against the server's copy is a
	// comparison of sets.
	//
	// The capture reader has neither: its durable is unfiltered on the broker, and the
	// reader filters at hand-out instead (forwards; NewReader says why).
	filters []string
	// sub is the current pull subscription. It is written by the read-loop goroutine
	// (bind, on first attach and on self-heal re-bind) and read by the lifecycle
	// goroutine (ExecuteStop's Unsubscribe), so it is an atomic pointer rather than a
	// plain field — the self-heal made it mutable across goroutines.
	sub atomic.Pointer[nats.Subscription]
	// gate pauses consumption until the service's data plane is ready (ADR-022
	// decision 3): a degraded service parks in ReadMessage instead of draining
	// messages without live auth.
	gate *core.ReadinessGate
	// pending buffers the remainder of the last batch Fetch so ReadMessage can
	// hand messages out one at a time while fetching in batches (B1). Messages
	// are not acked here; the ack handle rides the returned Message (A3).
	pending           []*nats.Msg
	pendingGeneration time.Time
	recoveryBinding   atomic.Pointer[recoveryReaderBinding]
	// consecutiveTimeouts counts empty fetches since the last delivery, driving the
	// periodic consumer-liveness probe. Only the single read-loop goroutine touches
	// it, so it needs no synchronization.
	consecutiveTimeouts int
	// answered records that the broker completed a round trip with this reader since the
	// last non-EOF error ReadMessage returned: a fetch that delivered, a liveness probe that
	// found the consumer, a (re)bind, a reconnect the client completed (noteReconnect), or a
	// fresh backpressure measurement taken while the reader was parked behind it. The next
	// such error carries it (readError) and clears it. That is how the read loop's pacer
	// tells two separate failures from one long one on a stream that delivers nothing in
	// between (core.BrokerContact).
	//
	// An EMPTY fetch is deliberately not evidence. nats.go reports one as ErrTimeout from
	// its own client-side deadline even while disconnected — the pull request is buffered
	// for the reconnect and never reaches a server — and swallows the server's own 408, so
	// an empty fetch reads the same whether the broker is there or not. The liveness probe
	// that follows every few of them is a real round trip, and that is what counts.
	//
	// 🔴 THE BIT BELONGS TO THE READER, NOT TO A LOOP. It goes with the next non-EOF error
	// returned to ANY caller: event-processing's fact catch-up reads these readers before
	// its loops do, and an error there takes the bit without pacing it. That and every gap
	// below can only make a run end LATE (the fail-closed side), never early.
	//
	// 🔴 A PARKED READER GATHERS NO EVIDENCE OF ITS OWN. While it waits on the readiness
	// gate, on a term gate that is closed, between terms, or on a capacity slot, it neither
	// fetches nor probes, so an error just before such a park and one just after it still
	// join one run unless something else (a bind, a backpressure sample, or a reconnect the
	// client completed during the park, credited at the first fetch after it) answered in
	// between. The readiness-gate park is left that way on purpose: what is not ready
	// there is the service's own data plane, which is not something the broker can vouch for.
	//
	// Atomic because bindLocked also runs on the term-build goroutine (BindTerm); every
	// other writer is the read goroutine.
	answered atomic.Bool
	// reconnectsSeen is the client's reconnect count when this reader last recorded one as an
	// answer (or when it was built), so noteReconnect can tell a reconnect it has not yet
	// counted from one it has. Read goroutine only, after NewReader sets it.
	reconnectsSeen uint64
	// lastErrorAt is when ReadMessage last handed out a non-EOF error, so a backpressure
	// measurement can be told to be newer than it. Read goroutine only.
	lastErrorAt time.Time
	// deliverNew, when set, creates the durable at the stream tail (DeliverNewPolicy)
	// instead of the default DeliverAll — see ReaderWithDeliverNew.
	deliverNew bool
	// deliverLookback, when positive, creates the durable at a start time that far in the past
	// on first creation (DeliverByStartTimePolicy) — see ReaderWithDeliverLookback.
	deliverLookback time.Duration
	// pinned is the delivery policy the durable actually carries (read back, or chosen at its
	// creation) once pinLookback has settled it; consumerConfig applies it so every later
	// UpdateConsumer/AddConsumer of this reader repeats the immutable fields unchanged.
	pinned *pinnedDelivery
	// ackFloorStart, when set, makes the durable an AckAll consumer created at the position
	// it returns — see ReaderWithAckFloor.
	ackFloorStart func(ctx context.Context) (uint64, error)
	// ackGen counts successful ack-floor binds; see floorAck.
	ackGen atomic.Uint64
	// held, when set, is the leadership-term predicate this reader is gated on: no
	// message is handed out unless it reports true. See ReaderWithTermGate.
	held func() bool
	// releaseOnPark makes a term-gated reader give up its fetch buffer when its gate
	// closes and when it stops reading. See ReaderWithReleaseOnPark.
	releaseOnPark bool
	// reading enforces MessageReader's one-goroutine-at-a-time contract. pending and
	// consecutiveTimeouts above are plain fields on purpose — a durable pull consumer
	// is drained by ONE loop — and this is what makes that a CHECKED precondition
	// rather than a comment on an unexported field no caller can see.
	//
	// It is a busy flag, not a lock: an overlapping second call is REFUSED with
	// ErrConcurrentRead rather than serialized. Serializing would remove the data race
	// while leaving the defect the race is a symptom of — two goroutines splitting one
	// durable's deliveries between them, each acking messages the other never saw —
	// intact and, worse, invisible.
	//
	// It is cleared on every return, so SEQUENTIAL use from different goroutines stays
	// legal, which matters: event-processing drains these readers to head on its
	// startup goroutine and then hands the same readers to consumer goroutines it
	// launches afterwards. Only genuine overlap is refused.
	reading atomic.Bool
	// bindMu makes the multi-step (re)bind sequence atomic against itself and against
	// UnbindTerm. sub is an atomic pointer, so each individual write is already safe;
	// the SEQUENCE (Unsubscribe, AddConsumer, reconcileFilterSubject, PullSubscribe,
	// Store) is what needs the exclusion, because bind is reachable from the read loop
	// (rebindWithBackoff) while BindTerm/UnbindTerm run on the term-build goroutine.
	// It is not on the per-message path, so it costs nothing.
	bindMu sync.Mutex
	// unbound records that a term has ended, and is what stops a re-bind already in
	// flight from restoring the reply-inbox interest AFTER UnbindTerm removed it — the
	// exact state UnbindTerm's doc says it exists to prevent, which the mutex alone
	// does not prevent because it orders the two operations without ordering the term.
	// Guarded by bindMu so the check and the subscription Store are one step. Only
	// BindTerm clears it, so a process-scoped reader (one that never unbinds) is
	// unaffected.
	unbound bool

	// downstreams are the streams this reader can forward into. The reader parks before
	// fetching while any gate refuses. An ungrouped reader covers every selected group;
	// a grouped reader covers only its own group.
	downstreams []string

	// slots is what ReaderWithCapacity asked for; 0 means a plain reader. capacity is the
	// pool NewReader builds from it (nil for a plain reader, which is how every capacity
	// branch below is skipped). pendingSlots runs parallel to pending — one slot per
	// buffered message — and is empty for a plain reader. See capacity.go.
	slots        int
	capacity     *capacity
	pendingSlots []*slot
	// leftoverSince is the fetch time of the oldest pull request that could still deliver
	// into this subscription's buffer: the start of the last Fetch that found the buffer
	// empty. A message already buffered when a Fetch starts was produced by an EARLIER
	// request, whose clock started no later than this, so it is stamped with it rather than
	// with the new request's time. Capacity readers only; read-loop goroutine only.
	leftoverSince time.Time

	// The fetch-ahead state (fetch_ahead.go). All of it is touched only by the goroutine
	// that holds the reading flag, except aheadGen, which bindLocked also bumps. The
	// settings are resolved from the instance configuration when the reader is built.
	fetchSize   int           // messages one pull asks for
	ahead       bool          // whether this reader fetches ahead at all
	aheadBudget time.Duration // the longest recent batches may take to hand out and still be fetched ahead
	future      *fetchFuture  // the one request in flight, if any
	aheadGen    atomic.Uint64 // bumped by every (re)bind; a future from an older one is stale
	batchFresh  bool          // pending was just fetched and its first message not yet handed out
	drainStart  time.Time     // when the current batch's first message was handed out
	drainEWMA   time.Duration // moving average of how long a batch takes to hand out
	aheadStarts atomic.Int64  // futures started, for tests and diagnosis
	aheadLive   atomic.Int64  // futures whose goroutine is still running, for tests and diagnosis

	// carried, when set, is the direct stream (one a device QoS 1 publish lands in, see
	// mqtt_failclosed_view.go) whose copies the MQTT message store holds while the
	// fail-closed store is in force; this reader acks and skips them. With the setting off
	// and the store never seen marked for this instance, the check returns at once.
	carried string
	// store marks a reader over the MQTT message store (NewMqttMessageStoreReader): it binds
	// to its durable and never creates it, and hands its messages out as the device published
	// them (mqtt_failclosed_reader.go). storeMissingLogged edge-triggers its one log line
	// while the durable is gone. Read goroutine only.
	store              bool
	storeMissingLogged bool
	// foreignLogged edge-triggers dropForeign's log line. Read goroutine only.
	foreignLogged bool
	// legacyDurable is, on the capture reader, the durable an earlier build read the capture
	// stream with; every bind deletes it before creating this reader's own (see
	// CaptureDurableName). Empty on every other reader.
	legacyDurable string
	// legacyUnconfirmed is true while the last attempt to delete legacyDurable ended without the
	// broker confirming it gone (neither deleted nor not-found). See retireLegacyCaptureDurable.
	legacyUnconfirmed atomic.Bool
	// forwards is the subject pattern of what a reader hands out when the broker does not
	// filter for it; a message delivered outside it is acked and dropped, never handed to the
	// caller. Two kinds of reader have one: a store reader (storeHandOut; it differs from
	// subject, the durable's filter, only on the unfiltered events durable), and the
	// device-events capture reader, whose durable carries no filter at all (NewReader).
	forwards string
	// alsoForwards are further patterns such a reader hands out
	// (MqttFailClosedDurable.AlsoForwards, and the capture reader's gateway subject).
	alsoForwards []string
}

// ReaderOption tunes a reader's durable consumer at creation time. Options only
// affect the FIRST creation of a given durable: the consumer config is frozen on the
// server, so an option that changes consumerConfig will make AddConsumer reject an
// already-created durable and crash-loop startup on a non-fresh cluster (see the
// warning on consumerConfig). Changing such an option therefore rides a fresh bring-up
// (down+up) or an explicit consumer migration — the pre-GA decisive cutover. An option
// that shapes only how this client reads (ReaderWithTermGate, ReaderWithReleaseOnPark,
// ReaderWithCapacity) touches no durable config and can be adopted or dropped freely.
type ReaderOption func(*natsReader)

// ReaderWithDeliverNew starts the durable at the stream tail (DeliverNewPolicy) on
// first creation instead of replaying the retained stream (the default DeliverAll).
// Use it for a consumer where replaying history on first enable would be harmful —
// e.g. the notification dispatcher, where DeliverAll would page humans about every
// alarm retained in the stream (up to streamMaxAge) the first time the service is
// enabled on a running fleet. Downtime-safety is unaffected: once the durable exists
// its ack cursor persists, so a restart still resumes from the last ack, not the tail.
func ReaderWithDeliverNew() ReaderOption {
	return func(r *natsReader) { r.deliverNew = true }
}

// ReaderWithDeliverLookback starts the durable, on first creation only, at the stream position
// from d ago instead of at the tail (ReaderWithDeliverNew) or the beginning of the retained
// history (the default). It is for a consumer that must not replay the whole retained stream the
// first time it is enabled, yet must not lose what was published in the rollout window just
// BEFORE its durable existed — the traffic of a producer that was switched on a moment before
// this consumer was. The caller must make each message safe to see late (an idempotent or
// predicated claim), because the window can hold messages that were already handled.
//
// Like every creation-time option the policy is frozen on the server: an existing durable is
// kept exactly as it is (its start time is read back, not recomputed), so a restart resumes from
// the last ack and a later pod's different "now" never makes AddConsumer refuse the durable.
// It takes precedence over ReaderWithDeliverNew.
func ReaderWithDeliverLookback(d time.Duration) ReaderOption {
	return func(r *natsReader) { r.deliverLookback = d }
}

// termGatePoll is how often a term-gated reader re-evaluates its predicate while
// parked. The predicate is a pair of atomic loads, so this is cheap; it is a poll
// rather than a condition variable because the thing being waited on can become
// true again on its own — a renewal that lands after a broker blip re-opens the
// window with no event to signal it.
const termGatePoll = 50 * time.Millisecond

// ReaderWithTermGate makes this reader consume ONLY while a leadership term is
// held, evaluating the predicate on every ReadMessage before a message is handed
// out — including one already sitting in the fetch buffer, which is why the check
// precedes the pending pop rather than wrapping the Fetch. It is checked again when a
// Fetch returns, so a batch fetched across the moment the gate closed is not handed out
// either: a closed gate hands out nothing later than one poll after it closed. One
// consequence: a context cancelled while a Fetch is waiting now returns end-of-stream with
// that batch still in the buffer, unacked, rather than handing its first message out; a
// reader without ReaderWithReleaseOnPark leaves it for the broker to redeliver at AckWait.
//
// What the reader has buffered SURVIVES a park inside one term, but not a term boundary:
// when the gate reopens within the same term, the buffer is handed out where it left off.
// That is DETECT's behaviour and it is deliberate — Held can go false and back to true
// inside one term (a renewal that lands late re-opens the window), and dropping the buffer
// there would reorder a single writer's input. BindTerm, at the start of the NEXT term,
// discards whatever a previous term left, so a term hands out only what it fetched itself.
// A reader with no ordered state to protect opts out of the buffer with
// ReaderWithReleaseOnPark.
//
// 🔴 THE PREDICATE IS LATE-BOUND ON PURPOSE. NewReader runs at service start, long
// before any lease is acquired, so this takes a function rather than a value: the
// closure reads whatever the caller's term currently is (typically an atomic
// pointer to a messaging.Holder), and a reader created before the first term still
// gates correctly on every term after it.
//
// 🔴 A CLOSED GATE BLOCKS; IT DOES NOT REPORT EOF. Every DETECT read loop treats
// io.EOF as "shut down" and returns, so an EOF here would produce a leader that has
// finished its term build, reports itself live, and reads nothing — a failure with
// no symptom any liveness signal can see. Parking instead means the reader resumes
// the moment ownership is re-confirmed, and the loops still unwind normally when
// the TERM CONTEXT is cancelled, because that is the ctx passed to ReadMessage and
// it surfaces as EOF at the top of the loop.
func ReaderWithTermGate(held func() bool) ReaderOption {
	return func(r *natsReader) { r.held = held }
}

// ReaderWithReleaseOnPark makes a term-gated reader give up what it has buffered when its
// gate closes: every message in the buffer is Nak'd (best effort, once) and the buffer is
// dropped, so a replica that later regains the term never hands out a batch another
// replica has since dispatched. It is also applied when the reader stops reading (an
// end-of-stream return, which is how a cancelled context surfaces), so a clean stop hands
// the batch to the successor at once instead of after AckWait. It has no effect without
// ReaderWithTermGate.
//
// 🔴 IT IS OPT-IN, NOT A PROPERTY OF EVERY TERM-GATED READER. Held can go false and back
// to true inside ONE term, and for a single writer (DETECT) dropping the buffer mid-term
// would reorder its input; see ReaderWithTermGate. It is for a reader that holds no
// ordered state, where the only cost of a dropped buffer is a redelivery.
//
// The Nak is the one this package otherwise refuses to give a consumer (see Message), and
// it is safe here for a reason that does not generalize: it happens once per gate-close
// edge, not once per failed attempt, so it costs each buffered message ONE delivery per
// park — never the millisecond redelivery loop that makes a per-attempt Nak a MaxDeliver
// fuse. On a real term loss that delivery is one the AckWait expiry would have spent
// anyway. On a flicker (Held false and back inside one term) it is an EXTRA delivery the
// buffer would otherwise not have cost, so a message caught in the buffer across enough
// flickers could exhaust MaxDeliver; a flicker needs a renewal landing far behind the
// lease TTL, so this is a bounded, rare cost, not a steady one. A message whose Nak does
// not reach the broker is simply redelivered at AckWait.
//
// 🔴 WHAT IT DOES NOT RELEASE: messages a timed-out Fetch left in the SUBSCRIPTION's own
// buffer (a pull request answered just after the client stopped waiting on it; see
// holdFetched's leftovers). Those are not in the reader's buffer, so they are neither
// Nak'd nor dropped, and the broker redelivers them to another replica at AckWait. A parked
// reader makes no Fetch, so if this replica later regains the term its next Fetch hands
// those first-delivery copies out first, and a message another replica has since
// dispatched can be dispatched again. The window is a Fetch timing out at the instant the broker answers it,
// followed by a term loss and a return; a caller that cannot tolerate a duplicate across
// terms must deduplicate downstream.
func ReaderWithReleaseOnPark() ReaderOption {
	return func(r *natsReader) { r.releaseOnPark = true }
}

// releases reports whether this reader gives up its buffer at a park or a stop.
func (r *natsReader) releases() bool { return r.releaseOnPark && r.held != nil }

// BindTerm attaches the pull subscription for a new leadership term. It is the
// counterpart of UnbindTerm, and the split between them is not cosmetic.
//
// bind() unsubscribes and then makes three JetStream API calls, so calling it at
// term END fails in precisely the outage that ended the term: each call times out,
// bind returns an error, and the subscription pointer is left referring to a CLOSED
// subscription. The next term's first Fetch then returns ErrSubscriptionClosed,
// which ReadMessage maps to io.EOF, which every read loop treats as shutdown — a
// term that builds cleanly, reports itself leader and live, and reads nothing.
//
// Doing the bind at term START instead puts that failure inside the term build,
// where it is a term-build failure the caller's retry fuse already covers.
//
// 🔴 IT ALSO DISCARDS WHAT A PREVIOUS TERM LEFT IN THE FETCH BUFFER, WITHOUT A NAK. A
// term-gated reader keeps its buffer across a park (see ReaderWithTermGate), so without
// this a replica that lost the term with messages buffered and later regained it would
// hand those out first: messages fetched under an old ownership epoch, which the new
// term's replay is about to re-derive. The drop is here, at the next term's start, and
// NOT on the end-of-stream path, because a park inside one term must keep the buffer.
//
// What the drop costs is time and deliveries, not correctness. The messages are unacked,
// so the broker redelivers each at AckWait — after newer messages the new term has
// already fetched, which is the same reordering a takeover by another replica imposes,
// and which the consumers tolerate. And each drop spends one delivery against MaxDeliver,
// so under a flapping lease a message caught in the buffer across enough terms can
// exhaust: on the resolved-events stream that is counted as a replay-covered exhaustion
// (and can raise ReplayCoveredDeliveriesExhausted), on a fact stream it is a dead letter.
// No Nak is sent, so a drop never costs more than the AckWait expiry would have.
//
// The buffer has no concurrent writer here: the only caller binds at term start, after
// the previous term's read loops have been joined. That is a CHECKED precondition — a
// read in flight is refused with ErrConcurrentRead, as an overlapping ReadMessage is —
// so a future caller that breaks it gets a term-build failure, not a data race.
func (r *natsReader) BindTerm() error {
	r.bindMu.Lock()
	defer r.bindMu.Unlock()
	if !r.reading.CompareAndSwap(false, true) {
		return fmt.Errorf("%w: BindTerm on durable %q while a read is in flight", ErrConcurrentRead, r.durable)
	}
	r.dropPending()
	r.reading.Store(false)
	// A new term re-opens the reader the last UnbindTerm closed. This is the ONLY
	// thing that clears the flag, so nothing between the two terms can re-attach.
	r.unbound = false
	if err := r.bindLocked(); err != nil {
		return err
	}
	r.retireLegacyDurable()
	return nil
}

// UnbindTerm drops the pull subscription at the end of a leadership term.
//
// This is what removes the reply-inbox interest, and that is the whole point: the
// NATS connection is PROCESS-WIDE and survives the term, with an 8 MB reconnect
// buffer, so a pull request issued just before a disconnect is flushed to the
// server on reconnect and served — landing messages past the NEW leader's replay
// head, which is the loss this gate exists to prevent. With the subscription gone
// the server drops that request for want of interest (measured both ways).
//
// Unlike BindTerm this is purely local and succeeds while disconnected, which is
// why it is safe on the loss path.
func (r *natsReader) UnbindTerm() error {
	r.bindMu.Lock()
	defer r.bindMu.Unlock()
	// Set BEFORE the swap and under the same lock a bind takes, so a re-bind is either
	// wholly before this — and its subscription is then the one swapped out here — or
	// refused. Without it the read loop's self-heal can re-attach a moment later and
	// hand the old term's pull requests a live reply inbox again.
	r.unbound = true
	if old := r.sub.Swap(nil); old != nil {
		return old.Unsubscribe()
	}
	return nil
}

// consumerConfig is the durable pull-consumer configuration (A4) — explicit-ack so a
// message is only removed once a consumer acks it after durable handling (A3), a
// deliberate AckWait sized to persistence latency, a finite MaxDeliver so a poison
// message stops redelivering, and the cross-tenant wildcard filter.
//
// Every field here MUST match what the prior PullSubscribe(subject, durable,
// AckExplicit, AckWait, MaxDeliver) created, so that AddConsumer is idempotent
// against a durable an older build already created on an existing cluster (nats.go's
// checkConfig only compares fields the config sets, and rejects a mismatch). In
// particular: DeliverPolicy is left at its zero value (DeliverAll) to match, and
// MaxAckPending is pinned to the value the old PullSubscribe path used implicitly
// (its subscription channel capacity) rather than left unset — unset would inherit
// the server default (1000) on freshly-created consumers while upgraded-in-place
// durables kept the old value, a silent config fork.
//
// WARNING: changing any field here (or adding a newly-compared one) will make
// AddConsumer reject an existing durable and crash-loop startup on a non-fresh
// cluster — a config change must ride a fresh bring-up (down+up) or an explicit
// consumer migration (pre-GA: prefer the decisive cutover).
//
// 🔴 FilterSubject IS THE ONE EXCEPTION, AND IT IS THE OPPOSITE OF LOUD. The server
// does not compare it on the create path at all: AddConsumer against an existing
// durable with a CHANGED filter returns SUCCESS and leaves the old filter in place
// (measured — TestAddConsumerSilentlyIgnoresAChangedFilterSubject). Every other
// field behaves as the warning above describes; this one reports that it did what
// it did not do. bind() therefore reconciles it explicitly rather than trusting
// AddConsumer's success, because the alternative is a consumer left filtering for
// a subject shape no producer publishes to any more.
func (r *natsReader) consumerConfig() *nats.ConsumerConfig {
	cfg := &nats.ConsumerConfig{
		Durable:       r.durable,
		AckPolicy:     nats.AckExplicitPolicy,
		AckWait:       r.nmgr.ackWait(),
		MaxDeliver:    MaxDeliver,
		MaxAckPending: readerMaxAckPending,
		FilterSubject: r.subject,
	}
	// A reader with a filter LIST (the max-delivery recorder) sets FilterSubjects instead;
	// the server refuses a config carrying both.
	if len(r.filters) > 0 {
		cfg.FilterSubject = ""
		cfg.FilterSubjects = r.filters
	}
	if r.suffix == streams.MaxDeliveries && r.subject != "" {
		cfg.MaxDeliver = -1
	}
	// DeliverPolicy is otherwise left at its zero value (DeliverAll) so AddConsumer
	// stays idempotent against durables older builds created without setting it; a
	// reader that opted into ReaderWithDeliverNew pins DeliverNew on its own durable
	// (a distinct, per-service consumer, so it forks no shared config).
	if r.deliverNew {
		cfg.DeliverPolicy = nats.DeliverNewPolicy
	}
	if p := r.pinned; p != nil {
		cfg.DeliverPolicy, cfg.OptStartTime, cfg.OptStartSeq = p.policy, p.start, p.seq
	}
	return cfg
}

// pinLookback settles ReaderWithDeliverLookback's delivery policy. A durable that already
// exists keeps the delivery policy it was created with (read back from the server); only a
// first creation computes a start time from now.
func (r *natsReader) pinLookback() error {
	if r.deliverLookback <= 0 {
		return nil
	}
	info, err := r.nmgr.js.ConsumerInfo(r.stream, r.durable, nats.Context(r.nmgr.opContext()))
	switch {
	case err == nil:
		r.pinned = &pinnedDelivery{policy: info.Config.DeliverPolicy, start: info.Config.OptStartTime, seq: info.Config.OptStartSeq}
	case errors.Is(err, nats.ErrConsumerNotFound):
		start := time.Now().Add(-r.deliverLookback)
		r.pinned = &pinnedDelivery{policy: nats.DeliverByStartTimePolicy, start: &start}
	default:
		return err
	}
	return nil
}

// pinnedDelivery is a durable's immutable delivery fields.
type pinnedDelivery struct {
	policy nats.DeliverPolicy
	start  *time.Time
	seq    uint64
}

// bind (re)creates the durable consumer if needed and binds a pull subscription to
// it WITHOUT owning its lifecycle. This is the fix for the rolling-update hazard: a
// pull subscription that CREATED its consumer deletes it on Unsubscribe/Drain
// (nats.go sets the delete-consumer flag), so during a rolling update — where the
// old and new pods briefly share this one durable — the terminating pod would delete
// the consumer out from under the new pod, which then hot-spins on a dead
// subscription. Creating the consumer out-of-band (AddConsumer is idempotent for a
// matching durable) and attaching with nats.Bind leaves the client's delete flag off,
// so the durable survives every pod's shutdown. bind is also the self-heal path:
// ReadMessage calls it to re-attach if the consumer ever does go away.
func (r *natsReader) bind() error {
	r.bindMu.Lock()
	defer r.bindMu.Unlock()
	return r.bindLocked()
}

// errReaderUnbound is what a bind reports when the reader's leadership term has
// already ended. It is terminal for the self-heal (see rebindWithBackoff): there is
// nothing to heal back to until a successor term calls BindTerm.
var errReaderUnbound = errors.New("messaging: reader is unbound; its leadership term has ended")

// bindLocked is bind's body, with bindMu already held.
func (r *natsReader) bindLocked() error {
	if r.unbound {
		return errReaderUnbound
	}
	// Whatever request is in flight belongs to the subscription about to be released; a
	// result it delivers is stale from here (see takeAhead).
	r.aheadGen.Add(1)
	// Release any stale subscription first. With a bound sub this does not delete the
	// durable; it just releases the old (dead) subscription on a re-bind. The old
	// pointer stays published until the new one is ready, so a concurrent
	// ExecuteStop always sees a non-nil, safe-to-Unsubscribe subscription.
	if old := r.sub.Load(); old != nil {
		_ = old.Unsubscribe()
	}
	if r.ackFloor() {
		return r.bindAckFloorLocked()
	}
	var generation time.Time
	if r.tracksRecoverySource() {
		var err error
		generation, err = r.readStreamGeneration(r.nmgr.opContext())
		if err != nil {
			return err
		}
	}
	// A reader over the MQTT message store binds to its durable and never creates it: the
	// fail-closed pass owns the durables (see mqtt_failclosed_reader.go).
	if !r.store {
		// Consumer provisioning runs under the manager's run context, as stream provisioning
		// does (see opContext): a stop abandons a create or update still in flight rather than
		// waiting out the client's request timeout on each call.
		r.retireLegacyCaptureDurable()
		if err := r.pinLookback(); err != nil {
			return err
		}
		_, err := r.nmgr.js.AddConsumer(r.stream, r.consumerConfig(), nats.Context(r.nmgr.opContext()))
		if err != nil && r.deliverLookback > 0 && errors.Is(err, nats.ErrConsumerNameAlreadyInUse) {
			// Another replica created the durable between our lookup and our create, with its own
			// start time. Adopt the winner's policy rather than fight over an immutable field.
			r.pinned = nil
			if err = r.pinLookback(); err == nil {
				_, err = r.nmgr.js.AddConsumer(r.stream, r.consumerConfig(), nats.Context(r.nmgr.opContext()))
			}
		}
		if err != nil {
			return err
		}
		if err := r.reconcileFilterSubject(); err != nil {
			return err
		}
	}
	sub, err := r.nmgr.js.PullSubscribe(r.subject, r.durable, nats.Bind(r.stream, r.durable))
	if err != nil {
		return err
	}
	if !generation.IsZero() {
		current, err := r.readStreamGeneration(r.nmgr.opContext())
		if err != nil || !current.Equal(generation) {
			_ = sub.Unsubscribe()
			if err != nil {
				return err
			}
			return fmt.Errorf("messaging: stream %s was recreated during reader bind", r.stream)
		}
		r.recoveryBinding.Store(&recoveryReaderBinding{sub: sub, generation: generation})
	}
	r.sub.Store(sub)
	// AddConsumer and the bind both reached the broker and were answered: every path that
	// (re)attaches — the first bind, the self-heal re-bind, a new term's BindTerm — is
	// evidence for the pacer (see answered).
	r.answered.Store(true)
	return nil
}

// reconcileFilterSubject moves an existing durable onto THIS build's filter subject.
//
// It exists because AddConsumer cannot: the server accepts a create against an
// existing durable whose filter differs, keeps the old filter, and reports success
// (see consumerConfig). The mismatch then surfaces one line later, when PullSubscribe
// binds and the client refuses with "subject does not match consumer" — so the failure
// is loud, but it is loud in a place that describes the symptom rather than the cause,
// and there is nothing the operator can do about it short of deleting the durable.
//
// This is not hypothetical bookkeeping. A suffix's SHAPE can change (a tenant-scoped
// subject becoming per-device, which is how command-responses gained the device
// segment that makes a response attributable), and StreamSubject then returns a filter
// one wildcard level deeper. The stream itself already reconciles — ensureStream calls
// applyStreamSubjects — so without this the stream captures the new subjects while the
// consumer reading them is stuck on the old filter: the two halves of the same
// declaration, reconciled on one side only.
//
// 🔑 IT UPDATES ONLY AFTER AddConsumer HAS ALREADY RETURNED CLEAN, which is what keeps
// the loud path loud. Any OTHER changed field makes AddConsumer fail above and we never
// reach here, so this cannot quietly converge a config change that was meant to be
// refused — it only closes the one gap where the server's own answer is unreliable.
func (r *natsReader) reconcileFilterSubject() error {
	ctx := r.nmgr.opContext()
	info, err := r.nmgr.js.ConsumerInfo(r.stream, r.durable, nats.Context(ctx))
	if err != nil {
		return err
	}
	// A filter LIST is compared as a set, for the same reason and with the same explicit
	// update: the recorder's list follows its area's readers, so a release that adds or
	// drops a reader must move the durable too, and AddConsumer reports success without
	// moving it.
	have := slices.Clone(info.Config.FilterSubjects)
	slices.Sort(have)
	if info.Config.FilterSubject == r.subject && slices.Equal(have, r.filters) {
		return nil
	}
	if r.subject == "" && len(r.filters) == 0 {
		return r.recreateUnfiltered(info.Config.FilterSubject, have)
	}
	log.Info().Str("stream", r.stream).Str("durable", r.durable).
		Str("from", info.Config.FilterSubject).Str("to", r.subject).
		Strs("fromList", have).Strs("toList", r.filters).
		Msg("Moving an existing durable consumer onto this build's filter subject")
	if _, err := r.nmgr.js.UpdateConsumer(r.stream, r.consumerConfig(), nats.Context(ctx)); err != nil {
		return fmt.Errorf("moving durable %q from filter %q %v to %q %v: %w",
			r.durable, info.Config.FilterSubject, have, r.subject, r.filters, err)
	}
	return nil
}

// retireLegacyCaptureDurable deletes the durable an earlier build read the capture stream with
// (legacyDurable), if it is there, before this reader creates its own (see CaptureDurableName).
// It is a no-op on every other reader.
//
// It runs on EVERY bind, not once, because a pod of the earlier build running beside this one
// recreates the old name whenever its own durable has gone: until this reader's durable exists,
// that recreate can win the race, and the work queue then refuses this reader's create (two
// overlapping consumers). The bind fails, the read loop's pacer retries it, and the retry deletes
// the old name again. Once this reader's durable exists, the work queue refuses the old build's
// create instead, and the old pod retries until it is replaced. Deleting the old durable loses
// nothing: a work queue keeps every message until it is acked, and this reader's new durable
// starts from the stream's first message, so what the old one had delivered and not had acked is
// delivered again (its forward is deduplicated downstream by the capture sequence).
//
// 🔴 A DELETE THAT CANNOT BE CONFIRMED MUST NOT STOP THE SERVICE STARTING. The delete is a request
// to the broker, and it times out across a broker roll, which is exactly when an upgrade runs it
// (a pod crashed once on this). Not-found means done. Any other error is retried a few times with
// backoff, and if the old durable still cannot be confirmed gone this logs a WARN and returns:
// the caller goes on to create its own. The old durable is then the only cost, and the work queue
// decides what that costs:
//   - the old build's filtered create is refused while this reader's durable exists, so the old
//     pod cannot re-filter anything of ours (the hazard CaptureDurableName closes), and no
//     message is ever split across two consumers;
//   - this reader's own create is refused while the old durable exists. That bind error is not
//     fatal either (see NewReader): the reader is left unbound and its read loop re-binds with
//     backoff, which deletes the old name again, until the broker answers.
func (r *natsReader) retireLegacyCaptureDurable() {
	if r.legacyDurable == "" || r.legacyDurable == r.durable {
		return
	}
	ctx := r.nmgr.opContext()
	backoff := legacyDeleteBackoff
	var err error
	for attempt := 1; attempt <= legacyDeleteAttempts; attempt++ {
		err = r.nmgr.js.DeleteConsumer(r.stream, r.legacyDurable, nats.Context(ctx))
		if err == nil {
			r.legacyUnconfirmed.Store(false)
			log.Info().Str("stream", r.stream).Str("durable", r.legacyDurable).Str("replacedBy", r.durable).
				Msg("Deleted the capture durable an earlier build read with; its unacked messages are delivered again under the new one")
			return
		}
		if errors.Is(err, nats.ErrConsumerNotFound) {
			r.legacyUnconfirmed.Store(false)
			return
		}
		if attempt == legacyDeleteAttempts || ctx.Err() != nil ||
			errors.Is(err, nats.ErrConnectionClosed) || errors.Is(err, nats.ErrConnectionDraining) {
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(backoff):
			backoff *= 2
		}
	}
	r.legacyUnconfirmed.Store(true)
	log.Warn().Err(err).Str("stream", r.stream).Str("durable", r.legacyDurable).Str("replacedBy", r.durable).
		Msg("Could not confirm the earlier build's capture durable is gone; continuing with the new one. " +
			"The old durable is harmless to this reader's messages and is deleted again on the next bind.")
}

// recreateUnfiltered moves an existing filtered durable onto NO filter by deleting it and
// creating it again, never by updating it in place.
//
// 🔴 AN IN-PLACE UPDATE THAT TAKES THE FILTER OFF LEAVES A DURABLE THE STREAM NO LONGER
// SIGNALS (nats-server 2.15.1, measured: TestAnOlderCaptureDurableIsRecreatedNotUpdated). The
// update succeeds and the durable still delivers what a pull asks for, but a message stored
// after it is not counted in its num_pending, and a pull waiting at the end of the stream is not
// woken when one arrives: it waits out its whole expiry. The backlog metrics and alerts read
// num_pending, and every quiet device would wait a fetch timeout per message. A durable
// created unfiltered is signalled normally.
//
// Recreating loses nothing on the stream this is for. The capture stream is a work queue, which
// keeps a message until it is acked, whether or not a consumer exists (it holds what devices
// publish before event-sources has ever started); the new durable starts from the stream's first
// message, so whatever the old one had delivered and not had acked is delivered again, and the
// forward is deduplicated downstream by the capture sequence it is named by. A reader of another
// replica bound to the deleted durable re-binds to the new one by the self-heal every reader has.
// Two replicas starting at once can each delete and create; the second delete costs only a
// redelivery, for the same reason.
//
// 🔴 IT IS NOT WHAT CARRIES AN UPGRADE. A pod of the previous build running beside this one (a
// rolling update keeps one) re-binds with its own reconcile, which moves a durable of the SAME
// name back onto its filter list in place, after which this reader, which reconciles only when it
// binds, would read a filtered durable without knowing it. The capture reader therefore reads a
// durable under a NEW name that no earlier build knows (CaptureDurableName), created unfiltered,
// and this path only ever meets a durable of that name that someone changed by hand.
func (r *natsReader) recreateUnfiltered(fromSubject string, fromList []string) error {
	ctx := r.nmgr.opContext()
	log.Info().Str("stream", r.stream).Str("durable", r.durable).
		Str("from", fromSubject).Strs("fromList", fromList).
		Msg("Recreating an existing durable consumer without a filter; what it had not had acked is delivered again")
	if err := r.nmgr.js.DeleteConsumer(r.stream, r.durable, nats.Context(ctx)); err != nil && !errors.Is(err, nats.ErrConsumerNotFound) {
		return fmt.Errorf("deleting durable %q to recreate it without the filter %q %v: %w", r.durable, fromSubject, fromList, err)
	}
	if _, err := r.nmgr.js.AddConsumer(r.stream, r.consumerConfig(), nats.Context(ctx)); err != nil {
		return fmt.Errorf("recreating durable %q without a filter: %w", r.durable, err)
	}
	return nil
}

// NewReader creates a durable pull consumer for the given subject suffix,
// subscribing to the cross-tenant wildcard so one shared pod drains every
// tenant. The durable name is scoped to the instance + functional area + suffix
// (not the tenant), so every replica of a service shares one consumer and each
// message is delivered to exactly one of them.
//
// It refuses the advisory capture (streams.MaxDeliveries). Only the manager's own
// max-delivery recorder reads that stream, through an exact filter per durable; a second
// reader with the whole-stream filter would overlap it, which a work-queue stream forbids —
// and every advisory it took would be one no recorder lettered.
func (nmgr *NatsManager) NewReader(suffix string, opts ...ReaderOption) (MessageReader, error) {
	nmgr.freezeStreamRouting()
	if err := nmgr.refuseUnroutedRead(suffix); err != nil {
		return nil, err
	}
	if streams.ShapeOf(suffix) == streams.ShapeAdvisory {
		return nil, fmt.Errorf("messaging: %q is read only by the max-delivery recorder (RecordMaxDeliveries), "+
			"not through NewReader", suffix)
	}
	r := &natsReader{
		nmgr:    nmgr,
		suffix:  suffix,
		durable: ReaderDurableName(nmgr.Microservice.InstanceId, nmgr.Microservice.FunctionalArea, suffix),
		gate:    nmgr.Microservice.Readiness,
	}
	for _, opt := range opts {
		opt(r)
	}
	selectedSuffix, err := nmgr.readerSuffix(suffix, r.shardGroup)
	if err != nil {
		return nil, err
	}
	if _, err := nmgr.ensureStream(suffix); err != nil {
		return nil, err
	}
	r.downstreams = nmgr.readerDownstreams(streams.ForwardsInto(suffix, nmgr.Microservice.FunctionalArea), r.shardGroup)
	r.stream = StreamName(nmgr.Microservice.InstanceId, selectedSuffix)
	r.durable = ReaderDurableName(nmgr.Microservice.InstanceId, nmgr.Microservice.FunctionalArea, selectedSuffix)
	// The device-events capture stream stores two subjects (a device's own telemetry and a
	// gateway's for its children), which no single pattern expresses. Its durable carries NO
	// filter on the broker, and the reader hands out those two subjects only (forwards).
	//
	// 🔴 WHY THE BROKER IS NOT ASKED TO FILTER: A FILTER LIST COSTS A VISIT TO EVERY DEVICE'S
	// SUBJECT PER DELIVERED MESSAGE ONCE THE READER IS BEHIND. With more than one filter
	// subject, nats-server finds each next message through the file block's per-subject index
	// whenever the block holds fewer distinct subjects than there are sequences left to walk
	// (2.15.1 filestore, msgBlock.firstMatchingMulti), and that visits every subject in the
	// block and matches each against the list. A reader that keeps up reads near the end of a
	// block and takes the cheap linear walk. One that falls more than a block's subject count
	// behind (about 2,000 messages with 2,000 devices) pays for every device on every message,
	// reads slower than the devices publish, and does not catch up, with nothing else wrong.
	// On GKE (v1 gate G3, rounds 17 and 18) the capture reader fell from 3,500/s to ~2,000/s
	// after one short stall and stayed there until the 1 GiB stream filled and evicted 1.36M
	// PUBACKed events; a backlog built with no other load drained at the same ~2,000/s, with a
	// broker core in that lookup. Unfiltered, the broker reads the next sequence. The list was
	// exactly the stream's own subjects, so it never filtered anything out. The fail-closed
	// store's events durable is unfiltered for the same reason (MqttFailClosedDurable.Filter);
	// nats-io/nats-server#8778 reports the lookup.
	//
	// 🔴 AND WHY THE READER STILL FILTERS. An unfiltered durable is delivered everything the
	// stream stores, and a stream can hold an entry under a subject outside its own list: a push
	// consumer on another stream whose deliver subject is one of this stream's stores its message
	// here under the SOURCE stream's subject (probe P7 of the per-service broker logins design).
	// A filtered durable never delivered such an entry. This reader acks and drops it
	// (dropForeign), so what reaches event-sources is still a device-events subject and nothing
	// else.
	//
	// The hand-out filter is the two device-events subjects, not "whatever the stream
	// captures": were the stream ever given a subject beyond those two, its messages would be
	// acked here and so deleted from the work queue, unread. Widening the capture's subjects
	// means widening forwards with them.
	//
	// 🔴 AND THE DURABLE HAS A NEW NAME (CaptureDurableName), because a rolling upgrade keeps a
	// pod of the previous build running beside this one, and that build re-filters the durable
	// it knows in place whenever it re-binds; see CaptureDurableName.
	if streams.ShapeOf(suffix) == streams.ShapeDeviceEvents {
		// 🔴 THE HAND-OUT DOES NOT FOLLOW THE OPT-IN, THE STREAM'S SUBJECT LIST DOES. A reader that
		// acks and drops what it does not hand out would delete a raw payload a flag-on replica's
		// grant let a device publish, if this replica had not yet been told the setting (a roll in
		// either direction), so every replica of this release hands out every shape it knows.
		subjects := DeviceEventsSubjectsWith(nmgr.Microservice.InstanceId, true)
		r.forwards, r.alsoForwards = subjects[0], subjects[1:]
		r.legacyDurable = DurableName(nmgr.Microservice.InstanceId, nmgr.Microservice.FunctionalArea, suffix)
	} else {
		r.subject = StreamSubject(nmgr.Microservice.InstanceId, selectedSuffix)
	}
	if err := r.validateAckFloor(); err != nil {
		return nil, err
	}
	// A reader of a stream device QoS 1 publishes land in directly skips the copies the
	// fail-closed MQTT store holds (mqtt_failclosed_view.go, carriedByStore, which decides
	// nothing in a pod with the setting off that has never seen the store marked). Not on an
	// ack-floor reader, whose ack of one message acknowledges everything below it.
	if carriesDirectCopies(suffix) && !r.ackFloor() {
		r.carried = suffix
	}
	mode := streams.ReadDurable
	if r.ackFloor() {
		r.durable = AckFloorDurableName(nmgr.Microservice.InstanceId, nmgr.Microservice.FunctionalArea, selectedSuffix)
		mode = streams.ReadAckFloor
	}
	// The stream is already ensured above, which the area's administration of it allowed; what
	// is held here is the CONSUMER: its mode, and so its name, must be one the area declares.
	if err := nmgr.requireReader(suffix, mode); err != nil {
		return nil, err
	}
	declaredDurable := r.durable
	if selectedSuffix != suffix {
		declaredDurable = ReaderDurableName(nmgr.Microservice.InstanceId, nmgr.Microservice.FunctionalArea, suffix)
		if r.ackFloor() {
			declaredDurable = AckFloorDurableName(nmgr.Microservice.InstanceId, nmgr.Microservice.FunctionalArea, suffix)
		}
	}
	if err := nmgr.requireConsumer(suffix, declaredDurable); err != nil {
		return nil, err
	}
	for _, downstream := range r.downstreams {
		nmgr.registerBackpressure(downstream)
	}
	r.configureFetch()
	if r.slots > 0 {
		r.capacity = newCapacity(r.slots, nmgr.ackWait(), nmgr.metrics.heldPastAckWaitFor(r.durable))
	}
	if nmgr.nc != nil {
		// A reconnect before this reader existed is no answer to it.
		r.reconnectsSeen = nmgr.nc.Stats().Reconnects
	}
	if err := r.bind(); err != nil {
		// A bind that failed while the earlier build's capture durable could not be confirmed
		// gone is the work queue refusing this reader's create beside it (or the broker still
		// rolling). Failing the start for it is what crashed a pod across a broker roll: leave
		// the reader unbound instead, and its read loop re-binds with backoff (see ReadMessage).
		//
		// The same holds when the delete WAS confirmed but a pod of the earlier build recreated its
		// filtered durable before this reader's own create: the broker's refusal is the work queue's
		// own answer (workQueueRefusal), not a fault of this pod, and the next bind deletes the old
		// name again. Any other error still fails the start.
		if r.legacyDurable != "" && r.legacyDurable != r.durable && workQueueRefusal(err) {
			r.legacyUnconfirmed.Store(true)
		}
		if !r.legacyUnconfirmed.Load() || errors.Is(err, nats.ErrConnectionClosed) || errors.Is(err, nats.ErrConnectionDraining) {
			return nil, err
		}
		log.Warn().Err(err).Str("durable", r.durable).
			Msg("Could not bind the capture durable beside the earlier build's; the reader will keep retrying")
	}
	nmgr.streamMu.Lock()
	nmgr.readers = append(nmgr.readers, r)
	nmgr.streamMu.Unlock()
	// The per-durable series exist at 0 from here, before the first sample or count — see
	// initDurable.
	// metrics is nil only on a manager built as a struct literal rather than by
	// NewNatsManager, which is how tests outside this package attach a bare reader; such
	// a manager has no sampler either (runStreamMetrics would dereference the same nil),
	// so there is no series to initialise and nothing that would ever update one.
	if nmgr.metrics != nil {
		nmgr.metrics.initDurable(r.stream, r.durable, r.capacity != nil)
		if r.forwards != "" {
			nmgr.metrics.initForeignDropped(r.stream, r.durable)
		}
	}
	log.Info().Str("durable", r.durable).Str("subject", r.subject).Strs("filters", r.filters).Msg("Added new NATS reader")
	return r, nil
}

// isConsumerGone reports whether a Fetch error means the durable consumer no longer
// exists (deleted, not found, inactive) or is unreachable (no responders) — the
// conditions the reader self-heals from by re-binding, as opposed to a transient
// timeout or a shutdown-time connection close.
func isConsumerGone(err error) bool {
	return errors.Is(err, nats.ErrConsumerDeleted) ||
		errors.Is(err, nats.ErrConsumerNotFound) ||
		errors.Is(err, nats.ErrConsumerNotActive) ||
		errors.Is(err, nats.ErrNoResponders)
}

// workQueueRefusal reports the broker's own refusal of a consumer that overlaps another one on a
// work-queue stream (JSConsumerWQMultipleUnfilteredErr, JSConsumerWQConsumerNotUniqueErr). It is
// matched by API error code, never by text.
func workQueueRefusal(err error) bool {
	var apiErr *nats.APIError
	return errors.As(err, &apiErr) &&
		(apiErr.ErrorCode == jsErrWQMultipleUnfiltered || apiErr.ErrorCode == jsErrWQConsumerNotUnique)
}

const (
	jsErrWQMultipleUnfiltered nats.ErrorCode = 10099
	jsErrWQConsumerNotUnique  nats.ErrorCode = 10100
)

// The bounds on deleting the earlier build's capture durable; see retireLegacyCaptureDurable.
const (
	legacyDeleteAttempts = 4
	legacyDeleteBackoff  = 250 * time.Millisecond
)

// rebindWithBackoff re-attaches the reader to its durable consumer (recreating it if
// needed), retrying with capped exponential backoff until it succeeds or ctx is
// cancelled (shutdown). It never gives up on its own: a consumer the service is
// meant to be draining should be restored, not abandoned.
func (r *natsReader) rebindWithBackoff(ctx context.Context) error {
	backoff := rebindBackoffMin
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(backoff):
		}
		if err := r.bind(); err != nil {
			// A closing/draining connection means the service is shutting down (or the
			// broker went away): stop trying and let the caller unwind as EOF, rather
			// than looping forever — some readers stop by draining the connection
			// instead of cancelling this context (e.g. command-delivery).
			if errors.Is(err, nats.ErrConnectionClosed) || errors.Is(err, nats.ErrConnectionDraining) {
				return err
			}
			// The term ended underneath us. Re-attaching now is the thing UnbindTerm
			// exists to prevent, so stop and let the caller unwind as EOF — which is
			// what a term teardown wants its read loops to do anyway.
			if errors.Is(err, errReaderUnbound) {
				return err
			}
			log.Error().Err(err).Str("durable", r.durable).Msg("Re-bind of durable consumer failed; will retry")
			if backoff *= 2; backoff > rebindBackoffMax {
				backoff = rebindBackoffMax
			}
			continue
		}
		if r.ackFloor() {
			// Whatever is buffered came from the consumer that was just replaced.
			r.dropPending()
		}
		log.Info().Str("durable", r.durable).Msg("Re-bound durable consumer")
		return nil
	}
}

// ReadMessage returns the next message, blocking until one is available, the
// context is cancelled, or the subscription closes. Messages are fetched in
// batches (B1) and buffered, so most calls return from the buffer without a
// round trip. The message is NOT acked here (A3): its ack handle rides the
// returned envelope so the consumer can Ack only after durably handling it. A
// transient failure is retried by NOT acking, so AckWait paces redelivery (there
// is deliberately no Nak — see Message; the one exception is a reader built with
// ReaderWithReleaseOnPark giving up its buffer). On shutdown (ctx cancelled or
// subscription/connection closed) it returns io.EOF so the existing processor EOF
// handling applies.
//
// A capacity reader (ReaderWithCapacity) differs in three places, and only there: it
// fetches no more than its free slots and blocks while none is free; it stamps each
// message with the time its broker clock started (Message.AckDeadline); and it never
// hands out a buffered message whose AckWait has already run out.
func (r *natsReader) ReadMessage(ctx context.Context) (_ Message, err error) {
	// Enforce the one-goroutine contract stated on MessageReader.ReadMessage: refuse
	// an overlapping call rather than racing pending and consecutiveTimeouts, which
	// can hand the same message out twice or drop a whole fetched batch. See the
	// reading field for why this refuses instead of serializing.
	if !r.reading.CompareAndSwap(false, true) {
		// NOT through readError, deliberately. This call does not own the reader, so the
		// evidence in answered belongs to the read in flight; and a concurrent read is a
		// programming error that never clears on its own, so it must still run out the
		// pacer's budget rather than be excused by another read's broker answer.
		return Message{}, fmt.Errorf("%w: durable %q", ErrConcurrentRead, r.durable)
	}
	defer r.reading.Store(false)
	// A capacity reader that stops reading gives its buffered messages' slots back, on
	// every end-of-stream return rather than at each one: the messages stay unacked, so the
	// broker redelivers them, and slots held for messages nobody will hand out would only
	// starve whoever reads this reader next. A reader built with ReaderWithReleaseOnPark
	// also Naks them, so the redelivery is immediate rather than an AckWait away.
	if r.capacity != nil || r.releases() {
		defer func() {
			if errors.Is(err, io.EOF) {
				if r.releases() {
					r.releasePending()
				} else {
					r.dropPending()
				}
			}
		}()
	}
	for {
		if err := ctx.Err(); err != nil {
			return Message{}, io.EOF
		}
		// A different WAL writer mode must not fetch or pop a buffered member
		// while the store belongs to the other mode.
		if r.store && r.suffix == streams.DeviceEventsCapture && !r.nmgr.mqttView().writerModeReady() {
			select {
			case <-ctx.Done():
				return Message{}, io.EOF
			case <-time.After(termGatePoll):
			}
			continue
		}
		// Stay parked until the data plane is released (ADR-022 decision 3). A
		// cancelled context here means shutdown, which surfaces as EOF below.
		if r.gate != nil {
			if err := r.gate.WaitReady(ctx); err != nil {
				return Message{}, io.EOF
			}
		}
		// Park while this replica does not own the partition (ADR-070). This sits
		// BEFORE the pending pop deliberately: a term can end with up to a full fetch
		// batch already buffered here, and handing those out would be exactly the
		// single-writer violation the lease exists to prevent — the messages were
		// fetched under our ownership but would be applied, published and acked under
		// someone else's. Parking rather than returning EOF is explained on
		// ReaderWithTermGate.
		if r.held != nil && !r.held() {
			// A reader built with ReaderWithReleaseOnPark gives its buffer up at the first
			// poll of a park; the buffer is then empty, so later polls do nothing.
			if r.releases() && (len(r.pending) > 0 || r.future != nil) {
				r.releasePending()
			}
			select {
			case <-ctx.Done():
				return Message{}, io.EOF
			case <-time.After(termGatePoll):
			}
			continue
		}
		if len(r.pending) == 0 {
			r.noteDrained()
			sub := r.sub.Load()
			if sub == nil && r.store {
				// A store reader whose durable is missing (or not created yet): look for it
				// again every mqttStoreBindRetry, quietly. See storeLost.
				if r.storeRebind() {
					continue
				}
				select {
				case <-ctx.Done():
					return Message{}, io.EOF
				case <-time.After(mqttStoreBindRetry):
				}
				continue
			}
			if sub == nil && r.legacyUnconfirmed.Load() {
				// The start could not bind beside the earlier build's capture durable; keep
				// retrying (each bind deletes it again) until the broker lets this reader in.
				if rebindErr := r.rebindWithBackoff(ctx); rebindErr != nil {
					return Message{}, io.EOF
				}
				continue
			}
			if sub == nil {
				// UnbindTerm has run and BindTerm has not yet: we are between terms.
				// The gate above normally covers this, but the two are set by different
				// goroutines, so park here too rather than dereferencing nil.
				select {
				case <-ctx.Done():
					return Message{}, io.EOF
				case <-time.After(termGatePoll):
				}
				continue
			}
			// Park while any stream this reader can forward into refuses (backpressure.go).
			// BEFORE the fetch, and before a capacity slot is taken, because a fetched
			// message has already spent one of its MaxDeliver deliveries: fetching it only
			// to fail its onward publish would leave it unacked to spend another, and one
			// that spends them all is given up on as poison. Parked here, the backlog waits
			// in this stream, undelivered, and a parked reader holds no slot.
			if bp := r.downstreamRefusal(); bp != nil {
				r.noteBackpressureAnswer(bp)
				select {
				case <-ctx.Done():
					return Message{}, io.EOF
				case <-time.After(termGatePoll):
				}
				continue
			}
			batch := r.batchSize()
			var fetchedAt time.Time
			leftovers := 0
			if r.capacity != nil {
				// Fetch only what a worker can start (capacity.go). Blocking here is the
				// back-pressure: every slot is held by a message in a worker or in the buffer.
				n, ok := r.capacity.acquire(ctx, fetchBatch)
				if !ok {
					return Message{}, io.EOF
				}
				batch = n
				fetchedAt = time.Now()
				if p, _, perr := sub.Pending(); perr == nil && p > 0 {
					leftovers = p
				} else {
					r.leftoverSince = fetchedAt
				}
			}
			binding := r.recoveryBinding.Load()
			msgs, err, ok := r.takeAhead(sub)
			if !ok {
				msgs, err = sub.Fetch(batch, nats.MaxWait(fetchTimeout))
			}
			// Before the error is handed out, so the error the reconnect interrupted carries it.
			r.noteReconnect()
			if r.capacity != nil {
				r.holdFetched(msgs, batch, leftovers, fetchedAt)
			}
			if err != nil {
				if errors.Is(err, nats.ErrTimeout) {
					// An empty fetch. A run of them can also mean the consumer was
					// deleted without the next fetch surfacing an explicit error, so
					// periodically confirm it still exists and re-bind if it has gone.
					r.consecutiveTimeouts++
					if r.consecutiveTimeouts >= livenessProbeAfterTimeouts {
						r.consecutiveTimeouts = 0
						_, cerr := r.nmgr.js.ConsumerInfo(r.stream, r.durable)
						switch {
						case cerr == nil:
							// Only the consumer's leader answers this with success, so it is
							// proof the broker is serving this consumer, not just that a
							// socket is open (see answered).
							r.answered.Store(true)
						case errors.Is(cerr, nats.ErrConsumerNotFound) && r.store:
							r.storeLost(cerr)
						case errors.Is(cerr, nats.ErrConsumerNotFound):
							log.Warn().Str("durable", r.durable).Msg("Durable consumer missing on liveness probe; re-binding")
							if rebindErr := r.rebindWithBackoff(ctx); rebindErr != nil {
								return Message{}, io.EOF
							}
						}
					}
					continue
				}
				r.consecutiveTimeouts = 0
				if errors.Is(err, nats.ErrConnectionClosed) ||
					errors.Is(err, nats.ErrSubscriptionClosed) ||
					errors.Is(err, nats.ErrConnectionDraining) {
					return Message{}, io.EOF
				}
				// The durable consumer went away underneath us — e.g. an older pod's
				// Unsubscribe during a rolling update, or a broker restart. Re-bind to
				// it (recreating it if needed) with bounded backoff instead of
				// hot-spinning on a dead subscription. A cancelled context during the
				// backoff means shutdown, surfaced as EOF.
				//
				// Note the at-least-once cost: if the consumer was truly deleted, the
				// re-created consumer starts at DeliverAll and replays retained (up to
				// streamMaxAge) messages once. This happens on the FIRST rollout onto
				// this fix, because the terminating old-code pod still deletes the
				// durable it owned; from then on the durable survives and there is no
				// replay. A fresh bring-up (down+up) avoids the one-time transition
				// replay entirely.
				if isConsumerGone(err) && r.store {
					r.storeLost(err)
					continue
				}
				if isConsumerGone(err) {
					log.Warn().Err(err).Str("durable", r.durable).Msg("Durable consumer unavailable; re-binding")
					if rebindErr := r.rebindWithBackoff(ctx); rebindErr != nil {
						return Message{}, io.EOF
					}
					continue
				}
				// A fetch interrupted by a reconnect returns `disconnected during fetch` like the
				// one the disconnect interrupted; noteReconnect above has already told them apart.
				return Message{}, r.readError(err)
			}
			if len(msgs) == 0 {
				continue
			}
			r.answered.Store(true)
			r.consecutiveTimeouts = 0
			r.pendingGeneration = time.Time{}
			if r.tracksRecoverySource() {
				if binding == nil || binding.sub != sub {
					r.pending = msgs
					r.dropPending()
					continue
				}
				confirmed := confirmRecoveryGeneration(ctx, binding.generation, r.readStreamGeneration, func() {
					for _, msg := range msgs {
						_ = msg.InProgress()
					}
				})
				if !confirmed {
					// The stream or reader term may have ended. An old acknowledgement
					// must never address a recreated consumer with the same name.
					r.pending = msgs
					r.dropPending()
					if ctx.Err() != nil {
						return Message{}, io.EOF
					}
					if rebindErr := r.rebindWithBackoff(ctx); rebindErr != nil {
						return Message{}, io.EOF
					}
					continue
				}
				r.pendingGeneration = binding.generation
			}
			r.pending = msgs
			r.batchFresh = true
			// A Fetch can wait out its whole long-poll, so the term may have ended while it
			// did. Re-evaluate the gate before handing any of the batch out, rather than
			// handing out one message a full fetchTimeout after the gate closed.
			if r.held != nil {
				continue
			}
		}
		if r.batchFresh {
			r.batchFresh = false
			r.drainStart = time.Now()
			r.startAhead()
		}
		nm := r.pending[0]
		r.pending = r.pending[1:]
		var sl *slot
		if r.capacity != nil {
			sl = r.pendingSlots[0]
			r.pendingSlots = r.pendingSlots[1:]
			if !sl.handOut() {
				continue // its AckWait has run out: the broker is redelivering it
			}
		}
		seq, deliv, appended, pending := msgMeta(nm)
		// A direct copy of a device QoS 1 publish the fail-closed store holds: the store copy is
		// the one forwarded, so this one is acked and skipped.
		if r.carried != "" && r.nmgr.mqttView().carriedByStore(r.carried, nm.Header.Get(mqttGatewayHeader), seq) {
			r.skipHandOut(nm, sl)
			continue
		}
		var ack Acknowledger = natsAck{nm: nm}
		if r.ackFloor() {
			ack = floorAck{nm: nm, r: r, gen: r.ackGen.Load()}
		}
		// A reader the broker does not filter for hands out its own subjects only.
		if !r.store && r.forwards != "" && !r.forwardsSubject(nm.Subject) {
			r.dropForeign(nm, sl, seq)
			continue
		}
		msg := NewConsumedMessage(nm.Subject, nm.Data, deliv, natsHeaders(nm), ack)
		// A member split out of an event envelope arrives with the deliveries it already spent
		// and the coordinate it came from (HeaderRetry). Only inbound-events carries the header.
		if r.suffix == streams.InboundEvents {
			ApplyRetryHeader(&msg)
		}
		if r.store && !r.storeHandOut(nm, &msg, seq, appended) {
			r.skipHandOut(nm, sl)
			continue
		}
		msg.StreamSeq = seq
		msg.StreamGeneration = r.pendingGeneration
		msg.AppendTime = appended
		msg.NumPending = pending
		msg.slot = sl
		msg.origin = Origin{Suffix: r.suffix, Stream: r.stream, Consumer: r.durable, Seq: seq}
		return msg, nil
	}
}

// noteReconnect records, as a broker answer, a reconnect the client has completed since this
// reader last counted one. The reconnect is the broker answering: without counting it, an
// outage longer than the pacer's budget would end the process at the moment the broker came
// back, when a restart has nothing left to re-dial. The disconnect side of the same outage
// finds no new completed reconnect and carries no answer.
//
// 🔴 IT IS READ FROM THE CONNECTION, NOT FROM THE FETCH A RECONNECT INTERRUPTS. nats.go does
// interrupt a fetch in flight on every change of connection status, but a reconnect does not
// always land on one: the client holds its lock through the whole handshake, so a fetch whose
// own deadline runs out meanwhile ends empty and the next one starts already connected, and a
// fetch whose deadline and status change arrive together can take either. A reconnect missed
// that way left the outage's run open until the next liveness probe, and an error before the
// probe landed on a run longer than the budget.
//
// The count is sampled on both sides of the status, so the CONNECTED it reads belongs to the
// connection that count made: a count that moved under the status read is left for the next
// fetch, and a reconnect attempt that failed its handshake (it counts, but the client stays
// reconnecting) is never taken for an answer.
func (r *natsReader) noteReconnect() {
	if r.nmgr == nil || r.nmgr.nc == nil {
		return
	}
	nc := r.nmgr.nc
	before := nc.Stats().Reconnects
	if before == r.reconnectsSeen || !nc.IsConnected() || nc.Stats().Reconnects != before {
		return
	}
	r.reconnectsSeen = before
	r.answered.Store(true)
}

// brokerReadError is a non-EOF read error together with whether the broker had answered
// this reader since its previous one (core.BrokerContact). It changes nothing a caller
// sees: Error is the wrapped error's text and Unwrap returns it, so errors.Is and errors.As
// find what they found before.
type brokerReadError struct {
	err      error
	answered bool
}

func (e *brokerReadError) Error() string                    { return e.err.Error() }
func (e *brokerReadError) Unwrap() error                    { return e.err }
func (e *brokerReadError) AnsweredSincePreviousError() bool { return e.answered }

var _ core.BrokerContact = (*brokerReadError)(nil)

// readError hands out a non-EOF read error with the evidence gathered since the last one,
// and starts the next interval. Swap, not Load: the bit describes the interval BETWEEN two
// errors, so reading it must end that interval.
func (r *natsReader) readError(err error) error {
	r.lastErrorAt = time.Now()
	return &brokerReadError{err: err, answered: r.answered.Swap(false)}
}

// noteBackpressureAnswer counts a backpressure park as a broker answer when the gate's
// verdict rests on a measurement taken AFTER this reader's last error. A gate that is
// refusing on a fresh sample proves the broker answered the sampler's ConsumerInfo and
// StreamInfo, and a reader can sit parked behind it for as long as the backlog takes to
// drain — minutes — without fetching or probing anything itself. A stale gate proves
// nothing (it is stale BECAUSE the sampler is not being answered), and neither does a
// sample older than the last error.
func (r *natsReader) noteBackpressureAnswer(bp error) {
	var be *BackpressureError
	if errors.As(bp, &be) && !be.Stale && be.sampledAt.After(r.lastErrorAt) {
		r.answered.Store(true)
	}
}

// holdFetched gives each message a capacity reader just fetched a slot of its own, stamped
// with the time its broker clock started, and returns the slots the fetch did not fill.
//
// Fetch never returns more than it was asked for, so every result is covered by a slot
// acquired for it. The first min(leftovers, len(msgs)) results were already sitting in the
// subscription's buffer when this Fetch started — delivered to an EARLIER pull request that
// the client had stopped waiting on — so their clocks started no later than leftoverSince,
// and that is what they are stamped with. Stamping them with this request's time would
// credit them budget the broker is not giving them.
func (r *natsReader) holdFetched(msgs []*nats.Msg, acquired, leftovers int, fetchedAt time.Time) {
	r.capacity.put(acquired - len(msgs))
	since := r.leftoverSince
	if since.IsZero() {
		since = fetchedAt
	}
	for i := range msgs {
		stamp := fetchedAt
		if i < leftovers {
			stamp = since
		}
		r.pendingSlots = append(r.pendingSlots, r.capacity.hold(stamp))
	}
}

// releasePending Naks every buffered message and then drops the buffer (see
// ReaderWithReleaseOnPark). A Nak's error is ignored: a message whose Nak does not reach
// the broker is still unacked, and is redelivered once its AckWait runs out.
func (r *natsReader) releasePending() {
	for _, nm := range r.pending {
		_ = nm.Nak()
	}
	r.dropAhead(true)
	r.dropPending()
}

// dropPending discards a reader's buffered messages and returns any capacity slots they
// held. The messages are unacked, so the broker redelivers each once its AckWait runs out.
func (r *natsReader) dropPending() {
	for _, sl := range r.pendingSlots {
		sl.release()
	}
	r.pending = nil
	r.pendingSlots = nil
	// The request in flight and the batch's timing go with the buffer: they belong to the
	// same fetch position, and a new term or a replaced consumer starts over from it.
	r.dropAhead(false)
	r.batchFresh = false
	r.drainStart = time.Time{}
}

// SubscribeLive opens an ephemeral, tenant-scoped fan-out subscription over a
// suffix's live subject, for streaming events to a connected client (the
// GraphQL subscription bridge, ADR-037/ADR-039). Unlike NewReader's durable,
// load-balanced pull consumer, each SubscribeLive is its own core NATS
// subscription bound to a single tenant's subject ("{instance}.{tenant}.{suffix}"):
// every subscriber receives every message for its tenant (fan-out, not
// load-balanced), there are no acks, and there is no backlog replay — a client
// sees events from subscribe time onward. The subscription is torn down when ctx
// is cancelled (the client unsubscribed or the socket closed). A slow reader
// drops messages (bounded buffer) rather than stalling the pipeline.
func (nmgr *NatsManager) SubscribeLive(ctx context.Context, tenant string, suffix string) (<-chan Message, error) {
	nmgr.freezeStreamRouting()
	if err := nmgr.refuseUnroutedRead(suffix); err != nil {
		return nil, err
	}
	if err := nmgr.requireReader(suffix, streams.ReadLive); err != nil {
		return nil, err
	}
	// Validate the tenant before it becomes a subscription filter — the read-side
	// twin of the WriteMessages guard, and the higher-blast-radius one: a tenant of
	// "*"/">" here would subscribe across EVERY tenant's live feed, not just corrupt
	// one publish. Legitimate tenants (a verified JWT claim, grammar-checked at
	// creation) always pass; a malformed one is rejected rather than fanned in.
	if err := core.ValidateToken(tenant); err != nil {
		return nil, fmt.Errorf("messaging: refusing to subscribe to a subject for an invalid tenant: %w", err)
	}
	// A per-device suffix has no tenant-scoped subject to listen on: nothing
	// publishes there, so a live subscription would sit silent forever with no error
	// — the same silent class the per-device addressing exists to remove. Listen
	// across that tenant's devices instead.
	//
	// A sharded suffix publishes a tenant's messages on its group's subject, so the live
	// feed listens there too. An unplaced tenant is refused rather than handed a feed on
	// group 0's subject that would sit silent.
	//
	// A shared live hub resolves the placement once per Subscribe and pins it on ctx,
	// so the feed listens on exactly the group the hub compared against (see
	// pinnedLiveSuffix); without a pin the placement is resolved here.
	liveSuffix, pinned := pinnedLiveSuffix(ctx, tenant, suffix)
	var placeErr error
	if !pinned {
		liveSuffix, placeErr = nmgr.tenantSuffix(tenant, suffix)
	}
	if placeErr != nil {
		return nil, placeErr
	}
	subject := ScopedSubject(nmgr.Microservice.InstanceId, tenant, liveSuffix)
	if IsPerDeviceSuffix(suffix) {
		subject += ".*"
	}
	raw := make(chan *nats.Msg, liveBuffer)
	sub, err := nmgr.nc.ChanSubscribe(subject, raw)
	if err != nil {
		return nil, err
	}
	// 🔴 Confirmed with the server before this returns, because a live feed has no
	// replay to fall back on: a client sees events from subscribe time onward, there
	// are no acks and no gap detection, so an event missed in the window is
	// indistinguishable from one that never happened.
	//
	// This narrows the window to the earliest point the server can close it; it does
	// NOT create a happens-before edge with the client. graphql-ws has no "subscribed"
	// acknowledgement, so a console that opens a subscription and immediately issues a
	// mutation still races our handling of its ws frame, and can miss the event for its
	// own mutation. Closing that fully needs an ack in the protocol, which is a
	// separate change; what this removes is the part we were adding for free.
	//
	// The cost is one round trip per subscription open, which is a human-scale event.
	if err := ConfirmSubscribed(nmgr.nc); err != nil {
		_ = sub.Unsubscribe()
		return nil, err
	}
	out := make(chan Message)
	go func() {
		defer close(out)
		defer func() { _ = sub.Unsubscribe() }()
		for {
			select {
			case <-ctx.Done():
				return
			case nm, ok := <-raw:
				if !ok {
					return
				}
				// A live message is never acked (no acknowledger): it is a
				// fire-and-forget fan-out to the connected client, not a
				// durable-processing handoff. Headers are dropped (nil): the live
				// feed's consumer reads only the payload, so building a per-message
				// header map would be wasted work on the hot path. The one it keeps is the
				// envelope marker, without which an event envelope would read as a single
				// event it is not.
				var headers map[string]string
				if len(nm.Header) > 0 {
					if v := nm.Header.Get(eventenvelope.HeaderName); v != "" {
						headers = map[string]string{eventenvelope.HeaderName: v}
					}
				}
				msg := NewConsumedMessage(nm.Subject, nm.Data, 0, headers, nil)
				select {
				case out <- msg:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	log.Info().Str("subject", subject).Msg("Opened live NATS subscription")
	return out, nil
}

// skipHandOut acks a delivered message the reader does not hand out (a direct copy the
// fail-closed store carries, or a store copy of a publish the direct copy carries) and gives
// back its capacity slot. A failed ack only redelivers it, to be skipped again.
func (r *natsReader) skipHandOut(nm *nats.Msg, sl *slot) {
	if err := nm.Ack(); err != nil {
		log.Debug().Err(err).Str("durable", r.durable).Msg("Failed to ack a skipped message; it will be redelivered and skipped again")
	}
	if sl != nil {
		sl.release()
	}
	r.nmgr.mqttSkipped.Add(1)
}

// dropForeign acks and drops a message delivered to a reader the broker does not filter for,
// whose subject is not one the reader hands out (forwards): an entry stored under a subject
// outside the stream's own list. It is never handed to the caller. The first one a reader
// meets is logged at warn with its subject and sequence; every one is counted.
func (r *natsReader) dropForeign(nm *nats.Msg, sl *slot, seq uint64) {
	if err := nm.Ack(); err != nil {
		log.Debug().Err(err).Str("durable", r.durable).Msg("Failed to ack a dropped foreign message; it will be redelivered and dropped again")
	}
	if sl != nil {
		sl.release()
	}
	r.nmgr.metrics.foreignDroppedFor(r.stream, r.durable)
	if !r.foreignLogged {
		r.foreignLogged = true
		log.Warn().Str("stream", r.stream).Str("durable", r.durable).Str("subject", nm.Subject).Uint64("seq", seq).
			Msg("Dropped a message stored under a subject this stream does not capture; it was not forwarded")
	}
}

// natsHeaders flattens a delivered message's NATS headers into the transport-
// neutral map carried on the envelope (E15), or nil when there are none.
func natsHeaders(nm *nats.Msg) map[string]string {
	if len(nm.Header) == 0 {
		return nil
	}
	headers := make(map[string]string, len(nm.Header))
	for k := range nm.Header {
		headers[k] = nm.Header.Get(k)
	}
	return headers
}

// msgMeta returns the JetStream stream sequence, delivery-attempt count and
// append time of a consumed message, and how many messages the broker still had queued for the consumer
// when it delivered this one, in a single metadata parse (the reply subject is parsed once, not once per
// field). All four are zero when metadata is unavailable — a non-JetStream message — which callers treat as "no durable
// position / first delivery / no send time".
//
// The stream sequence is the durable, gapless position a checkpointing consumer
// records to dedup replays (ADR-051); a 0 never matches a real stream sequence, so
// a metadata-less message is treated by the DETECT consumer as unprocessable rather
// than as a valid checkpoint.
//
// The append time is the broker's own timestamp for when the message was written
// to the stream, which for the ingest capture stream is when the device published
// it — so it is the tenant's SEND time, and the clock a drain-admission gate must
// meter against rather than the time we got round to reading it (ADR-030 I4).
func msgMeta(nm *nats.Msg) (streamSeq uint64, numDelivered int, appendTime time.Time, numPending uint64) {
	md, err := nm.Metadata()
	if err != nil {
		return 0, 0, time.Time{}, 0
	}
	return md.Sequence.Stream, int(md.NumDelivered), md.Timestamp, md.NumPending
}

// HandleResponse logs the result of a read operation.
func (r *natsReader) HandleResponse(err error) {
	if err != nil {
		log.Error().Err(err).Str("suffix", r.suffix).Msg("nats read operation failed")
	} else if log.Debug().Enabled() {
		log.Debug().Str("suffix", r.suffix).Msg("nats read operation successful")
	}
}

// Backlog reports this reader's durable consumer's UNDELIVERED count (pending) and
// DELIVERED-BUT-UNACKED count (ackPending) from the broker's ConsumerInfo — the authoritative
// "is anyone still working the tail?" signal. Both zero means the durable is fully drained:
// nothing waits on the stream AND nothing is in flight at any consumer instance. It is the
// positive "caught up to the live tail" evidence a wall-clock idle-advance requires before it
// may fire a silent-series timer (ADR-051 slice 4c) — inferring caught-up from a quiet read
// loop is unsound, because the loop is ALSO quiet during a broker outage or a consumer re-bind
// while a backlog piles up. ackPending additionally exposes messages a PEER consumer took
// during a rolling-update overlap (invisible to pending), narrowing the split-brain window
// before the Slice-6 singleton deploy closes it. An error (broker unreachable, consumer gone)
// is surfaced so the caller fails safe. It queries ConsumerInfo directly and touches none of
// the read-loop goroutine's mutable state (stream and durable are immutable after creation),
// so it is safe to call concurrently with the read loop's Fetch. (pending also backs the
// Slice-8 consumer-lag operations gauge.)
func (r *natsReader) Backlog(ctx context.Context) (pending, ackPending uint64, err error) {
	ci, err := r.nmgr.js.ConsumerInfo(r.stream, r.durable, nats.Context(ctx))
	if err != nil {
		return 0, 0, err
	}
	return ci.NumPending, uint64(ci.NumAckPending), nil
}

// DeliveredThrough reports the highest stream sequence this reader's durable consumer has handed
// to any consumer instance, from the broker's ConsumerInfo. A consumer that checkpoints behind
// its own ack floor reads it at the start of a replay to tell the part of the stream an earlier
// instance may already have acted on (at or below it) from the part no instance was ever given
// (above it). It is an upper bound on what was acted on, not a record of it: a fetch hands out a
// batch, and a message delivered just before a crash may never have been applied.
//
// A durable that does not exist has delivered nothing, so that is 0 and no error. A durable that
// is created afresh starts at the start position its creator gave it, and the broker reports the
// sequence before that start as delivered. Like Backlog it touches no read-loop state and is safe
// to call concurrently with Fetch.
func (r *natsReader) DeliveredThrough(ctx context.Context) (uint64, error) {
	ci, err := r.nmgr.js.ConsumerInfo(r.stream, r.durable, nats.Context(ctx))
	if errors.Is(err, nats.ErrConsumerNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return ci.Delivered.Stream, nil
}

// ----------------
// Lifecycle
// ----------------

// Initialize component.
func (nmgr *NatsManager) Initialize(ctx context.Context) error {
	return nmgr.lifecycle.Initialize(ctx)
}

// connectionEventHandlers logs the client's connection lifecycle.
//
// Without these, a broker outage is COMPLETELY SILENT on the client side. The
// options above are MaxReconnects(-1) and RetryOnFailedConnect(true) — deliberate,
// and right, because a service that dies when the broker blinks is worse than one
// that waits — but their combined effect is that the library absorbs every
// disconnect, retries forever, and says nothing. A service can sit unable to
// publish for an hour while its logs show only the silence of a service with
// nothing to do, which are indistinguishable.
//
// That gap widens with ADR-020 A0 rather than closing: the point of a 3-node
// cluster is to survive losing a node, and surviving it means clients disconnect
// and reconnect somewhere else. Those are the events that say whether failover
// happened at all, how long it took, and — via ConnectedUrl — whether the client
// actually landed on a different server or is looping against the same one.
//
// Logs, not metrics, and deliberately: what makes these useful is the WHICH and
// the WHY (which server, which error), and a counter cannot carry either. The
// broker-side counterpart is the prometheus-nats-exporter (nats_prom_exporter),
// which reports the same events from the server's view; a disconnect visible in
// one and not the other localizes the fault to the network between them.
//
// A server that STOPS ANSWERING closes nothing, so none of these handlers fires for it
// until the client gives the connection up on its own. That is what
// BrokerLivenessOptions bounds, and why every connection carries those options too:
// without them a lost node's clients stayed CONNECTED, and silent, for minutes.
//
// requested is the connection's closeRequested flag; see that field.
func (nmgr *NatsManager) connectionEventHandlers(requested *atomic.Bool) []nats.Option {
	area := nmgr.Microservice.FunctionalArea
	const consequence = "Publishes are buffered up to the client's pending limit and then fail; " +
		"consumers stop receiving until the connection is restored"
	return []nats.Option{
		// The error is NON-nil for everything that actually loses a broker — io.EOF,
		// connection reset, a stale connection — and nil only when the client itself
		// closed. Lame-duck is NOT the nil case: the server announces it, then closes
		// the socket, and the read loop surfaces io.EOF like any other drop. (An
		// earlier version of this comment had that backwards.) Logged at warn either
		// way: the client is not connected, which is the fact that matters.
		//
		// A connection that died WITHOUT being closed is told apart, counted and given
		// a message of its own, because it is the trace of a lost node that Kubernetes
		// may never report. The stall closer's flag is taken first: a stale ping that
		// wins the race to give up a connection a stalled write had already closed is
		// still that write's doing.
		nats.DisconnectErrHandler(func(nc *nats.Conn, err error) {
			rec := log.Warn().Str("area", area).Err(SanitizeNATSError(err)).Str("server", redactedNatsURL(nmgr.lastConnectedServer()))
			switch {
			case nmgr.writeStalled.Swap(false):
				nmgr.metrics.countDeadConnection(deadByWrite)
				rec.Msg(fmt.Sprintf("Disconnected from NATS: a write to the server made no progress for %s, "+
					"so the connection had died without being closed (a lost or restarted node, a network "+
					"partition, or a server that stopped reading). Reconnecting. %s",
					BrokerWriteTimeout, consequence))
			case errors.Is(err, nats.ErrStaleConnection):
				nmgr.metrics.countDeadConnection(deadByPing)
				rec.Msg(fmt.Sprintf("Disconnected from NATS: the server left %d pings sent %s apart "+
					"unanswered, so the connection had died without being closed (a lost or restarted node, "+
					"a network partition, or a server that stopped reading). Reconnecting. %s",
					BrokerMaxPingsOutstanding, BrokerPingInterval, consequence))
			default:
				rec.Msg("Disconnected from NATS; retrying until the outage limit. " +
					consequence)
			}
		}),
		// The recovery, and the one that carries the interesting datum: which server
		// the client came back on. In a clustered broker a reconnect to a DIFFERENT
		// URL is failover working; repeated reconnects to the SAME one are a flapping
		// server rather than a node loss, and the two want opposite responses.
		// The FIRST successful connect does not come through ReconnectHandler.
		//
		// Under RetryOnFailedConnect the client fires ConnectedCB for the initial
		// attach and ReconnectedCB only afterwards — so without this handler, a
		// service that starts while the broker is down logs nothing at all when the
		// broker finally arrives. That is precisely the silence these handlers exist
		// to end, in the one case (a cold start of the whole instance, where NATS and
		// the services race) that A0's own rollout makes routine.
		nats.ConnectHandler(func(nc *nats.Conn) {
			nmgr.writeStalled.Store(false) // see writeStalled
			nmgr.connectedServer.Store(nc.ConnectedUrl())
			log.Info().Str("area", area).Str("server", redactedNatsURL(nc.ConnectedUrl())).
				Msg("Connected to NATS")
		}),
		nats.ReconnectHandler(func(nc *nats.Conn) {
			nmgr.writeStalled.Store(false) // see writeStalled
			nmgr.connectedServer.Store(nc.ConnectedUrl())
			nmgr.aff().noteReconnect()
			nmgr.runReconnectHooks()
			log.Info().Str("area", area).Str("server", redactedNatsURL(nc.ConnectedUrl())).
				Msg("Reconnected to NATS. Durable consumers resume from their last ack; " +
					"anything the client had buffered while disconnected has been flushed")
		}),
		// Terminal. Unlimited reconnects do not make this unreachable: besides an
		// explicit Close, the client ABORTS the retry loop on a repeated
		// authorization error (nats.go sets `ar` on the second identical auth
		// failure unless IgnoreAuthErrorAbort), and an unparsed server -ERR closes
		// outright. A rotated or revoked broker credential is therefore an ordinary
		// route here, not an exotic one.
		//
		// When it was not asked for, it is logged at ERROR and it marks the process
		// NOT LIVE: the connection will not come back on its own, every publish and
		// subscription on it is dead, and nothing inside the process can fix that. A
		// restart can — it re-reads the mounted credential and dials again — so /healthz
		// now fails and the kubelet does it. If the credential is still wrong, the
		// restart fails its startup the same way, and a revoked credential shows up as a
		// visible crash loop rather than a Ready pod that does nothing. It is the one
		// connection event that is not self-healing, which is exactly why it must not
		// share a level with the two above.
		//
		// It marks liveness rather than calling FailNow on purpose: the remedy is a
		// restart that re-reads the credential, and a credential that is still wrong
		// should surface as the kubelet's visible crash loop — the process knows only
		// that it cannot recover, not that it must go this instant.
		nats.ClosedHandler(func(nc *nats.Conn) {
			if requested.Load() {
				log.Info().Str("area", area).Msg("NATS connection closed during shutdown")
				return
			}
			cause := SanitizeNATSError(nc.LastError())
			if cause == nil {
				cause = errors.New("the client reported no error")
			}
			log.Error().Str("area", area).Err(cause).
				Msg("NATS connection CLOSED permanently and NOT as part of a shutdown; it will not " +
					"reconnect. This service is now mute: no publishes, no deliveries, and no " +
					"further retries. Liveness now fails, so Kubernetes restarts the pod and it " +
					"re-reads its broker credential")
			nmgr.Microservice.MarkNotLive(fmt.Errorf(
				"NATS connection closed permanently and not by this process: %w", cause))
		}),
	}
}

// lastConnectedServer returns the broker URL last known to be connected, or the
// first configured URL if none has been observed yet.
func (nmgr *NatsManager) lastConnectedServer() string {
	if v, ok := nmgr.connectedServer.Load().(string); ok && v != "" {
		return v
	}
	first, _, _ := strings.Cut(nmgr.NatsUrl(), ",")
	return first
}

// Both APP connections use the same service login, TLS trust, inbox grant
// and boot identity. Only the main one drives cache and affinity hooks.
func (nmgr *NatsManager) appOptions() ([]nats.Option, *tls.Config, error) {
	natscfg := nmgr.Microservice.InstanceConfiguration.Infrastructure.Nats
	name := nmgr.Microservice.FunctionalArea
	if id := nmgr.Microservice.BrokerBootID; id != "" {
		name += "/" + id
	}
	opts := []nats.Option{
		nats.Name(name),
		nats.MaxReconnects(-1),
		nats.RetryOnFailedConnect(true),
		// The area's own reply-inbox prefix: the broker lets this login subscribe to
		// "_INBOX_<area>.>" and no other inbox (see InboxPrefix).
		nats.CustomInboxPrefix(InboxPrefix(nmgr.Microservice.FunctionalArea)),
	}
	// A qualified publisher must stay on the configured instance Service,
	// including reconnects. Never follow a server-advertised external URL.
	if nmgr.Microservice.BrokerBootID != "" && os.Getenv("DC_OWNER_POD_NAME") != "" {
		opts = append(opts, nats.IgnoreDiscoveredServers())
	}
	// When the broker terminates TLS (ADR-025) every client must dial over TLS or
	// the handshake on the TLS-required port fails; verify the server against the
	// CA threaded into the instance config.
	serverName := natscfg.Hostname
	if strings.ContainsAny(serverName, "@,") {
		// Let NATS verify each parsed hostname without including URL userinfo in TLS errors.
		serverName = ""
	}
	tlsConfig, err := natscfg.TLSConfig(serverName)
	if err != nil {
		return nil, nil, err
	}
	if tlsConfig != nil {
		opts = append(opts, nats.Secure(tlsConfig))
	}
	// Present the shared service credential once broker auth is enabled (ADR-025);
	// internal services are exempt from the device callout via auth_users, so this
	// static login is what places them in the APP account with full permissions.
	if natscfg.Auth.User != "" {
		opts = append(opts, nats.UserInfo(natscfg.Auth.User, natscfg.Auth.Password))
	}
	return opts, tlsConfig, nil
}

// ExecuteInitialize connects to NATS and obtains a JetStream context.
func (nmgr *NatsManager) ExecuteInitialize(ctx context.Context) error {
	// Two services (lwm2m-ingest, sparkplug-ingest) build their writers on the initialize
	// path, after the dial and before Start, so provisioning there runs under this
	// context; ExecuteStart replaces it (see opContext).
	nmgr.setRunContext(ctx)
	brokerURLs := nmgr.NatsUrl()
	natscfg := nmgr.Microservice.InstanceConfiguration.Infrastructure.Nats
	// Fail closed on a fetch setting the readers could not honour, before anything dials:
	// the hold budget is judged against the acknowledgement window, which only this
	// package knows.
	if err := natscfg.Fetch.ValidateAgainst(nmgr.ackWait()); err != nil {
		return err
	}
	opts, tlsConfig, err := nmgr.appOptions()
	if err != nil {
		return err
	}
	// Before the handlers: these bound how long a connection that died without being
	// closed stays in use, which is what makes the disconnect handler fire for one at all.
	opts = append(opts, BrokerLivenessOptions(nmgr.Microservice.FunctionalArea,
		func() { nmgr.writeStalled.Store(true) })...)
	requested := new(atomic.Bool)
	opts = append(opts, nmgr.connectionEventHandlers(requested)...)
	// nats.go keeps nothing of a dial that fails before the handshake — LastError is nil
	// for a name that does not resolve, a refused port or a dial that times out, which
	// are exactly what an unreachable broker produces — and reports each failed retry
	// only to this callback. Kept so that a failed initialize can say WHY.
	lastDialErr := new(atomic.Pointer[error])
	opts = append(opts, nats.ReconnectErrHandler(func(_ *nats.Conn, err error) {
		if err != nil {
			lastDialErr.Store(&err)
		}
	}))
	watch := nmgr.publisherWatch("main", requested)
	nc, err := nats.Connect(brokerURLs, append(opts, watch.option)...)
	if err != nil {
		return SanitizeNATSError(err)
	}
	// 🔴 nats.Connect HAS NOT NECESSARILY CONNECTED YET.
	//
	// RetryOnFailedConnect(true) — set above so a service starting before the
	// broker keeps trying instead of crashlooping — makes Connect return a non-nil
	// conn and a NIL ERROR while it is still dialling. The conn is usable in the
	// sense that publishes queue, so nothing here fails; what breaks is everything
	// that reads CONNECTION-DERIVED state, because nats.go returns the zero value
	// for all of it unless the status is CONNECTED.
	//
	// That is not a theoretical hazard. It has now bitten twice:
	//
	//   - brokerIsClustered() cached "not clustered" from a still-dialling
	//     connection, which clamped every replica factor to 1 on a healthy HA
	//     cluster (fixed by reading it live, but the root cause was here);
	//   - KeyValueStore fails outright, because js.KeyValue consults
	//     ConnectedServerVersion() — empty unless CONNECTED — and reports
	//     "nats: key-value requires at least server version 2.6.2" against a
	//     2.14 server. Observed on a live cluster: device-management crashlooped
	//     every restart with an error blaming the server's version.
	//
	// The second one is the reason this waits rather than each call site guarding
	// itself. Making initialization mean "connected" fixes both, and every future
	// reader of connection state, in one place — and it makes the log line below
	// true.
	//
	// 🔴 SO RUNNING OUT OF THE WAIT IS A FAILED INITIALIZE, NOT A DEGRADED ONE. An
	// earlier version logged a warning here and carried on, on the theory that the
	// broker might still arrive. What it actually did was report SUCCESS for a
	// service with no broker: it built a JetStream context on the still-dialling
	// connection, logged "Verified connectivity", and returned nil. From there the
	// service either died a little later with an error about something else (the
	// KV version error above, for any service that makes a bucket during startup)
	// or came up and served while unable to publish or receive anything.
	//
	// A late broker is still tolerated — that is what the wait is for, and why it is
	// generous. Past it, the process exits non-zero naming the broker it could not
	// reach, and the pod restart that follows is the retry: a crash loop whose log
	// says "broker unreachable" is the honest report of an unreachable broker.
	if err := waitForConnected(ctx, nc, nmgr.connectWaitOrDefault()); err != nil {
		// Close what was dialled either way, so nats.go's background retry stops with
		// the failed initialize instead of outliving it.
		closeConn(nc, requested)
		// A CANCELLATION IS NOT A TIMEOUT: the caller has stopped wanting this service,
		// which says nothing about the broker. It keeps its own error, so a shutdown
		// during startup is not reported as an unreachable broker.
		if ctx.Err() != nil {
			return err
		}
		// A handshake or authorization failure is on LastError; a dial failure only
		// ever reached the retry callback.
		last := nc.LastError()
		if p := lastDialErr.Load(); last == nil && p != nil {
			last = *p
		}
		if last != nil {
			err = fmt.Errorf("%w (last connection error: %w)", err, SanitizeNATSError(last))
		}
		return fmt.Errorf("%w: %s: %w", ErrBrokerUnreachable, natsBrokerAddresses(brokerURLs), err)
	}
	watch.attach(nc)
	js, err := nc.JetStream()
	if err != nil {
		closeConn(nc, requested)
		return SanitizeNATSError(err)
	}
	nmgr.nc = nc
	nmgr.closeRequested = requested
	nmgr.js = js
	nmgr.connectedServer.Store(nc.ConnectedUrl())
	// Read the topology now, while the connection is known to be up, so the replica clamp has
	// an observation before anything creates a stream or bucket. Without it, a connection that
	// drops between here and the first create (user-management's identity buckets are made on
	// a connection of their own, and the administrator's KV pass has no retry) would leave the
	// clamp with nothing observed, and it would ask a single-server broker for the configured
	// count and be refused.
	url := nmgr.lastConnectedServer()
	nmgr.replicaClampClustering()
	log.Info().Str("url", redactedNatsURL(url)).Msg("Verified connectivity to NATS")
	// The identity account, for the one service that holds its login. Dialled after the main
	// connection so a broker that is merely slow fails here with the same named error, and closed
	// with it if this fails: a service that cannot reach the account it is configured to use
	// does not start.
	if err := nmgr.initializeIdentity(ctx, tlsConfig); err != nil {
		closeConn(nc, requested)
		nmgr.nc, nmgr.js = nil, nil
		return err
	}
	return nil
}

// ErrBrokerUnreachable is what Initialize returns when the broker never answered
// within the connection wait. The service cannot do its job without one, so it does
// not start; the error names the address it was trying.
var ErrBrokerUnreachable = errors.New("messaging: the NATS broker was not reachable before " +
	"the startup connection wait ran out; this service cannot start without it")

// connectWaitTimeout bounds how long initialization waits for the connection to
// actually be established, after which Initialize fails with ErrBrokerUnreachable.
// Generous, because the thing being waited on is a broker that may still be
// starting — a cold start of the whole instance, or a rollout of the NATS
// StatefulSet alongside the Deployments. It matches the roughly one minute core.RetryInfraConnect
// allows the relational database, which is initialized first: when the database answers
// (or refuses) promptly, the two together stay inside the chart's default startup probe
// allowance (5s x 30), so a process that is going to fail on its broker says so itself
// before the kubelet kills it for silence. (A database whose every attempt runs out its
// 5s dial timeout can take longer than that on its own; the probe then wins either way.)
//
// It is deliberately not a setting. The startup probe bounds the whole initialization
// anyway, so a longer wait would only be cut short by the kubelet, and a failed wait is
// not fatal to the instance: the pod restart is the next attempt. A broker that is away
// for longer costs restarts, under the kubelet's backoff, not a service that never comes
// back.
const connectWaitTimeout = 60 * time.Second

// connectWaitOrDefault is the connection wait this manager uses: connectWaitTimeout,
// unless a test has set a shorter one.
func (nmgr *NatsManager) connectWaitOrDefault() time.Duration {
	if nmgr.connectWait > 0 {
		return nmgr.connectWait
	}
	return connectWaitTimeout
}

// waitForConnected blocks until the connection reports CONNECTED, the timeout
// elapses, or ctx is cancelled. It polls rather than using a handler because the
// connection may ALREADY be connected by the time we get here — the common case —
// and a handler-based wait would miss the event that already happened.
// Startup close handlers report permanent failure immediately. Waiting until
// the original deadline keeps a close from advancing the kubelet's backoff.
//
// The poll sleeps in a select rather than a time.Sleep, which is the whole of what
// makes ctx observable here: a bare sleep would still have to run out its 100ms and,
// worse, would keep going round for the remainder of the wait. Cancellation is checked
// before the first IsConnected too, so an already-cancelled caller never waits at all.
func waitForConnected(ctx context.Context, nc *nats.Conn, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("still %s when the wait was cancelled: %w", nc.Status(), err)
		}
		if nc.IsConnected() {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("still %s after %s", nc.Status(), timeout)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("still %s when the wait was cancelled: %w", nc.Status(), ctx.Err())
		case <-ticker.C:
		}
	}
}

// Start component.
func (nmgr *NatsManager) Start(ctx context.Context) error {
	return nmgr.lifecycle.Start(ctx)
}

// ExecuteStart instantiates the service's readers/writers via oncreate, starts the
// max-delivery recorder over those readers (recorder.go), then starts the
// stream-utilization sampler over the streams they ensured.
//
// The sampler's context is derived from the START context, so cancelling the root
// context ends the sampler without anything else having to ask — which is what E10
// says a long-running loop started by a lifecycle transition should do, and what the
// signalling channel this replaced could not do.
func (nmgr *NatsManager) ExecuteStart(ctx context.Context) error {
	// Hand the caller's context to the provisioning oncreate triggers (see opContext). It
	// stays set after oncreate returns, for constructors called later, and ExecuteStop
	// cancels it.
	nmgr.setRunContext(ctx)
	nmgr.finalRepairs = nil // Each OnCreate binds its own processors.
	if err := nmgr.oncreate(nmgr); err != nil {
		return err
	}
	// The max-delivery recorder follows the readers oncreate just built, so it starts after
	// them; see recorder.go for why a manager with readers and no recorder refuses to start.
	if err := nmgr.startRecorder(ctx); err != nil {
		return err
	}
	// Guard against starting a second sampler if Start is ever retried without an
	// intervening Stop (a real Starter.Postprocess failure): a nil samplerCancel means
	// none is running. ExecuteStop nils it back out.
	if nmgr.samplerCancel == nil {
		sctx, cancel := context.WithCancel(ctx)
		nmgr.samplerCancel = cancel
		nmgr.samplerWg.Add(1)
		go nmgr.runStreamMetrics(sctx)
		if g := nmgr.metrics.captureGap; g != nil && g.stream != "" {
			nmgr.samplerWg.Add(1)
			go func() {
				defer nmgr.samplerWg.Done()
				g.run(sctx, nmgr)
			}()
		}
	}
	// Leader affinity starts with the sampler, after oncreate: its census answers name the
	// durables the readers just built, and its loop dials for the writers just built.
	nmgr.aff().start(ctx)
	log.Info().Msg("NATS component creation completed successfully.")
	return nil
}

// Stop component.
func (nmgr *NatsManager) Stop(ctx context.Context) error {
	return nmgr.lifecycle.Stop(ctx)
}

// ExecuteStop stops the metrics sampler and the max-delivery recorder, unsubscribes
// readers, drains the connection and WAITS for the drain to finish, so the connection is closed when it returns. The
// sampler is stopped first (before Drain) so it is not mid-StreamInfo when the
// connection closes. See drainAndWait for the wait and its bound.
//
// 🔴 THAT ORDERING IS WHY THE JOIN HAS TO BE BOUNDED. Waiting for the sampler comes
// BEFORE every reader unsubscribe and before the drain, so however long the join
// takes is time no reader spends unsubscribing. The sampler is a straight-line run of
// StreamInfo calls over every stream and bucket this service tracks, and against a
// broker that has stopped answering each of those is a full JetStream request wait —
// so a service tracking a dozen of them could spend the entire termination grace
// period here and be SIGKILLed before reaching the clean shutdown this ordering
// exists to produce.
//
// ctx bounds it, and two separate things observe the cancellation:
//
//   - samplerCancel ends the sampler's own context, which is threaded into the
//     StreamInfo calls, so a request in flight is aborted rather than waited out;
//   - the select below, so that even a sampler which somehow does not return still
//     cannot hold the stop past the caller's deadline. The capture-gap sampler's
//     optional checkpoint writes are fenced and its lease expires if release fails.
func (nmgr *NatsManager) ExecuteStop(ctx context.Context) error {
	nmgr.endRunContext()
	if nmgr.samplerCancel != nil {
		nmgr.samplerCancel()
		joined := make(chan struct{})
		go func() {
			nmgr.samplerWg.Wait()
			close(joined)
		}()
		select {
		case <-joined:
		case <-ctx.Done():
			log.Warn().Err(ctx.Err()).Msg("Stream-metrics sampler did not stop within the shutdown budget; " +
				"continuing with reader shutdown rather than holding the whole teardown for it.")
		}
		nmgr.samplerCancel = nil
	}
	// The affinity loop is joined the same bounded way; its leader connections stay open
	// until the manager's own connection has drained (closeConns below).
	nmgr.aff().stop(ctx)
	// The recorder is joined the same bounded way, and before the reader unsubscribes: it
	// may be mid-letter, and the letter is worth more than the few seconds.
	nmgr.stopRecorder(ctx)
	// A connection that is already closed has no subscriptions left to release, and
	// every Unsubscribe on it fails. That is the ordinary state of a stop that follows
	// an unrequested close — the kubelet stopping the container whose liveness failed —
	// so logging each of those at ERROR would bury the one ERROR that says why, on every
	// cycle of a crash loop. Expect this debug path on every such cycle: by the time the
	// stop runs, that close's ClosedHandler has latched MarkNotLive (or is queued to, and
	// drainAndWait leaves closeRequested alone so it still does).
	readers := nmgr.readersSnapshot()
	if nmgr.nc != nil && nmgr.nc.IsClosed() {
		log.Debug().Int("readers", len(readers)).
			Msg("NATS connection is already closed; no reader subscriptions to release.")
	} else {
		log.Info().Msg("Shutting down NATS readers.")
		nmgr.streamMu.Lock()
		readers = append(readers, nmgr.storeReaders...)
		nmgr.streamMu.Unlock()
		for _, r := range readers {
			// A bound subscription's Unsubscribe does NOT delete the durable (that is the
			// whole point of the Bind attach), so this releases local interest without
			// disturbing the consumer other replicas share.
			if s := r.sub.Load(); s != nil {
				if err := s.Unsubscribe(); err != nil {
					log.Error().Err(err).Str("suffix", r.suffix).Msg("Error unsubscribing NATS reader.")
				}
			}
		}
	}
	// Follow-up deletes need the live connection, so flush before draining it; ctx
	// bounds the deletes and the join of any follow-up already running.
	nmgr.flushCacheFollowUps(ctx)
	if nmgr.nc != nil {
		drainAndWait(ctx, nmgr.nc, nmgr.closeRequested)
	}
	nmgr.closeDevicePublisher(ctx)
	nmgr.aff().closeConns(ctx)
	nmgr.closeIdentity()
	return nil
}

// closeReserve is the part of the stop budget drainAndWait leaves unspent when the
// budget ends the wait: room for the Close that follows to flush the outbound buffer,
// and for the components that stop after NATS (the database, the probe server) before
// the teardown's own deadline abandons the stop. It is clamped to a quarter of what
// remains, so a small budget still spends most of itself on the drain.
const closeReserve = time.Second

// drainAndWait drains nc and waits until it has closed, bounded by ctx.
//
// 🔴 nats.Conn.Drain IS ASYNCHRONOUS. It moves the connection to DRAINING_SUBS, starts
// a goroutine that drains each subscription, flushes and closes, and returns at once.
// This used to return straight after it, and the Close in ExecuteTerminate — a few
// near-no-op steps later — cut the drain off: messages already queued on a live async
// subscription were never delivered, and the flush that confirms the server received
// the last publishes and acks never ran. Waiting is what makes the drain real.
//
// The wait is on the CONNECTION, not on anything the manager built: a CLOSED status
// listener registered before Drain. That makes it independent of how the manager was
// constructed or which handlers the connection carries, and a listener registered
// before the call cannot miss a close the call causes.
//
// The bound is ctx less closeReserve. With no deadline — tests — the library bounds the
// drain itself (DrainTimeout, 30s by default, then a 5s flush), which is deliberately
// NOT set from the teardown budget here: ctx already is the remaining budget, measured
// at the moment the stop actually reached NATS, and a number fixed at connect time
// would be a second copy of it that is wrong by however long the earlier stops took.
//
// When the budget ends the wait, the connection is closed here, inline. Close flushes
// the outbound buffer, and doing that inside the budget is the point: the alternative
// is leaving it to ExecuteTerminate, which the teardown may never reach.
//
// ⚠️ That inline Close races the library's drain goroutine, which is still waiting on
// its subscriptions. Close ends that wait, and the goroutine then moves the status to
// DRAINING_PUBS over CLOSED, tries its flush against the closed socket and closes a
// second time. So on THIS path only, IsClosed can read false for a few seconds after
// Stop returns. Nothing depends on it — the socket is gone — and the path is taken only
// when the budget ran out.
func drainAndWait(ctx context.Context, nc *nats.Conn, requested *atomic.Bool) {
	// Already dead — the normal case when an unrequested close is what brought the
	// process down. Its ERROR has been logged, or is about to be: this returns BEFORE
	// closeRequested is set, because the ClosedHandler for that close may still be queued
	// on the client's callback goroutine, and it reads the flag when it runs. Setting it
	// here would relabel the close that actually happened as this stop's, and that
	// handler would then skip MarkNotLive.
	if nc.IsClosed() {
		log.Debug().Msg("NATS connection was already closed; nothing to drain.")
		return
	}
	// An already-spent budget has nothing to drain with: the sampler join can use all
	// of a short one. Close flushes what is buffered, which is the part still owed.
	if ctx.Err() != nil {
		log.Warn().Err(ctx.Err()).Msg("No shutdown budget left to drain the NATS connection; closing it.")
		closeConn(nc, requested)
		return
	}

	closed := nc.StatusChanged(nats.CLOSED)
	defer nc.RemoveStatusListener(closed)

	// Before Drain, which is what fires the ClosedHandler.
	if requested != nil {
		requested.Store(true)
	}
	switch err := nc.Drain(); {
	case errors.Is(err, nats.ErrConnectionClosed):
		// Closed in the instant between the IsClosed check above and here. The flag
		// already reads requested, so that close's handler logs it as a shutdown; the
		// window is a few instructions wide and the process is exiting either way.
		log.Debug().Msg("NATS connection was already closed; nothing to drain.")
		return
	case errors.Is(err, nats.ErrConnectionReconnecting):
		// Drain has closed it synchronously: a connection that is (re)connecting has
		// nothing in flight to drain. The ordinary case for a pod stopping while the
		// broker rolls, so it is not an error.
		log.Info().Msg("NATS connection was reconnecting when the stop began; closed without a drain.")
		return
	case err != nil:
		log.Error().Err(err).Msg("Error draining NATS connection; closing it.")
		closeConn(nc, requested)
		return
	}

	waitCtx := ctx
	if deadline, ok := ctx.Deadline(); ok {
		reserve := min(closeReserve, time.Until(deadline)/4)
		var cancel context.CancelFunc
		waitCtx, cancel = context.WithDeadline(ctx, deadline.Add(-reserve))
		defer cancel()
	}
	select {
	case <-closed:
		log.Info().Msg("NATS connection drained and closed.")
	case <-waitCtx.Done():
		log.Warn().Err(waitCtx.Err()).Int("subscriptionsStillDraining", nc.NumSubscriptions()).
			Msg("NATS drain did not finish within the shutdown budget; closing the connection now. " +
				"Messages still queued on the remaining subscriptions are not delivered.")
		closeConn(nc, requested)
	}
}

// closeConn closes nmgr.nc as a close this manager asked for. See closeConn (the
// function) — this is the same thing for the published connection.
func (nmgr *NatsManager) closeConn() {
	closeConn(nmgr.nc, nmgr.closeRequested)
}

// closeConn is the one way this package closes a connection it owns: it records that
// the close was requested and THEN closes, so the ClosedHandler — which reads the flag
// when it runs — classifies it as orderly and does not trip liveness. A call site that
// closed without it would restart the pod on its way out. requested may be nil for a
// connection that carries no ClosedHandler of ours.
func closeConn(nc *nats.Conn, requested *atomic.Bool) {
	if requested != nil {
		requested.Store(true)
	}
	nc.Close()
}

// Terminate component.
func (nmgr *NatsManager) Terminate(ctx context.Context) error {
	return nmgr.lifecycle.Terminate(ctx)
}

// ExecuteTerminate closes the NATS connection if it is still open.
//
// After a Stop it normally is not: ExecuteStop waits for the drain to close it, and
// closes it itself when the budget runs out. This is the fallback for whatever that
// left open — including the few seconds after a budget-expired stop in which the
// library's drain goroutine reports the connection as draining again — and closing an
// already-closed connection is a no-op.
func (nmgr *NatsManager) ExecuteTerminate(context.Context) error {
	// A manager initialized and never started still holds its initialize context.
	nmgr.endRunContext()
	if nmgr.nc != nil && !nmgr.nc.IsClosed() {
		nmgr.closeConn()
	}
	nmgr.closeDevicePublisher(nil)
	nmgr.closeIdentity()
	return nil
}

// OnReconnect registers fn to run each time this manager's connection comes back after a
// drop (not on the first connect). It exists for state a service keeps in process memory
// that is kept honest by messages on core NATS, which are not replayed: a replica that
// was away may have missed some, so it drops what it holds rather than trust it. fn runs
// on the client library's callback goroutine and must be quick and must not block.
func (nmgr *NatsManager) OnReconnect(fn func()) {
	nmgr.reconnectMu.Lock()
	defer nmgr.reconnectMu.Unlock()
	nmgr.onReconnect = append(nmgr.onReconnect, fn)
}

func (nmgr *NatsManager) runReconnectHooks() {
	nmgr.reconnectMu.Lock()
	hooks := append([]func(){}, nmgr.onReconnect...)
	nmgr.reconnectMu.Unlock()
	for _, fn := range hooks {
		fn()
	}
}
