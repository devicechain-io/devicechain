// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Command sparkplug-ingest is the DeviceChain Sparkplug B Host Application
// (ADR-069): a stateful adapter that connects OUT to one or more per-tenant
// customer MQTT brokers, announces its Sparkplug 3.0 STATE on each, subscribes to
// the configured Sparkplug groups, and decodes edge-node / device telemetry.
// Tenancy is connection-scoped (M7): every message is attributed to the tenant
// configured for the broker it arrived on, never parsed from the untrusted
// Sparkplug topic. It maps each edge-node/device identity to a DeviceChain device
// (SP3b), emits measurements and presence StateChange events (SP4a), and elects a
// single leader via a core/lease so only one replica connects as the Host
// Application (SP4b — ADR-070; two would publish duplicate STATE). On every (re)connect
// the leader reconciles presence against the device-state projection (rebirth-all +
// liveness probe) so a node that died while no Host was connected is not stranded
// CONNECTED — the authoritative-presence correctness guarantee (ADR-067 SP4b).
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog/log"

	"github.com/devicechain-io/dc-event-sources/adapter"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/cmddownlink"
	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/governance"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/partition"
	"github.com/devicechain-io/dc-microservice/readingquota"
	"github.com/devicechain-io/dc-microservice/service"
	"github.com/devicechain-io/dc-microservice/shardgroups"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/devicechain-io/dc-sparkplug-ingest/config"
	"github.com/devicechain-io/dc-sparkplug-ingest/downlink"
	"github.com/devicechain-io/dc-sparkplug-ingest/host"
)

const (
	// leasePartition names this service's single ownership lease within the shared
	// instance lease bucket (ADR-070). The Sparkplug adapter is one Class-3 owner per
	// instance (GA is one shard; the key is instance-unique so N-shard later is config,
	// not a rewrite).
	leasePartition = "sparkplug"
	// leaseRenewInterval renews well inside the TTL (<= TTL/3) on the KeepAlive
	// goroutine, decoupled from any processing loop (ADR-070 M4).
	leaseRenewInterval = messaging.DefaultLeaseTTL / 3
	// standbyRetryInterval is how often a warm standby re-attempts acquisition.
	standbyRetryInterval = 5 * time.Second
)

var (
	stopStreamSharding context.CancelFunc
	Microservice       *core.Microservice
	Configuration      *config.SparkplugConfiguration
	Manager            *host.Manager
	NatsManager        *messaging.NatsManager
	Lease              *messaging.DistributedLease
	readingPublisher   *readingquota.Publisher

	// PublishWriters are the AsyncWriters the sources publish through, one per source and each
	// built ONCE for the life of the process (not per leadership term: a writer holds a reply
	// subscription until the connection closes). A term only drains one (Settle, in the
	// source's Stop); they are closed once, by beforeMicroserviceStopped.
	PublishWriters []messaging.AsyncWriter

	// Dispatcher is the Sparkplug command dispatcher (G19 S3): nil unless at least one source enables
	// commands, in which case the service behaves exactly as it did before the downlink existed.
	// It is built once and run once per leadership term. CommandReader and ResponseWriter are the
	// durable device-commands consumer and the command-responses writer it uses, also built once.
	Dispatcher     *downlink.Dispatcher
	CommandReader  messaging.MessageReader
	ResponseWriter messaging.MessageWriter

	// dispatchMetrics are the dispatcher's instruments, built once in the initialize phase with the
	// rest (see buildMetrics) whether or not any source enables commands.
	dispatchMetrics downlink.Metrics

	// commandRegistrar and tenantGate are the ingest path's registrar and tenant-lifecycle gate,
	// kept so the command path shares them (the registrar's cache is what lets the reverse index
	// learn a born device's token without a round trip).
	commandRegistrar *adapter.Registrar
	tenantGate       func(string) bool

	// Svc drives the broker and the HTTP surface (probes + metrics) in core/service's one
	// sequence. The leadership loop is this service's own and is not in it: it starts after
	// Svc and is unwound before it, because releasing the lease is a KV write over Svc's
	// broker connection.
	Svc *service.Service

	// leaderGauge is 1 while this replica holds the lease and is connecting sources,
	// 0 while it is a warm standby (ADR-070 A6 observability).
	leaderGauge prometheus.Gauge
	// leadershipCancel stops the leadership loop on shutdown; leadershipDone closes
	// when it has fully unwound (Manager stopped, lease released).
	leadershipCancel context.CancelFunc
	leadershipDone   chan struct{}
)

func main() {
	callbacks := core.LifecycleCallbacks{
		Initializer: core.LifecycleCallback{
			Preprocess:  func(context.Context) error { return nil },
			Postprocess: afterMicroserviceInitialized,
		},
		Starter: core.LifecycleCallback{
			Preprocess:  func(context.Context) error { return nil },
			Postprocess: afterMicroserviceStarted,
		},
		Stopper: core.LifecycleCallback{
			Preprocess:  beforeMicroserviceStopped,
			Postprocess: func(ctx context.Context) error { return Svc.StopRefreshes(ctx) },
		},
		Terminator: core.LifecycleCallback{
			Preprocess:  func(context.Context) error { return nil },
			Postprocess: afterMicroserviceTerminated,
		},
	}
	Microservice = core.NewMicroservice(callbacks)
	Microservice.Run()
}

// parseConfiguration loads the typed config from the mounted document.
func parseConfiguration() error {
	cfg := &config.SparkplugConfiguration{}
	if err := core.LoadConfiguration(Microservice.MicroserviceConfigurationRaw, cfg); err != nil {
		return err
	}
	Configuration = cfg
	return nil
}

// afterMicroserviceInitialized parses config, assembles the broker and the HTTP surface
// (probes + metrics) through core/service, and builds one tenant-bound Host Application
// client per configured source. It starts no auth gate: this service validates no bearer
// tokens — it is a transport that connects out to customer brokers — so readiness
// is opened by the Manager once it is supervising (afterMicroserviceStarted).
// safetyGates reports whether this service's optional safety gates are wired
// (<area>_safety_gate_enabled). Built once in afterMicroserviceInitialized.
var safetyGates *governance.SafetyGates

func afterMicroserviceInitialized(ctx context.Context) error {
	if publisher, err := readingquota.LoadActivatedPublisher(Microservice.InstanceId); err != nil {
		return err
	} else {
		readingPublisher = publisher
	}
	if err := parseConfiguration(); err != nil {
		return err
	}

	infra := Microservice.InstanceConfiguration.Infrastructure
	peers := svcclient.NewPeers(infra, Microservice.FunctionalArea)

	// Every Prometheus instrument this service keeps for its whole life, built in the
	// INITIALIZE phase. See buildMetrics for why the phase matters.
	metrics := buildMetrics()

	// Bring up the durable emit path. The writer is created SYNCHRONOUSLY here, right
	// after Initialize sets the JetStream context — NOT in the NatsManager's oncreate
	// callback, which does not run until Start. Capturing the oncreate-populated
	// global at this point would hand the emitter a nil writer and panic the receive
	// goroutine on the first message; NewWriter only needs the JS context, so it is
	// safe (and correct) to build the writer now and pass it in by value.
	Svc = service.New(Microservice, service.Spec{
		GovernanceRefreshes: true,
		Nats:                &service.NatsSpec{OnCreate: func(*messaging.NatsManager) error { return nil }},
	})
	safetyGates = Svc.SafetyGates()
	if err := Svc.Initialize(ctx); err != nil {
		return err
	}
	NatsManager = Svc.Nats
	stop, err := shardgroups.Enable(NatsManager)
	if err != nil {
		return err
	}
	stopStreamSharding = stop

	// The ingest pipeline (device resolution + durable emit) is REQUIRED whenever the
	// adapter has any source to ingest from — a source with an unreachable device
	// path would silently drop all its telemetry. Build it only when there are
	// sources so an inert (empty-sources) deployment does not demand service auth it
	// will never use.
	var ingester *host.Ingester
	var limiter *adapter.IngestLimiter
	var reconciler *host.Reconciler
	if len(Configuration.Sources) > 0 {
		// 🔑 THIS WRITER PUBLISHES NOTHING FROM THE RECEIVE PATH. Each source publishes through
		// an AsyncWriter of its own (publisherFactory, below), so the receive goroutine never
		// waits for an acknowledgement. The Emitter still needs a writer to be built (it is
		// the shared adapter's synchronous Emit, which this service does not call), and a nil
		// one is refused at startup.
		writer, err := NatsManager.NewWriter(streams.InboundEvents)
		if err != nil {
			return err
		}
		built, rec, err := buildIngester(writer, peers)
		if err != nil {
			return err
		}
		ingester = built
		reconciler = rec
		// Built beside the ingester, and only with it: every client that ingests charges
		// its DATA readings against the tenant's ingest ceiling.
		limiter = buildSampleLimiter(peers, Configuration.IngestRateLimit,
			adapter.IngestLimiterMetrics{SamplesShed: Microservice.NewCounter("ingest_samples_shed_total",
				"Sparkplug readings dropped at the tenant's ingest ceiling (counted in readings).")},
			governance.NewUnresolvedAdmissions(Microservice, governance.Ingest))
	}

	clients, err := resolveSources(Configuration, Microservice.InstanceId, ingester, limiter, reconciler, metrics,
		publisherFactory(NatsManager, Configuration))
	if err != nil {
		return err
	}
	if control.Enforced && len(clients) > 0 {
		wireRepairIssuers(infra, peers, clients)
	}
	Manager = host.NewManager(clients)
	log.Info().Int("sources", len(clients)).Msg("Built Sparkplug source connections.")

	// Each source's command breaker, read at scrape time: its state moves with the clock (a backoff
	// that has ended is half-open) and not only when a command or a disconnect touches it. Labelled
	// by tenant and by the source's own qualified id, both bounded by the configured sources.
	Microservice.NewScrapedGaugeVec("command_breaker_state",
		"Each source's command circuit breaker: 0 closed, 1 open (commands fail fast), 2 half-open (one command is let through). It opens when the broker drops the Host session right after a command publish, which usually means the source's credential may not publish on the NCMD/DCMD topics.",
		breakerGaugeLabels, func() []core.GaugeSample {
			samplers := make([]breakerSampler, len(clients))
			for i, c := range clients {
				samplers[i] = c
			}
			return breakerGaugeSamples(Microservice.InstanceId, samplers)
		})

	if Configuration.AnyCommandsEnabled() {
		d, err := buildDispatcher(clients, dispatchMetrics, peers)
		if err != nil {
			return err
		}
		Dispatcher = d
	}

	return nil
}

// breakerGaugeLabels are the command_breaker_state label names. vpartition was added beside
// tenant and source (core/partition); a query grouping by tenant and source is unaffected.
var breakerGaugeLabels = []string{"tenant", "vpartition", "source"}

// breakerSampler is what the breaker gauge reads from a source's client.
type breakerSampler interface {
	BreakerSample() (tenant, source string, state host.BreakerState)
}

// breakerGaugeSamples is one sample per source, labelled in breakerGaugeLabels order.
func breakerGaugeSamples(instanceID string, sources []breakerSampler) []core.GaugeSample {
	out := make([]core.GaugeSample, 0, len(sources))
	for _, c := range sources {
		tenant, source, state := c.BreakerSample()
		out = append(out, core.GaugeSample{
			Labels: []string{tenant, vpartitionLabel(instanceID, tenant), source},
			Value:  float64(state),
		})
	}
	return out
}

// vpartitionLabel is the vpartition a tenant hashes to, as a metric label (core/partition).
//
// It adds no series: a tenant's vpartition is a function of the tenant, so a series already keyed
// by tenant gains a label, not a dimension, and the label has at most P (64) values. It is the
// HASHED vpartition: nothing pins a tenant elsewhere yet, and when placement overrides are read
// by services this is the call that moves to the mirrored table.
func vpartitionLabel(instanceID, tenant string) string {
	return partition.Label(partition.HashedVPartition(instanceID, tenant, partition.DefaultP))
}

// newCommandReader builds the durable device-commands consumer the dispatcher reads.
//
// 🔴 IT IS A NAMED CONSTRUCTOR SO THE DELIVER POLICY HAS SOMETHING TO BE TESTED THROUGH. The reader
// MUST start at the stream tail (ReaderWithDeliverNew): a durable created without it replays the
// stream's retained backlog and publishes already-expired commands to nodes as live actuations.
// Dropping the option changes nothing a compiler or a unit test of the dispatcher can see.
//
// It is also TERM-GATED, like REACT's: it hands out nothing unless this replica is serving a
// leadership term (commandTermHeld), and gives back what it has buffered when the term ends, so a
// batch fetched across a handover is redelivered to the new leader at once instead of after the ack
// wait. The dispatcher only reads while its term is live, so the gate is a second fence, not the first.
func newCommandReader(m *messaging.NatsManager) (messaging.MessageReader, error) {
	return m.NewReader(streams.DeviceCommands, downlink.ReaderOptions(commandTermHeld.Load)...)
}

// commandTermHeld is true while this replica serves a leadership term with a running dispatcher.
var commandTermHeld atomic.Bool

// commandDeliveryEndpoint validates the coordinate the command path needs and returns
// command-delivery's GraphQL URL. It fails closed: without it no command could be claimed, and a
// dispatcher that published unclaimed commands would actuate a node twice.
func commandDeliveryEndpoint(infra mscfg.InfrastructureConfiguration) (string, error) {
	if infra.ServiceAuth.Secret == "" {
		return "", fmt.Errorf("service secret not configured (infrastructure.serviceAuth) — sparkplug-ingest cannot claim commands")
	}
	if !infra.CommandDelivery.Endpoint().Configured() {
		return "", fmt.Errorf("command-delivery endpoint not configured (infrastructure.commandDelivery) — sparkplug-ingest has sources with commands enabled and cannot claim, park or answer them")
	}
	return infra.CommandDelivery.Endpoint().GraphQLURL(), nil
}

// wireRepairIssuers gives each source the grant it needs to ask a node to rebirth in an enforcing
// build. Without a way to reach command-delivery the service still starts and ingests: every
// automatic rebirth is refused, and this says so once rather than on each attempt.
func wireRepairIssuers(infra mscfg.InfrastructureConfiguration, peers *svcclient.Peers, clients []*host.Client) bool {
	url, err := commandDeliveryEndpoint(infra)
	if err != nil {
		log.Warn().Err(err).Msg("Automatic Sparkplug rebirth is unavailable: no grant can be requested from command-delivery.")
		return false
	}
	claims := peers.Client(auth.CommandClaim)
	for _, c := range clients {
		c.SetRepairBegin(c.RepairIssuer(claims, url))
	}
	return true
}

// buildDispatcher assembles the command dispatcher over the built sources. It is called only when
// a source enables commands.
//
// 🔑 THE SERVICE TOKEN CARRIES command:read, command:claim AND command:park, AND NOTHING ELSE. It
// reads a woken device's backlog, takes a command it is about to publish out of the delivery sweep's
// reach (the claim is the only thing standing between a redelivery and a second actuation), and
// hands one back when the device cannot be addressed. command:write would also let it create and
// cancel commands for any tenant, which it has no business doing. It is a client of its own, apart
// from the ingest path's, so neither can be widened by the other's needs.
func buildDispatcher(clients []*host.Client, dm downlink.Metrics, peers *svcclient.Peers) (*downlink.Dispatcher, error) {
	infra := Microservice.InstanceConfiguration.Infrastructure
	url, err := commandDeliveryEndpoint(infra)
	if err != nil {
		return nil, err
	}
	if commandRegistrar == nil || tenantGate == nil {
		return nil, fmt.Errorf("sparkplug sources enable commands but have no ingest path to learn device tokens from")
	}
	reader, err := newCommandReader(NatsManager)
	if err != nil {
		return nil, err
	}
	CommandReader = reader
	responses, err := NatsManager.NewWriter(streams.CommandResponses)
	if err != nil {
		return nil, err
	}
	ResponseWriter = responses
	awaiting, err := NatsManager.SparkplugCommandsAwaitingStore()
	if err != nil {
		return nil, err
	}
	client := peers.Client(auth.CommandRead, auth.CommandClaim, auth.CommandPark)

	sources := make([]downlink.Source, 0, len(clients))
	for _, c := range clients {
		c.SetTokenResolver(host.NewTokenResolver(commandRegistrar))
		sources = append(sources, c)
	}
	d := downlink.New(CommandReader, ResponseWriter,
		cmddownlink.NewFetcher(client, url, "sparkplug"),
		cmddownlink.NewClaimer(client, url), cmddownlink.NewParker(client, url),
		downlink.NewKVAwaitingStore(awaiting), sources, dm, downlink.Options{
			ReadPacer:     core.NewReadPacer(Microservice, "device commands"),
			TenantDeleted: tenantGate,
		})
	log.Info().Str("commandDelivery", url).Msg("Sparkplug commands are enabled: consuming device-commands, publishing NCMD/DCMD on the Host sessions.")
	return d, nil
}

// buildMetrics creates every Prometheus instrument exactly once and returns the ones
// the sources share. They are intentionally NOT labeled by tenant: a per-tenant label
// on a counter driven by broker traffic is a cardinality risk (the governance lesson)
// and the aggregate is enough here — per-source attribution lives in the
// (cardinality-safe) logs.
//
// 🔴 IT IS CALLED FROM THE INITIALIZE PHASE, NOT FROM WHERE LEADERSHIP STARTS, for the
// same reason routes are registered there. Microservice.NewGauge goes
// through promauto, which panics on a duplicate registration, and LifecycleComponent
// does not promise ExecuteStart runs once: a start that fails restores the component to
// Initialized, so a retried start enters the start path again. Building an instrument
// there turns that retry into a crash. Initialize is where a process-scoped instrument
// belongs, which is what makes this the safe half. lwm2m-ingest's buildMetrics says the
// same thing for the same reason.
//
// 🔴 It is also a named function rather than a block inside the initializer so a test
// can drive the CONSTRUCTION ITSELF. A test that built its own gauge would be asserting
// against its own copy of the wiring and would keep passing if this moved back onto the
// start path, which is the exact regression it has to prevent.
//
// leaderGauge is built here unconditionally, including for a source-less deployment
// that takes no lease and connects nothing: it then reads 0 for the life of the pod,
// which is what it claims — this replica is not connecting sources.
func buildMetrics() host.Metrics {
	leaderGauge = Microservice.NewGauge("is_leader",
		"1 when this replica holds the Sparkplug leadership lease and is connecting sources, else 0 (warm standby).")

	dispatchMetrics = downlink.Metrics{
		Commands: commandsPrecreated(Microservice.NewCounterVec("commands_total",
			"Sparkplug commands by result: published (put on the wire), parked (handed back for the device's next birth), drained (a backlogged command dispatched), the refused_* results (answered UNSENT before the wire, each naming the gate that refused it), confirmed (a report of the requested value, or the node's new birth, settled it), confirmed_unchanged (the window ended with the node still at the value, on a primary host), unconfirmed (the window ended with no report, or the broker dropped the session right after the publish), superseded (a newer command for the same metric replaced it), rearmed (a new term picked it up from the awaiting set), not_served (another protocol's command), and the faults claim_failed, park_failed, publish_failed, kv_failed and response_failed.",
			[]string{"result"})),
		Awaiting: Microservice.NewGauge("commands_awaiting",
			"Sparkplug commands published and awaiting an outcome (entries in the awaiting set)."),
		ConfirmSeconds: Microservice.NewHistogramVec("command_confirm_seconds",
			"Seconds from a Sparkplug command's publish to the report that confirmed it (a report of the requested value, or the node's new birth). Commands that were never confirmed are not observed; they are counted by commands_total{result=\"unconfirmed\"}.",
			nil, []float64{0.5, 1, 2, 5, 10, 20, 40, 60, 90, 120, 300, 600, 1800}).WithLabelValues(),
	}

	return host.Metrics{
		CommandBreakerTrips: Microservice.NewCounter("command_breaker_trips_total",
			"Times a source's command breaker opened (a session ended within five seconds of a command publish). A single trip can be a coincident network blip; a repeating one is a publish permission."),
		Messages: Microservice.NewCounterVec("messages_total",
			"Sparkplug messages received, by message type.", []string{"type"}),
		DecodeErrors: Microservice.NewCounter("decode_errors_total",
			"Sparkplug messages that failed topic parse or payload decode."),
		RebirthRequests: Microservice.NewCounter("rebirth_requests_total",
			"Sparkplug node rebirth commands emitted by the session machine."),
		RebirthEnqueued: Microservice.NewCounter("rebirth_enqueued_total",
			"Rebirth requests the session machine put on the publish queue (rebirth_requests_total counts only the ones that then reached the wire)."),
		RebirthDropped: Microservice.NewCounter("rebirth_dropped_total",
			"Rebirth requests discarded because the publish queue was full. A latency signal, not an error rate: the per-node backoff re-requests on the next window."),
		ConnectFailures: Microservice.NewCounter("connect_failures_total",
			"Failed broker connect attempts across all sources (readiness is not broker-gated; this is how a broken source config surfaces)."),
		SubscribeFailures: Microservice.NewCounter("subscribe_failures_total",
			"Sessions abandoned because a Sparkplug group subscription failed after the broker accepted the connection (most often a refusal: the source's credential may not read that group). The source never announces ONLINE and ingests none of its groups while any group is refused; it retries with backoff."),
		SamplesSkipped: skippedPrecreated(Microservice.NewCounterVec("samples_skipped_total",
			"Metrics of accepted Sparkplug messages that produced no sample, by reason: non_numeric (a boolean, string, bytes, dataset or template value), null (is_null), unnamed (no name and no resolvable alias), oversize (the message carried more metrics than one message may, so none were read) or untyped (an integer whose datatype neither the message nor its birth declared, and whose value reads differently as signed and unsigned). A node publishing only such metrics otherwise looks identical to an idle one.",
			[]string{"reason"})),
		IngestFailures: Microservice.NewCounter("ingest_failures_total",
			"Accepted messages whose samples or presence transitions were dropped, plus presence-reconciliation disconnect batches that could not be stored: samples at once when inbound-events refused them under backpressure; "+
				"either after the retry budget was exhausted (device-management or NATS unreachable, whether resolving the device failed or the stream did not acknowledge the publish) or on connection shutdown. "+
				"A clean-session Host gets no redelivery, so each one is lost."),
		IngestDrops: dropsPrecreated(Microservice.NewCounterVec("ingest_drops_total",
			"ingest_failures_total split by why the ingest was abandoned: backpressure (inbound-events refused it because a reader is behind; not retried), retry_exhausted (device-management or the stream unreachable past the retry budget), queue_full (the retry queue was full), shutdown (the connection or term was ending), no_publisher or unplaced (the tenant has no valid shard-group placement; not retried, and not backpressure). Every abandonment counts on exactly one reason and on ingest_failures_total. A clean-session Host gets no redelivery, so each one is lost.",
			[]string{"reason"})),
		PresenceProbes: probePrecreated(Microservice.NewCounterVec("presence_probes_total",
			"Liveness probes that reached a verdict, by trigger: connect (the failover reconciliation run once per broker session) or periodic (one slot of the re-check that visits every node once per presence.probeSeconds on a steady session). "+
				"A probe asks every asserted device that has gone quiet to rebirth and declares the ones that do not answer DISCONNECTED. A flat periodic series on a connected Host means the probe is not running.",
			[]string{"trigger"})),
		SessionRefused: Microservice.NewCounterVec("session_refused_total", "Sparkplug capacity refusals by reason: placeholder_cap, session_cap or seen_cap.", []string{"reason"}),
		BirthRecoveryPending: Microservice.NewGauge("birth_recovery_pending",
			"Sparkplug nodes whose births could not be registered (most often the source's deviceTypeToken names a device type that does not exist yet) and that are being asked to rebirth. A standing non-zero value is a node, or a whole source, that is not registering: create the device type."),
		BirthRecoveryRebirths: Microservice.NewCounter("birth_recovery_rebirths_total",
			"Rebirth commands sent to nodes that could not be registered, on a doubling interval up to a minute. A climbing series with a non-zero birth_recovery_pending is a registration that keeps failing."),
		PresenceProbePass: Microservice.NewPeriodicTaskMetrics("presence_probe"),
		PresenceProbeDisconnects: probePrecreated(Microservice.NewCounterVec("presence_probe_disconnects_total",
			"Asserted devices a liveness probe declared DISCONNECTED for not answering a rebirth inside the probe window, by trigger (connect or periodic). Near zero in a healthy fleet; a standing periodic rate means death certificates are being lost.",
			[]string{"trigger"})),
	}
}

// probePrecreated creates both trigger children at 0, so the periodic series exists — and
// reads as flat rather than absent — on a Host whose probe has not yet reached a verdict.
func probePrecreated(v *prometheus.CounterVec) *prometheus.CounterVec {
	for _, tr := range []string{host.ProbeTriggerConnect, host.ProbeTriggerPeriodic} {
		v.WithLabelValues(tr)
	}
	return v
}

// dropsPrecreated creates every drop reason's child at 0, so a rate over the series has
// something to read before the first drop.
func dropsPrecreated(v *prometheus.CounterVec) *prometheus.CounterVec {
	for _, r := range host.DropReasons {
		v.WithLabelValues(r)
	}
	return v
}

// commandsPrecreated creates every result's child at 0, so a rate over the series has something to
// read before the first command.
func commandsPrecreated(v *prometheus.CounterVec) *prometheus.CounterVec {
	for _, r := range downlink.Results {
		v.WithLabelValues(r)
	}
	return v
}

// skippedPrecreated creates every skip reason's child at 0, so a rate over the series has
// something to read before the first skip.
func skippedPrecreated(v *prometheus.CounterVec) *prometheus.CounterVec {
	for _, r := range host.SkipReasons {
		v.WithLabelValues(r)
	}
	return v
}

// resolveSources turns each configured source into a resolved Host Application
// client. Failing here (bad scheme, an intended-but-empty password env) fails the
// service closed at startup rather than dialing a mis-authenticated broker and
// retry-looping silently — repo convention (ADR-022).
func resolveSources(cfg *config.SparkplugConfiguration, instanceId string, ingester *host.Ingester,
	limiter *adapter.IngestLimiter, reconciler *host.Reconciler, metrics host.Metrics,
	newPublisher func() (host.Publisher, error)) ([]*host.Client, error) {
	// Convert a possibly-nil *Ingester into the interface as a real nil rather than a
	// typed nil: passing a nil *Ingester directly would wrap into a NON-nil interface,
	// so the Client's `ingester != nil` guard would pass and Ingest would panic. This
	// makes the "non-nil whenever there are sources" invariant structural, not a
	// comment. (In production the caller only builds an ingester when Sources is
	// non-empty, so this stays nil only for the zero-source case.) The limiter is
	// converted the same way, for the same reason: a typed-nil limiter would pass
	// NewClient's check and panic on the first DATA message instead.
	var si host.SampleIngester
	if ingester != nil {
		si = ingester
	}
	var sl host.SampleLimiter
	if limiter != nil {
		sl = limiter
	}
	if si != nil && sl == nil {
		return nil, fmt.Errorf("sparkplug sources were given an ingest path but no ingest ceiling: " +
			"every client that ingests must charge its readings against the tenant's ceiling")
	}
	if si != nil && newPublisher == nil {
		return nil, fmt.Errorf("sparkplug sources were given an ingest path but no way to publish: " +
			"every client that ingests needs its own publisher, or what it accepts could not be stored")
	}
	clients := make([]*host.Client, 0, len(cfg.Sources))
	for i := range cfg.Sources {
		src := cfg.Sources[i]
		if src.Commands.Enabled && si == nil {
			return nil, fmt.Errorf("sources[%d]: commands are enabled but the source has no ingest path, so the devices it commands could not be identified", i)
		}
		broker, err := resolveBroker(src, instanceId, i)
		if err != nil {
			return nil, err
		}
		client := host.NewClient(src, broker, si, sl, time.Now, metrics)
		// One publisher per connection, so the window is per connection and a stalled broker
		// holds only its own source's publishes. Set before Connect, like the reconciler.
		if si != nil {
			pub, err := newPublisher()
			if err != nil {
				return nil, fmt.Errorf("sources[%d]: %w", i, err)
			}
			client.SetPublisher(pub)
		}
		// The reconciler is shared across sources; a nil one (no ingest path) leaves
		// reconciliation off. Set before Connect so the first onConnected can use it.
		if reconciler != nil {
			client.SetReconciler(reconciler)
		}
		// The periodic liveness probe's cadence, the same for every source. Set before
		// Connect so the first session's loop runs at the configured interval.
		client.SetPresenceProbeInterval(cfg.Presence.ProbeInterval())
		client.SetPresenceProbeWindow(cfg.Presence.ProbeWindow())
		clients = append(clients, client)
	}
	return clients, nil
}

// publisherFactory is how resolveSources gets each source's publisher: a writer of its own at
// the configured ingest.publishWindow, recorded in PublishWriters so the stop hook can close
// it. It is a function of its own so a test can drive the wiring itself: a processor test
// builds its own writer, so a service that stopped passing the setting would run the default
// while every other test stayed green.
func publisherFactory(nmgr *messaging.NatsManager, cfg *config.SparkplugConfiguration) func() (host.Publisher, error) {
	return func() (host.Publisher, error) {
		w, err := newPublishWriter(nmgr, cfg.Ingest.PublishWindowSize())
		if err != nil {
			return nil, err
		}
		PublishWriters = append(PublishWriters, w)
		return w, nil
	}
}

// newPublishWriter builds the AsyncWriter one source publishes inbound-events through: window
// publishes in flight, refusing at a closed backpressure gate as the synchronous writer it
// replaced did (telemetry is refused; a presence transition carries BypassBackpressure and
// is not). It is a function of its own so a wiring test can check that the writer main
// wires is the one a test observes, at the configured window.
func newPublishWriter(nmgr *messaging.NatsManager, window int) (messaging.AsyncWriter, error) {
	return nmgr.NewAsyncWriter(streams.InboundEvents, messaging.WriterSparkplug, window, true)
}

// closePublishWriters drains and closes every source's writer. A source's Stop has already
// settled the term's publishes by the time this runs; what a settle that timed out left in
// flight is failed and counted by its own writer here, rather than cut off by the broker
// manager's drain.
func closePublishWriters() {
	for _, w := range PublishWriters {
		w.Draining()
		w.Close()
	}
}

// buildSampleLimiter builds the per-tenant reading ceiling every DATA message is charged
// against: the tenant's ingest ceiling from user-management (cached, failing open to the
// platform default) when it is configured, or the platform default for every tenant when
// it is not — either way a real limit, never unlimited. It is stage 2 of
// adapter.IngestLimiter alone (NewSampleLimiter): the Sparkplug session machine must
// observe every message, so there is no message stage to shed at. The token is a separate
// service token scoped to tenant:read alone, like the tenant gate's.
func buildSampleLimiter(peers *svcclient.Peers, cfg config.IngestRateLimit,
	metrics adapter.IngestLimiterMetrics, unresolved func(core.CeilingSource)) *adapter.IngestLimiter {
	def := governance.Limits{RatePerSecond: cfg.ReadingsPerSecond, Burst: cfg.Burst}
	resolve := core.StaticCeiling(def.RatePerSecond, def.Burst)
	seam, peerErr := peers.UserManagement(auth.TenantRead)
	if peerErr != nil {
		log.Warn().Msg("Service secret or user-management endpoint not configured — per-tenant Sparkplug ingest overrides disabled; metering every tenant at the platform default.")
	} else {
		client := seam.Client
		umURL := seam.URL
		resolve = governance.NewServiceLimitResolver(client, umURL, def, governance.Ingest).Ceiling
	}
	return adapter.NewSampleLimiter(resolve, metrics, unresolved)
}

// buildIngester assembles the device-resolution + durable-emit pipeline around a
// live inbound-events writer. It fails closed when the ingest path is not configured
// (or the writer is nil): a Sparkplug adapter that cannot reach device-management or
// NATS would resolve no devices / emit nothing and silently drop every measurement,
// so a misconfigured deploy or a wiring-order regression must be visible at startup,
// not at runtime (ADR-022). The service token carries device:read (lookup by external
// id), device:write (auto-registration), and state:read (failover reconciliation reads
// the device-state presence projection, ADR-067 SP4b) only — least privilege.
func buildIngester(writer messaging.MessageWriter, peers *svcclient.Peers) (*host.Ingester, *host.Reconciler, error) {
	if writer == nil {
		return nil, nil, fmt.Errorf("inbound-events writer is nil — the durable emit path was not wired before the ingester was built")
	}
	infra := Microservice.InstanceConfiguration.Infrastructure
	graphqlURL, err := ingestEndpoint(infra)
	if err != nil {
		return nil, nil, err
	}
	deviceStateURL, err := deviceStateEndpoint(infra)
	if err != nil {
		return nil, nil, err
	}
	client := peers.Client(auth.DeviceRead, auth.DeviceWrite, auth.StateRead)

	ingestMetrics := buildIngestMetrics()
	// The ADR-077 gate. A Sparkplug publisher's devices do pass the broker auth-callout,
	// so this is the second gate rather than the only one — but the callout stops a
	// CONNECT, and a Sparkplug host application publishes on behalf of devices over its
	// own long-lived connection, which a purge does not interrupt. A SEPARATE service
	// token from the client above, scoped to tenant:read alone.
	gate := governance.NewTenantLifecycleGateFor(peers, safetyGates)
	registrar := host.NewRegistrar(client, graphqlURL, gate)
	commandRegistrar = registrar
	tenantGate = gate
	emitter := host.NewEmitter(writer, time.Now)
	if publisher := readingPublisher; publisher != nil {
		emitter.WithLiveReadingDebit(func(tenant, source string, readings int) error {
			hostID, ok := strings.CutPrefix(source, "sparkplug:")
			if !ok {
				return readingquota.ErrPermission
			}
			return publisher.Debit(tenant, readingquota.SparkplugScope(hostID), readings)
		})
	}
	reconciler := host.NewReconciler(client, deviceStateURL)
	log.Info().Str("deviceManagement", graphqlURL).Str("deviceState", deviceStateURL).
		Msg("Sparkplug ingest will resolve + emit telemetry via device-management and reconcile presence via device-state (ADR-044/067).")
	return host.NewIngester(registrar, emitter, ingestMetrics), reconciler, nil
}

// buildIngestMetrics creates the ingester's instruments. It is its own function so a test
// builds them exactly as a start does: a field left out here is a nil counter, which the
// ingester skips without a word, so the readings it should count are dropped uncounted.
func buildIngestMetrics() host.IngestMetrics {
	return host.IngestMetrics{
		MeasurementsEmitted: Microservice.NewCounter("measurements_emitted_total",
			"Numeric Sparkplug samples durably written to the inbound-events stream."),
		PresenceEmitted: Microservice.NewCounter("presence_emitted_total",
			"Presence StateChange events (ADR-067) durably written on a Sparkplug BIRTH/DEATH."),
		DevicesRegistered: Microservice.NewCounter("devices_registered_total",
			"Devices auto-registered on first sight of their Sparkplug identity."),
		UnknownDropped: Microservice.NewCounter("unknown_device_dropped_total",
			"Samples/presence dropped for an unregistered device on a source with auto-registration off."),
		TenantGoneDropped: Microservice.NewCounter("tenant_deleted_dropped_total",
			"Samples/presence dropped because the tenant has been deleted and its data is being reclaimed."),
		TooOldDropped: Microservice.NewCounter("samples_too_old_dropped_total",
			"Numeric Sparkplug samples dropped because their timestamp is more than 366 days before the host received them; the rest of their message is stored."),
	}
}

// deviceStateEndpoint validates the infrastructure the failover reconciliation needs
// and returns device-state's GraphQL URL. It fails closed: reconciliation is the
// authoritative-presence correctness guarantee (ADR-067 SP4b) — an adapter that cannot
// reach device-state on failover would leave devices stranded CONNECTED after a missed
// death — so a missing coordinate must surface at startup, not as a silent gap.
func deviceStateEndpoint(infra mscfg.InfrastructureConfiguration) (string, error) {
	if !infra.DeviceState.Endpoint().Configured() {
		return "", fmt.Errorf("device-state endpoint not configured (infrastructure.deviceState) — sparkplug-ingest cannot reconcile presence on failover and would strand devices connected after a missed death")
	}
	return infra.DeviceState.Endpoint().GraphQLURL(), nil
}

// ingestEndpoint validates the infrastructure the ingest path needs and returns
// device-management's GraphQL URL. It fails closed: a Sparkplug adapter that cannot
// reach device-management resolves no devices and silently drops every measurement,
// so a missing service secret or device-management coordinate must surface at
// startup, not as invisible data loss at runtime.
func ingestEndpoint(infra mscfg.InfrastructureConfiguration) (string, error) {
	if infra.ServiceAuth.Secret == "" {
		return "", fmt.Errorf("service secret not configured (infrastructure.serviceAuth) — sparkplug-ingest cannot resolve devices and would drop all telemetry")
	}
	if !infra.DeviceManagement.Endpoint().Configured() {
		return "", fmt.Errorf("device-management endpoint not configured (infrastructure.deviceManagement) — sparkplug-ingest cannot resolve devices and would drop all telemetry")
	}
	return infra.DeviceManagement.Endpoint().GraphQLURL(), nil
}

// resolveBroker builds one source's MQTT connection: TLS is selected by the URL
// scheme (ssl:// ⇒ TLS with the system root CAs; custom-CA / mutual-TLS to a
// private broker is a post-GA follow-up), the password is read once from the named
// environment variable (a Kubernetes Secret projected by the chart, never
// cleartext in config), and the client id is made unique per source so two sources
// on one broker cannot race for the same id.
func resolveBroker(src config.SparkplugSource, instanceId string, index int) (host.Broker, error) {
	// The URL was already parsed + scheme-validated by config.Validate; parse again
	// only to derive the transport. Keep the switch to the schemes Validate accepts
	// (tcp / ssl / tls) so the two cannot drift.
	u, err := url.Parse(src.Broker.URL)
	if err != nil {
		return host.Broker{}, fmt.Errorf("sources[%d]: broker.url %q is not a valid URL: %w", index, src.Broker.URL, err)
	}
	var tlsCfg *tls.Config
	switch u.Scheme {
	case "ssl", "tls":
		tlsCfg = &tls.Config{MinVersion: tls.VersionTLS12}
	case "tcp":
		// plaintext transport; no TLS config
	default:
		return host.Broker{}, fmt.Errorf("sources[%d]: unsupported broker URL scheme %q (want tcp:// or ssl://)", index, u.Scheme)
	}

	var password string
	if src.Broker.PasswordEnv != "" {
		password = os.Getenv(src.Broker.PasswordEnv)
		if password == "" {
			return host.Broker{}, fmt.Errorf("sources[%d]: passwordEnv %q is set but that environment variable is empty (the broker Secret was not projected)", index, src.Broker.PasswordEnv)
		}
	}

	return host.Broker{
		URL:      src.Broker.URL,
		ClientID: fmt.Sprintf("dc-sparkplug-host-%s-%d", instanceId, index),
		Username: src.Broker.Username,
		Password: password,
		TLS:      tlsCfg,
	}, nil
}

// afterMicroserviceStarted starts the HTTP surface and the broker, then the Manager
// (which connects every source in the background), and opens readiness. Readiness is not
// gated on any broker being reachable — a customer broker being down degrades that one
// source, never the pod.
func afterMicroserviceStarted(ctx context.Context) error {
	// The probe server, then the durable writer — both BEFORE the sources connect, so the
	// JetStream publish path is live before the first broker message can arrive.
	if err := Svc.Start(ctx); err != nil {
		return err
	}
	if readingPublisher != nil {
		go readingPublisher.Run(ctx)
	}

	// The Sparkplug adapter is a Class-3 single-owner operator (ADR-070): two replicas
	// connecting as the same Host Application would publish duplicate STATE and emit
	// duplicate telemetry/presence. So a leader-election lease gates the WHOLE Client
	// lifecycle — only the holder connects; a warm standby binds nothing. Readiness is
	// opened regardless: a standby is "ready" to take over (its /readyz must pass so it
	// is not killed while waiting). With no sources there is nothing to lead.
	if len(Configuration.Sources) > 0 {
		if err := startLeadership(); err != nil {
			return err
		}
	} else {
		Manager.Start()
	}
	// NO VALIDATOR, DELIBERATELY. This service's HTTP surface is /healthz, /readyz and
	// /metrics; edge nodes authenticate at the MQTT gateway and nothing here verifies a
	// JWT, so there is no token for a validator to check. See lwm2m-ingest, which says the
	// same thing for the same reason.
	Microservice.MarkReadyWithoutAuthSurface()
	return nil
}

// startLeadership acquires the single-owner lease and launches the leadership loop that
// owns the Manager for as long as this replica holds it.
//
// 🔴 IT BUILDS NOTHING THAT CANNOT BE BUILT TWICE. It runs from the start phase, which is entered again by any
// start retried after a failed one — so a Prometheus instrument constructed here would
// panic on the duplicate registration the second time round. The instruments are built
// once, in the initialize phase, by buildMetrics.
//
// It is a named function rather than a block inside afterMicroserviceStarted so a test
// can call the start path twice; the uncovered remainder is the one line that calls it.
func startLeadership() error {
	lease, err := NatsManager.NewDistributedLease(messaging.DefaultLeaseTTL)
	if err != nil {
		return err
	}
	Lease = lease
	lctx, cancel := context.WithCancel(context.Background())
	leadershipCancel = cancel
	leadershipDone = make(chan struct{})
	go func() {
		defer close(leadershipDone)
		runLeadership(lctx, lease)
	}()
	return nil
}

// runLeadership is the acquire/serve/standby loop. It repeatedly tries to acquire the
// single ownership lease; while another replica holds it, this replica is a warm
// standby that connects nothing and retries. On acquisition it serves as leader until
// the lease is lost or the service is shutting down, then loops to re-acquire.
func runLeadership(ctx context.Context, lease *messaging.DistributedLease) {
	for {
		if ctx.Err() != nil {
			return
		}
		held, err := lease.Acquire(leasePartition)
		if err != nil {
			if errors.Is(err, messaging.ErrLeaseHeld) {
				log.Info().Msg("Another replica holds the Sparkplug lease; standing by.")
			} else {
				log.Warn().Err(err).Msg("Failed to acquire the Sparkplug leadership lease; retrying as standby.")
			}
			setLeader(false)
			if !sleepCtx(ctx, standbyRetryInterval) {
				return
			}
			continue
		}
		serveAsLeader(ctx, held)
	}
}

// leaseTerm is the narrow slice of *messaging.Lease that a leadership term drives.
// It exists so the term's teardown ORDERING — join the renewer, THEN release — can
// be exercised deterministically by a unit test with a fake lease, the way
// lwm2m-ingest's serveServer lets its serve supervision be tested with a fake
// transport. *messaging.Lease satisfies it.
type leaseTerm interface {
	Epoch() uint64
	KeepAlive(ctx context.Context, interval time.Duration) error
	Release() error
}

// serveAsLeader connects every source and holds them until the lease is definitively
// lost (KeepAlive returns ErrNotHolder) or the service is shutting down (ctx). On
// either it self-evicts: stop the sources (announcing OFFLINE, firing the wills),
// join the renewer, and release the lease so a standby can take over. KeepAlive runs
// on its OWN goroutine so no processing stall can starve renewal (ADR-070 M4).
func serveAsLeader(ctx context.Context, lease leaseTerm) {
	log.Info().Uint64("epoch", lease.Epoch()).Msg("Acquired Sparkplug leadership; connecting sources.")
	setLeader(true)

	leaderCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	// keepAliveDone closes when the renewer has stopped. The release below does not
	// depend on that to order its revision CAS — Lease.Release serializes against an
	// in-flight Renew itself — but the teardown still joins on it so the term's
	// goroutines do not outlive the term. See the join in the teardown.
	keepAliveDone := make(chan struct{})
	go func() {
		defer close(keepAliveDone)
		if errors.Is(lease.KeepAlive(leaderCtx, leaseRenewInterval), messaging.ErrNotHolder) {
			log.Error().Msg("Lost the Sparkplug leadership lease; self-evicting.")
			cancel()
		}
	}()

	// The command dispatcher runs for the term and is READY before any source connects, so the first
	// birth's wake finds a shard to land on rather than being dropped into a window where the
	// device's parked commands would wait for its next birth.
	dispatcherCancel, dispatcherDone := startDispatcher(leaderCtx)

	Manager.Start()
	<-leaderCtx.Done()

	// The teardown order is the whole of it, and it matches DETECT's endTerm.
	// 0. The dispatcher stops publishing first: it publishes over the sources' sessions, so it must
	//    be finished with them before they are disconnected.
	// 1. Stop everything that reads or writes: the sources announce OFFLINE and
	//    disconnect, so past this point nothing is still ingesting for this term.
	setLeader(false)
	dispatcherCancel()
	<-dispatcherDone
	Manager.Stop()
	// 2. Join the renewer BEFORE releasing. The revision CAS is NOT what this buys any
	//    more: Lease.Release serializes itself against an in-flight Renew, so the
	//    ordering holds whether or not a caller joins first. What the join buys is that
	//    no goroutine from this term outlives the term — leaderCtx is already cancelled
	//    here, so this waits only for the renewer to observe that and stop, and past
	//    this point nothing from the term is still running or still logging against a
	//    partition a successor may already own.
	<-keepAliveDone
	// 3. Release last, once nothing can still be writing to the entry.
	if err := lease.Release(); err != nil {
		log.Warn().Err(err).Msg("Error releasing the Sparkplug lease (it will age out via its TTL).")
	}
	log.Info().Msg("Released Sparkplug leadership; returning to standby.")
}

// startDispatcher runs the command dispatcher for one leadership term, returning once it is ready
// (or the term ended first). With no dispatcher, the cancel is a no-op and done is already closed.
func startDispatcher(leaderCtx context.Context) (cancel context.CancelFunc, done <-chan struct{}) {
	finished := make(chan struct{})
	if Dispatcher == nil {
		close(finished)
		return func() {}, finished
	}
	dctx, dcancel := context.WithCancel(leaderCtx)
	ready := make(chan struct{})
	commandTermHeld.Store(true)
	go func() {
		defer close(finished)
		defer commandTermHeld.Store(false)
		Dispatcher.Run(dctx, func() { close(ready) })
	}()
	select {
	case <-ready:
	case <-leaderCtx.Done():
	}
	return dcancel, finished
}

// setLeader records leadership on the gauge (0/1), tolerating a nil gauge.
func setLeader(leader bool) {
	if leaderGauge == nil {
		return
	}
	if leader {
		leaderGauge.Set(1)
	} else {
		leaderGauge.Set(0)
	}
}

// sleepCtx waits for d or ctx cancellation; it returns false if ctx was cancelled.
func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// beforeMicroserviceStopped announces OFFLINE on every source, disconnects them, and then
// stops the broker and the HTTP surface through core/service.
//
// Readiness is NOT drained here: core drains the gate and waits out the window before teardown
// reaches this hook, so a call here could only be the second one.
func beforeMicroserviceStopped(ctx context.Context) error {
	// Stop the sources first (announce OFFLINE, disconnect) so no further message can
	// be emitted, THEN stop the writer. When leadership is running, cancelling it makes
	// the loop self-evict (Manager.Stop + lease Release) and exit; we wait for that to
	// unwind. With no sources there is no leadership loop, so stop the Manager directly.
	if leadershipCancel != nil {
		leadershipCancel()
		<-leadershipDone
	} else if Manager != nil {
		Manager.Stop()
	}
	// 🔴 The writers are closed AFTER the sources have stopped (their last term settled its
	// publishes) and BEFORE Svc.Stop drains the connection they publish on, so whatever is
	// still in flight is settled by its own writer and not cut off by the drain. Not a defer:
	// a deferred close runs after Svc.Stop, which is the order this exists to prevent.
	closePublishWriters()
	// 🔴 AFTER the unwind above, never before it: the unwind ends in a lease release, a KV
	// write over the broker connection Svc.Stop drains. Svc then stops the broker and,
	// last, the probe server, so /metrics answers through the whole of this.
	if stopStreamSharding != nil {
		stopStreamSharding()
	}
	return Svc.Stop(ctx)
}

// afterMicroserviceTerminated releases the broker's resources.
func afterMicroserviceTerminated(ctx context.Context) error {
	if stopStreamSharding != nil {
		stopStreamSharding()
	}
	return Svc.Terminate(ctx)
}
