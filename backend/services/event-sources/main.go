// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/devicechain-io/dc-microservice/tracing"
	"os"
	"time"

	"github.com/devicechain-io/dc-microservice/cmddownlink"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/rs/zerolog/log"

	"github.com/devicechain-io/dc-event-sources/commandpull"
	"github.com/devicechain-io/dc-event-sources/integration"

	"github.com/devicechain-io/dc-event-sources/config"
	"github.com/devicechain-io/dc-event-sources/coverage"
	"github.com/devicechain-io/dc-event-sources/credcheck"
	"github.com/devicechain-io/dc-event-sources/graphql"
	"github.com/devicechain-io/dc-event-sources/model"
	processor "github.com/devicechain-io/dc-event-sources/processor"
	esproto "github.com/devicechain-io/dc-event-sources/proto"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/credential"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/governance"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/integrationcodec"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/payloadredact"
	"github.com/devicechain-io/dc-microservice/replaycoverage"
	"github.com/devicechain-io/dc-microservice/service"
	"github.com/devicechain-io/dc-microservice/shardgroups"
	"github.com/devicechain-io/dc-microservice/sourcelimit"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/prometheus/client_golang/prometheus"
)

var (
	stopStreamSharding context.CancelFunc
	servicePeers       *svcclient.Peers
	Microservice       *core.Microservice
	Configuration      *config.EventSourcesConfiguration
	EventSources       []core.LifecycleComponent

	// Svc owns the managers below and the order of all four of their lifecycle phases.
	Svc *service.Service

	NatsManager *messaging.NatsManager

	// SecretTransit seals a device's presented credential secret before the event is
	// published, so the inbound stream never stores a password as sent. Derived from the
	// instance root key at start; the service does not start without it.
	SecretTransit *credential.SecretTransit

	// RateLimiter meters inbound events per tenant against the platform ingest
	// ceiling; over-limit events are shed at the receive point before decode. It
	// meters on WALL-CLOCK arrival and serves every authenticated source that is
	// keeping up (HTTP ingest is metered in HttpRateLimiter).
	RateLimiter *core.TenantRateLimiter

	// BacklogRateLimiter meters events being drained from the capture stream well
	// after they were sent, on the SEND timeline rather than on arrival (ADR-030 I4).
	//
	// It is a second limiter rather than a second clock on the first one, and that
	// separation is load-bearing rather than tidiness. On the shared-bucket design this
	// replaces, feeding ONE bucket both wall-clock arrivals and hours-old send times
	// rewound its clock on every backlog message and re-accrued it on every live one,
	// minting roughly `burst` admissions per interleave (one second of consumer lag
	// turned a 100/s ceiling into ~2000 admissions). core.TenantRateLimiter now keeps
	// each bucket's clock from going backwards, so that interleave can no longer mint —
	// but one bucket still could not meter both correctly: once a live post has moved
	// its clock to now, every backlog message is charged at now too, and a compliant
	// drain would be shed as if it had all arrived at once.
	//
	// So each bucket meters the clock it belongs to: the live bucket only ever sees
	// now, the backlog bucket only ever sees broker append times. Those are not
	// monotonic (a stream leader change between servers whose clocks disagree steps
	// them backwards); a backwards step costs over-shedding, never minting.
	//
	// The cost is that a tenant who is simultaneously live AND draining a real
	// backlog can be admitted up to twice their ceiling for the duration of the
	// drain (three times, with HTTP; see HttpRateLimiter). That is bounded and
	// predictable — where an unbounded, lag-scaled bypass is a different category of
	// problem entirely.
	BacklogRateLimiter *core.TenantRateLimiter

	// HttpRateLimiter meters HTTP ingest, and only HTTP ingest: every message whose
	// tenant is a string the sender chose before any credential was checked
	// (processor.OriginUntrusted).
	//
	// It is separate from RateLimiter because HTTP admits a message BEFORE the device
	// credential in its body is checked. Anyone who can reach the HTTP port and knows a
	// tenant's name can post as that tenant; on a shared allowance such a caller could
	// spend it and shed the tenant's captured MQTT telemetry, which the capture source
	// acks away — permanent loss of data the broker had already PUBACKed. Separate, the
	// most such a caller can exhaust is the tenant's HTTP allowance, which is
	// unavoidable while HTTP admits before it authenticates.
	//
	// The residual: this limiter resolves the same ceiling as the other two, so a
	// tenant sending over HTTP while its authenticated traffic is live and draining a
	// backlog can be admitted up to three times its ceiling per replica.
	//
	// It alone holds the bounded pool of unconfirmed tenant names and the shared
	// overflow bucket past it (core.TenantRateLimiter.AllowUntrusted). On an instance
	// with no user-management no name is ever confirmed (a static ceiling confirms
	// nothing untrusted), so during a spray of invented names past the pool a real
	// tenant's HTTP traffic can land in the overflow too. Before this limiter existed a
	// real tenant's own authenticated traffic promoted it to a confirmed bucket on the
	// shared limiter; that no longer happens. Such an instance is a development
	// topology (the chart always wires user-management) and the result is still bounded.
	HttpRateLimiter *core.TenantRateLimiter

	// ReadingRateLimiter, BacklogReadingRateLimiter and HttpReadingRateLimiter are the
	// READING-stage counterparts of RateLimiter, BacklogRateLimiter and HttpRateLimiter:
	// each charges a decoded message's readings, over the same resolver as its message
	// counterpart wrapped in governance.ReadingCeiling, with the same contention shedding
	// (live and HTTP shed, backlog never). They carry no unresolved or overflow counter:
	// the message stage already counts each message once.
	ReadingRateLimiter        *core.TenantRateLimiter
	BacklogReadingRateLimiter *core.TenantRateLimiter
	HttpReadingRateLimiter    *core.TenantRateLimiter

	// IntegrationRateLimiter and IntegrationReadingRateLimiter meter the inbound-integration route
	// (processor.OriginIntegration) apart from every other path: its tenant is proven by the
	// pre-check, so these are confirmed buckets at the tenant's own ceiling, and integration traffic
	// never spends the allowance captured MQTT traffic does nor the unauthenticated HTTP pool.
	IntegrationRateLimiter        *core.TenantRateLimiter
	IntegrationReadingRateLimiter *core.TenantRateLimiter

	// TenantGone is the FAIL-CLOSED reading of the deleted-tenant lifecycle, shared with the
	// envelope walks so an evicted round is not stepped past for an erased tenant: true unless a
	// fresh answer says the tenant is active. Nil when user-management is unconfigured.
	TenantGone func(string) bool
	// ShedPriorityResolver resolves a tenant's ADR-063 shed priority (band) from
	// user-management, cached like the ingest ceiling. It is what turns the contention
	// floor into a per-tenant shed factor and what labels a shed by its class. nil when
	// user-management is not configured (the degenerate no-overrides path), in which
	// case every tenant resolves to the fail-safe bronze band.
	ShedPriorityResolver *governance.ShedPriorityResolver

	// IngestMeteringMode is how the ingest gate meters a message (see IngestMeteringEnv); legacy unless the
	// operator chose otherwise. LagCredit is the lag-credited gate, built only in lagCredit mode.
	IngestMeteringMode = IngestMeteringLegacy
	LagCredit          *processor.LagCreditIngest
	// ingestBaseCeiling and ingestShedPriority are the BASE (never shed-adjusted) ceiling resolver and the
	// shed-priority lookup buildRateLimiter built, kept for the lag-credited gate, which applies the
	// contention factor itself (a separate bucket) instead of tightening the ceiling.
	ingestBaseCeiling  core.TenantCeilingResolver
	ingestShedPriority func(string) (int, bool)
	// ingestUnresolved counts admissions metered at the platform default for want of the tenant's own
	// ceiling (governance_unresolved_admissions_total); the lag-credited gate reports to the same counter.
	ingestUnresolved func(core.CeilingSource)

	// Messaging.
	InboundEventsWriter messaging.MessageWriter
	// IntegrationUplinksWriter writes the integration route's IntegrationUplink events, which go to
	// their own stream and never to InboundEventsWriter's (streams.IntegrationUplinks says why).
	IntegrationUplinksWriter messaging.MessageWriter

	// LpwanDownlinkEventsWriter writes the network server's downlink reports (a ChirpStack ack or
	// txack) the integration route accepted, to the stream outbound-connectors reads.
	LpwanDownlinkEventsWriter messaging.MessageWriter
	// InboundEnvelopeMetrics are the instruments of inbound envelopes (realised k, linger paid,
	// settlement counters). Built once with the other instruments; nil-safe, so it exists whether
	// or not the setting is on.
	InboundEnvelopeMetrics *messaging.EnvelopeMetrics
	// HTTPGroupCommit is the HTTP path's group commit, non-nil only with
	// infrastructure.messaging.envelopes.inbound on. Built in createNatsComponents, stopped with the sources.
	HTTPGroupCommit    *processor.HTTPEnvelopes
	FailedDecodeWriter messaging.MessageWriter
	// ExternalPublishers are the publishers of the external MQTT sources, one per source and
	// each built ONCE for the life of the process (not per lease term: a writer holds a reply
	// subscription until the connection closes). Built in INITIALIZE with the sources, given
	// their writers in createNatsComponents, closed in beforeMicroserviceStopped.
	ExternalPublishers []*processor.AsyncEventPublisher
	// CaptureReader is the durable consumer of raw device telemetry (ADR-030
	// amendment). It is the gateway's ingest path: the broker stores a device's
	// publish here itself, so the message is in a stream before our code runs (the
	// PUBACK does not wait for this stream; see streams.DeviceEventsCapture). Shared across pods — one durable, messages distributed — which is what
	// lets event-sources scale past a single replica at all.
	CaptureReader messaging.MessageReader
	// MqttFailClosedMetrics, MqttFailClosedWatch and MqttMessageStore are the fail-closed
	// MQTT acknowledgement's (infrastructure.nats.mqttFailClosed; see messaging.
	// ReconcileMqttFailClosed). The metrics and the store state stay zero with the setting
	// off. The metrics are built once, in INITIALIZE; the store is declared in
	// createNatsComponents, ahead of every reader; the watch runs from start to stop in every
	// pod (with the setting off it writes nothing on a store that carries no mark of this
	// instance, and exports nothing).
	MqttFailClosedMetrics *messaging.MqttFailClosedMetrics
	MqttFailClosedWatch   *messaging.MqttFailClosedWatch
	// MqttStoreBoundMetrics and MqttStoreBoundWatch keep the gateway's streams bounded as the
	// gateway creates them (on the first device connection, long after startup). Every pod,
	// whatever mqttFailClosed says.
	MqttStoreBoundMetrics *messaging.MqttStoreBoundMetrics
	MqttStoreBoundWatch   *messaging.MqttStoreBoundWatch
	MqttMessageStore      messaging.MqttMessageStoreState
	// StoreSource is the gateway source over the MQTT message store's events durable
	// (processor.GatewayJetStreamSource.UseMessageStore), built beside GatewaySource with the
	// same decoder and gates, and started by mqttStoreIngest rather than with EventSources: a
	// pod with the setting off starts it only once it sees the store marked for this instance.
	StoreSource *processor.GatewayJetStreamSource
	// GatewaySource is the capture-stream source, held from the INITIALIZE phase
	// (where sources are built) so that START (where readers are created) can hand
	// it CaptureReader. nil when no source is pointed at the platform broker.
	GatewaySource *processor.GatewayJetStreamSource
	// GatewaySourceId is that source's configured id, recorded WHERE THE SOURCE IS
	// BUILT rather than re-derived. The broker-presence tap emits under it, and the one
	// thing that must not happen is a second expression for "which source is the
	// platform broker": the dispatch below is exact string equality against the NATS
	// hostname, and a copy of that test would drift from it silently, leaving presence
	// attributed to a source no device's events carry.
	GatewaySourceId string

	// ingestGate is the ONE admission gate every transport passes: the ADR-077 refusal
	// for a deleted tenant over the ADR-023 per-tenant ceiling. Package-scoped because
	// the broker-presence tap needs it too, and it must be the SAME gate — a presence
	// event is a durable write into a tenant, so a path around it would be a path
	// around both the erasure refusal and the ceiling.
	ingestGate processor.RateGate
	// readingGate is the reading stage every transport passes after decode, built once
	// over the three reading limiters and shared like ingestGate.
	readingGate processor.ReadingGate

	// Metrics
	MessagesCounter     *prometheus.CounterVec
	DecodedCounter      *prometheus.CounterVec
	FailedDecodeCounter *prometheus.CounterVec
	RateLimitedCounter  *prometheus.CounterVec
	// ReadingLimitedCounter counts decoded messages shed at the per-tenant ingest ceiling
	// for the readings they carry, and ReadingsRateLimitedCounter the readings in them.
	// Apart from RateLimitedCounter because such a message WAS received (it is counted on
	// total_inbound_messages), where a message RateLimitedCounter counts was not; keeping
	// them apart keeps "received minus rate-limited" meaning what it meant.
	ReadingLimitedCounter      *prometheus.CounterVec
	ReadingsRateLimitedCounter *prometheus.CounterVec
	// DeviceShareLimitedCounter counts captured messages shed at their DEVICE's share of the
	// tenant's ceiling, by stage (message or reading); DeviceShareUntrackedCounter counts charges
	// the share could not track because its table was full, which fell through to the tenant
	// ceiling. Neither carries a tenant or a device label: both are unbounded.
	DeviceShareLimitedCounter   *prometheus.CounterVec
	DeviceShareUntrackedCounter *prometheus.CounterVec
	// TenantGoneCounter counts inbound messages refused because their tenant has been
	// deleted (ADR-077). Apart from RateLimitedCounter because the two mean opposite
	// things: a rate shed is a tenant pressing against a ceiling, this is the platform
	// refusing to write into data being erased. Labelled by SOURCE only — never by
	// tenant, whose values here are exactly the unverified strings off the wire
	// (ADR-023 G.3).
	TenantGoneCounter *prometheus.CounterVec
	// PlacementUnavailableCounter counts captured messages held during a placement outage.
	PlacementUnavailableCounter prometheus.Counter
	PlacementHeldGauge          *prometheus.GaugeVec
	// PlacementHoldFallbackCounter counts final deliveries that fell back to unheld, by reason.
	PlacementHoldFallbackCounter *prometheus.CounterVec
	// BackpressureCounter counts inbound messages refused because inbound-events is applying
	// backpressure: a reader of it is so far behind that accepting more would discard events
	// it has not read. Apart from RateLimitedCounter because the cause is the platform, not
	// the tenant. Labelled by SOURCE only.
	BackpressureCounter *prometheus.CounterVec
	// InvalidEventTimeCounter counts inbound messages refused because a timestamp on
	// them — the envelope's or any entry's — is not an RFC3339 instant, or is more than
	// eventtime.MaxAge (366 days) before the platform received the message. A subset of
	// FailedDecodeCounter, kept separate because a fleet with wrong clocks is a
	// different operational fact from a broken payload shape.
	InvalidEventTimeCounter *prometheus.CounterVec
	// TooManyReadingsCounter counts inbound messages refused for carrying more readings
	// than one event may hold (eventlimit.MaxReadingsPerEvent). Also a subset of
	// FailedDecodeCounter, and separate for the same reason: this one names a fleet whose
	// BATCH SIZE needs lowering, which is a firmware conversation, not a bug report. It is the
	// only signal that a device is losing nothing but delivering nothing either.
	TooManyReadingsCounter *prometheus.CounterVec
	// CredentialInMqttBodyCounter counts events refused because they arrived over the platform
	// MQTT broker, which had already authenticated the device, and still carried a credential
	// in the body. Also a subset of FailedDecodeCounter, and the one an operator acts on: the
	// device's secret was written to the capture stream by the broker before any platform code
	// ran, so a counted device's credential should be treated as exposed and rotated. The
	// device itself is NOT told (the broker PUBACKed at capture); this counter and the
	// failed-decode record, which names the device, are the only signals.
	CredentialInMqttBodyCounter *prometheus.CounterVec
	// EarlyCloseCounter counts connections to an HTTP ingest listener that closed
	// before delivering a request. It is the only external signal that the listener's
	// header bound is closing connections at all: net/http closes them itself, before
	// any handler runs, so there is no event, no error and nothing in the pipeline to
	// attribute a cut-off device to. Labelled by SOURCE only — a connection that never
	// sent a request named no tenant.
	EarlyCloseCounter *prometheus.CounterVec

	// IntegrationRequestsCounter, IntegrationUplinksCounter, IntegrationFlattenSkippedCounter and
	// IntegrationUnregisteredOverflowCounter are the inbound-integration route's accounting. None
	// carries a tenant or an integration name: both are strings a sender chose before its
	// credential was checked. Every series is exported at zero from the start, so the first
	// refusal after a restart is an increase.
	IntegrationRequestsCounter             *prometheus.CounterVec
	IntegrationUplinksCounter              *prometheus.CounterVec
	IntegrationDownlinkReportsCounter      *prometheus.CounterVec
	IntegrationFlattenSkippedCounter       *prometheus.CounterVec
	IntegrationUnregisteredOverflowCounter prometheus.Counter
	// The payload-decoder selection's accounting, under the same rule: no tenant, no integration.
	IntegrationDecoderLookupsCounter          *prometheus.CounterVec
	IntegrationDecoderProbeUnsupportedCounter prometheus.Counter
	// DeviceUplinkRequestsCounter and DeviceUplinkChargedCounter report the device-uplink route.
	DeviceUplinkRequestsCounter      *prometheus.CounterVec
	DeviceUplinkMessagesCounter      *prometheus.CounterVec
	DeviceUplinkChargedCounter       prometheus.Counter
	IntegrationDecoderChargedCounter prometheus.Counter

	// CommandPullRequestsCounter and CommandPullPollersGauge are the HTTP command pull's accounting,
	// under the same rule: no tenant and no device, both being strings a sender chose.
	CommandPullRequestsCounter *prometheus.CounterVec
	CommandPullPollersGauge    prometheus.Gauge
	// integrationUndecoded batches the undecoded-uplink markers and is run from start to stop.
	integrationUndecoded               []*integration.Undecoded
	IntegrationUndecodedDroppedCounter prometheus.Counter

	// ExternalMqttOwnerGauge is 1 on the pod that reads an external MQTT source and 0 on
	// every other, per source; see processor.OwnedMqttSource.
	ExternalMqttOwnerGauge *prometheus.GaugeVec
	// NotOwnerCounter counts messages an external broker delivered to a pod that had
	// already lost the source, which are dropped rather than stored a second time.
	NotOwnerCounter *prometheus.CounterVec
	// PublishFailedCounter counts external MQTT queue expirations and failed or
	// unconfirmed publishes. A missing acknowledgement leaves delivery uncertain.
	PublishFailedCounter *prometheus.CounterVec

	StoreReportDrops *prometheus.CounterVec

	// BuildDroppedCounter counts decoded events whose inbound-events message could not be built, by
	// source and cause (see the buildDrop* constants): the event is dropped, never published as sent.
	// HTTP answers such a request 500, and the other transports settle the message, so each is an
	// event stored nowhere.
	BuildDroppedCounter *prometheus.CounterVec

	// IngestRefusedCounter counts the requests HTTP /events refused synchronously with a 401, by
	// source and reason (processor.RefusedUnknownTenant, processor.RefusedCredential). The sender
	// is told one thing for both; the operator is told which.
	IngestRefusedCounter *prometheus.CounterVec
	// CredentialCheckCounter counts the credential check's calls to device-management by outcome
	// (accepted, rejected, error), and CredentialCheckSkippedCounter the checks not made by reason
	// (busy, held, probing, table_full): each skipped check is a request accepted unchecked.
	CredentialCheckCounter        *prometheus.CounterVec
	CredentialCheckSkippedCounter *prometheus.CounterVec
	// TenantDirectory answers whether a tenant is known not to exist, from the same cache the
	// ingest ceiling is resolved through. nil when user-management is not configured.
	TenantDirectory *governance.TenantLimitResolver

	// ShedAcknowledgedCounter counts messages shed at the per-tenant ingest ceiling from an MQTT
	// source, every one of which the device (or the operator's broker) had ALREADY been told
	// arrived: a PUBACK is sent before this service reads the message, and a shed message is
	// acknowledged and dropped. So unlike an HTTP shed, which answers 429 and is retried, each of
	// these is a stored-nowhere message. It is in addition to the rate and reading shed counters,
	// which also count HTTP; it exists so an alert can name exactly the sheds that lose data.
	ShedAcknowledgedCounter *prometheus.CounterVec
	// acknowledgedShedSources is the set of configured source ids whose transport is MQTT, built
	// once when the metrics are initialised and read-only after.
	acknowledgedShedSources map[string]struct{}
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
			Preprocess:  beforeMicroserviceTerminated,
			Postprocess: func(context.Context) error { return nil },
		},
	}
	Microservice = core.NewMicroservice(callbacks)
	Microservice.Run()
}

// Parses the configuration from raw bytes.
func parseConfiguration() error {
	config := &config.EventSourcesConfiguration{}
	err := core.LoadConfiguration(Microservice.MicroserviceConfigurationRaw, config)
	if err != nil {
		return err
	}
	Configuration = config
	return nil
}

// Initialize metrics.
func initializeMetrics() {
	MessagesCounter = Microservice.NewCounterVec(
		"total_inbound_messages",
		"Count of total inbound messages from event sources",
		[]string{"source"})
	DecodedCounter = Microservice.NewCounterVec(
		"total_msg_decode_successful",
		"Count of total messages successfully decoded",
		[]string{"source"})
	FailedDecodeCounter = Microservice.NewCounterVec(
		"total_msg_failed_decode",
		"Count of total messages that failed to decode",
		[]string{"source"})
	RateLimitedCounter = Microservice.NewCounterVec(
		"total_msg_rate_limited",
		"Count of inbound messages shed at the per-tenant ingest ceiling, by ADR-063 shed class",
		// shed_class is the ADR-063 P4 bounded label — a shed is attributed to the
		// tenant's class (gold/silver/bronze/best-effort), NOT the tenant (which is an
		// unbounded, attacker-influenceable cardinality vector, ADR-023 G.3). It lets an
		// operator see WHICH tier is being shed under a contention floor without leaking
		// per-tenant cardinality into the metric.
		[]string{"source", "shed_class"})
	ReadingLimitedCounter = Microservice.NewCounterVec(
		"total_msg_reading_limited",
		"Count of decoded inbound messages shed at the per-tenant ingest ceiling for the readings they carry, by shed class",
		[]string{"source", "shed_class"})
	ReadingsRateLimitedCounter = Microservice.NewCounterVec(
		"total_readings_rate_limited",
		"Count of decoded readings shed at the per-tenant ingest ceiling, by shed class",
		[]string{"source", "shed_class"})
	DeviceShareLimitedCounter = Microservice.NewCounterVec(
		"total_msg_device_share_limited",
		"Count of captured messages shed because their device exceeded its share of the tenant's ingest ceiling, by stage (message or reading)",
		// stage only: a device or tenant label would be an unbounded cardinality vector. The
		// share logs the device it shed, at a bounded rate, for an operator to find it.
		[]string{"stage"})
	DeviceShareUntrackedCounter = Microservice.NewCounterVec(
		"total_device_share_untracked",
		"Count of captured-message charges admitted past the per-device share because its device table was full; each was still metered against the tenant's ceiling",
		[]string{"stage"})
	InvalidEventTimeCounter = Microservice.NewCounterVec(
		"total_msg_invalid_event_time",
		"Count of inbound messages refused because a timestamp on them is not an RFC3339 instant or is more than 366 days before the platform received the message",
		[]string{"source"})
	TooManyReadingsCounter = Microservice.NewCounterVec(
		"total_msg_too_many_readings",
		"Count of inbound messages refused for carrying more readings than one event may hold",
		// SOURCE only, never tenant (ADR-023 G.3) — the tenant on an undecodable
		// message is an unverified string off the wire.
		[]string{"source"})
	CredentialInMqttBodyCounter = Microservice.NewCounterVec(
		"total_msg_credential_in_mqtt_body",
		"Count of inbound messages on the platform MQTT broker that carried a credential in the body, which the broker's own authentication of the device makes unnecessary: refused",
		// SOURCE only, never tenant (ADR-023 G.3), like every refusal counter on this path.
		[]string{"source"})
	EarlyCloseCounter = Microservice.NewCounterVec(
		"total_http_connections_closed_before_request",
		"Count of connections to an HTTP ingest listener that closed before delivering a request — "+
			"a header-timeout close, but equally a port scan, a TCP health check or a client that hung up",
		[]string{"source"})
	InboundEnvelopeMetrics = messaging.NewEnvelopeMetrics(Microservice, "inbound")
	BackpressureCounter = Microservice.NewCounterVec(
		"total_msg_backpressured",
		"Count of inbound messages refused because the ingest pipeline is applying backpressure "+
			"(a consumer's unread backlog is near its stream's ceiling, or the full stream is close to "+
			"discarding the messages it has not read)",
		[]string{"source"})
	TenantGoneCounter = Microservice.NewCounterVec(
		"total_msg_tenant_deleted",
		"Count of inbound messages refused because their tenant has been deleted and its data is being reclaimed",
		[]string{"source"})
	PlacementUnavailableCounter = Microservice.NewCounter(
		"total_msg_placement_unavailable",
		"Count of captured messages left unacknowledged because shard placement is unavailable")
	PlacementHeldGauge = Microservice.NewGaugeVec(
		"placement_held_messages",
		"Captured final deliveries held while shard placement is unavailable",
		[]string{"source"})
	PlacementHoldFallbackCounter = Microservice.NewCounterVec(
		"total_placement_hold_fallback",
		"Captured final deliveries not held (reason full) or no longer held (reason expired) during a placement outage; "+
			"each is left unacknowledged for the max-delivery recorder",
		[]string{"source", "reason"})
	ExternalMqttOwnerGauge = Microservice.NewGaugeVec(
		"external_mqtt_owner",
		"1 on the pod that reads an external MQTT broker source, 0 on the others; per source, the sum across pods should be 1",
		[]string{"source"})
	NotOwnerCounter = Microservice.NewCounterVec(
		"total_msg_not_owner",
		"Count of messages from an external MQTT broker dropped because this pod no longer owns the source "+
			"(another pod has taken it over and reads the same messages)",
		[]string{"source"})
	PublishFailedCounter = Microservice.NewCounterVec(
		"total_msg_publish_failed",
		"External MQTT messages discarded at the local queue limit or whose inbound publish failed or was "+
			"unconfirmed. An acknowledgement timeout can still be followed by delivery on reconnect.",
		[]string{"source"})
	StoreReportDrops = Microservice.NewCounterVec("mqtt_store_reports_dropped_total",
		"Device reports dropped by the MQTT store forwarder, by reason.", []string{"reason"})
	StoreReportDrops.WithLabelValues(processor.ReportSourceGone)
	BuildDroppedCounter = Microservice.NewCounterVec(
		"total_msg_build_dropped",
		"Count of decoded events dropped because their inbound-events message could not be built, by cause: "+
			"no tenant, no transit key, a credential that could not be sealed, or a marshal failure. "+
			"HTTP answers 500 for each; no transport stores them",
		[]string{"source", "cause"})
	IngestRefusedCounter = Microservice.NewCounterVec(
		"total_http_ingest_refused",
		"Count of HTTP /events requests refused synchronously with a 401, by reason: the tenant in the path "+
			"does not exist, or the credential in the body does not authenticate. The sender sees one answer "+
			"for both. A body that does not decode, addressed to a tenant that does not exist, is counted "+
			"as unknown_tenant too, and answered as any malformed body",
		[]string{"source", "reason"})
	CredentialCheckCounter = Microservice.NewCounterVec(
		"total_http_credential_checks",
		"Count of calls the HTTP credential check made to device-management, by outcome. A device posting "+
			"with a verdict already remembered makes no call",
		[]string{"outcome"})
	CredentialCheckSkippedCounter = Microservice.NewCounterVec(
		"total_http_credential_checks_skipped",
		"Count of HTTP credential checks not made, by reason: the in-flight bound (busy), the credential "+
			"is held off after repeated failures (held), another check of the same credential is in flight "+
			"(probing), or the failure table is full (table_full). The "+
			"request is accepted unchecked and device-management decides, as it always did",
		[]string{"reason"})
	for _, outcome := range []string{"accepted", "rejected", "error"} {
		CredentialCheckCounter.WithLabelValues(outcome)
	}
	for _, reason := range []string{"busy", "held", "probing", "table_full"} {
		CredentialCheckSkippedCounter.WithLabelValues(reason)
	}
	ShedAcknowledgedCounter = Microservice.NewCounterVec(
		"total_msg_shed_acknowledged",
		"Count of messages from an MQTT source shed at the per-tenant ingest ceiling after the device had "+
			"already been acknowledged (PUBACK), by message or by the readings it carried. Each one is lost, "+
			"not deferred; HTTP sheds are answered 429 and are not counted here",
		[]string{"source"})
	acknowledgedShedSources = mqttSourceIDs()
	for source := range acknowledgedShedSources {
		ShedAcknowledgedCounter.WithLabelValues(source) // exported at 0, so the first shed is an increase
	}
	initializeLagCreditMetrics()
	initializeIntegrationMetrics()
	initializeCommandPullMetrics()
	seedRefusalCounters(configuredSourceIDs())
	initializePresenceMetrics()
}

// initializeIntegrationMetrics registers the inbound-integration route's counters and exports
// every series at zero.
func initializeIntegrationMetrics() {
	IntegrationRequestsCounter = Microservice.NewCounterVec(
		"integration_requests_total",
		"Count of requests to the inbound-integration route by integration type and result. A request has "+
			"one result; precheck_stale and resolve_stale are counted in addition to it, for a request answered "+
			"from a last-known-good authentication or device lookup because device-management could not be asked",
		[]string{"type", "result"})
	IntegrationUplinksCounter = Microservice.NewCounterVec(
		"integration_uplinks_total",
		"Count of uplinks read from accepted integration requests by what became of each",
		[]string{"result"})
	IntegrationDownlinkReportsCounter = Microservice.NewCounterVec(
		"integration_downlink_reports_total",
		"Count of network-server downlink reports (ChirpStack ack and txack) read from accepted integration "+
			"requests by what became of each. unknown_device is a report for a device the integration does not govern",
		[]string{"result"})
	for _, r := range processor.IntegrationDownlinkReportResults {
		IntegrationDownlinkReportsCounter.WithLabelValues(r)
	}
	IntegrationFlattenSkippedCounter = Microservice.NewCounterVec(
		"integration_flatten_skipped_total",
		"Count of leaves of a network server's decoded object that were not stored as readings, by reason",
		[]string{"reason"})
	IntegrationUndecodedDroppedCounter = Microservice.NewCounter(
		"integration_undecoded_dropped_total",
		"Count of undecoded-uplink tallies not recorded on an integration because too many integrations were waiting to be written")
	IntegrationUnregisteredOverflowCounter = Microservice.NewCounter(
		"integration_unregistered_overflow_total",
		"Count of unregistered-device sightings not recorded because an integration already records the most it may")
	IntegrationDecoderLookupsCounter = Microservice.NewCounterVec(
		"integration_decoder_lookups_total",
		"Count of payload-decoder plan lookups made for resolved integration uplinks, by result. unsupported "+
			"is a device-management that predates payload decoders (a rolling upgrade): those uplinks are "+
			"flattened as before, and are counted here and not as an error",
		[]string{"result"})
	IntegrationDecoderProbeUnsupportedCounter = Microservice.NewCounter(
		"integration_decoder_probe_unsupported_total",
		"Count of calls to device-management's integrationDecoder query that a device-management without "+
			"the query answered with a validation error. Non-zero outside a rolling upgrade means "+
			"device-management is older than event-sources")
	IntegrationDecoderChargedCounter = Microservice.NewCounter(
		"integration_decoder_charged_readings_total",
		"Count of readings charged at the reading gate for integration uplinks carried to a payload decoder")
	DeviceUplinkRequestsCounter = Microservice.NewCounterVec(
		"device_uplink_requests_total",
		"Count of requests to the device-uplink route (a device's own payload, read by its type's decoder) by result",
		[]string{"result"})
	DeviceUplinkMessagesCounter = Microservice.NewCounterVec(
		"device_uplink_messages_total",
		"Count of raw payloads a device published to its own MQTT uplink topic (read by its type's decoder) by result",
		[]string{"result"})
	DeviceUplinkChargedCounter = Microservice.NewCounter(
		"device_uplink_charged_readings_total",
		"Count of readings charged at the reading gate for device uplinks carried to a payload decoder")
	for _, r := range processor.DeviceUplinkResults {
		DeviceUplinkRequestsCounter.WithLabelValues(r)
		DeviceUplinkMessagesCounter.WithLabelValues(r)
	}
	for _, r := range processor.IntegrationDecoderLookupResults {
		IntegrationDecoderLookupsCounter.WithLabelValues(r)
	}
	for _, t := range processor.IntegrationTypes {
		for _, r := range processor.IntegrationRequestResults {
			IntegrationRequestsCounter.WithLabelValues(t, r)
		}
	}
	for _, r := range processor.IntegrationUplinkResults {
		IntegrationUplinksCounter.WithLabelValues(r)
	}
	for _, r := range integrationcodec.SkipReasons {
		IntegrationFlattenSkippedCounter.WithLabelValues(r)
	}
}

// initializeCommandPullMetrics registers the HTTP command pull's accounting and exports every
// series at zero, so the first refusal after a restart is an increase.
func initializeCommandPullMetrics() {
	CommandPullRequestsCounter = Microservice.NewCounterVec(
		"http_command_pull_requests_total",
		"Count of requests to the HTTP command pull by operation (poll, ack, response) and result. "+
			"unauthorized, forbidden, source_limited and poller_cap are refusals; unavailable is a "+
			"platform failure the device is told to retry",
		[]string{"op", "result"})
	CommandPullPollersGauge = Microservice.NewGauge(
		"http_command_pull_pollers",
		"Number of HTTP command polls this replica is holding open right now, across tenants")
	for _, op := range processor.CommandPullOps {
		for _, r := range processor.CommandPullResults {
			CommandPullRequestsCounter.WithLabelValues(op, r)
		}
	}
}

// commandPullMetrics is the route's reporting, reading the collectors when called: the route is
// built before they are registered.
func commandPullMetrics() processor.CommandPullMetrics {
	return processor.CommandPullMetrics{
		Request: func(op, result string) {
			if CommandPullRequestsCounter != nil {
				CommandPullRequestsCounter.WithLabelValues(op, result).Inc()
			}
		},
		Pollers: func(delta int) {
			if CommandPullPollersGauge != nil {
				CommandPullPollersGauge.Add(float64(delta))
			}
		},
	}
}

// The per-source allowance for HTTP command pull requests. Every request asks device-management to
// prove its token, so unlike the integration route nothing is answered from memory and every
// request is charged: a burst of 600 and one more every 20 ms (50 a second sustained) per source
// address, which a fleet behind one NAT polling every 25 seconds does not approach, and which
// makes guessing a 256-bit token from one address pointless.
const (
	commandPullSourceBurst = 600
	commandPullSourceEvery = 20 * time.Millisecond
	commandPullSourceKeys  = 4096
)

// buildCommandPullRoute builds the HTTP command pull over a service-token client holding
// device:read (to prove the token) and command:claim (to hand out, acknowledge and settle
// commands). It returns nil, with the reason logged, when device-management or command-delivery
// cannot be reached from here: the routes then answer 503 rather than authenticating against
// nothing.
func buildCommandPullRoute(peers *svcclient.Peers) *processor.CommandPullRoute {
	infra := Microservice.InstanceConfiguration.Infrastructure
	if infra.ServiceAuth.Secret == "" || !infra.UserManagement.Endpoint().Configured() ||
		!infra.DeviceManagement.Endpoint().Configured() ||
		!infra.CommandDelivery.Endpoint().Configured() {
		log.Warn().Msg("Service secret or user-management, device-management or command-delivery endpoint not " +
			"configured - the HTTP command pull will answer 503.")
		return nil
	}
	trusted, err := infra.Http.TrustedProxyPrefixes()
	if err != nil {
		log.Error().Err(err).Msg("infrastructure.http.trustedProxies is invalid - the HTTP command pull will answer 503.")
		return nil
	}
	sources, err := sourcelimit.New(sourcelimit.Limits{Burst: commandPullSourceBurst, Every: commandPullSourceEvery, MaxKeys: commandPullSourceKeys})
	if err != nil {
		log.Error().Err(err).Msg("Unable to build the HTTP command pull source limiter - the route will answer 503.")
		return nil
	}
	client := peers.Client(auth.DeviceRead, auth.CommandClaim)
	dmURL := infra.DeviceManagement.Endpoint().GraphQLURL()
	cdURL, _ := peers.URL(infra.CommandDelivery.Endpoint())
	return &processor.CommandPullRoute{
		Backend:             commandpull.New(client, dmURL, cdURL),
		Sources:             sources,
		TrustedProxies:      trusted,
		MaxPollersPerTenant: Configuration.HttpIngest.CommandPollCap(),
		Metrics:             commandPullMetrics(),
	}
}

// integrationMetrics is the route's reporting, reading the counters when called: the route is
// built before the counters are registered.
func integrationMetrics() processor.IntegrationMetrics {
	return processor.IntegrationMetrics{
		Request: func(t, result string) {
			if IntegrationRequestsCounter != nil {
				IntegrationRequestsCounter.WithLabelValues(t, result).Inc()
			}
		},
		Uplink: func(result string) {
			if IntegrationUplinksCounter != nil {
				IntegrationUplinksCounter.WithLabelValues(result).Inc()
			}
		},
		DownlinkReport: func(result string) {
			if IntegrationDownlinkReportsCounter != nil {
				IntegrationDownlinkReportsCounter.WithLabelValues(result).Inc()
			}
		},
		FlattenSkipped: func(reason string, n int) {
			if IntegrationFlattenSkippedCounter != nil {
				IntegrationFlattenSkippedCounter.WithLabelValues(reason).Add(float64(n))
			}
		},
		UnregisteredOverflow: func() {
			if IntegrationUnregisteredOverflowCounter != nil {
				IntegrationUnregisteredOverflowCounter.Inc()
			}
		},
		DecoderLookup: func(result string) {
			if IntegrationDecoderLookupsCounter != nil {
				IntegrationDecoderLookupsCounter.WithLabelValues(result).Inc()
			}
		},
		DecoderCharge: func(n int) {
			if IntegrationDecoderChargedCounter != nil {
				IntegrationDecoderChargedCounter.Add(float64(n))
			}
		},
	}
}

// The per-source allowance for requests the inbound-integration pre-check would have to ask
// device-management about: a burst of 60 and one more every 200 ms (5 a second sustained). A network
// server's steady traffic is answered from the pre-check's memory and is not charged, so this meets
// only first sights, rotated or wrong tokens and guesses.
const (
	integrationSourceBurst = 60
	integrationSourceEvery = 200 * time.Millisecond
	integrationSourceKeys  = 4096
)

// buildIntegrationRoute builds the inbound-integration route over a service-token client that
// holds device:read and nothing else. It returns nil, with the reason logged, when device-
// management cannot be reached from here (no service secret or no endpoint): the route then
// answers 503 rather than authenticating against nothing.
func buildIntegrationRoute(peers *svcclient.Peers) *processor.IntegrationRoute {
	infra := Microservice.InstanceConfiguration.Infrastructure
	if infra.ServiceAuth.Secret == "" || !infra.UserManagement.Endpoint().Configured() ||
		!infra.DeviceManagement.Endpoint().Configured() {
		log.Warn().Msg("Service secret or user-management or device-management endpoint not configured - " +
			"the inbound-integration route will answer 503.")
		return nil
	}
	// The same typed key, and the same value dcctl renders, that device-management reads for its
	// per-source limits. Without it every sender behind the ingress controller is one address.
	trusted, err := infra.Http.TrustedProxyPrefixes()
	if err != nil {
		log.Error().Err(err).Msg("infrastructure.http.trustedProxies is invalid - the inbound-integration route will answer 503.")
		return nil
	}
	if len(trusted) == 0 {
		log.Warn().Msg("infrastructure.http.trustedProxies is empty: the inbound-integration route's per-source " +
			"limit keys on the ingress, not the sender, so every sender behind it shares one allowance. Name the " +
			"ingress controller's range to key on the client address.")
	}
	sources, err := sourcelimit.New(sourcelimit.Limits{Burst: integrationSourceBurst, Every: integrationSourceEvery, MaxKeys: integrationSourceKeys})
	if err != nil {
		log.Error().Err(err).Msg("Unable to build the inbound-integration source limiter - the route will answer 503.")
		return nil
	}
	client := peers.Client(auth.DeviceRead)
	dmURL := infra.DeviceManagement.Endpoint().GraphQLURL()
	backend := integration.NewDM(client, dmURL)
	undecoded := integration.NewUndecoded(backend, 0, nil, func() {
		if IntegrationUndecodedDroppedCounter != nil {
			IntegrationUndecodedDroppedCounter.Inc()
		}
	})
	integrationUndecoded = append(integrationUndecoded, undecoded)
	route := &processor.IntegrationRoute{
		Auth:           integration.NewAuthenticator(backend, integration.AuthConfig{}),
		Sources:        sources,
		TrustedProxies: trusted,
		Devices:        integration.NewDevices(backend, integration.DeviceConfig{}),
		Decoders: integration.NewDecoders(backend, integration.DecoderConfig{OnUnsupported: func() {
			if IntegrationDecoderProbeUnsupportedCounter != nil {
				IntegrationDecoderProbeUnsupportedCounter.Inc()
			}
		}}),
		Undecoded: undecoded,
		Seal: func(tenant, integrationToken, bearer string) ([]byte, error) {
			if SecretTransit == nil {
				return nil, errors.New("no transit key to seal the integration token with")
			}
			return SecretTransit.SealToken(tenant, credential.IntegrationSealKind(integrationToken), bearer)
		},
		Publish: onIntegrationEventDecoded,
		Metrics: integrationMetrics(),
	}
	if Configuration != nil && Configuration.LpwanDownlink {
		route.PublishDownlink = onDownlinkReport
		route.DownlinkLimiter = sourcelimit.Must(downlinkReportLimits)
	}
	return route
}

// downlinkReportLimits is a tenant's allowance for network-server downlink reports: a burst of 100
// and 20 a second sustained. Reports follow the commands a tenant sends to LoRaWAN devices, which a
// device's duty cycle keeps far below telemetry rates. The limit exists so that one tenant's flood of
// them cannot fill the shared, small stream and evict other tenants' acknowledgements.
var downlinkReportLimits = sourcelimit.Limits{Burst: 100, Every: 50 * time.Millisecond, MaxKeys: 10000}

// buildDeviceUplinkRoute builds the device-uplink route's dependencies, or nil when the operator has
// not turned the route on (httpIngest.deviceUplinks, off by default so a rolling upgrade cannot lose
// an accepted uplink) or device-management cannot be reached from here. The route then does not exist.
func buildDeviceUplinkRoute(ingest config.HttpIngest, peers *svcclient.Peers) *processor.DeviceUplinkRoute {
	if !ingest.DeviceUplinks {
		return nil
	}
	return newDeviceUplinkRoute(peers)
}

const (
	deviceUplinkSourceBurst = 600
	deviceUplinkSourceEvery = 20 * time.Millisecond
	deviceUplinkSourceKeys  = 4096
)

// newDeviceUplinkRoute is the device-uplink route's dependencies, without asking whether an
// operator switched a transport on. The MQTT wire is switched on at the broker (the grant to publish
// to the uplink topic, infrastructure.nats.mqttDeviceUplinks), so this service serves whatever the
// broker captured; nil only when device-management cannot be reached from here.
func newDeviceUplinkRoute(peers *svcclient.Peers) *processor.DeviceUplinkRoute {
	infra := Microservice.InstanceConfiguration.Infrastructure
	// Hostname only, as before the peer migration: the MQTT gateway shares this route, so a
	// stricter check here would change what it does with a captured uplink.
	if infra.DeviceManagement.Hostname == "" {
		return nil
	}
	trusted, err := infra.Http.TrustedProxyPrefixes()
	if err != nil {
		log.Error().Err(err).Msg("Invalid trusted proxies for device uplinks")
		return nil
	}
	sources, err := sourcelimit.New(sourcelimit.Limits{Burst: deviceUplinkSourceBurst, Every: deviceUplinkSourceEvery, MaxKeys: deviceUplinkSourceKeys})
	if err != nil {
		log.Error().Err(err).Msg("Unable to build device uplink source limiter")
		return nil
	}
	client := peers.Client(auth.DeviceRead)
	dmURL := infra.DeviceManagement.Endpoint().GraphQLURL()
	return &processor.DeviceUplinkRoute{
		Sources:        sources,
		TrustedProxies: trusted,
		Plans:          integration.NewDeviceDecoders(integration.NewDM(client, dmURL), integration.DeviceDecoderConfig{}),
		Publish:        onDeviceUplinkDecoded,
		Result: func(result string) {
			if DeviceUplinkRequestsCounter != nil {
				DeviceUplinkRequestsCounter.WithLabelValues(result).Inc()
			}
		},
		Charged: func(n int) {
			if DeviceUplinkChargedCounter != nil {
				DeviceUplinkChargedCounter.Add(float64(n))
			}
		},
		Message: func(result string) {
			if DeviceUplinkMessagesCounter != nil {
				DeviceUplinkMessagesCounter.WithLabelValues(result).Inc()
			}
		},
	}
}

// onDeviceUplinkDecoded publishes a device's own IntegrationUplink, synchronously, to the uplink
// stream. It is the only device-facing publish that may carry that type: the event is stamped with
// the source, any integration mark is cleared (a device has none), the presented credential is
// sealed, and nothing is written to inbound-events.
func onDeviceUplinkDecoded(source string, tenant string, event *model.UnresolvedEvent, payload interface{},
	dedupID string) error {
	event.Source = source
	processor.ClearIntegrationMark(event)
	// The uplink route records a build failure itself (its caller sends it to failed-decode with
	// the device's own bytes), so the builder does not also record one.
	ctx, msg, ok := buildMessage(source, tenant, event, payload, dedupID, false)
	if !ok {
		return processor.ErrEventNotBuilt
	}
	return writeIntegrationUplink(ctx, source, msg)
}

// buildIngestChecks builds the synchronous refusals HTTP /events makes before it answers 202:
// 401 for a tenant that does not exist and for a credential that will not authenticate.
//
// Each half is built only when what it needs is configured, and each fails open: with no
// user-management there is no authority on which tenants exist, and with no device-management
// there is nobody to ask about a credential, so the door is then exactly what it was.
func buildIngestChecks(peers *svcclient.Peers) *processor.IngestChecks {
	checks := &processor.IngestChecks{
		Refused: func(source, reason string) {
			if IngestRefusedCounter != nil {
				IngestRefusedCounter.WithLabelValues(source, reason).Inc()
			}
		},
	}
	if dir := TenantDirectory; dir != nil {
		checks.TenantUnknown = func(ctx context.Context, tenant string) bool {
			// A warm answer is a cache read. Only a tenant never seen before waits, and then
			// for at most the budget: the timer is made for that request alone.
			switch dir.Existence(tenant) {
			case governance.ExistenceNone:
				return true
			case governance.ExistenceKnown:
				return false
			}
			wctx, cancel := context.WithTimeout(ctx, processor.TenantWaitBudget)
			defer cancel()
			return dir.AwaitExistence(wctx, tenant) == governance.ExistenceNone
		}
	}
	infra := Microservice.InstanceConfiguration.Infrastructure
	if infra.ServiceAuth.Secret == "" || !infra.UserManagement.Endpoint().Configured() ||
		!infra.DeviceManagement.Endpoint().Configured() {
		log.Warn().Msg("Service secret or user-management or device-management endpoint not configured - " +
			"HTTP /events will not check a device credential before it answers 202.")
		return checks
	}
	client := peers.Client(auth.DeviceRead)
	dmURL := infra.DeviceManagement.Endpoint().GraphQLURL()
	verifier, err := credcheck.New(credcheck.NewDM(client, dmURL), credcheck.Config{
		OnCall: func(outcome string) {
			if CredentialCheckCounter != nil {
				CredentialCheckCounter.WithLabelValues(outcome).Inc()
			}
		},
		OnSkip: func(reason string) {
			if CredentialCheckSkippedCounter != nil {
				CredentialCheckSkippedCounter.WithLabelValues(reason).Inc()
			}
		},
	})
	if err != nil {
		log.Error().Err(err).Msg("Unable to build the HTTP credential check - /events will not check a credential before it answers 202.")
		return checks
	}
	checks.Credential = verifier
	return checks
}

// contentionLevel is the effective ADR-063 shed level. At GA it is just the operator
// manual floor (the composite L = max(auto, manual) collapses to manual because the
// auto controller is deferred). A function so the deferred runtime signal can slot in
// without touching the shed path.
func contentionLevel() int { return Configuration.Contention.ManualFloor }

// shedAdjusted wraps a base ceiling resolver with the ADR-063 shed factor: at the
// active contention level, a shed class's effective ceiling is lowered (best-effort
// first, then bronze, then silver; gold's factor is always 1.0, so gold's ceiling is
// never touched — the promise). The existing ADR-023 limiter then sheds the overflow
// at its normal 429 path; this adds no new drop, it only tightens the ceiling.
//
// Level 0 (the resting default, contention off) is a fast path: base is returned
// untouched and the shed priority is never resolved, so the whole mechanism is
// zero-cost until an operator sets a floor.
//
// The base ceiling's Source is carried through untouched: shedding changes how much a
// tenant may send, never whether its ceiling was known.
func shedAdjusted(base core.TenantCeilingResolver, shedPriority func(string) (int, bool)) core.TenantCeilingResolver {
	return governance.ShedCeiling(base, contentionLevel, shedPriority)
}

// buildRateLimiter constructs the per-tenant ingest limiters. When the service
// secret and user-management endpoint are configured, per-tenant overrides
// (ADR-023) and shed priorities (ADR-063) are fetched from user-management over a
// service token and cached, failing open to the platform default; otherwise every
// tenant is metered at the platform default and resolves to the fail-safe shed band.
// Either way the ceiling is a real limit — never unlimited — since ApplyDefaults
// guarantees positive platform defaults.
//
// All three limiters report admissions metered at the platform default for want of a
// tenant's own ceiling to ONE counter (a message reaches exactly one of them), and the
// HTTP limiter — the only one HTTP ingest's unconfirmed tenant names reach — reports
// admissions its shared overflow allowance served. The overflow option goes to that
// limiter alone: nothing calls AllowUntrusted on the other two, and the counter is one
// registration, so it belongs to exactly one limiter.
func buildRateLimiter(peers *svcclient.Peers) {
	ingestUnresolved = governance.NewUnresolvedAdmissions(Microservice, governance.Ingest)
	unresolved := core.WithUnresolvedAdmissions(ingestUnresolved)
	overflow := core.WithOverflowAdmissions(governance.NewOverflowAdmissions(Microservice))
	def := governance.Limits{
		RatePerSecond: Configuration.IngestRateLimit.ReadingsPerSecond,
		Burst:         Configuration.IngestRateLimit.Burst,
	}
	infra := Microservice.InstanceConfiguration.Infrastructure
	if infra.ServiceAuth.Secret == "" || !infra.UserManagement.Endpoint().Configured() {
		log.Warn().Msg("Service secret or user-management endpoint not configured — per-tenant ingest overrides disabled; metering every tenant at the platform default.")
		flat := core.StaticCeiling(def.RatePerSecond, def.Burst)
		// No user-management ⇒ no shed priorities to differentiate tenants; everyone
		// resolves to the fail-safe bronze band. Still honor the floor on the LIVE and
		// HTTP limiters so a drill in a no-UM dev instance behaves, but nothing here reads a
		// tenant's tier. The backlog limiter is NOT shed (see below).
		// No user-management ⇒ no per-tenant priorities. Everyone resolves to the
		// fail-safe bronze band, and it IS resolved (there is no authority to be
		// transiently down, so the default is the real answer here — unlike the
		// UM-backed path, where an unfetched tenant is genuinely unresolved).
		shedPrio := func(string) (int, bool) { return governance.DefaultShedPriority, true }
		ingestBaseCeiling, ingestShedPriority = flat, shedPrio
		RateLimiter = core.NewTenantRateLimiter(shedAdjusted(flat, shedPrio), unresolved)
		BacklogRateLimiter = core.NewTenantRateLimiter(flat, unresolved)
		HttpRateLimiter = core.NewTenantRateLimiter(shedAdjusted(flat, shedPrio), unresolved, overflow)
		IntegrationRateLimiter = core.NewTenantRateLimiter(shedAdjusted(flat, shedPrio), unresolved)
		buildReadingRateLimiters(flat, shedPrio)
		return
	}
	client := peers.Client(auth.TenantRead)
	umURL := infra.UserManagement.Endpoint().GraphQLURL()
	resolver := governance.NewServiceLimitResolver(client, umURL, def, governance.Ingest)
	TenantDirectory = resolver
	ShedPriorityResolver = governance.NewShedPriorityResolver(client, umURL)
	ingestBaseCeiling, ingestShedPriority = resolver.Ceiling, ShedPriorityResolver.Resolve
	// Both limiters share the ceiling resolver, so a tenant's ADR-023 override applies
	// to their live traffic and their backlog alike — the ceiling is the same, only the
	// timeline each bucket measures against differs.
	//
	// The ADR-063 shed factor rides on the LIVE limiter ONLY. The backlog limiter meters
	// the capture-stream drain — messages the broker already PUBACKed (ADR-030), i.e.
	// DURABLY ACCEPTED. ADR-063's invariant is that priority acts only at ADMISSION,
	// "before an event is durably accepted into the log", never on an accepted stream;
	// shedding the backlog would retroactively discard already-accepted, already-durable
	// data — a violation of that invariant AND of ADR-030's durability promise. So the
	// backlog drains un-shed: contention shapes new ingress, never recovery of committed data.
	//
	// The HTTP limiter is shed exactly like the live one: HTTP is new ingress, judged at
	// admission, so the backlog's exemption does not apply to it.
	RateLimiter = core.NewTenantRateLimiter(shedAdjusted(resolver.Ceiling, ShedPriorityResolver.Resolve), unresolved)
	BacklogRateLimiter = core.NewTenantRateLimiter(resolver.Ceiling, unresolved)
	HttpRateLimiter = core.NewTenantRateLimiter(shedAdjusted(resolver.Ceiling, ShedPriorityResolver.Resolve), unresolved, overflow)
	IntegrationRateLimiter = core.NewTenantRateLimiter(shedAdjusted(resolver.Ceiling, ShedPriorityResolver.Resolve), unresolved)
	buildReadingRateLimiters(resolver.Ceiling, ShedPriorityResolver.Resolve)
	log.Info().Str("userManagement", umURL).Int("contentionFloor", contentionLevel()).
		Msg("Per-tenant ingest overrides + ADR-063 shed priorities enabled (fail-open to platform default).")
}

// buildReadingRateLimiters builds the reading-stage limiters over the same base resolver
// and shed priorities as the message stage, each through governance.ReadingCeiling (the
// one definition of a reading ceiling). It is one function for both branches of
// buildRateLimiter so the rule the message stage follows holds here by construction: the
// live and HTTP allowances carry the contention shed, and the backlog allowance never
// does, because it drains messages the broker already PUBACKed.
func buildReadingRateLimiters(base core.TenantCeilingResolver, shedPriority func(string) (int, bool)) {
	ReadingRateLimiter = core.NewTenantRateLimiter(governance.ReadingCeiling(shedAdjusted(base, shedPriority)))
	BacklogReadingRateLimiter = core.NewTenantRateLimiter(governance.ReadingCeiling(base))
	HttpReadingRateLimiter = core.NewTenantRateLimiter(governance.ReadingCeiling(shedAdjusted(base, shedPriority)))
	IntegrationReadingRateLimiter = core.NewTenantRateLimiter(governance.ReadingCeiling(shedAdjusted(base, shedPriority)))
}

// Create decoder based on event source configuration.
func createDecoder(source config.EventSource) (processor.Decoder, error) {
	switch source.Decoder.Type {
	case processor.DECODER_TYPE_JSON:
		return processor.NewJsonDecoder(source.Decoder.Configuration), nil
	default:
		return nil, fmt.Errorf("unknown decoder type: %s", source.Decoder.Type)
	}
}

// Use configuration to build event sources.
func buildEventSources(peers *svcclient.Peers) error {
	created := make([]core.LifecycleComponent, 0)
	// Every HTTP source builds a route with a recorder of its own; start from none so a build run
	// again does not run the earlier ones twice.
	integrationUndecoded = nil
	gatewaySourceBuilt := false
	// The replay coverage inventory is recorded here, as each route is wired, so a route's class
	// is what the wiring made it rather than a second reading of the configuration.
	inventory := coverage.NewInventory(readingPublisher != nil,
		Microservice.InstanceConfiguration.Infrastructure.Nats.Auth.CalloutEnabled())

	// ONE admission gate for every transport, built once and shared. Each source takes
	// it as a constructor argument, so a transport added later cannot be wired without
	// one — which is the property that matters here, since this is now where the ADR-077
	// lifecycle refusal lives as well as the ADR-023 ceiling. Built per-source before,
	// the three call sites were identical and a fourth would have been a copy.
	//
	// The lifecycle refusal covers the gap the other gates leave: LwM2M and Sparkplug
	// resolve devices through the Registrar's gate and never come here, MQTT/NATS
	// CONNECTS are stopped at the broker callout (but an established session keeps its
	// minted JWT for its full TTL), and HTTP ingest has no transport auth at all.
	tenantGate, tenantGoneStrict := ingestTenantGates(peers, safetyGates)
	TenantGone = tenantGoneStrict
	legacyGate := processor.NewRateGate(RateLimiter, BacklogRateLimiter, HttpRateLimiter, IntegrationRateLimiter, onRateShed)
	// The live/backlog routing decision the capture source makes once per message, sized to
	// the tenant's live burst (see processor.NewMeterAt).
	meterAt := processor.NewMeterAt(RateLimiter)
	// The reading stage, charged after decode on every transport. One gate, built once,
	// for the same reason as ingestGate.
	readingGate = processor.NewReadingGate(ReadingRateLimiter, BacklogReadingRateLimiter, HttpReadingRateLimiter, IntegrationReadingRateLimiter,
		onReadingShed)
	// In lagCredit mode the gateway sources meter themselves in the lag-credited gate, and so do the
	// sources with no stream (external MQTT, presence); HTTP, integrations and untrusted names keep the
	// existing limiters either way.
	LagCredit = nil
	if IngestMeteringMode == IngestMeteringLagCredit {
		LagCredit = buildLagCreditIngest()
		legacyGate = processor.NewLagCreditRateGate(LagCredit, legacyGate)
		readingGate = processor.NewLagCreditReadingGate(LagCredit, readingGate)
	}
	ingestGate = processor.RefuseDeletedTenants(tenantGate, legacyGate, onTenantGone)
	shares := buildDeviceShares(Configuration.IngestRateLimit.DeviceShareFraction())

	for _, source := range Configuration.EventSources {
		// Create decoder.
		decoder, err := createDecoder(source)
		if err != nil {
			return err
		}

		// Create event source.
		switch source.Type {
		case processor.TYPE_MQTT:
			// THE GATEWAY SOURCE IS NO LONGER AN MQTT CLIENT (ADR-030 amendment). A
			// source pointed at our OWN broker consumes the durable capture stream the
			// broker writes every device publish into, so the message is in a stream
			// before any of our code runs (the PUBACK does not wait for that store; see
			// streams.DeviceEventsCapture).
			//
			// An MQTT client could not have been made durable here at all, which is why
			// this is a replacement rather than a fix. NATS discards a CleanSession
			// session and every unacked message on disconnect — exactly the SIGKILL case
			// — and it speaks MQTT 3.1.1, where shared subscriptions do not exist: a
			// "$share" subscribe is accepted and then delivers nothing, so that design
			// could never have exceeded one replica either.
			//
			// With the gateway off this path, everything the MQTT client needed for it
			// goes too: the NATS TLS material, the shared service credential, and the
			// derived device-events topic filter. What remains below is the
			// EXTERNAL-broker source, which keeps paho and stays at-most-once by
			// decision — on a broker we do not own, session and retention are the
			// operator's configuration, so a durability claim would be unenforceable.
			//
			// The dispatch is exact string equality against the configured NATS
			// hostname. A source that names the same broker by IP, by an FQDN alias, or
			// past a hostname override therefore falls through to the paho branch and
			// silently gets the OLD architecture — at-most-once, plaintext, anonymous,
			// and subscribed to "+/#", which re-ingests the service's own internal
			// traffic (the PR #458 defect, whose denylist names only two of the internal
			// suffixes). With broker auth on this fails loudly at connect; with auth off
			// it is silent. Worth tightening, but the comparison predates this change
			// and the shipped defaults match on both sides.
			natscfg := Microservice.InstanceConfiguration.Infrastructure.Nats
			if source.Configuration["host"] == natscfg.Hostname {
				// One gateway source only. Every gateway source would wrap the SAME
				// CaptureReader, and a natsReader is single-consumer by construction —
				// its pending buffer and timeout counter are mutated without a lock — so
				// a second read loop on it is a data race, not merely redundant work.
				if gatewaySourceBuilt {
					return fmt.Errorf("event source %q is a second source pointed at the platform broker %q: "+
						"the capture-stream consumer is single-reader, so only one gateway source may be configured",
						source.Id, natscfg.Hostname)
				}
				gatewaySourceBuilt = true
				GatewaySourceId = source.Id
				// The capture stream charges every message the broker asserts (all of it: the
				// stream captures only device subjects the broker grant confines a publisher to),
				// and so does the MQTT message store. The store route is declared whether or not
				// its reader runs yet: the fail-closed watch can start it at any time, and an idle
				// route counts exactly like a busy one.
				inventory.Declare(coverage.KeyCapture, source.Id, replaycoverage.ClassAssertedCapture)
				inventory.Declare(coverage.KeyMqttStore, source.Id, replaycoverage.ClassDeviceMQTT)
				gateway := processor.NewGatewayJetStreamSource(Microservice, source.Id, decoder,
					onMessageReceived, inboundEventMessage, onEventDecodeFailed,
					ingestGate, readingGate, meterAt)
				gateway.UsePlacementUnavailableCounter(PlacementUnavailableCounter)
				wirePlacementHold(gateway)
				// Held so createNatsComponents can hand it the capture reader and its
				// inbound-events writer once they exist. Sources are built in the
				// INITIALIZE phase and readers and writers are created in START, so there
				// is nothing to wire here yet.
				gateway.UseDeviceShares(shares)
				if readingPublisher != nil {
					gateway.UseLiveReadingCredits(readingPublisher.Debit, readingPublisher.Available)
				}
				GatewaySource = gateway
				if LagCredit != nil {
					gateway.UseLagCredit(LagCredit, processor.StreamCapture)
				}
				created = append(created, gateway)
				// The same source over the MQTT message store: the copy of a device's QoS 1
				// publish the broker PUBACKs on, read with the fail-closed store (see
				// mqttStoreIngest). The same id, so what it forwards is attributed to the
				// same source as what the capture path forwards.
				StoreSource = processor.NewGatewayJetStreamSource(Microservice, source.Id, decoder,
					onMessageReceived, inboundEventMessage, onEventDecodeFailed,
					ingestGate, readingGate, meterAt)
				StoreSource.UsePlacementUnavailableCounter(PlacementUnavailableCounter)
				wirePlacementHold(StoreSource)
				StoreSource.UseMessageStore()
				if readingPublisher != nil {
					StoreSource.UseLiveReadingCredits(readingPublisher.Debit, readingPublisher.Available)
				}
				// The SAME shares: a device's current traffic on either path spends one allowance, and
				// each path's backlog is metered on that path's own timeline (see DeviceShare).
				StoreSource.UseDeviceShares(shares)
				if LagCredit != nil {
					StoreSource.UseLagCredit(LagCredit, processor.StreamStore)
				}
				// A device's raw payload (its own uplink topic) reaches its type's decoder from either
				// path. The grant to publish there is the operator's, so this serves whatever the
				// broker captured.
				if dr := newDeviceUplinkRoute(peers); dr != nil {
					// A raw payload's readings are not known until its decoder runs, so nothing
					// here charges them.
					inventory.Declare(coverage.KeyCaptureUplink, source.Id, replaycoverage.ClassRawUplink)
					if err := gateway.UseDeviceUplinks(dr); err != nil {
						return err
					}
					if err := StoreSource.UseDeviceUplinks(dr); err != nil {
						return err
					}
				}
				continue
			}
			// An external broker must NOT be forced to verify against the NATS CA (it
			// would dial ssl:// at a plaintext port, or fail verification), and keeps
			// its own credentials. Per-source TLS for external brokers is a later
			// concern, so this dials plaintext and anonymous.
			// failProcess, because a broker that refuses this source's subscription on a
			// reconnect is a post-startup failure; see the source's onConnect.
			//
			// OWNED, so that exactly one pod reads the source at a time, under a client id
			// of its own (see processor.OwnedMqttSource). One MQTT session receives every
			// message on its filter and this path publishes no dedup id (see
			// inboundEventMessage), so a second reading pod would store every event twice;
			// and a shared client id has the pods take one session from each other.
			// The customer's broker authenticates nobody against this platform, and nothing here
			// charges what it delivers.
			inventory.Declare(coverage.KeyExternalMqtt, source.Id, replaycoverage.ClassExternalMQTT)
			publisher, err := processor.NewAsyncEventPublisher(source.Id, inboundEventMessage,
				processor.PublishHooks{Backpressured: onExternalMqttBackpressured, Failed: onExternalMqttPublishFailed})
			if err != nil {
				return err
			}
			ExternalPublishers = append(ExternalPublishers, publisher)
			// Export the source's publish failure series at 0 from the start: a counter that first
			// appears at 1 has no increase() over a window, so the first failure after a restart
			// would not raise ExternalMqttSourceLosingEvents.
			if PublishFailedCounter != nil {
				PublishFailedCounter.WithLabelValues(source.Id)
			}
			owned, err := processor.NewOwnedMqttSource(source.Id, Microservice.InstanceId, replicaName(),
				func(clientID string, owns func() bool) (processor.TermSource, error) {
					// Never return the *MqttEventSource itself on error: a nil pointer in a
					// non-nil interface.
					mqtt, err := processor.NewMqttEventSource(source.Id, clientID, source.Configuration, nil, "", "",
						decoder, onMessageReceived, publisher, onEventDecodeFailed,
						ingestGate, readingGate, admitInbound, owns, failProcess)
					if err != nil {
						return nil, err
					}
					return mqtt, nil
				},
				externalSourceLeases,
				processor.OwnerHooks{Fail: failProcess, SetOwner: onExternalMqttOwner, NotOwner: onExternalMqttNotOwner})
			if err != nil {
				return err
			}
			created = append(created, owned)
		case processor.TYPE_HTTP:
			http, err := processor.NewHttpEventSource(source.Id, source.Configuration, Microservice.InstanceId,
				Configuration.HttpIngest,
				decoder, onMessageReceived, onEventDecoded, onEventDecodeFailed,
				ingestGate, readingGate, admitInbound, onConnectionClosedBeforeRequest)
			if err != nil {
				return err
			}
			// With a reading-quota capability, a request that carries readings is published only
			// once its device credential is verified and its readings bound to the budget (and is
			// refused when the verifier is missing), in every device auth mode.
			inventory.Declare(coverage.KeyHttp, source.Id, replaycoverage.ClassBoundHTTP)
			// Every HTTP source serves the integration route. Without a way to reach
			// device-management from here it answers 503.
			if route := buildIntegrationRoute(peers); route != nil {
				inventory.Declare(coverage.KeyHttpIntegration, source.Id, replaycoverage.ClassIntegration)
				if err := http.UseIntegrations(route); err != nil {
					return err
				}
			}
			if dr := buildDeviceUplinkRoute(Configuration.HttpIngest, peers); dr != nil {
				inventory.Declare(coverage.KeyHttpUplink, source.Id, replaycoverage.ClassRawUplink)
				if err := http.UseDeviceUplinks(dr); err != nil {
					return err
				}
			}
			http.UseIngestChecks(buildIngestChecks(peers))
			if readingPublisher != nil {
				http.UseLiveReadingCredits(readingPublisher.Debit, quotaHTTPBinding(peers))
			}
			// ... and the command pull, which answers 503 the same way.
			if route := buildCommandPullRoute(peers); route != nil {
				if err := http.UseCommandPull(route); err != nil {
					return err
				}
			}
			created = append(created, http)
		default:
			return fmt.Errorf("unknown event source type: %s", source.Type)
		}
	}
	EventSources = created
	CoverageRoutes = inventory.Routes()
	return nil
}

// externalSourceLeases is the lease bucket the pods agree through on which one reads each
// external MQTT source. Called when such a source starts, by which time the platform
// broker is connected.
func externalSourceLeases() (processor.SourceLeases, error) {
	if NatsManager == nil {
		return nil, errors.New("no connection to the platform broker")
	}
	l, err := NatsManager.NewDistributedLease(messaging.DefaultLeaseTTL)
	if err != nil {
		return nil, err
	}
	return processor.DistributedSourceLeases(l), nil
}

// onExternalMqttOwner records whether this pod reads an external MQTT source.
func onExternalMqttOwner(source string, owned bool) {
	if ExternalMqttOwnerGauge == nil {
		return
	}
	v := 0.0
	if owned {
		v = 1
	}
	ExternalMqttOwnerGauge.WithLabelValues(source).Set(v)
}

// onExternalMqttBackpressured counts an external MQTT event the writer refused because the
// gate closed between the source's admit check and the publish.
func onExternalMqttBackpressured(source string) {
	if BackpressureCounter != nil {
		BackpressureCounter.WithLabelValues(source).Inc()
	}
}

// onExternalMqttPublishFailed counts queue expiry and failed or unconfirmed publishes.
func onExternalMqttPublishFailed(source string, _ error) {
	if PublishFailedCounter != nil {
		PublishFailedCounter.WithLabelValues(source).Inc()
	}
}

// onExternalMqttNotOwner counts a message an external broker delivered to a pod that no
// longer owns the source.
func onExternalMqttNotOwner(source string) {
	if NotOwnerCounter == nil {
		return
	}
	NotOwnerCounter.WithLabelValues(source).Inc()
}

// Handle accounting for received messages.
func onMessageReceived(source string, raw []byte) {
	// Increment counter for metrics.
	MessagesCounter.WithLabelValues(source).Inc()
}

// onRateShed accounts for one shed inbound message, recording it against the
// per-(source, shed_class) metric so an operator can see WHICH tier is being shed
// under a contention floor. Called at the receive point of each transport, before
// decode.
//
// The admission decision itself — including which timeline a message is metered on —
// lives in processor.NewRateGate; this is only the shed accounting.
// admitInbound reports whether inbound-events is accepting events, counting a refusal
// against source. The HTTP and external-MQTT sources ask it before reading a message.
//
// The answer itself comes from inboundBackpressure; this adds the accounting.
func admitInbound(tenant, source string) error {
	err := inboundBackpressure(tenant)
	if err != nil {
		BackpressureCounter.WithLabelValues(source).Inc()
	}
	return err
}

// inboundBackpressure is inbound-events' gate as this process sees it. A variable only so
// that a test driving the HTTP listener without a broker can open it; nothing in
// production reassigns it.
//
// With no manager it refuses: an answer of "accepting" from a process that cannot see the
// stream is the fail-open this exists to prevent.
var inboundBackpressure = func(tenant string) error {
	if NatsManager == nil {
		return messaging.ErrStreamBackpressure
	}
	return NatsManager.AdmitPublish(tenant, streams.InboundEvents)
}

// onTenantGone accounts for a message refused by the ADR-077 lifecycle gate. Same
// no-per-tenant-label discipline as onRateShed, and for a sharper reason here: the whole
// point of this path is that it fires for tenants that no longer exist, so a tenant label
// would be an unbounded series of dead values.
func onTenantGone(source string, tenant string) {
	TenantGoneCounter.WithLabelValues(source).Inc()
	if log.Debug().Enabled() {
		log.Debug().Str("source", source).Str("tenant", tenant).
			Msg("Refused inbound event for a tenant that has been deleted")
	}
}

// onConnectionClosedBeforeRequest accounts for one connection to an HTTP ingest listener
// that closed without ever delivering a request. Same source-only labelling as the
// counters above, for a sharper reason here: a connection that sent no request named no
// tenant at all.
func onConnectionClosedBeforeRequest(source string) {
	EarlyCloseCounter.WithLabelValues(source).Inc()
}

func onRateShed(source string, tenant string) {
	RateLimitedCounter.WithLabelValues(source, shedClassOf(tenant)).Inc()
	countAcknowledgedShed(source)
	// Per-tenant attribution is logged (debug) rather than carried as a metric label:
	// this service does not verify tenant existence, so a tenant label would be an
	// unbounded, attacker-influenceable cardinality vector (ADR-023 G.3). The metric
	// carries the BOUNDED shed class instead (ADR-063 P4).
	if log.Debug().Enabled() {
		log.Debug().Str("source", source).Str("tenant", tenant).
			Msg("Shed inbound event exceeding per-tenant ingest rate limit")
	}
}

// onReadingShed accounts for one decoded message shed at its tenant's ceiling for the
// readings it carries: one message on ReadingLimitedCounter and its readings on
// ReadingsRateLimitedCounter, both by the bounded shed class. The tenant goes to the
// debug log as a FIELD only, for the reason onRateShed gives.
func onReadingShed(source, tenant string, readings int) {
	class := shedClassOf(tenant)
	ReadingLimitedCounter.WithLabelValues(source, class).Inc()
	ReadingsRateLimitedCounter.WithLabelValues(source, class).Add(float64(readings))
	countAcknowledgedShed(source)
	if log.Debug().Enabled() {
		log.Debug().Str("source", source).Str("tenant", tenant).Int("readings", readings).
			Msg("Shed a decoded event exceeding the per-tenant ingest ceiling in readings")
	}
}

// buildDeviceShares builds the per-device allowance of the capture path (processor.DeviceShare)
// at fraction of each tenant's ceiling, on both stages. A fraction of 1 lets a device spend the
// whole ceiling, so there is nothing to meter and none is built.
//
// The share is a fraction of the tenant's BASE ceiling (the backlog limiters', which carry no
// contention shed): under contention the tenant's live allowance shrinks and the tenant gate sheds
// it, and a device's share shrinking with it as well would shed the same message twice over.
func buildDeviceShares(fraction float64) *processor.DeviceShares {
	if fraction >= 1 {
		return nil
	}
	counted := func(stage string) []processor.DeviceShareOption {
		if DeviceShareLimitedCounter == nil || DeviceShareUntrackedCounter == nil {
			return nil // metrics not created (a wiring test that builds no microservice metrics)
		}
		limited := DeviceShareLimitedCounter.WithLabelValues(stage)
		untracked := DeviceShareUntrackedCounter.WithLabelValues(stage)
		return []processor.DeviceShareOption{
			processor.WithDeviceShareShed(func(string, string) {
				limited.Inc()
				// A captured message was PUBACKed to its device before it was read.
				countAcknowledgedShed(GatewaySourceId)
			}),
			processor.WithDeviceShareUntracked(untracked.Inc),
		}
	}
	return &processor.DeviceShares{
		Messages: processor.NewDeviceShare(fraction, 1, BacklogRateLimiter.Ceiling, counted("message")...),
		Readings: processor.NewReadingDeviceShare(fraction, BacklogReadingRateLimiter.Ceiling, counted("reading")...),
	}
}

// shedClassOf resolves a tenant's ADR-063 shed class for the bounded shed metric. It
// serves off the same cached resolver the shed factor uses, so it costs a cached
// lookup, not a query. When user-management is not configured (no resolver) every
// tenant reads as the fail-safe bronze band — the same class the flat limiter sheds by.
func shedClassOf(tenant string) string {
	prio := governance.DefaultShedPriority
	if ShedPriorityResolver != nil {
		// The metric labels every shed by class, including a not-yet-resolved tenant's
		// (banded from the fail-safe default) — a shed of an unresolved tenant is a
		// base-ceiling shed, and bronze is a fine label for the rare cold-cache case.
		prio, _ = ShedPriorityResolver.Resolve(tenant)
	}
	return governance.ShedClassOf(prio).String()
}

// inboundEventMessage builds the inbound-events message for an event a source decoded:
// the metric, the source stamp, the AuthenticatedTransport clamp, the tenant drop, the
// marshal and the capture dedup id. It is the ONE definition every publish path uses —
// onEventDecoded's synchronous one, the gateway source's pipelined one, and the external
// MQTT source's asynchronous one.
//
// The tenant is derived by the source from its own addressing (MQTT topic / HTTP path)
// before the event reaches here; an empty tenant cannot be published to a tenant-scoped
// subject, so the event is dropped (fail-closed) rather than published unscoped.
//
// ok=false is such a drop, and it means "do not send this again": the two fail-closed
// drops below are terminal decisions, so the source settles the message nil, and
// reporting them as failures would ask the broker to redeliver a message that will be
// dropped identically forever.
func inboundEventMessage(source string, tenant string, event *model.UnresolvedEvent, payload interface{},
	dedupID string) (context.Context, messaging.Message, bool) {
	event.Source = source
	// Like the transport-authenticated clamp below: whatever produced this event, it is not the
	// integration route, so it carries no integration's authority. Only that route sets the marks,
	// and it publishes through integrationEventMessage.
	processor.ClearIntegrationMark(event)
	// An IntegrationUplink is the integration route's alone: it carries a sender's raw input for a
	// decoder to read, which no device-facing source may hand the resolver. The device JSON decode
	// refuses the type by name; this is the publish-side guard behind it, so a decoder or source
	// added later that builds the type still cannot reach the stream. A terminal drop, like the
	// others here: a redelivery would be refused identically.
	if event.EventType == eventtype.IntegrationUplink {
		log.Error().Str("source", source).Msg("Refusing to publish an integration-uplink event from a device-facing source")
		if FailedDecodeCounter != nil {
			FailedDecodeCounter.WithLabelValues(source).Inc()
		}
		return nil, messaging.Message{}, false
	}
	return buildInboundMessage(source, tenant, event, payload, dedupID)
}

// integrationEventMessage is inboundEventMessage for the integration route's events. It differs
// in exactly one way: it keeps the Source and the integration marks the route stamped, where the
// device-facing path stamps the source's id and clears the marks.
func integrationEventMessage(source string, tenant string, event *model.UnresolvedEvent, payload interface{},
	dedupID string) (context.Context, messaging.Message, bool) {
	return buildInboundMessage(source, tenant, event, payload, dedupID)
}

// buildInboundMessage is the part of building an inbound-events message that every path shares.
//
// A marshal failure is recorded on the failed-decode route for the event's tenant before the
// builder reports the drop: ok=false then means "recorded, settle nil". When the record cannot be
// written the ctx returned with ok=false carries a processor.BuildRefusal, and the source leaves
// the message unacked (or answers a retryable error) instead of dropping it unseen.
func buildInboundMessage(source string, tenant string, event *model.UnresolvedEvent, payload interface{},
	dedupID string) (context.Context, messaging.Message, bool) {
	return buildMessage(source, tenant, event, payload, dedupID, true)
}

func buildMessage(source string, tenant string, event *model.UnresolvedEvent, payload interface{},
	dedupID string, recordMarshalFailure bool) (context.Context, messaging.Message, bool) {
	// Increment counter for metrics.
	DecodedCounter.WithLabelValues(source).Inc()

	event.Payload = payload
	// A device controls the raw bytes a Decoder parses, so the device-facing decode
	// path must NEVER be able to mark an event transport-authenticated (that marker
	// bypasses the required-mode credential check, and is legitimately set only by the
	// internal ingest services that emit straight to inbound-events, not through here).
	// No current Decoder carries the field; clamp it to false unconditionally so the
	// guarantee is STRUCTURAL for every future decoder rather than a per-decoder pin.
	event.AuthenticatedTransport = false

	if tenant == "" {
		log.Warn().Msg(fmt.Sprintf("Dropping decoded event from source %q with no tenant", source))
		countBuildDropped(source, buildDropNoTenant)
		return nil, messaging.Message{}, false
	}
	base := context.Background()
	if tracing.Enabled() && event.TraceContext != nil {
		base = event.TraceContext
	}
	ctx := core.WithTenant(base, tenant)

	if cause := sealPresentedSecret(tenant, event); cause != "" {
		countBuildDropped(source, cause)
		return nil, messaging.Message{}, false
	}

	// Marshal event message to protobuf.
	bytes, err := esproto.MarshalUnresolvedEvent(event)
	if err != nil {
		log.Error().Err(err).Str("source", source).Msg("unable to marshal event to protobuf")
		countBuildDropped(source, buildDropMarshal)
		if !recordMarshalFailure {
			return nil, messaging.Message{}, false
		}
		return recordMarshalFailureEvidence(source, tenant, event, err), messaging.Message{}, false
	}

	// Create the message (the writer derives the scoped subject from ctx).
	//
	// DedupID makes the publish idempotent within the stream's duplicate window, so
	// a capture message redelivered after a crash between publish and ack is stored
	// once rather than twice. It is empty for a transport with no capture sequence
	// (HTTP, external MQTT), which publishes no dedup header at all.
	message := messaging.Message{
		Key:     []byte(event.Device),
		Value:   bytes,
		DedupID: dedupID,
	}
	return ctx, message.WithLiveReadingDebit(event.LiveReadingCredit), true
}

// recordMarshalFailureEvidence routes an event that could not be marshalled to the failed-decode
// stream of its own tenant, through the same funnel (and the same redaction) as a payload that
// could not be decoded. The decoded event is all that is left of the original payload by now, so
// that is what is kept. It returns nil when the evidence is durable, which lets the source settle
// the message as a terminal drop, and a processor.BuildRefusal context when it is not.
func recordMarshalFailureEvidence(source, tenant string, event *model.UnresolvedEvent, cause error) context.Context {
	cause = fmt.Errorf("marshal inbound event: %w", cause)
	raw, jerr := json.Marshal(event)
	if jerr != nil {
		raw = []byte(fmt.Sprintf("%+v", event.Payload))
	}
	var routeErr error
	if FailedDecodeWriter == nil {
		routeErr = errors.New("no failed-decode writer")
	} else {
		routeErr = recordFailedDecode(source, tenant, raw, cause, event.PublishQueuedAt)
	}
	if routeErr != nil {
		log.Error().Err(routeErr).Str("source", source).Str("tenant", tenant).
			Msg("An event that could not be marshalled could not be recorded on failed-decode either; leaving its message unsettled.")
		return processor.WithBuildRefusal(fmt.Errorf("%w: %w", processor.ErrDeadLetterUnavailable, routeErr))
	}
	return nil
}

// initSecretTransit sets SecretTransit from the instance root key, or refuses the start.
func initSecretTransit() (err error) {
	SecretTransit, err = deriveSecretTransit()
	return err
}

// deriveSecretTransit derives the key presented credential secrets are sealed under from
// the instance root key. A missing or malformed root key refuses the start.
func deriveSecretTransit() (*credential.SecretTransit, error) {
	root, err := Microservice.InstanceConfiguration.Infrastructure.Secrets.DecodedRootKey()
	if err != nil {
		return nil, fmt.Errorf("presented device credential secrets are sealed under a key derived from the instance root key: %w", err)
	}
	return credential.DeriveSecretTransit(root)
}

// sealPresentedSecret replaces the secret a device presented with its sealed form, so the
// message published to inbound-events (stored for the stream's retention period) never
// carries a password as sent. It reports false when the event must not be published: a
// secret that could not be sealed is dropped, never published as sent. The result is "" when
// the event may be published, else the buildDrop* cause it must be dropped for.
//
// A secret presented without a credential id authenticates nothing downstream (the
// resolver treats such an event as presenting no credential), so it is discarded rather
// than sealed. Dropping that is a terminal decision like the others in inboundEventMessage.
func sealPresentedSecret(tenant string, event *model.UnresolvedEvent) string {
	secret := event.CredentialSecret
	event.CredentialSecret = nil
	event.SealedCredentialSecret = nil
	event.SealedCredentialId = nil
	if cause := sealPresentedToken(tenant, event); cause != "" {
		return cause
	}
	if secret == nil || *secret == "" || event.CredentialId == nil || *event.CredentialId == "" {
		return ""
	}
	if SecretTransit == nil {
		log.Error().Msg("Dropping an event carrying a credential secret: no transit key to seal it with")
		return buildDropNoTransitKey
	}
	sealed, err := SecretTransit.Seal(tenant, *event.CredentialId, *secret)
	if err != nil {
		log.Error().Err(err).Msg("Dropping an event carrying a credential secret: it could not be sealed")
		return buildDropSealFailed
	}
	event.SealedCredentialSecret = sealed
	return ""
}

// sealPresentedToken replaces an ACCESS_TOKEN credential id, which is the bearer token
// itself, with its sealed form, bound to the tenant and the credential type (a token
// cannot be its own authenticated data). It reports false when the event must not be
// published: a token that could not be sealed is dropped, never published as sent. The result
// is "" when the event may be published, else the buildDrop* cause.
//
// A token presented without a credential type authenticates nothing downstream (the
// resolver treats such an event as presenting no credential), so it is discarded.
func sealPresentedToken(tenant string, event *model.UnresolvedEvent) string {
	if event.CredentialId == nil {
		return ""
	}
	if event.CredentialType == nil && *event.CredentialId != "" {
		event.CredentialId = nil
		return ""
	}
	if !esproto.IsBearerCredentialType(event.CredentialType) {
		return ""
	}
	token := *event.CredentialId
	event.CredentialId = nil
	if token == "" {
		return ""
	}
	if SecretTransit == nil {
		log.Error().Msg("Dropping an event carrying an access token: no transit key to seal it with")
		return buildDropNoTransitKey
	}
	sealed, err := SecretTransit.SealToken(tenant, *event.CredentialType, token)
	if err != nil {
		log.Error().Err(err).Msg("Dropping an event carrying an access token: it could not be sealed")
		return buildDropSealFailed
	}
	event.SealedCredentialId = sealed
	return ""
}

// The causes an inbound-events message is dropped for before it is published (the "cause" label
// of BuildDroppedCounter).
const (
	buildDropNoTenant     = "no_tenant"
	buildDropNoTransitKey = "no_transit_key"
	buildDropSealFailed   = "seal_failed"
	buildDropMarshal      = "marshal_failed"
)

func countBuildDropped(source, cause string) {
	if BuildDroppedCounter != nil {
		BuildDroppedCounter.WithLabelValues(source, cause).Inc()
	}
}

// onEventDecoded publishes a decoded event synchronously, for the source that publishes
// on the goroutine that decoded it: HTTP, whose 2xx follows the stream's acknowledgement.
// The gateway source pipelines the same message through its own ordered writer, and an
// external MQTT broker's source through its own AsyncWriter (processor.AsyncEventPublisher).
//
// It returns whether the event was DURABLY published: nil only when it was, processor.ErrEventNotBuilt
// when the message could not be built (see inboundEventMessage). A source that acknowledges its broker does so on this answer, so
// a swallowed error here would ack a message that was never forwarded; sources with
// nothing to acknowledge ignore the result.
func onEventDecoded(source string, tenant string, event *model.UnresolvedEvent, payload interface{},
	dedupID string) error {
	ctx, msg, ok := inboundEventMessage(source, tenant, event, payload, dedupID)
	if !ok {
		// A marshal failure whose evidence could not be recorded is retryable, unlike the drop.
		if refusal := processor.BuildRefusal(ctx); refusal != nil {
			return refusal
		}
		// The HTTP source answers its client from this result, and a nil here was a 202 for an event
		// that was dropped. The drop is terminal (a retry fails identically), so it is reported as
		// its own error, which the source answers 500 and not the retryable 503.
		return processor.ErrEventNotBuilt
	}
	if g := HTTPGroupCommit; g != nil {
		// A group commit (infrastructure.messaging.envelopes.inbound): this returns after the PubAck
		// of the message that holds the event, which is the event alone for a quiet tenant.
		return g.Publish(ctx, source, tenant, msg)
	}
	return writeInbound(ctx, source, msg)
}

// onIntegrationEventDecoded publishes an integration route's event, synchronously like
// onEventDecoded, with the route's own source and marks kept.
func onIntegrationEventDecoded(source string, tenant string, event *model.UnresolvedEvent, payload interface{},
	dedupID string) error {
	ctx, msg, ok := integrationEventMessage(source, tenant, event, payload, dedupID)
	if !ok {
		return processor.BuildRefusal(ctx)
	}
	if event.EventType == eventtype.IntegrationUplink {
		return writeIntegrationUplink(ctx, source, msg)
	}
	return writeInbound(ctx, source, msg)
}

// onDownlinkReport publishes a network server's downlink report, synchronously, to its own stream.
// The tenant comes from the route's authenticated path and rides the subject, never the body.
func onDownlinkReport(tenant string, report cmddownlink.DownlinkReport) error {
	if LpwanDownlinkEventsWriter == nil {
		return errors.New("no writer for the downlink report stream")
	}
	if tenant == "" {
		return errors.New("a downlink report needs a tenant")
	}
	body, err := json.Marshal(report)
	if err != nil {
		return err
	}
	err = LpwanDownlinkEventsWriter.WriteMessages(core.WithTenant(context.Background(), tenant),
		messaging.Message{Key: []byte(report.QueueItemID), Value: body})
	LpwanDownlinkEventsWriter.HandleResponse(err)
	return err
}

// writeIntegrationUplink writes an IntegrationUplink to ITS OWN stream. It is never written to
// inbound-events: a device-management built before payload decoders reads that stream, fails to
// unmarshal a type it does not know and dead-letters the message on delivery 1, so every
// uplink a rolling upgrade routed to such a replica would be lost (streams.IntegrationUplinks).
func writeIntegrationUplink(ctx context.Context, source string, msg messaging.Message) error {
	if IntegrationUplinksWriter == nil {
		return errors.New("no writer for the integration uplink stream")
	}
	err := IntegrationUplinksWriter.WriteMessages(ctx, msg)
	IntegrationUplinksWriter.HandleResponse(err)
	if errors.Is(err, messaging.ErrStreamBackpressure) {
		countBackpressured(source)
	}
	return err
}

// writeInbound writes one message to inbound-events and accounts for a backpressure refusal.
func writeInbound(ctx context.Context, source string, msg messaging.Message) error {
	err := publishInbound(ctx, msg)
	// The gate can close between a source's admit check and this publish; the refusal is
	// counted the same way, and the source answers it as it answers any refusal, including a
	// placement refusal (the envelope path counts both too).
	if messaging.IsRefusal(err) {
		countBackpressured(source)
	}
	return err
}

// publishInbound writes one message to inbound-events and reports the writer's response, without
// counting a refusal: the group commit counts per request, not per envelope.
func publishInbound(ctx context.Context, msg messaging.Message) error {
	err := InboundEventsWriter.WriteMessages(ctx, msg)
	InboundEventsWriter.HandleResponse(err)
	return err
}

// countBackpressured counts one request refused by the pipeline's backpressure.
func countBackpressured(source string) { BackpressureCounter.WithLabelValues(source).Inc() }

// Handle failed decoding. It returns whether the undecodable payload was durably
// routed to the failed-decode path, so a source consuming a durable stream can
// acknowledge on the real outcome rather than on having tried.
func onEventDecodeFailed(source string, tenant string, raw []byte, err error) error {
	var queuedAt time.Time
	var admission interface{ QueuedAt() time.Time }
	if errors.As(err, &admission) {
		queuedAt = admission.QueuedAt()
	}
	return recordFailedDecode(source, tenant, raw, err, queuedAt)
}

func recordFailedDecode(source, tenant string, raw []byte, err error, queuedAt time.Time) error {
	// Increment counter for metrics.
	FailedDecodeCounter.WithLabelValues(source).Inc()
	// A timestamp that is not an instant is counted APART from a malformed payload,
	// because the two ask for different work: bad JSON is a broken integration, a bad
	// clock is a fleet whose devices need their time source fixed. Neither is visible
	// today — the platform used to accept an unparseable per-entry time silently and
	// store the reading at the wrong instant, so a fleet with wrong clocks looked
	// perfectly healthy. Labelled by SOURCE only, never by tenant (ADR-023 G.3).
	if errors.Is(err, processor.ErrInvalidEventTime) {
		InvalidEventTimeCounter.WithLabelValues(source).Inc()
	}
	// A message over the per-event reading limit is counted apart for the same reason,
	// and it is the one
	// refusal an operator MUST be able to see: the device is behaving correctly and
	// still getting nothing through, so without a counter the symptom is a fleet that
	// reports fine and stores nothing.
	//
	// 🔴 ON MQTT THE DEVICE IS NOT TOLD. The broker PUBACKs from the capture stream
	// before any of this code runs, so a message refused here was already acknowledged;
	// only this counter and the failed-decode subject show it. HTTP does answer 400.
	// That asymmetry is why the counter is not optional.
	if errors.Is(err, model.ErrTooManyReadings) {
		TooManyReadingsCounter.WithLabelValues(source).Inc()
	}
	// A body credential on the platform broker is counted apart for the same reason, and it
	// is the one refusal that is also a SECURITY signal: see CredentialInMqttBodyCounter.
	if errors.Is(err, model.ErrCredentialInMqttBody) {
		CredentialInMqttBodyCounter.WithLabelValues(source).Inc()
	}

	// A message that could not be decoded is still routed to the failed-decode
	// subject for the originating tenant; without a tenant it cannot be scoped, so
	// it is dropped fail-closed — terminally, hence a nil error.
	if tenant == "" {
		log.Warn().Msg(fmt.Sprintf("Dropping failed-decode message from source %q with no tenant", source))
		return nil
	}
	ctx := core.WithTenant(context.Background(), tenant)

	// Create and deliver message. The body is kept for diagnosis, so it is kept WITHOUT the
	// credential the device presented: this is the one funnel every transport's refusal
	// passes through, so redacting here covers MQTT, HTTP and the capture-stream source alike.
	msg := messaging.Message{
		Key:      []byte(source),
		Value:    payloadredact.Redact(raw, failedDecodeMaxBytes),
		QueuedAt: queuedAt,
	}
	// Redaction and marshal-failure handling also spend the original queue
	// budget. This writer is synchronous, so check at the handoff.
	if !queuedAt.IsZero() && messaging.PublishQueueExpired(queuedAt) {
		onExternalMqttPublishFailed(source, context.DeadlineExceeded)
		log.Error().Str("source", source).Str("tenant", tenant).Msg("Discarding expired external MQTT failed-decode message")
		return context.DeadlineExceeded
	}
	senderr := FailedDecodeWriter.WriteMessages(ctx, msg)
	FailedDecodeWriter.HandleResponse(senderr)
	return senderr
}

// newGatewayWriter builds the gateway source's ordered inbound-events writer at the
// configured capture.publishWindow. (The external MQTT sources have windowed writers of their
// own, sized by externalMqtt.publishWindow; HTTP and the presence tap publish synchronously
// through InboundEventsWriter.) It is a function of its own so a wiring test can check the
// configured window reaches it: a processor test builds its own writer, so a service that
// stopped passing the setting would run the default while every other test stayed green.
func newGatewayWriter(nmgr *messaging.NatsManager) (messaging.OrderedWriter, error) {
	return processor.NewInboundWriter(nmgr, Configuration.Capture.PublishWindowSize())
}

// Create messaging components used by this microservice.
func createNatsComponents(nmgr *messaging.NatsManager) error {
	stop, err := shardgroups.Enable(nmgr)
	if err != nil {
		return err
	}
	stopStreamSharding = stop
	mode := messaging.MqttStoreWriterPerMessage
	if Configuration.Capture.MqttStoreEnvelopes && envelopesInbound() {
		mode = messaging.MqttStoreWriterEnvelopes
	}
	if err := nmgr.SetMqttMessageStoreWriterMode(mode); err != nil {
		return err
	}
	// The fail-closed MQTT store comes FIRST, before any reader, writer or source exists:
	// it is the store the broker acknowledges device QoS 1 publishes against, and its
	// platform durables are what make it keep them. A store this cannot declare would
	// acknowledge and then lose, so with the setting on its failure stops the start.
	if nmgr.Microservice.InstanceConfiguration.Infrastructure.Nats.MqttFailClosed {
		if StoreSource == nil {
			return errNoGatewaySourceForStore
		}
		state, err := nmgr.ReconcileMqttFailClosed(context.Background())
		if err != nil {
			return err
		}
		MqttMessageStore = state
	}

	ievents, err := nmgr.NewWriter(streams.InboundEvents)
	if err != nil {
		return err
	}
	InboundEventsWriter = ievents

	iuplinks, err := nmgr.NewWriter(streams.IntegrationUplinks)
	if err != nil {
		return err
	}
	IntegrationUplinksWriter = iuplinks

	// The downlink-report stream's writer. Creating it also ensures the stream, so a report is never
	// refused for want of one; with outbound-connectors' adapter off nothing reads it and the
	// broker's age limit trims it.
	lreports, err := nmgr.NewWriter(streams.LpwanDownlinkEvents)
	if err != nil {
		return err
	}
	LpwanDownlinkEventsWriter = lreports

	// The presence tap's asynchronous writer (see newPresenceWriter). Built here, once for
	// the life of the process, and closed by stopBrokerPresence.
	if err := buildPresenceWriter(nmgr); err != nil {
		return err
	}

	// The capture stream's durable consumer. Created here rather than inside the
	// source so the stream is ensured at startup even before any device publishes:
	// the stream must EXIST before the broker can write a device's message into it,
	// so a fresh instance whose first device connects before event-sources starts
	// would otherwise lose exactly the messages this is meant to make durable.
	capture, err := nmgr.NewReader(streams.DeviceEventsCapture)
	if err != nil {
		return err
	}
	CaptureReader = capture
	// Wire the reader into the source that consumes it. This is the phase peer
	// consumers do the same in (command-delivery, event-processing), and it is the
	// earliest point at which the reader exists at all — buildEventSources ran back
	// in INITIALIZE, when there was nothing to give it.
	//
	// The gateway source also gets its OWN ordered writer to inbound-events, which keeps
	// capture.publishWindow publishes in flight instead of one per decode
	// worker; newGatewayWriter builds it at that window. The source owns it from here and settles and closes it in its own stop,
	// which runs before the manager drains the connection. InboundEventsWriter above
	// stays for HTTP and the presence tap, which publish synchronously; the two do
	// not share a JetStream context, since the ordered writer builds its own.
	startGatewayFeedback(nmgr)
	if GatewaySource != nil {
		GatewaySource.UseGatewayFeedback(GatewayAnswers)
		GatewaySource.SetReader(capture)
		pipeline, err := newGatewayWriter(nmgr)
		if err != nil {
			return err
		}
		GatewaySource.SetWriter(pipeline)
		if envelopesInbound() {
			rounds, err := nmgr.NewRoundPublisher(streams.InboundEvents)
			if err != nil {
				return err
			}
			if err := GatewaySource.UseEnvelopes(processor.CaptureEnvelopes{
				Rounds: rounds, Former: inboundFormerConfig(), Metrics: InboundEnvelopeMetrics, TenantGone: TenantGone,
			}); err != nil {
				return err
			}
		}
	}
	if err := buildHTTPGroupCommit(); err != nil {
		return err
	}

	// One AsyncWriter per external MQTT source, shared by every lease term of that source and
	// sized by externalMqtt.publishWindow. A term only drains it (Settle); the writer is
	// closed once, when the service stops.
	for _, publisher := range ExternalPublishers {
		w, err := processor.NewExternalMqttWriter(nmgr, Configuration.ExternalMqtt.PublishWindowSize())
		if err != nil {
			return err
		}
		publisher.SetWriter(w)
	}

	failed, err := nmgr.NewWriter(streams.FailedDecode)
	if err != nil {
		return err
	}
	FailedDecodeWriter = failed
	return nil
}

// Called after microservice has been initialized.
// safetyGates reports whether this service's optional safety gates are wired
// (<area>_safety_gate_enabled). Built once in afterMicroserviceInitialized.
var safetyGates *governance.SafetyGates

// ingestTenantGates builds the deleted-tenant gate every ingest transport refuses work through (nil
// when user-management is unconfigured, with the tenant_lifecycle safety gate recorded either way)
// plus the strict (fail-closed) reading of the same cache,
// which the envelope walks ask before stepping past a missing round (see TenantGone).
func ingestTenantGates(peers *svcclient.Peers, gates *governance.SafetyGates) (gate, strict func(string) bool) {
	return governance.NewTenantLifecycleGatesFor(peers, gates)
}

func afterMicroserviceInitialized(ctx context.Context) error {
	// Parse configuration.
	err := parseConfiguration()
	if err != nil {
		return err
	}

	servicePeers = svcclient.NewPeers(Microservice.InstanceConfiguration.Infrastructure, Microservice.FunctionalArea)
	if err := loadReadingPublisher(); err != nil {
		return err
	}
	if err := loadReplayCoverage(); err != nil {
		return err
	}

	// The metering mode is read from the environment (see IngestMeteringEnv), and a mode this build
	// cannot run stops the service here rather than running a different gate than the one asked for.
	if IngestMeteringMode, err = resolveIngestMetering(os.Getenv); err != nil {
		return err
	}

	// The key every presented credential secret is sealed under before it is published.
	// No key, no start: without it an event carrying a password could only be published
	// unsealed, or dropped.
	if err = initSecretTransit(); err != nil {
		return err
	}

	// core/service builds the broker manager and the GraphQL manager and owns the order of
	// all four lifecycle phases. It also installs the max-delivery recorder on the broker
	// manager, so a capture delivery that runs out with no outcome is lettered like any
	// other; the manager refuses to start its reader without it.
	Svc = service.New(Microservice, service.Spec{
		GovernanceRefreshes: true,
		Nats:                &service.NatsSpec{OnCreate: createNatsComponents},
		AfterNats: func(ctx context.Context, m *service.Managers) error {
			NatsManager = m.Nats

			// Auth degrades instead of failing startup (ADR-022 decision 3): fetch the
			// validator in the background and gate the data plane on readiness rather
			// than exiting when user-management is briefly unreachable (amends ADR-008).
			Microservice.StartInstanceAuthGate(ctx)
			return nil
		},
		GraphQL: &service.GraphQLSpec{
			Schema:    graphql.SchemaContent,
			Resolver:  func() interface{} { return &graphql.SchemaResolver{} },
			Providers: func() map[gqlcore.ContextKey]interface{} { return map[gqlcore.ContextKey]interface{}{} },
		},
	})
	safetyGates = Svc.SafetyGates()

	// Build the per-tenant ingest rate limiter before the sources that use it.
	buildRateLimiter(servicePeers)

	// Build event sources from configuration.
	err = buildEventSources(servicePeers)
	if err != nil {
		return err
	}

	// Initialize metrics.
	initializeMetrics()
	MqttStoreBoundMetrics = messaging.NewMqttStoreBoundMetrics(Microservice)
	// The fail-closed store's watch series exist only with the setting on, so an install
	// with it off exports exactly what it did before the setting existed.
	if Microservice.InstanceConfiguration.Infrastructure.Nats.MqttFailClosed {
		MqttFailClosedMetrics = messaging.NewMqttFailClosedMetrics(Microservice, Microservice.InstanceId)
	}

	if err = Svc.Initialize(ctx); err != nil {
		return err
	}

	// Initialize each event source.
	for _, source := range EventSources {
		err = source.Initialize(ctx)
		if err != nil {
			return err
		}
	}

	return nil
}

// Called after microservice has been started.
func afterMicroserviceStarted(ctx context.Context) error {
	// Start the broker manager, then the GraphQL manager.
	err := Svc.Start(ctx)
	if err != nil {
		return err
	}

	if readingPublisher != nil {
		go readingPublisher.Run(ctx)
	}

	// Start each event source, once the replay coverage ledger (when replay is active) has this
	// process's route set for every tenant.
	if err := startEventSources(ctx); err != nil {
		return err
	}

	// The integration route's undecoded markers are written in batches; this flushes the ones a
	// quiet integration would otherwise leave waiting for its next uplink.
	for _, u := range integrationUndecoded {
		go u.Run(context.Background())
	}

	// A capture stream created before it became a work queue keeps its old retention until
	// its backlog has been forwarded; the source started above is what drains it, so this
	// runs after it. The wait is bounded, and failing here stops the service rather than
	// leaving it on a stream that does not behave as declared.
	if err := NatsManager.MigratePendingRetention(ctx); err != nil {
		return err
	}

	// Bound the MQTT gateway's own JetStream streams, which nats-server creates
	// with no size limit at all and offers no option to bound.
	//
	// This service owns that because it owns MQTT ingest, not because it causes the
	// streams: it does not connect over MQTT to the platform broker (it reads the
	// capture stream), so the gateway creates them when the first device connects,
	// and on an instance no device has reached yet they do not exist. The reconcile
	// waits briefly for them and applies the bound on a later start if they are not
	// there.
	//
	// With mqttFailClosed off this is deliberately NOT fatal. An unbounded gateway
	// stream is a disk-budget risk that shows up under load; refusing to start ingest
	// over it would turn that risk into an immediate outage, which is the worse trade.
	// It is logged loudly and retried on the next startup.
	//
	// With it on, $MQTT_msgs was already declared, fatally, in createNatsComponents,
	// so only the QoS 2 stores are bounded here (still non-fatally, for the reason
	// above), and the watch that keeps the store and its durables in shape starts.
	natscfg := Microservice.InstanceConfiguration.Infrastructure.Nats
	if natscfg.MqttFailClosed {
		if err := NatsManager.ReconcileMqttQoS2Stores(ctx, natscfg.MqttQoS2StoreMaxBytes); err != nil {
			log.Error().Err(err).Msg(
				"Could not bound the MQTT gateway's QoS 2 streams. They are UNBOUNDED as nats-server " +
					"creates them and share the same max_file_store as the platform's streams. Ingest continues.")
		}
		// The readers over the store's durables, declared in createNatsComponents. Fatal:
		// a store with durables nobody reads fills, and then refuses every QoS 1 publish.
		if err := mqttStoreIngest.start(ctx, NatsManager); err != nil {
			return err
		}
	} else {
		if err := NatsManager.ReconcileMqttStores(ctx, natscfg.MqttStoreMaxBytes, natscfg.MqttQoS2StoreMaxBytes); err != nil {
			log.Error().Err(err).Msg(
				"Could not bound the MQTT gateway's JetStream streams. They are UNBOUNDED as " +
					"nats-server creates them and share the same max_file_store as the platform's " +
					"streams, so QoS>=1 traffic can consume the disk budget's headroom. Ingest continues.")
		}
		// A store still marked for this instance (pods with the setting on hold it, or it was
		// released and has durables left) has durables this pod reads too; see storeIngest.
		if NatsManager.MqttMessageStoreMarked() {
			if err := mqttStoreIngest.start(ctx, NatsManager); err != nil {
				log.Error().Err(err).Msg("Could not start reading the platform durables on the MQTT message store; " +
					"the next check tries again")
			}
		}
	}
	MqttFailClosedWatch = NatsManager.StartMqttFailClosedWatch(ctx, MqttFailClosedMetrics,
		messaging.MqttFailClosedWatchInterval, onFailClosedPass(ctx, NatsManager))

	// The gateway creates its streams when the first device connects, which on a fresh install
	// is after the reconcile above has stopped waiting; this bounds them whenever they appear.
	// With the fail-closed setting on $MQTT_msgs is the fail-closed reconcile's (msgs 0: leave it).
	msgsBound := natscfg.MqttStoreMaxBytes
	if natscfg.MqttFailClosed {
		msgsBound = 0
	}
	MqttStoreBoundWatch = NatsManager.StartMqttStoreBoundWatch(ctx, MqttStoreBoundMetrics,
		messaging.MqttStoreBoundWatchInterval, msgsBound, natscfg.MqttQoS2StoreMaxBytes)

	// Broker-asserted MQTT presence (ADR-067). Started LAST and never fatal: it is an
	// enrichment of ingest, not a precondition for it. A missing writer is not an
	// environment condition but a wiring fault, so it alone stops the service.
	if err := requirePresenceWriter(); err != nil {
		return err
	}
	startBrokerPresence(ctx, servicePeers)

	// Serving device-session kicks (see session_kick_wiring.go). Refuses to start the service
	// when it ingests the platform broker and holds no way to end a session.
	if err := startSessionKick(ctx); err != nil {
		return err
	}

	return startMQTT5Handoff()
}

// Called before microservice has been stopped.
func beforeMicroserviceStopped(ctx context.Context) error {
	if stopMQTT5Handoff != nil {
		stopMQTT5Handoff()
	}
	stopReplayCoverage()
	stopGatewayFeedback()
	// Stop the presence tap before the sources: it holds its own broker connection and
	// its own goroutines, and a reconciliation pass mid-shutdown would emit into a
	// writer that is about to close.
	stopSessionKick()
	stopBrokerPresence()
	for _, u := range integrationUndecoded {
		u.Close(ctx)
	}
	// The fail-closed store's watch holds no writer, but it uses the broker connection the
	// manager drains below.
	MqttFailClosedWatch.Stop()
	MqttFailClosedWatch = nil
	MqttStoreBoundWatch.Stop()
	MqttStoreBoundWatch = nil

	// Stop each event source. The external sources' writers outlive their terms, so they are
	// closed here, once the sources (and with them the last term, which settled its
	// publishes) have stopped, and BEFORE the broker manager drains the connection they
	// publish on: whatever a settle that timed out left in flight is then failed and counted
	// by its own writer, not cut off by the drain. On a failed stop too.
	//
	// 🔴 Not a defer: a deferred close runs after Svc.Stop, which is the order this exists to
	// prevent (pinned by TestServiceStopClosesTheExternalWritersBeforeTheBrokerStops).
	for _, source := range EventSources {
		err := source.Stop(ctx)
		if err != nil {
			closeExternalPublishers()
			mqttStoreIngest.stop(ctx)
			// A source that failed to stop may still serve its route: no departure, so the
			// ledger holds this replica's census until its lease runs out.
			return err
		}
	}
	closeExternalPublishers()
	// The readers over the MQTT message store settle their publishes in their own stop, which
	// has to run before the broker manager drains the connection, as the sources' does.
	mqttStoreIngest.stop(ctx)
	// Every route this replica declared to the replay coverage ledger has stopped: withdraw its
	// census now, and not before (the renewal pass was stopped first, above).
	departReplayCoverage(ctx)

	// Stop the GraphQL manager, then the broker manager.
	err := Svc.Stop(ctx)
	// Keep placement available to publishes until the service's managers finish stopping.
	if stopStreamSharding != nil {
		stopStreamSharding()
	}
	return err
}

// envelopesInbound reports infrastructure.messaging.envelopes.inbound: whether this service
// publishes inbound-events as envelopes (the capture hop and HTTP /events).
func envelopesInbound() bool {
	return Microservice.InstanceConfiguration.Infrastructure.Messaging.Envelopes.Inbound
}

// inboundFormerConfig is the grouping the setting asks for: the configured linger (validated at
// startup, so it is in range here) and the format's bounds.
func inboundFormerConfig() messaging.FormerConfig {
	return messaging.FormerConfig{Linger: Microservice.InstanceConfiguration.Infrastructure.Messaging.Envelopes.InboundLinger()}
}

// buildHTTPGroupCommit builds the HTTP path's group commit when the setting is on, replacing (and
// first flushing) the one an earlier start built.
func buildHTTPGroupCommit() error {
	stopHTTPGroupCommit()
	if !envelopesInbound() {
		return nil
	}
	g, err := processor.NewHTTPEnvelopes(inboundFormerConfig(), InboundEnvelopeMetrics,
		func(ctx context.Context, _ string, msg messaging.Message) error {
			return publishInbound(ctx, msg)
		}, countBackpressured)
	if err != nil {
		return err
	}
	HTTPGroupCommit = g
	return nil
}

// stopHTTPGroupCommit flushes every open group and refuses further requests. It runs once the HTTP
// sources have stopped (nothing is waiting on a group then) and before the broker connection drains.
func stopHTTPGroupCommit() {
	if HTTPGroupCommit != nil {
		HTTPGroupCommit.Stop()
		HTTPGroupCommit = nil
	}
}

// closeExternalPublishers drains and closes every external source's writer.
func closeExternalPublishers() {
	stopHTTPGroupCommit()
	for _, publisher := range ExternalPublishers {
		publisher.Close()
	}
}

// Called before microservice has been terminated.
func beforeMicroserviceTerminated(ctx context.Context) error {
	// Terminate each event source.
	for _, source := range EventSources {
		err := source.Terminate(ctx)
		if err != nil {
			return err
		}
	}

	// Terminate the GraphQL manager, then the broker manager.
	err := Svc.Terminate(ctx)
	// Release the placement watch only after the service's managers terminate.
	if stopStreamSharding != nil {
		stopStreamSharding()
	}
	return err
}

// failedDecodeMaxBytes bounds the (redacted) body kept on the failed-decode stream.
const failedDecodeMaxBytes = payloadredact.DiagnosticMaxBytes

// Sources are built before NATS components; resolve the live manager at poll time.
// Placement is per tenant and independent of writer backpressure.
func wirePlacementHold(source *processor.GatewayJetStreamSource) {
	source.UsePlacementCheck(inboundPlacementCheck)
	if PlacementHeldGauge != nil {
		source.UsePlacementHeldGauge(PlacementHeldGauge.WithLabelValues(source.Id))
	}
	if PlacementHoldFallbackCounter != nil {
		source.UsePlacementHoldFallbackCounter(PlacementHoldFallbackCounter)
	}
}

func inboundPlacementCheck(tenant string) error {
	_, err := NatsManager.TenantShardGroup(tenant, streams.InboundEvents)
	return err
}
