// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Command lwm2m-ingest is the DeviceChain LwM2M ingest adapter (ADR-075): a stateful
// service that terminates OMA LwM2M over CoAP/UDP+DTLS from constrained devices and folds
// their registration (presence), telemetry, and commands onto the canonical
// device-management model. Slice L0 stood up the transport (a DTLS-PSK CoAP server, CID
// on by default); L0.5 extracted the shared ingest adapter; L1 added the /rd registration
// interface and the device-presence it drives; L2 added the Observe/Notify telemetry
// lifecycle and the per-tenant ingest limiter; L3 elects a single leader via a fenced
// ownership lease (ADR-070) so only one replica serves, and reconstructs presence on a
// leadership handover; L4a (this) dispatches platform commands DOWN to devices —
// consuming device-commands (leader-only), mapping each to a CoAP Read/Write/Execute on
// the device's live session, and reporting the outcome on command-responses.
//
// Tenancy is bound to the AUTHENTICATED DTLS PSK identity, never the device's own
// registration payload (ADR-075 D1): the handler recovers the identity from the
// connection and resolves it to a (tenant, external id) binding from config.
//
// HA posture (ADR-075 C1, ADR-070): LwM2M devices connect IN to one bound UDP socket, so a
// warm standby that also bound the socket would silently receive and drop half the datagrams
// a Service sprays across replicas. GA runs a SINGLE serving replica; a fenced ownership
// lease gates SERVING — only the leader binds the socket and mounts the /rd handlers; a
// standby binds nothing and retries acquisition. At GA (replicas:1 + Recreate) the lease is
// rollout-fencing plus the N-shard hook. Because the leader binds only while it holds the
// lease, the transport Server is rebuilt per leadership term (its Stop is one-shot and it
// binds at construction). Failover RECONSTRUCTION of the registration table (rebuild from
// device-state, lifetime-timer sweep) is L3b: L3a leaves a device's presence missed across a
// leadership handover as the known gap L3b closes. The epoch floor is read from device-state
// on every acquisition, so a restart or re-election across a wall-clock step-back cannot mint
// stale-rejected presence epochs.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog/log"

	"github.com/devicechain-io/dc-event-sources/adapter"
	"github.com/devicechain-io/dc-lwm2m-ingest/config"
	"github.com/devicechain-io/dc-lwm2m-ingest/decode"
	"github.com/devicechain-io/dc-lwm2m-ingest/downlink"
	"github.com/devicechain-io/dc-lwm2m-ingest/observe"
	"github.com/devicechain-io/dc-lwm2m-ingest/registry"
	"github.com/devicechain-io/dc-lwm2m-ingest/server"
	"github.com/devicechain-io/dc-microservice/auth"
	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/governance"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/readingquota"
	"github.com/devicechain-io/dc-microservice/service"
	"github.com/devicechain-io/dc-microservice/shardgroups"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/devicechain-io/dc-microservice/svcclient"
)

const (
	// leasePartition names this service's single ownership lease within the shared instance
	// lease bucket (ADR-070). The LwM2M adapter is one Class-3 owner per instance (GA is one
	// shard; the key is instance-unique so N-shard later is config, not a rewrite).
	leasePartition = "lwm2m"
	// leaseRenewInterval renews well inside the TTL (<= TTL/3) on the KeepAlive goroutine,
	// decoupled from any processing loop (ADR-070 M4).
	leaseRenewInterval = messaging.DefaultLeaseTTL / 3
)

// standbyRetryInterval is how often a warm standby re-attempts acquisition, and how long a term
// whose build failed backs off before returning to the acquire loop. A var (not a const) only so a
// test can shorten it; production runs at five seconds.
var standbyRetryInterval = 5 * time.Second

// reconcileQueryTimeout bounds EACH per-tenant device-state read that floors the epoch source
// AND rebuilds the shadow registration table on a leadership acquisition (ADR-075 L3b). A
// slow/absent device-state must not stall the acquisition — on timeout that tenant's read is
// skipped and RETRIED IN-TERM (retryReconstruct) with this same interval between rounds, so a
// device that would otherwise sit stuck CONNECTED is reconstructed once device-state recovers,
// without waiting for the next acquisition. It also paces the in-term retry loop.
//
// 🔑 IT COVERS A PAGED WALK, NOT ONE ROUND TRIP. The asserted-active read is bounded per
// page, so a tenant's fleet costs ceil(devices/500) sequential calls. Five seconds was one
// call's worth: against a busy device-state — the correlated state during a failover, which
// is precisely when this runs — a large tenant would miss the budget on every attempt and
// never floor its epoch generator, retrying forever without progressing. The walk carries
// its own page ceiling, so a generous value here cannot become an unbounded stall, and the
// pass is bound by leaderCtx so an eviction or shutdown still aborts it promptly.
//
// Raising it also slows the in-term retry loop below to the same cadence, which is wanted:
// re-attempting a read that cannot fit its budget every five seconds is load without
// progress.
const reconcileQueryTimeout = 30 * time.Second

// reconstructReadRetryInterval paces the in-term retry loop for tenants whose device-state read
// failed on the first reconstruction pass (ADR-075 L3b / F4). A var (not a const) only so a test
// can shorten it; production runs at reconcileQueryTimeout.
var reconstructReadRetryInterval = reconcileQueryTimeout

var (
	stopStreamSharding context.CancelFunc
	Microservice       *core.Microservice
	Configuration      *config.Lwm2mConfiguration
	NatsManager        *messaging.NatsManager

	// Credentials is the resolved PSK identity->key map, built once at Init (a missing/mis-
	// projected Secret must crash startup, not degrade a term build).
	Credentials map[string][]byte
	// ServerCertificate is presented to devices that authenticate with a certificate; nil without one.
	ServerCertificate *core.ServerCertificate
	// Writer is the durable inbound-events publish handle, built once after NatsManager
	// Initialize and reused by every leadership term's presence layer.
	Writer messaging.MessageWriter
	// CommandReader is the durable device-commands consumer (ADR-075 L4a), built once with
	// DeliverNew so a fresh durable never replays the stream's retained history into live
	// actuations. Only the LEADER's Dispatcher pulls from it (Run under the term ctx); a standby
	// builds+binds the shared durable but never reads it, so a non-serving replica cannot drain
	// commands the leader needs. ResponseWriter publishes command outcomes to command-responses.
	CommandReader  messaging.MessageReader
	ResponseWriter messaging.MessageWriter
	// ingestURL / deviceStateURL / commandDeliveryURL are validated once at Init (fail closed on a misconfiguration)
	// and reused by each term's presence layer.
	ingestURL          string
	deviceStateURL     string
	commandDeliveryURL string

	// Metrics are created ONCE at Init and shared across every leadership term: a Prometheus
	// instrument may be registered only once, so a per-term rebuild that re-created them would
	// panic on the second acquisition. Their counts are cumulative across terms, which is the
	// right operational semantics (handshakes_total etc. do not reset on a re-election).
	serverMetrics   server.Metrics
	registryMetrics registry.Metrics
	ingestMetrics   adapter.IngestMetrics
	obsMetrics      observe.Metrics
	limiterMetrics  adapter.IngestLimiterMetrics
	// limiterUnresolved counts messages admitted at the platform default for want of the
	// tenant's own ceiling. Built once with the other metrics because the limiter itself
	// is rebuilt per term, and a counter registered per term would panic on the second.
	limiterUnresolved func(core.CeilingSource)
	downlinkMetrics   downlink.Metrics
	harvestMetrics    downlink.HarvestMetrics
	leaderGauge       prometheus.Gauge
	servingGauge      prometheus.Gauge

	Lease *messaging.DistributedLease

	// Svc drives the broker (when there are credentials) and the HTTP surface (probes +
	// metrics, always) in core/service's one sequence. The leadership loop and the inert
	// transport are this service's own and are not in it: they start after Svc and are
	// unwound before it, because releasing the lease is a KV write over Svc's broker
	// connection.
	Svc *service.Service

	// leadershipCancel stops the leadership loop on shutdown; leadershipDone closes when it has
	// fully unwound (this term's Server stopped, registry timers stopped, lease released).
	leadershipCancel context.CancelFunc
	leadershipDone   chan struct{}

	// inertServer is the always-on health-only transport for an identity-less deployment: with
	// no credentials there is no presence state to own, so it takes no lease and serves
	// unconditionally. inertStop records serve intent so a graceful shutdown is not fatal.
	inertServer *server.Server
	inertStop   func()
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
	cfg := &config.Lwm2mConfiguration{}
	if err := core.LoadConfiguration(Microservice.MicroserviceConfigurationRaw, cfg); err != nil {
		return err
	}
	Configuration = cfg
	return nil
}

// afterMicroserviceInitialized parses config, resolves the PSK credential map, and builds the
// long-lived collaborators shared across leadership terms (all Prometheus metrics, and — when
// any credential is provisioned — the NATS manager, the durable writer, and the validated
// device-management/device-state endpoints). It builds NO transport and mounts NO handlers: the
// Server is rebuilt per leadership term (it binds at construction and its Stop is one-shot), so
// only the leader ever holds the socket. An identity-less deployment instead builds a single
// always-on health-only transport that takes no lease. It starts no bearer-token auth gate: this
// service authenticates devices at the DTLS layer, not with platform JWTs.
// safetyGates reports whether this service's optional safety gates are wired
// (<area>_safety_gate_enabled). Built once in afterMicroserviceInitialized.
var safetyGates *governance.SafetyGates

var readingPublisher *readingquota.Publisher

func afterMicroserviceInitialized(ctx context.Context) error {
	if publisher, err := readingquota.LoadActivatedPublisher(Microservice.InstanceId); err != nil {
		return err
	} else {
		readingPublisher = publisher
	}
	if err := parseConfiguration(); err != nil {
		return err
	}

	// Credentials are resolved here (not in the server) so a missing/mis-projected PSK Secret
	// crashes startup rather than degrading into a listener that cannot authenticate the identity
	// it was meant to. An empty identity set is a valid inert posture (bind, authenticate no one).
	creds, err := Configuration.ResolveCredentials()
	if err != nil {
		return err
	}
	Credentials = creds
	if ServerCertificate, err = loadServerCertificate(Configuration, os.Getenv); err != nil {
		return err
	}

	// All Prometheus instruments are created exactly once (register-once): they are shared by
	// every leadership term's transport + presence layer.
	buildMetrics()

	// The presence layer is REQUIRED whenever the adapter has any credential to serve — a
	// provisioned device whose presence path is unreachable would look registered but produce no
	// presence. Stand up its long-lived collaborators only when there are credentials so an inert
	// (no-identity) deployment does not demand the durable-emit + device-management coordinates it
	// will never use.
	spec := service.Spec{GovernanceRefreshes: true}
	if len(Configuration.Security.Identities) > 0 {
		infra := Microservice.InstanceConfiguration.Infrastructure
		if ingestURL, deviceStateURL, commandDeliveryURL, err = serviceEndpoints(infra); err != nil {
			return err
		}
		spec.Nats = &service.NatsSpec{OnCreate: func(*messaging.NatsManager) error { return nil }}
	}

	// The broker when there are credentials, and in every deployment — an inert one included —
	// the HTTP surface the chart probes.
	Svc = service.New(Microservice, spec)
	safetyGates = Svc.SafetyGates()
	if err := Svc.Initialize(ctx); err != nil {
		return err
	}
	// The catalog boot test drives this initializer against an embedded broker;
	// other lifecycle fixtures install NatsManager directly.
	NatsManager = Svc.Nats

	if NatsManager != nil {
		if err := createNatsComponents(NatsManager); err != nil {
			return err
		}
		log.Info().Str("deviceManagement", ingestURL).Str("deviceState", deviceStateURL).
			Msg("LwM2M ingest will resolve + emit presence via device-management and floor its epoch via device-state (ADR-044/067), and dispatch commands over device-commands→CoAP→command-responses (ADR-075 L4a).")
	} else {
		// Inert deployment: a single always-on health-only transport, no lease (nothing to own).
		srv, err := server.New(serverConfig(), serverMetrics)
		if err != nil {
			return err
		}
		inertServer = srv
		log.Info().Str("addr", srv.Addr().String()).
			Msg("Built an inert (no-credential) LwM2M CoAP/DTLS transport; it serves the health probe only and takes no leadership lease.")
	}

	return nil
}

// createNatsComponents wires routing before any handle shared by leadership terms.
func createNatsComponents(nmgr *messaging.NatsManager) error {
	stop, err := shardgroups.Enable(nmgr)
	if err != nil {
		return err
	}
	stopStreamSharding = stop
	// Build the writer synchronously here (right after Initialize sets the JetStream context),
	// not in the oncreate callback which does not run until Start — the same ordering the
	// Sparkplug adapter relies on. It is reused by every leadership term.
	writer, err := nmgr.NewWriter(streams.InboundEvents)
	if err != nil {
		return err
	}
	Writer = writer
	// The downlink command path (ADR-075 L4a): a durable consumer of device-commands and a
	// writer for command-responses, both built once and shared across leadership terms. The
	// reader MUST use DeliverNew — a brand-new durable created at a fresh install would otherwise
	// replay the stream's up-to-7-day retained backlog and dispatch already-TIMEOUT commands as
	// live actuations (B1). Only the leader's Dispatcher pulls from it; a standby binds it (a
	// harmless idempotent AddConsumer) but never reads.
	commandReader, err := newCommandReader(nmgr)
	if err != nil {
		return err
	}
	CommandReader = commandReader
	responseWriter, err := nmgr.NewWriter(streams.CommandResponses)
	if err != nil {
		return err
	}
	ResponseWriter = responseWriter
	return nil
}

// newCommandReader builds the durable device-commands consumer the downlink dispatcher reads.
//
// 🔴 IT IS A NAMED CONSTRUCTOR SO THE DELIVER POLICY HAS SOMETHING TO BE TESTED THROUGH. The
// reader MUST start at the stream tail (ReaderWithDeliverNew): a durable created without it
// replays the stream's retained backlog and dispatches already-TIMEOUT commands to devices
// as live actuations. Dropping the option changes nothing a compiler or a unit test of the
// dispatcher can see, so TestCommandReaderStartsAtTheStreamTail reads the policy off the
// broker's own consumer.
func newCommandReader(m *messaging.NatsManager) (messaging.MessageReader, error) {
	return m.NewReader(streams.DeviceCommands, messaging.ReaderWithDeliverNew())
}

// buildMetrics creates every Prometheus instrument exactly once. All are shared across
// leadership terms (a per-term rebuild would panic re-registering them).
func buildMetrics() {
	serverMetrics = server.Metrics{
		Handshakes: Microservice.NewCounter("handshakes_total",
			"Completed DTLS handshakes (each is a new authenticated LwM2M session)."),
		HandshakeFailures: Microservice.NewCounter("handshake_failures_total",
			"DTLS handshakes refused because the client presented an unprovisioned PSK identity (the fail-closed auth floor)."),
		ActiveSessions: Microservice.NewGauge("active_sessions",
			"Live DTLS sessions currently held."),
		SessionsRejected: Microservice.NewCounter("sessions_rejected_total",
			"New sessions refused because the live-session ceiling (maxSessions) was reached."),
		Requests: Microservice.NewCounterVec("coap_requests_total",
			"Transport-level CoAP requests handled by the L0 health probe, by response code. The /rd registration outcomes are metered by the registrations/updates/deregistrations/expiries counters.", []string{"code"}),
	}

	leaderGauge = Microservice.NewGauge("is_leader",
		"1 while this replica holds the LwM2M leadership lease, from acquisition rather than from the end of the term build, else 0 (warm standby).")
	servingGauge = Microservice.NewGauge("is_serving",
		"1 while this replica's CoAP/DTLS read loop is running; 0 while standing by OR while building a term it has already acquired. Read it WITH is_leader: is_leader=1 and is_serving=0 for more than a takeover's worth of time is a leader wedged in its term build, which every other health signal on this pod reports as healthy.")

	registryMetrics = registry.Metrics{
		Registrations: Microservice.NewCounter("registrations_total",
			"LwM2M /rd registrations accepted (a CONNECTED presence event was emitted)."),
		Updates: Microservice.NewCounter("registration_updates_total",
			"LwM2M registration lifetime refreshes (POST /rd/{id})."),
		Deregistrations: Microservice.NewCounter("deregistrations_total",
			"LwM2M explicit deregistrations (DELETE /rd/{id})."),
		Expiries: Microservice.NewCounter("registration_expiries_total",
			"LwM2M registrations that lapsed with no update (DISCONNECTED by lifetime timer)."),
		ActiveRegistrations: Microservice.NewGauge("active_registrations",
			"LwM2M registrations currently held. INCLUDES failover-reconstruction shadows immediately after a leadership takeover (ADR-075 L3b) — cross-check shadows_reconstructed_total and the per-tenant reconstruction log to tell a healthy takeover from a live fleet."),
		DevicesRegistered: Microservice.NewCounter("devices_registered_total",
			"Devices auto-created on their first LwM2M registration."),
		ShadowsReconstructed: Microservice.NewCounter("shadows_reconstructed_total",
			"Shadow registrations rebuilt from device-state on a leadership acquisition (ADR-075 L3b failover reconstruction) — a takeover marker; each is superseded by a re-Register or DISCONNECTED when its lifetime lapses."),
		PresenceEmitted: Microservice.NewCounter("presence_emitted_total",
			"Presence StateChange events (ADR-067) durably written on an LwM2M register/deregister/expiry."),
		Dropped: Microservice.NewCounter("presence_dropped_total",
			"Presence transitions dropped: an unregistered device on a no-auto-register credential, or a durable-emit budget exhausted."),
		AuthErrors: Microservice.NewCounter("auth_errors_total",
			"/rd requests refused because no authenticated PSK identity (or its tenancy binding) could be recovered."),
		BadRequests: Microservice.NewCounter("bad_requests_total",
			"Malformed /rd requests (e.g. a registration-item request with no location)."),
		DisabledRefused: Microservice.NewCounter("registrations_disabled_refused_total",
			"LwM2M /rd registrations refused (4.03) because an operator has disabled the device."),
		TenantSweep: Microservice.NewPeriodicTaskMetrics("tenant_sweep"),
		ObservationOverflow: Microservice.NewCounter("observation_overflow_total",
			"Telemetry object instances a registration declared beyond the per-registration observe cap (dropped, not observed)."),
	}

	ingestMetrics = adapter.IngestMetrics{
		MeasurementsEmitted: Microservice.NewCounter("measurements_emitted_total",
			"Individual measurement samples durably written from LwM2M Observe/Notify."),
		DevicesRegistered: Microservice.NewCounter("telemetry_devices_registered_total",
			"Devices auto-created on a first telemetry sample (rare: LwM2M devices are created at /rd registration)."),
		UnknownDropped: Microservice.NewCounter("telemetry_unknown_dropped_total",
			"Telemetry samples dropped for an unregistered device (auto-registration off for the credential)."),
		TenantGoneDropped: Microservice.NewCounter("telemetry_tenant_deleted_dropped_total",
			"Telemetry samples dropped because the tenant has been deleted and its data is being reclaimed."),
		TooOldDropped: Microservice.NewCounter("telemetry_too_old_dropped_total",
			"Telemetry samples dropped because their time is more than 366 days before the adapter received them; the rest of their Notify is stored."),
	}

	obsMetrics = observe.Metrics{
		NotifiesReceived: Microservice.NewCounter("notifies_received_total",
			"LwM2M Notify messages received on an observed object instance."),
		DecodeFailures: Microservice.NewCounter("notify_decode_failures_total",
			"LwM2M Notify payloads that could not be decoded (malformed or unreadable)."),
		UnknownContentFormat: Microservice.NewCounter("notify_unknown_content_format_total",
			"LwM2M Notify payloads in a content format this adapter does not decode (e.g. TLV; SenML-JSON only)."),
		ObserveEstablishRefused: Microservice.NewCounter("observe_establish_refused_total",
			"Observe requests refused or failed (dominant cause: a conformant LwM2M 1.0-only client answering the SenML Observe with 4.06)."),
		TerminalNotifications: Microservice.NewCounter("observe_terminal_notifications_total",
			"Notifications that terminated an observation (RFC 7641, e.g. 4.04 after the observed instance was deleted)."),
		RecordsNonNumeric: Microservice.NewCounter("notify_records_non_numeric_total",
			"SenML records skipped for carrying no numeric value (boolean/string/opaque readings, or sum-only). "+
				"Expected for a fleet whose objects are not measurements; it is what tells that apart from silence."),
		RecordsNonFinite: Microservice.NewCounter("notify_records_non_finite_total",
			"SenML records skipped because the value resolved to NaN or infinity. Always a device fault: "+
				"a non-finite value would otherwise be accepted by the resolver and stored."),
		RecordsUnnamed: Microservice.NewCounter("notify_records_unnamed_total",
			"SenML records skipped because the resolved name was empty. Always a device fault: "+
				"a sample with no resource path has no series to belong to."),
		IngestDropped: Microservice.NewCounter("notify_ingest_dropped_total",
			"LwM2M Notify messages whose samples were dropped because ingest failed or refused them, backpressure included "+
				"(no retry in the notify path; the next Notify supersedes)."),
		ActiveObservations: Microservice.NewGauge("active_observations",
			"Live LwM2M observations currently held across all sessions."),
	}

	limiterMetrics = adapter.IngestLimiterMetrics{
		MessagesShed: Microservice.NewCounter("ingest_messages_shed_total",
			"Device messages shed at the per-tenant ingest message-rate ceiling (Register/Update/Notify)."),
		SamplesShed: Microservice.NewCounter("ingest_samples_shed_total",
			"Decoded measurement samples shed at the per-tenant ingest ceiling (counted in readings)."),
	}
	limiterUnresolved = governance.NewUnresolvedAdmissions(Microservice, governance.Ingest)

	// Downlink command dispatch (ADR-075 L4a). The op label is a BOUNDED set (read/write/execute/
	// other), never the raw operator-authored command name (ADR-023 cardinality). No tenant/device
	// label. not_served vs served_offline are split: the first is a mirror of the whole instance's
	// command traffic (commands for other protocols' devices), the second is the operationally
	// interesting signal (a served device offline when a command arrived).
	downlinkMetrics = downlink.Metrics{
		Attempted: Microservice.NewCounterVec("commands_attempted_total",
			"LwM2M commands dispatched to a live device (= succeeded + failed), by operation.", []string{"op"}),
		Succeeded: Microservice.NewCounterVec("commands_succeeded_total",
			"LwM2M commands the device acknowledged with a 2.xx, by operation.", []string{"op"}),
		Failed: Microservice.NewCounterVec("commands_failed_total",
			"LwM2M commands the device rejected (4.xx/5.xx), timed out, or that failed local validation, by operation.", []string{"op"}),
		NotServed: Microservice.NewCounter("commands_not_served_total",
			"Commands ack-dropped because no device this adapter serves matches (another protocol's device, or none) — a mirror of the instance's command traffic, not an anomaly."),
		ServedOffline: Microservice.NewCounter("commands_served_offline_total",
			"Commands for a device this adapter serves that had no live connection — parked in command-delivery and drained on the device's next wake (L4b), or EXPIRED at their TTL if it never wakes."),
		// Park outcomes are SPLIT for the reason the claim outcomes below are: they mean
		// opposite things. Settled is the mechanism working — the command finished under us.
		// Errors mean command-delivery could not be reached, so the row is still SENT and will
		// blame the device with TIMEOUT if the retries run out. Skipped means parking was not
		// attempted at all, which on a configured instance should be flat zero.
		ParkErrors: Microservice.NewCounter("command_park_errors_total",
			"Undeliverable commands that could NOT be handed back to command-delivery; left unacked to retry on redelivery, and stuck in SENT until one succeeds."),
		ParkSettled: Microservice.NewCounter("command_park_settled_total",
			"Hand-backs that moved no row because the command had already been answered, cancelled, expired or re-claimed — a settled outcome, not a fault."),
		ParkSkipped: Microservice.NewCounter("command_park_skipped_total",
			"Undeliverable commands NOT handed back because no parker is wired or the delivery envelope carried no dispatch nonce; they stay SENT and ride their TTL."),
		Poison: Microservice.NewCounter("commands_poison_total",
			"Commands dropped as unprocessable (no parseable tenant in the subject, or an undecodable envelope)."),
		ResponseFails: Microservice.NewCounter("command_response_publish_failures_total",
			"Command outcomes that could not be published to command-responses after local retries (the op already ran, so the command is not redelivered; it will TIMEOUT)."),
		// L4b drain (ADR-075): commands held or parked for a device and delivered, in order, by
		// a drain turn once it is live.
		Drained: Microservice.NewCounter("commands_drained_total",
			"Backlogged (held or parked) commands dispatched to a live device by a drain, oldest first."),
		DrainErrors: Microservice.NewCounter("command_drain_errors_total",
			"Drain fetches that failed; retried after a short delay while the device stays live."),
		DrainTurns: Microservice.NewCounter("command_drain_turns_total",
			"Drain turns run: each fetches and dispatches at most a few backlogged commands for one device, alternating with live work on its shard."),
		// Parks instead of live dispatch, split by reason because each reads differently: full is
		// a slow device, offline is queue mode working, bind is a device reconnecting, unconfirmed
		// is command-delivery failing to confirm. Summed, a slow device would hide in queue mode.
		OverflowParked: Microservice.NewCounterVec("commands_overflow_parked_total",
			"Live commands parked in command-delivery instead of dispatched, by reason (full: the device's dispatch queue was full; offline: no live connection; bind: its backlog was not yet drained after it connected; unconfirmed: a command ahead of it could not be confirmed). Delivered in order by a drain moments later.",
			[]string{"reason"}),
		OverflowBlocked: Microservice.NewCounter("command_overflow_blocked_total",
			"Times the command reader, or a dispatch worker handing over a park, had to wait for the park pool because every park worker was busy; rises only while command-delivery is slow or unreachable."),
		// Live-path confirmation outcomes, split for the same reason as the claim outcomes below:
		// a stale dispatch is the exclusion working, a claim error is command-delivery unreachable.
		StaleDispatch: Microservice.NewCounter("commands_stale_dispatch_total",
			"Live commands discarded because the platform had already re-armed or re-dispatched them — a duplicate actuation avoided, not a fault."),
		LiveClaimErrors: Microservice.NewCounter("command_live_claim_errors_total",
			"Live commands NOT actuated because their dispatch could not be confirmed with command-delivery (or the delivery named no dispatch); left unacked to retry on redelivery."),
		// The two claim outcomes are SPLIT because they mean opposite things: a lost claim is the
		// exclusion mechanism working (someone else owns that command, so we correctly did not
		// actuate it twice), while a claim error is command-delivery being unreachable and a
		// deliverable command going undelivered. Summed into one series, an outage would look like
		// ordinary contention.
		DrainClaimLost: Microservice.NewCounter("command_drain_claims_lost_total",
			"Backlogged commands another dispatcher or the delivery sweep claimed first, so this drain did not dispatch them — a duplicate actuation avoided, not a fault."),
		DrainClaimErrors: Microservice.NewCounter("command_drain_claim_errors_total",
			"Backlogged commands NOT dispatched because ownership could not be established with command-delivery (fail-closed; retried shortly, in order)."),
		TenantGoneRefused: Microservice.NewCounter("commands_tenant_deleted_total",
			"Commands ack-dropped because their tenant has been deleted and its data is being reclaimed — the platform declining to actuate an offboarded customer's hardware."),
	}
	// Device-information harvest. The outcome label is a bounded set; no tenant or device label.
	harvestMetrics = downlink.HarvestMetrics{
		Runs: Microservice.NewCounterVec("device_info_harvests_total",
			"Device-object information harvests run on newly reachable devices, by outcome (complete: every supported resource read; partial: some resources missing; empty: the device answered but gave none; unanswered: the device did not respond).",
			[]string{"outcome"}),
		Retries: Microservice.NewCounter("device_info_harvest_retries_total",
			"Harvests re-queued once because the device did not answer."),
		Skipped: Microservice.NewCounter("device_info_harvest_skipped_total",
			"Harvest requests not run: the device was harvested recently, the shard queue was full, or the device was no longer reachable."),
		WriteErrors: Microservice.NewCounter("device_info_attribute_write_errors_total",
			"Harvested attributes that could not be written to device-management; retried at the device's next harvest."),
		WriteShed: Microservice.NewCounter("device_info_attribute_writes_shed_total",
			"Harvested attribute batches dropped because the attribute-write pool was busy; retried at the device's next harvest."),
	}
}

// serverConfig builds the transport configuration from the parsed config. It is called per
// leadership term (and once for an inert deployment).
func serverConfig() server.Config {
	cfg := server.Config{
		Addr:             fmt.Sprintf("%s:%d", Configuration.Listen.Host, Configuration.Listen.Port),
		Credentials:      Credentials,
		CIDLength:        Configuration.ConnectionIdLengthOrDefault(),
		HandshakeTimeout: durationSeconds(Configuration.Security.HandshakeTimeoutSeconds),
		MaxSessions:      Configuration.Security.MaxSessions,
		IdleTimeout:      durationSeconds(Configuration.Security.IdleTimeoutSeconds),
	}
	if ServerCertificate != nil {
		cfg.Certificates, cfg.ServerCertificate = Configuration.Certificates(), ServerCertificate.Get
	}
	return cfg
}

// buildPresenceLayer assembles a leadership term's registration/presence layer over the
// long-lived collaborators (the durable writer, the once-built metrics): a fresh cross-service
// GraphQL client (device:read/write to resolve+register devices, state:read to floor the epoch,
// tenant:read for governance overrides), the shared adapter's Registrar + Emitter (LwM2M
// token/dedup prefixes "lw-"/"lw"), a fresh EpochSource, the per-tenant ingest limiter, the
// Observe/Notify manager, the Registry, and its CoAP handlers. It is rebuilt per term so each
// leadership tenure starts with an empty registration table; leaderCtx gates the /rd handlers
// (5.03) the instant the term is evicted.
func buildPresenceLayer(leaderCtx context.Context, bindings map[string]config.PskBinding) (*registry.Handlers, *registry.Registry, *adapter.EpochSource, *adapter.Reconciler, *downlink.Dispatcher, error) {
	if Writer == nil {
		return nil, nil, nil, nil, nil, fmt.Errorf("inbound-events writer is nil — the durable emit path was not wired before the presence layer was built")
	}
	infra := Microservice.InstanceConfiguration.Infrastructure
	peers := svcclient.NewPeers(infra, Microservice.FunctionalArea)
	// TenantRead is added for the ADR-023 governance fetch (per-tenant ingest overrides, L2c):
	// the same client resolves devices (device:read/write), floors the epoch (state:read), and
	// reads tenantGovernance (tenant:read). Without the scope the override fetch fails and every
	// tenant meters at the platform default — fail-open-to-default, but overrides go dead.
	// CommandRead is added for the L4b wake-drain (ADR-075): the same client reads a waking device's
	// backlogged commands from command-delivery (command:read) so the dispatcher can deliver commands
	// held while the device was offline. Without the scope the drain query is forbidden and offline
	// commands ride their TTL to their terminal state (the L4a behavior) — degraded, not broken.
	//
	// CommandClaim is added because the wake drain is a DISPATCHER, not just a reader: before it
	// issues a command's CoAP op it CLAIMS the command (command-delivery's markCommandSent). The
	// claim is what stops the delivery sweep from publishing the same still-dispatchable command a
	// second time — and a command is a physical actuation, so the second publish moves real
	// hardware again. The LIVE path uses the same authority to confirm a published command's
	// dispatch (confirmCommandDispatch) immediately before actuating it, which is what makes a
	// late or redelivered delivery lose instead of moving the hardware twice.
	//
	// 🔑 command:claim, NOT command:write, and the narrowness is the point: this service must be
	// able to take a command it is about to dispatch out of the sweep's reach, and nothing more.
	// command:write would additionally let it CREATE and CANCEL commands for any tenant, neither of
	// which it has any business doing. It is also the only holder — event-processing's REACT sink
	// mints command:write, so gating the claim on that would have made a mutation written for one
	// caller answer to two.
	//
	// 🔑 command:park is the OPPOSITE direction and therefore its own authority rather than part
	// of the one above: it hands a command that was already DISPATCHED back to command-delivery,
	// because this adapter is the only thing that learns a registered device was actually asleep.
	// Folding it into command:claim would have falsified what that authority documents itself to
	// mean — taking commands OUT of the dispatchable set — and would have granted a re-arm
	// primitive to every future claim holder.
	client := peers.Client(auth.DeviceRead, auth.DeviceWrite, auth.StateRead,
		auth.TenantRead, auth.CommandRead, auth.CommandClaim, auth.CommandPark)

	// The ADR-077 gate. It matters more here than on any other ingest front: an LwM2M
	// device authenticates at the DTLS-PSK handshake against this server directly, so it
	// never passes the broker auth-callout that stops a deleted tenant's MQTT/Sparkplug
	// fleet. This gate and the registry's use of it are all that stand between a purged
	// tenant's devices and a session that would auto-register them straight back into the
	// tenant being erased. A SEPARATE service token, scoped to tenant:read alone.
	//
	// It also ENDS registrations already installed, because a registration outlives the
	// delete on its own: it holds the device token resolved at Register, an Update never
	// re-resolves it, and its lifetime can be a day — longer than a purge holds the tenant's
	// token. The registry ends a deleted tenant's registration on its next Update, and a
	// per-term sweep (registry.RunTenantSweep, started below) ends the rest, so none is still
	// installed — with its downlink conn — when the token is released to a successor.
	//
	// Writes a stale registration could still make while the purge runs are bounded
	// elsewhere. The presence it would write lands in device-state, whose writes go through
	// the ADR-077 erasure fence (rdb.RegisterTenantFence) like every other tenant-scoped
	// write, so it cannot re-create a projection row for a tenant whose data has been
	// reclaimed.
	tenantGate := governance.NewTenantLifecycleGateFor(peers, safetyGates)
	registrar := adapter.NewRegistrar(client, ingestURL, core.LwM2MTokenPrefix, tenantGate)
	// authenticatedTransport=true: LwM2M devices authenticate at the DTLS-PSK
	// handshake, and the device token is bound to that authenticated PSK identity
	// (ADR-075 D1), so emitted events carry no per-event credential but the resolver
	// can trust their device token under deviceAuthMode=required.
	emitter := adapter.NewEmitter(Writer, time.Now, "lw", true)
	if readingPublisher != nil {
		emitter.WithLiveReadingDebit(readingPublisher.Debit)
	}
	epoch := adapter.NewEpochSource(time.Now)
	reconciler := adapter.NewReconciler(client, deviceStateURL)

	// L2b telemetry: the shared ingester (REUSING the same registrar + emitter the presence path
	// uses) behind the Observe/Notify manager. A Notify's samples flow through the same durable
	// emit Sparkplug uses, gated by the per-tenant ingest limiter (ADR-023 / ADR-075 L2c).
	ingester := adapter.NewIngester(registrar, emitter, ingestMetrics)

	// The shared per-tenant ingest limiter (ADR-023 / ADR-075 L2c): STAGE 1 gates every device
	// message (Register/Update/Notify) at the tenant's message-rate ceiling before decode; STAGE 2
	// gates the decoded sample volume. Fail-safe (fail-open to the positive platform default) and
	// label-free. Wired into both the /rd handlers and the Notify manager so one limiter meters the
	// whole device-facing surface.
	limiter := buildIngestLimiter(client, infra, Configuration.IngestRateLimit, limiterUnresolved)
	obsManager := observe.NewManager(ingester, limiter, obsMetrics, observe.Options{HoldReadingCredit: readingPublisher != nil})

	// The downlink command conn table (ADR-075 L4a): the /rd handler records each device's live
	// conn here on Register/Update; the Dispatcher looks it up to dispatch a command. Rebuilt per
	// term with the rest of the presence layer, so a fresh tenure starts with an empty table.
	connTable := downlink.NewConnTable()

	reg := registry.New(registrar, emitter, epoch, registryMetrics, registry.Options{
		Source: registry.SourceLwM2M,
		// The registration lifetime ceiling (ADR-075 L3b / F2): live registrations are clamped
		// down to it, and failover-reconstruction shadow timers are armed at it. Equal by
		// construction, so a shadow-expiry DISCONNECT is only ever late-true, never false.
		MaxLife: durationSeconds(Configuration.MaxLifetimeSeconds),
		// A session end (Deregister/expiry) fans out to BOTH the observe manager (cancel that
		// session's observations, L2b) AND the downlink conn table (drop that session's conn so no
		// command is dispatched to a DISCONNECTED device, L4a). This is the ONE hook that keeps the
		// registry a pure presence machine while the two managers own all conn/observation state.
		OnSessionEnd: func(identity string, epoch uint64) {
			obsManager.Cancel(identity, epoch)
			connTable.End(identity, epoch)
		},
		// The same lifecycle gate the registrar uses: a deleted tenant's registrations are
		// ended (through OnSessionEnd above, so their observations and downlink conns go too)
		// rather than kept alive into whatever tenant holds the token after the purge.
		TenantDeleted: tenantGate,
	})
	// Bound to this term: a fresh term builds a fresh registry and starts its own sweep.
	if !reg.StartTenantSweep(leaderCtx, registry.DefaultTenantSweepInterval) {
		log.Warn().Msg("Could not start LwM2M tenant sweep: registry already stopped.")
	}
	handlers := registry.NewHandlers(reg, bindings, registryMetrics, obsManager, connTable, decode.DefaultObjectAllowlist, limiter, leaderCtx)
	handlers.UseCertificates(Configuration.Certificates(), certificateChecker(client, ingestURL))

	// The L4b wake-drain fetcher reads a waking device's backlogged commands from command-delivery so
	// the dispatcher can deliver commands held while the device was offline, and the CLAIMER is its
	// write half — it takes a still-dispatchable command out of the sweep's reach immediately before
	// the drain actuates it, and confirms a LIVE command's dispatch immediately before that one
	// actuates, so the same command is never carried out a second time. The PARKER hands back a
	// command whose device turned out to be asleep. All three are built from the same client and
	// the command-delivery coordinate validated at startup, which is REQUIRED: without the claimer
	// no command, live or drained, could be actuated at all.
	fetcher := downlink.NewCommandFetcher(client, commandDeliveryURL)
	claimer := downlink.NewCommandClaimer(client, commandDeliveryURL)
	parker := downlink.NewCommandParker(client, commandDeliveryURL)

	// The command dispatcher (L4a/L4b): it consumes device-commands (leader-only) and dispatches to
	// the term's conn table, plus drains commands held for a device while it was offline on the
	// device's next wake. Built only when the shared command reader/writer exist (they do whenever
	// there are credentials — the same condition as this presence layer); an inert deployment never
	// reaches here. The Ops executor is stateless.
	var dispatcher *downlink.Dispatcher
	if CommandReader != nil && ResponseWriter != nil {
		opts := downlink.Options{
			Workers:   Configuration.Downlink.Concurrency,
			OpTimeout: durationSeconds(Configuration.Downlink.TimeoutSeconds),
			// The SAME ADR-077 gate the registrar uses, and it is needed here for a
			// reason the registrar's does not cover: this is the second path by which a
			// command actuates hardware. command-delivery refuses to publish new commands
			// into a deleted tenant, but a command already durable on the stream still
			// arrives, and the L4b wake-drain re-fetches commands left HELD or PARKED and
			// fires them when a sleeping device next registers — which can be long after
			// the delete, off a (tenant, token) remembered from before it.
			TenantDeleted: tenantGate,
			// Built per leadership term, like the dispatcher it belongs to: a pacer's
			// budget measures ONE unbroken run on ONE subscription, and carrying a dead
			// term's failures into the term that replaced it would end a healthy process
			// for a fault it never saw.
			ReadPacer: core.NewReadPacer(Microservice, "device commands"),
		}
		opts.Parker = parker
		// The device-information harvest writes CLIENT attributes to device-management over the
		// registrar's own client and coordinate (the service token carries device:write).
		opts.Harvester = downlink.NewHarvester(client, ingestURL, harvestMetrics, registrar.Disabled)
		dispatcher = downlink.NewDispatcher(CommandReader, ResponseWriter, connTable, downlink.NewOps(), fetcher, claimer, downlinkMetrics, opts)
		// Wire the wake-drain: a device becoming reachable on a fresh conn (Register / re-handshake
		// Update) gates its live commands and triggers a drain of its held commands. A no-op when draining is disabled or on a
		// standby (Drain guards both). Then the device-information harvest: throttled per device,
		// queued (never run) here, and executed later on the device's own shard worker after its
		// commands, so it cannot delay the registration that triggered it. Set before serving begins.
		connTable.SetOnLive(dispatcher.OnLive)
	}
	return handlers, reg, epoch, reconciler, dispatcher, nil
}

// buildIngestLimiter constructs the shared two-stage per-tenant ingest limiter (ADR-023 /
// ADR-075 L2c). When user-management is configured, per-tenant overrides are fetched over the
// service token (the same client, tenant:read-scoped) and cached, failing open to the platform
// default; otherwise every tenant meters at the platform default. Either way the ceiling is a
// real limit — ApplyDefaults guarantees the platform default is positive, and a zero bucket
// admits nothing. It mirrors event-sources' buildRateLimiter, minus the two-clock backlog split:
// the device-facing LwM2M path has no durable capture backlog to drain.
//
// Every LwM2M tenant is PSK-authenticated before it reaches the limiter, so it always gets an
// allowance of its own; unresolved counts the messages admitted at the platform default for
// want of the tenant's own ceiling (see governance.NewUnresolvedAdmissions).
func buildIngestLimiter(client *svcclient.Client, infra mscfg.InfrastructureConfiguration,
	cfg config.IngestRateLimit, unresolved func(core.CeilingSource)) *adapter.IngestLimiter {
	def := governance.Limits{RatePerSecond: cfg.ReadingsPerSecond, Burst: cfg.Burst}
	var resolve core.TenantCeilingResolver
	if !infra.UserManagement.Endpoint().Configured() {
		log.Warn().Msg("user-management endpoint not configured — per-tenant LwM2M ingest overrides disabled; metering every tenant at the platform default.")
		resolve = core.StaticCeiling(def.RatePerSecond, def.Burst)
	} else {
		umURL := infra.UserManagement.Endpoint().GraphQLURL()
		resolve = governance.NewServiceLimitResolver(client, umURL, def, governance.Ingest).Ceiling
		log.Info().Str("userManagement", umURL).
			Msg("Per-tenant LwM2M ingest overrides enabled (ADR-023, fail-open to platform default).")
	}
	// The sample budget is the tenant's ingest ceiling itself, counted in readings
	// (governance.ReadingCeiling, the one definition every transport charges against), with its
	// burst floored at the platform's per-event limit — the SAME number the emitter splits a
	// Notify at, and the most AdmitSamples charges at once — so every charge fits an idle bucket
	// and a Notify is shed only on sustained rate.
	return adapter.NewIngestLimiter(resolve, limiterMetrics, unresolved)
}

// assertedActiveReader is the device-state read the reconstruction pass needs (*adapter.Reconciler
// implements it); the reconstruction functions depend on the interface so they are testable with a
// fake, without a live device-state.
type assertedActiveReader interface {
	AssertedActive(ctx context.Context, tenant, source string) ([]adapter.AssertedDevice, uint64, error)
}

// identityBinding pairs a PSK identity with its resolved tenancy binding — the reverse of the
// config's identity→binding map, keyed for the reconstruction lookup by (tenant, externalId).
type identityBinding struct {
	identity string
	binding  config.PskBinding
}

// reconstructPresence rebuilds LwM2M presence on a leadership acquisition (ADR-075 L3b). For each
// bound tenant it reads the asserted-active devices from device-state, floors the epoch source
// above the maximum stored session (ADR-067, so a fresh emission always supersedes a stored one),
// and reconstructs presence: a device with a live binding gets a shadow registration whose lifetime
// timer will DISCONNECT it if it stays silent; a device whose binding was decommissioned is
// DISCONNECTED now (B6). One EpochSource serves the whole socket, and SetFloor is a ratchet, so
// flooring per tenant converges on the global maximum. Tenants whose first read fails are retried
// in-term (F4): a skipped read leaves a device stuck CONNECTED until the next failover, so unlike
// the floor's one-shot best-effort posture the reconstruction cannot inherit it.
func reconstructPresence(ctx context.Context, epoch *adapter.EpochSource, reconciler assertedActiveReader, reg *registry.Registry, bindings map[string]config.PskBinding) {
	rev := buildReverseBindings(bindings)
	var pending []string
	for tenant := range rev {
		if !reconstructTenant(ctx, epoch, reconciler, reg, rev[tenant], tenant) {
			pending = append(pending, tenant)
		}
	}
	if len(pending) > 0 {
		// Retry the failed reads in the background so serving can start after the first pass (F4).
		reg.Go(func() { retryReconstruct(ctx, epoch, reconciler, reg, rev, pending) })
	}
}

// reconstructTenant reads one tenant's asserted-active devices, floors the epoch from the maximum
// session, and reconstructs each device's presence. It returns whether the device-state read
// succeeded (false ⇒ the caller schedules an in-term retry). The unmatched-device DISCONNECTs (B6)
// run in a single background goroutine so a slow device-management resolve never stalls serving;
// the shadow installs are pure in-memory and run inline.
func reconstructTenant(ctx context.Context, epoch *adapter.EpochSource, reconciler assertedActiveReader, reg *registry.Registry, byExternalId map[string]identityBinding, tenant string) bool {
	// A PER-TENANT timeout: a slow device-state must not let the first tenant burn a shared budget
	// and leave every later tenant unreconstructed (the at-risk case is precisely a slow
	// restart/re-election, which correlates with the step-back the floor guards).
	qctx, cancel := context.WithTimeout(ctx, reconcileQueryTimeout)
	devices, maxSession, err := reconciler.AssertedActive(qctx, tenant, registry.SourceLwM2M)
	cancel()
	if err != nil {
		log.Warn().Err(err).Str("tenant", tenant).
			Msg("Could not read device-state to reconstruct LwM2M presence for this tenant; skipping (retried in-term).")
		return false
	}
	if maxSession > 0 {
		epoch.SetFloor(maxSession + 1)
		log.Info().Uint64("floor", maxSession+1).Str("tenant", tenant).
			Msg("Floored the LwM2M epoch source from the device-state projection.")
	}
	var orphans []string
	shadows := 0
	for _, d := range devices {
		ib, ok := byExternalId[d.ExternalId]
		if !ok {
			orphans = append(orphans, d.ExternalId) // B6: no current credential — DISCONNECT below
			continue
		}
		if reg.ReconstructShadow(ib.identity, ib.binding) {
			shadows++
		}
	}
	log.Info().Str("tenant", tenant).Int("assertedDevices", len(devices)).Int("shadows", shadows).Int("orphans", len(orphans)).
		Msg("Reconstructed LwM2M presence for tenant on leadership acquisition (ADR-075 L3b).")
	if len(orphans) > 0 {
		// Tracked by the registry so the term's unwind joins it (reg.Wait) before the lease is
		// released and the broker connection drained; it is bound by ctx, the term.
		reg.Go(func() {
			for _, ext := range orphans {
				if ctx.Err() != nil {
					return
				}
				reg.ReconstructDisconnect(ctx, tenant, ext)
			}
		})
	}
	return true
}

// retryReconstruct re-attempts the reconstruction for tenants whose first device-state read failed,
// backing off between rounds, until every one succeeds or the leadership term ends (ADR-075 L3b /
// F4). A late-landing read re-floors the epoch (SetFloor ratchets) and installs any shadows the
// first pass missed; ReconstructShadow skips an identity that has since re-Registered (B1), so a
// device that came back while a tenant's read was failing is never shadowed over a live entry.
func retryReconstruct(ctx context.Context, epoch *adapter.EpochSource, reconciler assertedActiveReader, reg *registry.Registry, rev map[string]map[string]identityBinding, pending []string) {
	for len(pending) > 0 {
		if !sleepCtx(ctx, reconstructReadRetryInterval) {
			return // term ended
		}
		var still []string
		for _, tenant := range pending {
			if !reconstructTenant(ctx, epoch, reconciler, reg, rev[tenant], tenant) {
				still = append(still, tenant)
			}
		}
		pending = still
	}
	log.Info().Msg("In-term LwM2M presence reconstruction completed for all previously-failed tenants.")
}

// buildReverseBindings inverts the identity→binding map into tenant → externalId → (identity,
// binding), the lookup the reconstruction uses to map an asserted device's external id back to the
// credential that can re-authenticate it. A duplicate (tenant, externalId) across two identities is
// the credential-rotation overlap the config deliberately allows; it is resolved DETERMINISTICALLY
// (the lowest identity wins) and counted, so a shadow is installed under exactly one identity and
// the reconstruction is stable run-to-run (B8). Whichever identity the device actually re-Registers
// on supersedes the shadow at a higher epoch regardless of which one held it.
func buildReverseBindings(bindings map[string]config.PskBinding) map[string]map[string]identityBinding {
	ids := make([]string, 0, len(bindings))
	for id := range bindings {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	rev := map[string]map[string]identityBinding{}
	for _, id := range ids {
		b := bindings[id]
		byExt := rev[b.Tenant]
		if byExt == nil {
			byExt = map[string]identityBinding{}
			rev[b.Tenant] = byExt
		}
		if existing, dup := byExt[b.ExternalId]; dup {
			log.Warn().Str("tenant", b.Tenant).Str("externalId", b.ExternalId).
				Str("identity", existing.identity).Str("ignored", id).
				Msg("Two PSK identities share a (tenant, externalId); reconstruction uses the lower identity (credential-rotation overlap, ADR-075 L3b / B8).")
			continue
		}
		byExt[b.ExternalId] = identityBinding{identity: id, binding: b}
	}
	return rev
}

// serviceEndpoints validates, ONCE at startup, every service coordinate a credentialed adapter
// depends on, and returns their GraphQL URLs (fail closed): a term that cannot resolve devices,
// floor its epoch, or confirm a command before actuating it must not be a silent non-serving
// leader. It is the startup's one call, so a test of it is a test of what startup refuses.
func serviceEndpoints(infra mscfg.InfrastructureConfiguration) (ingest, deviceState, commandDelivery string, err error) {
	if ingest, err = ingestEndpoint(infra); err != nil {
		return "", "", "", err
	}
	if deviceState, err = deviceStateEndpoint(infra); err != nil {
		return "", "", "", err
	}
	if commandDelivery, err = commandDeliveryEndpoint(infra); err != nil {
		return "", "", "", err
	}
	return ingest, deviceState, commandDelivery, nil
}

// ingestEndpoint validates the device-management coordinate the registrar resolves through and
// returns its GraphQL URL. Fail closed: a device-facing source that cannot resolve devices would
// refuse every registration.
func ingestEndpoint(infra mscfg.InfrastructureConfiguration) (string, error) {
	if infra.ServiceAuth.Secret == "" {
		return "", fmt.Errorf("service secret not configured (infrastructure.serviceAuth) — lwm2m-ingest cannot resolve devices and would refuse all registrations")
	}
	if !infra.DeviceManagement.Endpoint().Configured() {
		return "", fmt.Errorf("device-management endpoint not configured (infrastructure.deviceManagement) — lwm2m-ingest cannot resolve devices and would refuse all registrations")
	}
	return infra.DeviceManagement.Endpoint().GraphQLURL(), nil
}

// deviceStateEndpoint validates the device-state coordinate the epoch floor-read needs and
// returns its GraphQL URL. Fail closed: without it a restart across a wall-clock step-back could
// mint stale-rejected epochs.
func deviceStateEndpoint(infra mscfg.InfrastructureConfiguration) (string, error) {
	if !infra.DeviceState.Endpoint().Configured() {
		return "", fmt.Errorf("device-state endpoint not configured (infrastructure.deviceState) — lwm2m-ingest cannot floor its presence epoch and a restart across a clock step-back could mint stale-rejected epochs")
	}
	return infra.DeviceState.Endpoint().GraphQLURL(), nil
}

// commandDeliveryEndpoint validates the command-delivery coordinate the downlink needs and returns
// its GraphQL URL. Fail closed, like the two above.
//
// 🔴 IT USED TO BE FAIL-OPEN, AND IT CANNOT BE ANY MORE. A missing coordinate once disabled only
// the wake drain, which was an enhancement over connected-only dispatch. Every LIVE command is now
// confirmed with command-delivery immediately before it actuates, so without the coordinate no
// LwM2M command could ever reach a device — a downlink that is dead behind a pod reporting Ready,
// with one warning at startup to say so. Refusing to start says it where it cannot be missed.
func commandDeliveryEndpoint(infra mscfg.InfrastructureConfiguration) (string, error) {
	if !infra.CommandDelivery.Endpoint().Configured() {
		return "", fmt.Errorf("command-delivery endpoint not configured (infrastructure.commandDelivery) — lwm2m-ingest confirms every command with command-delivery before actuating it, so without it no command could reach a device")
	}
	return infra.CommandDelivery.Endpoint().GraphQLURL(), nil
}

// afterMicroserviceStarted starts the HTTP surface and NATS (so the presence emitter can publish)
// through core/service and, when the adapter has credentials, launches the leadership loop that serves the transport only while this
// replica holds the ownership lease; an inert deployment serves its health-only transport
// unconditionally. Readiness is opened regardless — a standby is "ready" to take over and a
// device-less deployment is healthy — and is not gated on any device connecting.
func afterMicroserviceStarted(ctx context.Context) error {
	if err := Svc.Start(ctx); err != nil {
		return err
	}
	if readingPublisher != nil {
		go readingPublisher.Run(ctx)
	}
	if NatsManager != nil {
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
	} else if inertServer != nil {
		inertStop = superviseInertTransport(inertServer)
	}
	// NO VALIDATOR, DELIBERATELY. This service's HTTP surface is /healthz, /readyz and
	// /metrics; devices authenticate at DTLS-PSK and nothing here verifies a JWT, so there
	// is no token for a validator to check. Saying so is what keeps it distinguishable
	// from a service that simply lost its validator — the gate refuses a bare nil.
	Microservice.MarkReadyWithoutAuthSurface()
	return nil
}

// superviseInertTransport supervises the always-on health-only transport of an identity-less
// deployment, returning the stop function that records serve intent for the shutdown path.
//
// The inert transport takes NO lease, so unlike a leadership term nothing here has to be released
// before the process ends — but a dead transport still has to END the pod. Left unsupervised, an
// inert pod whose socket died would sit Ready and answer no probe, with nothing restarting it. It
// routes through failProcess rather than log.Fatal for the reason failProcess documents: log.Fatal
// is an immediate os.Exit that skips the readiness drain and the HTTP server's shutdown, severing
// whatever probe or scrape was in flight. Calling it from the serve goroutine is safe for the same
// reason as the leadership fuse: beforeMicroserviceStopped calls inertStop, which waits on that
// very goroutine, and FailNow returns at once and runs the teardown on its own goroutine.
//
// 🔴 It is a named function rather than a closure inline above so a test can drive the wiring
// ITSELF: a test that hand-built the same closure would be asserting against its own copy, and
// would keep passing if this call were dropped.
//
// That is not the whole gate, because a test driving THIS function directly passes just as well
// with the call in afterMicroserviceStarted deleted — the supervision would simply never be
// wired, on a path whose entire purpose is to end a pod nothing else will restart. The start
// phase is therefore driven end to end by a test of its own, on an ephemeral port through
// service.ProbesPort — the HTTP server Svc.Start binds is the only thing in the way.
func superviseInertTransport(srv serveServer) func() {
	return superviseServe(srv, func(err error) {
		failProcess(transportDeathError(err))
	})
}

// runLeadership is the acquire/serve/standby loop (ADR-070). It repeatedly tries to acquire the
// single ownership lease; while another replica holds it, this replica is a warm standby that
// binds no socket and retries. On acquisition it serves as leader until the lease is lost or the
// service is shutting down, then loops to re-acquire.
func runLeadership(ctx context.Context, lease *messaging.DistributedLease) {
	for {
		if ctx.Err() != nil {
			return
		}
		held, err := lease.Acquire(leasePartition)
		if err != nil {
			if errors.Is(err, messaging.ErrLeaseHeld) {
				log.Info().Msg("Another replica holds the LwM2M lease; standing by.")
			} else {
				log.Warn().Err(err).Msg("Failed to acquire the LwM2M leadership lease; retrying as standby.")
			}
			setLeader(false)
			if !sleepCtx(ctx, standbyRetryInterval) {
				return
			}
			continue
		}
		// A false return means the term has ended the process — the term-build fuse blew, or
		// this term's transport died. Looping would re-Acquire the partition this pod has
		// just released, on a replica that is shutting down and cannot serve it — taking it
		// back from whichever standby was about to, for as long as the teardown runs. Note
		// that neither of those cancels ctx, so this return is the ONLY thing that stops the
		// loop on either path.
		if !serveAsLeader(ctx, held) {
			return
		}
	}
}

// leaseTerm is the narrow slice of *messaging.Lease that a leadership term drives. It exists so
// the term's teardown — in particular that the lease is RELEASED before either of the two paths
// that end the process does so — can be exercised deterministically by a unit test with a fake lease, the way
// serveServer below lets the serve supervision be tested with a fake transport.
// *messaging.Lease satisfies it.
type leaseTerm interface {
	Epoch() uint64
	KeepAlive(ctx context.Context, interval time.Duration) error
	Release() error
}

// buildTermFn is the term builder serveAsLeader drives, behind a variable for the same reason
// core's exitProcess is: the decision it feeds — release the lease, then end the process on the
// consecutive-failure fuse — is only reachable through a build that FAILS, and a real buildTerm
// needs a broker, a bindable socket and a device-state to read before it can fail for the right
// reason. Only a test ever replaces it.
var buildTermFn = buildTerm

// superviseServeFn is the transport supervision a leadership term starts, behind a variable for a
// reason of its own: it is the only point in a term that lies strictly BETWEEN "the build
// returned" and "this replica reports itself as serving", and that gap is the whole content of
// the is_serving/is_leader pair. Every other observation a test can make — the gauge afterwards,
// the lease steps, the return value — is satisfied by a setServing(true) placed anywhere after a
// successful build, including before the read loop exists. Only a test replaces it.
var superviseServeFn = superviseServe

// serveAsLeader builds this term's presence layer + transport, floors the epoch from
// device-state, and serves until the lease is definitively lost (KeepAlive returns ErrNotHolder)
// or the service is shutting down (ctx). On either it self-evicts: cancel the term context (which
// 5.03s any in-flight /rd), stop the transport and the registry timers, and release the lease so a
// standby can take over. KeepAlive runs on its OWN goroutine so no processing stall can starve
// renewal (ADR-070 M4). The Server is built fresh here (it binds at construction, its Stop is
// one-shot) and torn down on eviction, so only the leader ever holds the socket.
//
// It returns false when the acquire/serve/standby loop must NOT continue. That means the term has
// ENDED THE PROCESS, and there are two ways it can: the term-build fuse blew after
// maxConsecutiveTermBuildFailures, or this term's transport died under it. Both release the lease
// first and then hand the reason to failProcess; what the false says to the caller is not which of
// them happened but that this replica is on its way out and must not take the partition again.
func serveAsLeader(ctx context.Context, lease leaseTerm) bool {
	log.Info().Uint64("epoch", lease.Epoch()).Msg("Acquired LwM2M leadership; building the transport and serving.")

	// is_leader goes up HERE, at ACQUIRE, not at the end of the term build. The build reads each
	// bound tenant's asserted-active devices from device-state with reconcileQueryTimeout per
	// tenant, serially — so raising the gauge afterwards reports this replica as leaderless for up
	// to that × the tenant count while it demonstrably holds the lease and is the only replica that
	// can serve. The no-leader alert this service's operations documentation asks for is written on
	// exactly this series, and it would fire through every one of those seconds on a HEALTHY
	// takeover, indistinguishable from the real outage it exists to catch.
	//
	// is_serving is the counterweight and is deliberately NOT touched here. It is already 0 — a
	// fresh gauge starts there and every exit from this function leaves it there — so from
	// acquisition until the read loop starts, the pair reads leader=1 serving=0 with no statement
	// needed to make it so. That pair is what names the one state neither gauge can express alone,
	// a leader wedged in its term build, which is otherwise a silent stall on a pod whose
	// readiness, liveness and is_leader are all green.
	setLeader(true)

	// leaderCtx is this term's lifetime: cancelled on eviction (lease lost) or shutdown (parent
	// ctx). It gates the /rd handlers (5.03 once cancelled) and bounds the epoch floor read.
	leaderCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Start KeepAlive on its own goroutine IMMEDIATELY after acquisition (ADR-070 M4), BEFORE the
	// term build: buildTerm's epoch floor read can take up to reconcileQueryTimeout per bound tenant
	// against a slow device-state — exactly the correlated state during a failover — and renewal
	// must not wait that out or the first renew lands past the TTL and the pod churns evict/rebuild.
	// keepaliveDone closes when the renewer has stopped. The release below does not depend on that
	// to order its revision CAS — Lease.Release serializes against an in-flight Renew itself — but
	// evict still joins on it so the renewer, which is term-scoped, does not outlive the term.
	keepaliveDone := make(chan struct{})
	go func() {
		defer close(keepaliveDone)
		if errors.Is(lease.KeepAlive(leaderCtx, leaseRenewInterval), messaging.ErrNotHolder) {
			log.Error().Msg("Lost the LwM2M leadership lease; self-evicting.")
			cancel()
		}
	}()

	// evict cancels the term, waits for the renewer to stop, and releases the lease so a standby can
	// acquire promptly. Idempotent-safe to call on every exit path (cancel + Release both are).
	evict := func() {
		cancel()
		<-keepaliveDone
		if err := lease.Release(); err != nil {
			log.Warn().Err(err).Msg("Error releasing the LwM2M lease (it will age out via its TTL).")
		}
	}

	srv, reg, dispatcher, err := buildTermFn(leaderCtx, Configuration.Bindings())
	if err != nil {
		// A term build that fails (e.g. the transport cannot bind) cannot serve. Release the lease
		// and back off before returning to the acquire loop, so a TRANSIENT local fault is a slow
		// retry rather than a hot loop. A PERSISTENT one (a bad listen address) would otherwise be an
		// invisible Ready-but-not-serving standby forever, so a consecutive-failure fuse restores the
		// pre-L3a crash-loop visibility a config-class fault used to get at startup.
		consecutiveTermBuildFailures++
		log.Error().Err(err).Int("consecutiveFailures", consecutiveTermBuildFailures).
			Msg("Could not build the LwM2M leadership term; releasing the lease and retrying.")
		// 🔴 EVICT BEFORE DECIDING WHETHER TO END THE PROCESS, NOT AFTER. evict() is what calls
		// Release, and the fuse below exits down its own path — so with the two the other way
		// round a blown fuse takes the partition to the grave with it, and the replacement pod's
		// Acquire is refused until the entry ages out a full DefaultLeaseTTL. Nothing serves the
		// transport for that window, on the one exit path taken precisely because nothing here can.
		setLeader(false)
		evict()
		if consecutiveTermBuildFailures >= maxConsecutiveTermBuildFailures {
			failProcess(fmt.Errorf("lwm2m-ingest: the leadership term build failed %d times in a row and "+
				"this replica cannot serve the transport, so the pod exits to be replaced (a persistent "+
				"local fault, e.g. a bad listen address): %w", consecutiveTermBuildFailures, err))
			return false
		}
		sleepCtx(ctx, standbyRetryInterval)
		return true
	}
	consecutiveTermBuildFailures = 0 // a successful build clears the fuse

	// Start the command dispatcher for THIS term (ADR-075 L4a/L4b) BEFORE serving: it pulls
	// device-commands and dispatches to this term's conn table, only while leaderCtx is live.
	// Leader-only pull is what keeps a standby (which never runs this) from draining the shared
	// durable. It returns when leaderCtx is cancelled; dispatcherDone lets the unwind wait for its
	// workers to finish. We wait for the dispatcher to be READY (its shards published) before
	// serving, so a Register in a serve-before-Run window does not silently lose its wake — a real
	// gap at failover when the whole fleet re-Registers at once.
	dispatcherDone := make(chan struct{})
	if dispatcher != nil {
		go func() {
			defer close(dispatcherDone)
			dispatcher.Run(leaderCtx)
		}()
		select {
		case <-dispatcher.Ready():
		case <-leaderCtx.Done(): // evicted before the dispatcher came up; the guard below is what then skips the serve
		}
	} else {
		close(dispatcherDone)
	}

	// Serve this term's transport (after the dispatcher can accept wake drains). A Serve return while
	// the term still intends to serve is a downed socket on the single serving replica — a total
	// ingest outage a Ready pod would hide — so it ends the pod. stopServing records intent so the
	// eviction Stop below is graceful, not fatal.
	//
	// 🔴 onDeath DOES NOT END THE PROCESS WHERE IT STANDS, AND IT DOES NOT JUST RECORD EITHER.
	// It runs on the serve goroutine, and this term still holds the partition, so both halves are
	// needed:
	//
	//   - It CANCELS the term, because nothing else observes a Serve return. superviseServe reports
	//     a death to onDeath and to no one else, and the line below is parked on leaderCtx — so
	//     without the cancel this replica goes on holding the lease with a dead transport until
	//     something else cancels it, which on the fuse path is FailNow's teardown, and that sleeps
	//     the readiness drain window first. A leader serving nothing, reporting is_serving=1.
	//   - It does NOT call failProcess, because failProcess must run AFTER the unwind below has
	//     released the lease. Ending the process first leaves the entry in place for a full
	//     DefaultLeaseTTL, and the replacement pod cannot Acquire for that whole window — on the
	//     one exit path taken precisely because this pod can no longer serve.
	// A plain send, not a guarded one: superviseServe calls onDeath AT MOST ONCE — one Serve, one
	// goroutine, one intent check — so the buffer of one is never contended and this never blocks.
	// That is the enforcer, not a convention: a select/default here would have to either describe a
	// second call that cannot happen or silently drop it if the shape below ever changed.
	transportDeath := make(chan error, 1)

	// 🔴 A TERM THAT IS ALREADY EVICTED DOES NOT START ITS READ LOOP. leaderCtx is cancelled by a
	// lost lease, by shutdown, or by the dispatcher wait above falling through, and without this
	// check every one of those still opens the socket, raises is_serving, falls straight through
	// the wait below and closes it again. The gauge is the part that matters: is_serving says
	// "this replica's read loop is running", and a term on its way out has no read loop to report.
	//
	// It is best-effort BY CONSTRUCTION, not by oversight: leaderCtx can be cancelled one
	// instruction after this reads it, and that case is already covered — the wait below returns
	// at once and the unwind stops the transport. What the check removes is the case where the
	// cancellation is ALREADY VISIBLE and the term serves anyway.
	//
	// stopServing is assigned on BOTH arms because it is what closes this term's socket, and the
	// socket is bound by buildTerm whether or not the term ever serves. superviseServe's version
	// adds the serve-intent record that makes the ensuing Serve return graceful; where there is no
	// serve there is no return to make graceful, so a bare Stop is the whole job.
	stopServing := srv.Stop
	if leaderCtx.Err() == nil {
		stopServing = superviseServeFn(srv, func(err error) {
			transportDeath <- err
			cancel()
		})
		setServing(true) // the read loop is running: this replica is now both the leader AND live
	}

	<-leaderCtx.Done() // eviction (lease lost), shutdown (parent ctx cancelled), or a transport death

	setServing(false)
	setLeader(false)
	stopServing()    // on a term that served: records intent, THEN Stops the socket, so the ensuing Serve return is graceful. On one that did not: the bare Stop that closes the bound socket
	reg.Stop()       // terminal: refuse further work + stop this term's lifetime timers (no presence emitted — a handover is not a device disconnect)
	reg.Wait()       // join the term's tenant sweep callbacks and reconstruction goroutines before releasing the lease; the cancelled leaderCtx aborts presence retries
	<-dispatcherDone // wait for the dispatcher's reader + workers to unwind (in-flight command ops abort on the cancelled leaderCtx and are left unacked to redeliver to the next leader)
	evict()

	// The lease is released; only now is it safe to end the process. Returning false stops the
	// acquire loop for the same reason the term-build fuse does: left looping it would immediately
	// re-Acquire the partition it has just released — the transport death has not cancelled the
	// loop's own context, and FailNow's teardown does not reach that cancel until it has slept the
	// drain window — taking the partition back from whichever standby had just picked it up, on a
	// replica that is shutting down and whose transport is dead.
	select {
	case err := <-transportDeath:
		failProcess(transportDeathError(err))
		return false
	default:
	}

	log.Info().Msg("Released LwM2M leadership; returning to standby.")
	return true
}

// transportDeathError says why the pod is going away when the CoAP/DTLS transport stops serving
// while it was still meant to, wrapping the Serve error when there is one. It is worded for both
// callers — a leadership term and the leaseless inert transport — because the verdict is the same
// on both: this replica can no longer ingest. What differs is the ORDERING around it, and that is
// enforced by where each caller puts the call, not by what the message says.
//
// 🔴 THE NIL CASE IS THE COMMON ONE, NOT AN EDGE CASE, and the wording matters because a reader
// who assumes otherwise treats the wrapped branch as the message operators actually see. go-coap's
// DTLS Serve returns nil on both of the ways a LIVE listener stops — the listener being closed,
// and its context being cancelled — and continues its accept loop on every other accept error. So
// a transport death that reaches here in production carries no error at all. The %w branch is
// reachable only from Serve's two pre-loop checks (an invalid blockwise size, and a second Serve
// on a server already serving), neither of which is a running transport dying.
//
// Formatting the two apart is therefore not tidiness: %w over a nil error wraps nothing and prints
// %!w(<nil>), which would make the only message an operator ever sees the malformed one.
func transportDeathError(err error) error {
	const reason = "lwm2m-ingest: the CoAP/DTLS transport stopped serving and this replica can no " +
		"longer ingest, so the pod exits to be replaced"
	if err == nil {
		return errors.New(reason + " (Serve returned without an error)")
	}
	return fmt.Errorf("%s: %w", reason, err)
}

// failProcess ends the process with a non-zero status.
//
// It is called from the leadership goroutine, and FailNow's teardown runs
// beforeMicroserviceStopped — which cancels the leadership loop and then WAITS on
// leadershipDone, the channel this goroutine closes when it returns. That is safe only because
// Microservice.FailNow returns at once and runs the teardown on its own goroutine; core pins that
// contract, so this caller does not repeat it.
//
// It is FailNow rather than log.Fatal because log.Fatal is an immediate os.Exit: it skips every
// lifecycle callback, including the shutdown ordering beforeMicroserviceStopped establishes (the
// leadership unwind must release its lease BEFORE the NATS manager drains the connection that
// release is written over) and the readiness drain. FailNow runs the whole teardown and still
// exits non-zero, which is what distinguishes a pod that failed from one that was rolled.
//
// It sits behind a variable so the fuse can be exercised by a test without ending the test
// binary. Only a test ever replaces it.
var failProcess = func(err error) {
	Microservice.FailNow(err)
}

// consecutiveTermBuildFailures counts back-to-back leadership-term build failures; it is only ever
// touched on the single leadership goroutine (serveAsLeader), so it needs no synchronization. A
// successful build resets it; maxConsecutiveTermBuildFailures of them in a row is a persistent local
// fault and terminates the pod (the fuse).
var consecutiveTermBuildFailures int

// maxConsecutiveTermBuildFailures is the fuse threshold: at standbyRetryInterval between attempts,
// it gives a transient fault (a socket not yet freed by the prior term) ample time to clear before a
// genuinely persistent one (a misconfigured listen address) crash-loops the pod for visibility.
const maxConsecutiveTermBuildFailures = 5

// buildTerm assembles a leadership term: the presence layer, the epoch floor read from
// device-state (on every acquisition, ADR-075 L3a/F4), and a freshly-bound transport with the /rd
// handlers mounted. The returned Server is not yet serving.
func buildTerm(leaderCtx context.Context, bindings map[string]config.PskBinding) (*server.Server, *registry.Registry, *downlink.Dispatcher, error) {
	handlers, reg, epoch, reconciler, dispatcher, err := buildPresenceLayer(leaderCtx, bindings)
	if err != nil {
		return nil, nil, nil, err
	}
	// Bind the transport BEFORE reconstruction. server.New binds the socket but does NOT serve
	// (Serve starts the read loop later, in serveAsLeader), and binding is the anticipated transient
	// failure on a handover — the fuse comment names "a socket not yet freed by the prior term". If
	// reconstruction ran first it would arm one maxLife+grace (~day-long) shadow timer per asserted
	// device, and a subsequent bind failure discards this term's registry WITHOUT ever calling
	// reg.Stop(), leaking every one of those timers to fire in a dead term. Binding first means a
	// bind failure returns before any timer is armed.
	srv, err := server.New(serverConfig(), serverMetrics, handlers.Mount)
	if err != nil {
		return nil, nil, nil, err
	}
	// Reconstruct presence after the bind succeeds but BEFORE serving (ADR-075 L3b): read each bound
	// tenant's asserted-active LwM2M devices from device-state, floor the epoch above the maximum
	// stored session (so no registration the read loop processes after Serve mints a stale-rejected
	// epoch), and rebuild a shadow registration table so a device that went silent across the
	// handover is still DISCONNECTED. The socket is bound but not yet reading, so no Register is
	// processed until Serve — the floor + shadows are in place first. Bound by leaderCtx (not
	// context.Background): the pass is best-effort — a slow device-state never fails the term — but
	// an eviction or shutdown mid-pass must abort the reads promptly so the unwind is not delayed
	// reconcileQueryTimeout × N tenants (risking a SIGKILL before the lease is released). Tenants
	// whose first read fails are retried in-term.
	reconstructPresence(leaderCtx, epoch, reconciler, reg, bindings)

	log.Info().Str("addr", srv.Addr().String()).Int("cidLength", Configuration.ConnectionIdLengthOrDefault()).
		Int("credentials", len(Credentials)).Msg("Built the LwM2M CoAP/DTLS transport for this leadership term.")
	return srv, reg, dispatcher, nil
}

// serveServer is the minimal transport surface superviseServe drives (*server.Server satisfies
// it); the interface lets the serve-intent supervision be unit-tested with a fake transport.
type serveServer interface {
	Serve() error
	Stop()
}

// superviseServe runs srv.Serve() on a goroutine and watches for its return. Until the returned
// stopServing is called, a Serve return is treated as an unexpected transport death and onDeath
// runs (production wires it to ending the pod — a single serving replica whose socket dies is a
// total ingest outage; the Serve error is passed through so the exit names the cause).
//
// 🔴 onDeath IS THE ONLY REPORT OF A DEATH. Nothing here signals the caller — no channel it can
// select on, no error from stopServing — so a caller that is parked on something else (the
// leadership term is parked on its term context) learns about a dead transport if and only if
// onDeath tells it. That is why serveAsLeader's onDeath cancels the term rather than only
// recording the error.
//
// stopServing records serve intent, THEN Stops the transport, so the ensuing Serve return is
// recognised as graceful and onDeath does not fire. This replaces a process-global "stopping" flag with
// per-serve-term intent: a leadership eviction Stops the socket without killing the pod (the "fix
// the shape, not the instance" case — any Stop outside shutdown is safe). The store happens-before
// Stop, and Stop causes the Serve return, so the goroutine always reads intent=true on the graceful
// path (no race); the only interleaving that fatals during a stop is a genuine socket death that
// returned before intent was recorded, and ending the pod is the right answer to that.
func superviseServe(srv serveServer, onDeath func(error)) (stopServing func()) {
	var leaving atomic.Bool
	done := make(chan struct{})
	go func() {
		err := srv.Serve()
		if !leaving.Load() {
			onDeath(err)
		}
		close(done)
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			leaving.Store(true) // BEFORE Stop: the serve goroutine reads this after Serve returns
			srv.Stop()
			<-done // ensure the serve goroutine has observed the intent and unwound
		})
	}
}

// setLeader records leadership on the gauge (0/1), tolerating a nil gauge. It is raised at
// ACQUIRE, not at the end of the term build — see the comment at the top of serveAsLeader.
func setLeader(leader bool) {
	setGauge(leaderGauge, leader)
}

// setServing records whether this replica's transport read loop is actually running (0/1),
// tolerating a nil gauge. Paired with setLeader it names the one state neither gauge can express
// alone: holding the lease but not yet serving, i.e. still inside a term build. Without the pair
// that state is either invisible (is_leader raised at acquire) or reported as a real outage
// (is_leader raised after the build) — see the comment at the top of serveAsLeader.
func setServing(serving bool) {
	setGauge(servingGauge, serving)
}

func setGauge(g prometheus.Gauge, on bool) {
	if g == nil {
		return
	}
	if on {
		g.Set(1)
	} else {
		g.Set(0)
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

// beforeMicroserviceStopped unwinds leadership (self-evict: stop the transport and registry
// timers, release the lease) or the inert transport, and then stops the NATS manager and, last,
// the HTTP server through core/service.
//
// It does NOT drain readiness. core/core/microservice.go flips the gate to 503 and waits out the
// drain window before it cancels the root context and calls teardown, and teardown is the only
// path that reaches this hook — so a BeginDrain here could only ever be the second one. It used
// to make one anyway, which was harmless (the gate is idempotent) and misleading: it read as
// though draining were each service's job, when twelve of the fourteen never did it and were
// drained correctly regardless.
func beforeMicroserviceStopped(ctx context.Context) error {
	// When leadership is running, cancelling it makes the loop self-evict (stop the transport +
	// registry timers, release the lease) and exit; wait for that to unwind. With no credentials
	// there is no leadership loop, so stop the inert transport directly.
	if leadershipCancel != nil {
		leadershipCancel()
		<-leadershipDone
	} else if inertStop != nil {
		inertStop()
	}
	// 🔴 AFTER the unwind above, never before it. The unwind ends in evict(), which
	// releases the lease with a KV write over the broker connection; Svc.Stop drains that
	// connection, so hoisting it above the unwind makes the release fail and leaves a
	// standby waiting out a full lease TTL to take over. nats_shutdown_test.go fails on
	// exactly that hoist.
	//
	// The NATS stop itself is core/service's to make. It used to be written out here, and
	// once it was left out: Terminate is only legal from Stopped, so the terminate that
	// followed was refused, the connection was never drained, and every orderly shutdown
	// logged that it had closed unasked (#924, fixed by #933).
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

// durationSeconds converts a whole-second config value to a Duration (0 stays 0).
func durationSeconds(seconds int) time.Duration {
	return time.Duration(seconds) * time.Second
}
