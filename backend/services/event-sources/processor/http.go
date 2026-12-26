// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"fmt"
	"github.com/devicechain-io/dc-microservice/tracing"
	"io"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/devicechain-io/dc-event-sources/config"
	"github.com/devicechain-io/dc-event-sources/credcheck"
	"github.com/devicechain-io/dc-event-sources/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/rs/zerolog/log"
)

const (
	// TYPE_HTTP and DEFAULT_HTTP_PORT are defined FROM the config package rather than
	// standing on their own here, because configuration validation has to know which
	// sources listen and on which port before any of them is built — and this package
	// imports that one, so the constants can only be shared in that direction.
	TYPE_HTTP = config.SourceTypeHttp
	// DEFAULT_HTTP_PORT is the listen port for HTTP ingest when none is configured.
	// It is distinct from the service's GraphQL/readiness server (8080) so device
	// telemetry and the management API do not share a listener.
	DEFAULT_HTTP_PORT = config.DefaultHttpIngestPort
	// maxBodyBytes caps an inbound event body so a single request cannot exhaust
	// memory; an event payload is small (a handful of measurements/locations).
	maxBodyBytes = 1 << 20 // 1 MiB
)

// HttpEventSource ingests device events over HTTP — the most common integration
// after MQTT (TB §2.9). A device POSTs a JSON event to
// "/{instanceId}/{tenant}/events"; the instance and tenant are taken from the path
// (mirroring the MQTT "{instanceId}/{tenant}/..." topic convention, ADR-006/ADR-048),
// the body is decoded by the configured decoder, and the result is handed to the
// same decoded/failed callbacks the MQTT source uses, so both transports share one
// publish path. The instance id is a literal path segment so an event addressed to
// another instance 404s here — the HTTP-side of the cross-instance isolation
// boundary. Device credentials ride in the event body (ADR-014), as on the MQTT
// path, so no separate transport auth is added here.
type HttpEventSource struct {
	Id         string
	Port       int
	InstanceId string
	Decoder    Decoder
	// Ingest carries the device-facing listener bounds — the header and whole-request
	// read timeouts — which are configurable precisely because this listener's callers
	// are devices on constrained links rather than a console on a datacentre network.
	Ingest config.HttpIngest

	// server is built by ExecuteStart and dropped by ExecuteStop, never reused: an
	// http.Server latches its shutting-down flag permanently, so a restarted one binds
	// nothing and serves nothing. It is nil before the first start and after every stop.
	server *core.HttpServer
	// tracker is the early-close accounting for the current server, drained by ExecuteStop.
	tracker   *connTracker
	lifecycle core.LifecycleManager
	received  func(string, []byte)
	decoded   func(string, string, *model.UnresolvedEvent, interface{}, string) error
	failed    func(string, string, []byte, error) error
	// allow meters an inbound request against its tenant's ingest rate limit
	// before the body is read/decoded; a false return sheds the request with a
	// 429. nil disables metering (used by tests that exercise decoding directly).
	allow RateGate
	// readings charges a decoded request's readings against its tenant's ingest ceiling; a
	// false return sheds it with a 429. Never nil (the constructor refuses one).
	readings ReadingGate
	// admit reports whether the tenant's ingest stream is accepting events: nil when it is,
	// a refusal (messaging.IsRefusal) when backpressured or placement is unavailable.
	// It is asked AFTER both stages of the tenant's own ceiling, so a tenant over its
	// ceiling is answered 429 and never the shared 503. A refused request has been
	// read and decoded. Never nil (the constructor refuses one).
	admit             func(tenant, source string) error
	liveReadings      LiveReadingSpend
	credentialBinding CredentialVerifier
	// earlyClose accounts for a connection that closed without ever delivering a
	// request, which is what a header-timeout close looks like from the outside. nil
	// disables the accounting.
	earlyClose func(string)
	// integrations is the inbound-integration route (http_integration.go), set by
	// UseIntegrations before the source starts. nil answers 503 on that route.
	integrations *IntegrationRoute
	// deviceUplinks is the device's own-payload route (http_device_uplink.go), set by
	// UseDeviceUplinks before the source starts. nil means the route does not exist.
	deviceUplinks *DeviceUplinkRoute
	// commandPull is the HTTP command pull (http_command_pull.go), set by UseCommandPull before
	// the source starts. nil answers 503 on its routes.
	commandPull *CommandPullRoute
	// checks are the synchronous refusals /events makes before it answers 202 (see
	// IngestChecks), set by UseIngestChecks before the source starts. nil makes none.
	checks *IngestChecks
	// certificates is the HTTPS listener for devices that authenticate with a client certificate
	// (http_certificate.go), set by UseClientCertificates before the source starts. nil opens none.
	certificates *CertificateListener
}

// Create a new HTTP event source based on the given configuration. instanceId is
// the literal first path segment the ingest route is scoped under (ADR-048), and
// ingest carries the listener bounds that apply to device-facing servers only.
//
// The port comes from config.HttpSourcePort, which is the same function the
// configuration validation reads — so the port that passed validation is the port this
// source binds, and one that could not have passed is refused here too rather than
// carried as far as the bind.
func NewHttpEventSource(id string, srcConfig map[string]string, instanceId string, ingest config.HttpIngest,
	decoder Decoder,
	received func(string, []byte),
	decoded func(string, string, *model.UnresolvedEvent, interface{}, string) error,
	failed func(string, string, []byte, error) error,
	allow RateGate,
	readings ReadingGate,
	admit func(tenant, source string) error,
	earlyClose func(string)) (*HttpEventSource, error) {
	// Refused rather than defaulted to "always admit": an ingest path built without the
	// question would accept events into a stream that is refusing them, and nothing at the
	// call site would show it had been left out.
	if admit == nil {
		return nil, errNoAdmit
	}
	if readings == nil {
		return nil, errNoReadingGate
	}
	port, err := config.HttpSourcePort(srcConfig)
	if err != nil {
		return nil, err
	}

	es := &HttpEventSource{
		Id:         id,
		Port:       port,
		InstanceId: instanceId,
		Ingest:     ingest,
		Decoder:    decoder,
		received:   received,
		decoded:    decoded,
		failed:     failed,
		allow:      allow,
		readings:   readings,
		admit:      admit,
		earlyClose: earlyClose,
	}
	es.lifecycle = core.NewLifecycleManager("http-event-source", es, core.NewNoOpLifecycleCallbacks())
	return es, nil
}

// ingestIdleTimeout is how long a quiet keep-alive connection is kept: longer than the 60 s an
// ingress-nginx upstream connection is kept, which is what makes the proxy the side that closes.
const ingestIdleTimeout = 75 * time.Second

// handler builds the routing mux. Exposed (unexported) so the lifecycle and tests
// share one definition of the routes.
func (es *HttpEventSource) handler() http.Handler {
	mux := http.NewServeMux()
	// The route is scoped under this instance's id as a literal first segment
	// (ADR-048) with the {tenant} segment mirroring the MQTT topic's tenant level
	// (ADR-006); the ServeMux only matches a non-empty segment, so a missing tenant
	// — or an event addressed to a different instance — 404s.
	mux.HandleFunc(fmt.Sprintf("POST /%s/{tenant}/events", es.InstanceId), es.handleEvent)
	// A device's own binary or vendor-JSON payload, read by the decoder on its type's profile. Only
	// registered when enabled, so /events and every other route are untouched.
	if es.deviceUplinks != nil {
		mux.HandleFunc(fmt.Sprintf("POST /%s/{tenant}/devices/{token}/uplink", es.InstanceId), es.handleDeviceUplink)
	}
	// The inbound integrations (a LoRaWAN network server or a webhook): authenticated by the
	// integration's bearer token, read by its registered type. See http_integration.go.
	mux.HandleFunc(fmt.Sprintf("POST /%s/{tenant}/integrations/{integration}", es.InstanceId), es.handleIntegration)
	mux.HandleFunc(fmt.Sprintf("POST /%s/{tenant}/integrations/{integration}/{messageType}", es.InstanceId), es.handleIntegration)
	// The same route without the instance segment, which is the form the chart's front end
	// forwards: it publishes /api/integrations/{tenant}/{integration}[/{messageType}] and a
	// Gateway API prefix rewrite can only replace the leading prefix, so it cannot insert the
	// instance id (or the "integrations" segment after the tenant). The instance is this
	// process's own, so a sender that names another instance reaches the form above and gets
	// a 404, and the alias answers the same handler. Only this route has an alias: the
	// front end does not forward /events, so nothing else is reachable without the instance.
	// An instance literally named "integrations" would make /integrations/{tenant}/events
	// ambiguous with it, so it keeps only the qualified form.
	// The HTTP command pull: how a device on the HTTP_PULL command channel receives commands.
	mux.HandleFunc(fmt.Sprintf("GET /%s/{tenant}/devices/{device}/commands", es.InstanceId), es.handleCommandPoll)
	mux.HandleFunc(fmt.Sprintf("POST /%s/{tenant}/devices/{device}/commands/{command}/ack", es.InstanceId), es.handleCommandAck)
	mux.HandleFunc(fmt.Sprintf("POST /%s/{tenant}/devices/{device}/commands/{command}/response", es.InstanceId), es.handleCommandResponse)
	if es.InstanceId != "integrations" {
		mux.HandleFunc("POST /integrations/{tenant}/{integration}", es.handleIntegration)
		mux.HandleFunc("POST /integrations/{tenant}/{integration}/{messageType}", es.handleIntegration)
	}
	return mux
}

// handleEvent decodes a single posted event and forwards it to the shared
// publish path. It returns 202 once the event is stored in the inbound stream (with an
// X-DC-Event-Id receipt), 400 when the body is not JSON or is JSON the platform
// refuses (the latter names the value by a JSON Pointer in a JSON body), 401 when the tenant does not exist or the
// credential in the body will not authenticate (one answer for both, see IngestChecks),
// 429 when the tenant is over its ingest ceiling
// (in messages before decode, or in readings after it), and 503 when it was not
// accepted: with a Retry-After when the pipeline refused it under backpressure (a
// reader is far behind; the event was certainly not stored), and without one when
// the publish itself failed (it may or may not have been stored, so a retry can
// duplicate it). The tenant's ceiling is checked first, so a tenant over it gets 429
// even while the pipeline is refusing.
// UseLiveReadingCredits installs local spending and a verifier that accepts
// only credentials proven against the tenant's registry. The regular ingress
// policy check can accept requests with authentication disabled.
func (es *HttpEventSource) UseLiveReadingCredits(spend LiveReadingSpend, binding CredentialVerifier) {
	es.liveReadings, es.credentialBinding = spend, binding
}

func (es *HttpEventSource) handleEvent(w http.ResponseWriter, r *http.Request) {
	tracing.HTTP(w, r, "ingest.http", es.handleTracedEvent)
}

func (es *HttpEventSource) handleTracedEvent(w http.ResponseWriter, r *http.Request) {
	tenant := r.PathValue("tenant")
	if tenant == "" {
		http.Error(w, "missing tenant in path", http.StatusBadRequest)
		return
	}
	eventId := newEventId()
	// A syntactically invalid tenant is knowable at request time and can never be
	// published to a valid subject, so reject it synchronously with a 400 rather
	// than accept (202) an event the async publish path will only drop. Mirrors the
	// fail-closed guard in messaging.WriteMessages (both call core.ValidateToken).
	if err := core.ValidateToken(tenant); err != nil {
		http.Error(w, fmt.Sprintf("invalid tenant in path: %v", err), http.StatusBadRequest)
		return
	}

	if es.refusesCertificates(w, r, tenant) {
		return
	}

	// 🔴 THE TENANT'S OWN CEILING IS CHECKED BEFORE THE SHARED BACKPRESSURE GATE, both its
	// stages. A tenant over its ceiling is answered 429 whether or not the pipeline is
	// refusing, and only a request within its tenant's ceiling can be answered the
	// backpressure 503. Checked the other way round, a tenant over its own ceiling could
	// keep filling the shared stream until the gate closed, and then every tenant was
	// refused for one tenant's overage. Charging before the gate does not charge the
	// retry twice for a client that honours the 503's Retry-After: that interval refills
	// the default burst several times over.
	//
	// The message stage first, before the body is read, so a tenant over its message
	// rate is shed having spent no read and no decode CPU. Advise a Retry-After
	// (RFC 6585 §4) so a well-behaved client backs off rather than immediately
	// re-hitting the gate.
	if es.allow != nil && !es.allow(es.Id, tenant, time.Time{}, false, OriginUntrusted) {
		w.Header().Set("Retry-After", "1")
		http.Error(w, "ingest rate limit exceeded for tenant", http.StatusTooManyRequests)
		return
	}

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err != nil {
		http.Error(w, "unable to read request body", http.StatusBadRequest)
		return
	}
	// Counted as inbound once its body is read, before decode, as the other transports
	// count a message before their decode workers: a request later refused for its
	// readings or by backpressure was received, and is counted on that refusal's own
	// counter as well.
	es.received(es.Id, body)

	// Received now: HTTP has no durable backlog in front of it.
	event, payload, err := es.Decoder.Decode(body, time.Time{})
	if err != nil {
		// A body addressed to a tenant that does not exist is not recorded: the failed-decode
		// stream is instance-wide and bounded, and invented tenant names would evict real
		// tenants' records. It is counted as an unknown-tenant refusal, and answered exactly
		// as any other malformed body, so the answer does not say whether the tenant exists.
		// An unavailable check reports false (fail-open), and the body is recorded as before.
		if es.checks != nil && es.checks.refusedTenant(r.Context(), tenant) {
			es.checks.count(es.Id, tenant, "", RefusedUnknownTenant)
		} else {
			es.failed(es.Id, tenant, body, err)
		}
		// Not JSON at all: nothing in it can be pointed at, so it is a plain-text 400.
		// JSON that is well formed and says something the platform refuses is still a 400, with a JSON body
		// that names the value (an RFC 6901 pointer), so the sender can fix the field rather than guess.
		if IsMalformedJSON(err) {
			http.Error(w, fmt.Sprintf("unable to decode event: %v", err), http.StatusBadRequest)
			return
		}
		writeUnprocessable(w, eventId, err)
		return
	}

	// The synchronous refusals, after the decode and before anything is charged or published: a
	// tenant that does not exist and a credential that will not authenticate are answered by the
	// SAME 401. The tenant check sits after the decode so a malformed body is answered the same
	// for every tenant, and the unknown-tenant answer does not arrive measurably before the others.
	if es.checks != nil && es.checks.refusedTenant(r.Context(), tenant) {
		es.checks.count(es.Id, tenant, event.Device, RefusedUnknownTenant)
		writeUnauthorized(w)
		return
	}

	// The reading stage: what the request turned out to carry, so a tenant cannot send
	// 256 readings for the price of one message.
	readings := readingsOf(payload)
	if !es.readings(es.Id, tenant, time.Time{}, false, OriginUntrusted, readings) {
		w.Header().Set("Retry-After", "1")
		http.Error(w, "ingest rate limit exceeded for tenant (counted in readings)", http.StatusTooManyRequests)
		return
	}

	// On the HTTPS device listener the credential is the client certificate, and only it.
	if es.certificates != nil && r.TLS != nil {
		es.acceptCertificateEvent(w, r, tenant, eventId, event, payload, readings)
		return
	}

	// The credential, once the request is known to be within its tenant's own ceiling: a flood of
	// wrong credentials is metered by that ceiling and never spends the check's bounded budget
	// on traffic the tenant was not allowed to send.
	if es.checks != nil && es.checks.refusedCredential(r.Context(), tenant, event) {
		es.checks.count(es.Id, tenant, event.Device, RefusedCredential)
		writeUnauthorized(w)
		return
	}

	// Only now the shared gate: this request is within its tenant's own ceiling.
	if err := es.admit(tenant, es.Id); err != nil {
		writeBackpressured(w)
		return
	}
	if es.liveReadings != nil && readings > 0 {
		if es.credentialBinding == nil {
			http.Error(w, "live reading credential verification unavailable", http.StatusServiceUnavailable)
			return
		}
		presented := presentedCredential(event)
		if presented.Type == "" || presented.Id == "" {
			writeUnauthorized(w)
			return
		}
		switch es.credentialBinding.Verify(r.Context(), tenant, presented) {
		case credcheck.Accepted:
			es.liveReadings.bind(event, tenant, es.Id, readings)
		case credcheck.Rejected:
			writeUnauthorized(w)
			return
		default:
			http.Error(w, "live reading credential verification unavailable", http.StatusServiceUnavailable)
			return
		}
	}
	// HTTP carries no capture sequence — there is no broker redelivery to dedup on
	// this path — so it publishes no dedup id (see processor.DedupID).
	//
	// The publish result is now reported to the CLIENT rather than swallowed. 202
	// means "accepted", and returning it for an event that never reached the stream
	// told the caller its data was safe when it had been dropped — the same silent
	// loss ADR-030 removes from the MQTT path, on the one transport that can
	// actually say so. A client that retries on 503 now loses nothing.
	es.publishEvent(w, r, tenant, eventId, event, payload)
}

// publishEvent hands an accepted event to the publish path and answers the request.
func (es *HttpEventSource) publishEvent(w http.ResponseWriter, r *http.Request, tenant, eventId string,
	event *model.UnresolvedEvent, payload interface{}) {
	if tracing.Enabled() {
		event.TraceContext = r.Context()
		tracing.Operation(r.Context(), "", tenant, false)
	}
	if err := es.decoded(es.Id, tenant, event, payload, ""); err != nil {
		// The gate can close between the admit check and the publish; that refusal is
		// the same answer as the one above.
		if errors.Is(err, messaging.ErrLiveReadingOversize) {
			http.Error(w, messaging.ErrLiveReadingOversize.Error(), http.StatusRequestEntityTooLarge)
			return
		}
		if errors.Is(err, messaging.ErrLiveReadingCredit) {
			w.Header().Set("Retry-After", "1")
			http.Error(w, "live reading quota exhausted for tenant", http.StatusTooManyRequests)
			return
		}
		if messaging.IsRefusal(err) {
			writeBackpressured(w)
			return
		}
		if errors.Is(err, ErrEventNotBuilt) {
			// Nothing was published and a retry fails the same way: not a 202, and not the 503 a
			// client retries. The reason is in the service's log, never in the response.
			http.Error(w, "unable to accept event: internal error", http.StatusInternalServerError)
			return
		}
		http.Error(w, "unable to accept event: downstream unavailable", http.StatusServiceUnavailable)
		return
	}
	// 202 carries the receipt the platform minted for this request, so a sender (or its support
	// ticket) can quote it.
	if eventId != "" {
		w.Header().Set(EventIdHeader, eventId)
	}
	w.WriteHeader(http.StatusAccepted)
}

// ErrEventNotBuilt is what the decoded hook returns for an event whose message could not be built
// (it could not be sealed or marshalled): dropped, never published. It is the HTTP 500.
var ErrEventNotBuilt = errors.New("the event's message could not be built, so it was not published")

// retryAfterSeconds is the Retry-After a backpressure refusal carries: the interval after
// which the gate has been measured again.
var retryAfterSeconds = strconv.Itoa(int(messaging.BackpressureRetryAfter / time.Second))

// writeBackpressured answers a backpressure refusal: 503 with a Retry-After.
//
// 🔴 ONLY A REFUSAL CARRIES THE Retry-After. It means "certainly not stored, come back in
// this long", which a refusal is: nothing was published. A publish that FAILED is a bare
// 503, because a publish that timed out may have been stored before its acknowledgement was
// lost, and a client (the load harness is one) that counts a Retry-After 503 as a clean
// non-accept would then be wrong about what the platform holds.
func writeBackpressured(w http.ResponseWriter) {
	w.Header().Set("Retry-After", retryAfterSeconds)
	http.Error(w, "ingest is applying backpressure: a consumer is far behind; retry later",
		http.StatusServiceUnavailable)
}

// Initialize event source
func (es *HttpEventSource) Initialize(ctx context.Context) error {
	return es.lifecycle.Initialize(ctx)
}

// Initialize event source (as called by lifecycle manager)
//
// The listening server is deliberately NOT built here. It is built per start, in
// ExecuteStart, because net/http's server cannot be started twice: Shutdown latches
// its shutting-down flag permanently, so a server built once and reused would bind and
// then serve nothing. ExecuteStart is entered again by any start retried after a failed
// one, and each entry has to get its own server for that reason.
func (es *HttpEventSource) ExecuteInitialize(ctx context.Context) error {
	log.Info().Msg("HTTP event source initialized.")
	return nil
}

// Start event source
func (es *HttpEventSource) Start(ctx context.Context) error {
	return es.lifecycle.Start(ctx)
}

// Start event source (as called by lifecycle manager)
//
// A fresh server is built on every entry — see ExecuteInitialize for why it cannot be
// built once — and the bind happens synchronously, so a port already in use or a
// permission refusal FAILS THE START instead of being logged from a goroutine nobody is
// listening to. Both of those used to be silent: the source reported
// a successful start and ingested nothing, and the only symptom was device telemetry
// over HTTP that stopped arriving.
func (es *HttpEventSource) ExecuteStart(ctx context.Context) error {
	tracker := es.newConnTracker()
	if es.commandPull != nil {
		es.commandPull.begin()
	}
	server := core.NewHttpServerForHandlerWithOptions(int32(es.Port), tracker.wrap(es.handler()), core.HttpServerOptions{
		ReadHeaderTimeout: es.Ingest.HeaderTimeout(),
		// 🔴 ReadTimeout IS SET HERE AND NOWHERE ELSE IN THE TREE, because this listener
		// serves nothing long-lived. The shared servers carry the GraphQL subscription
		// endpoint, whose connections are hijacked for a WebSocket and are meant to stay
		// open; this one serves one bounded POST per connection. The body was capped in
		// BYTES (1 MiB) and not in TIME, so a client dribbling a body held a connection
		// and a goroutine indefinitely — the larger of the two holds, and the only one
		// that was unbounded.
		//
		// WriteTimeout is deliberately still unset. Its clock starts when the request
		// headers are read, so it bounds the HANDLER rather than the write — and this
		// handler hands the event to the publish path before it answers. A publish that
		// is slow under load would sever the connection AFTER the event was accepted, so
		// the device would read a delivered event as a failure and send it again.
		// Bounding a response nobody is waiting on is not worth manufacturing duplicates
		// for.
		ReadTimeout: es.Ingest.RequestTimeout(),
		// Above ingress-nginx's 60 s upstream keep-alive, so the proxy closes a quiet connection
		// first and never sends a POST down one this server is closing (a reset the sender reads
		// as a failed uplink). See core.HttpServerOptions.IdleTimeout.
		IdleTimeout: ingestIdleTimeout,
		ConnState:   tracker.connState,
		ConnContext: tracker.connContext,
	})
	if err := server.Start(); err != nil {
		if es.commandPull != nil {
			es.commandPull.end()
		}
		return fmt.Errorf("unable to start http event source %q: %w", es.Id, err)
	}
	if err := es.startCertificateListener(); err != nil {
		if es.commandPull != nil {
			es.commandPull.end()
		}
		_ = server.Shutdown(ctx)
		return err
	}
	es.server = server
	es.tracker = tracker
	log.Info().Str("addr", server.Addr()).Msg("HTTP event source listening.")
	return nil
}

// Addr is the address this source is actually serving on, or "" when it is not started.
// It is not the configured port when the port was 0, which is the case anything
// discovering the listener from outside this package has to be able to see.
func (es *HttpEventSource) Addr() string {
	server := es.server
	if server == nil {
		return ""
	}
	return server.Addr()
}

// Stop event source
func (es *HttpEventSource) Stop(ctx context.Context) error {
	return es.lifecycle.Stop(ctx)
}

// Stop event source (as called by lifecycle manager)
//
// A stop can arrive on a source that was initialized and never started — Initialized is
// on the permitted set for stop, so that a component whose start failed halfway is still
// torn down — which is why the nil server is a no-op rather than a panic. Dropping the
// reference is what lets the next start bind again.
func (es *HttpEventSource) ExecuteStop(ctx context.Context) error {
	server := es.server
	if server == nil {
		return nil
	}
	// Held command polls are released first: Shutdown waits for every handler, and a poll would
	// otherwise keep a stopping source alive for the whole of its wait.
	if es.commandPull != nil {
		es.commandPull.end()
	}
	tracker := es.tracker
	es.server, es.tracker = nil, nil
	if err := errors.Join(server.Shutdown(ctx), es.stopCertificateListener(ctx)); err != nil {
		return err
	}
	return tracker.drain(ctx)
}

// Terminate event source
func (es *HttpEventSource) Terminate(ctx context.Context) error {
	return es.lifecycle.Terminate(ctx)
}

// Terminate event source (as called by lifecycle manager)
func (es *HttpEventSource) ExecuteTerminate(ctx context.Context) error {
	return nil
}

// connTracker counts connections to this listener that sent bytes and never produced a
// request, which is what a header-timeout close looks like from outside net/http.
//
// 🔑 IT EXISTS BECAUSE SUCH A CLOSE IS OTHERWISE INVISIBLE. net/http closes the
// connection itself, before any handler runs: there is no event, no error and no log
// line, so a device cut off mid-headers is indistinguishable from one that never called.
// An operator asking "is this bound costing us traffic?" has nothing to read, and a
// bound that is now configurable is a knob turned in the dark without one.
//
// 🔴 ConnState ALONE CANNOT ANSWER THIS, WHICH IS WHY THE HANDLER TAKES PART. StateActive
// fires as soon as ONE BYTE of a request has been read and before the request reaches a
// handler, so a connection abandoned part-way through its headers is already "active" and
// reads exactly like a served one. What separates them is whether a request ever entered
// the handler, which only the handler knows — so the handler marks its connection and the
// close hook reads the mark.
//
// 🔴 IT COUNTS WHAT IT CAN SEE, AND THE METRIC IS NAMED FOR THAT. A connection that sent
// bytes and produced no request is usually a header timeout, but it is also a client that
// hung up mid-request, a port scan that opened and wrote nothing, or a request net/http
// itself refused before routing it. It is a rate to WATCH rather than a count of
// timeouts. A slow BODY cut off by ReadTimeout is deliberately NOT counted: its headers
// were complete, so its request did reach the handler.
type connTracker struct {
	source string
	count  func(string)

	mu sync.Mutex
	// served holds the connections that have delivered at least one request. It is
	// bounded by the live connection count: an entry is only made for a connection that
	// reached the handler, and every entry is removed by the terminal state net/http
	// guarantees for each connection (closed or hijacked).
	served map[net.Conn]struct{}
	// live is the number of accepted connections that have not yet had their terminal
	// state callback finish, and idle is closed by the callback that brings it to zero
	// once a drain is waiting. See drain.
	live int
	idle chan struct{}
}

// connContextKey is the private key this listener's connection is carried under. It is
// a distinct unexported type so nothing else can read or collide with it.
type connContextKey struct{}

// newConnTracker returns the tracker for this source, or nil when nothing is accounting
// for early closes. Every method below is nil-safe, so the nil tracker is the "off"
// switch rather than a branch at each call site.
func (es *HttpEventSource) newConnTracker() *connTracker {
	if es.earlyClose == nil {
		return nil
	}
	return &connTracker{source: es.Id, count: es.earlyClose, served: make(map[net.Conn]struct{})}
}

// wrap marks the connection a request arrived on before handing the request on.
func (t *connTracker) wrap(handler http.Handler) http.Handler {
	if t == nil {
		return handler
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The value is absent when the handler is exercised directly rather than over a
		// connection, which is how most of this package's tests drive it. That is a
		// request with no connection to attribute, not an error.
		if conn, ok := r.Context().Value(connContextKey{}).(net.Conn); ok {
			t.mu.Lock()
			t.served[conn] = struct{}{}
			t.mu.Unlock()
		}
		handler.ServeHTTP(w, r)
	})
}

// connContext puts the connection on the base context of every request it carries.
func (t *connTracker) connContext(ctx context.Context, conn net.Conn) context.Context {
	if t == nil {
		return ctx
	}
	return context.WithValue(ctx, connContextKey{}, conn)
}

// connState counts a connection that ends without ever having reached the handler.
func (t *connTracker) connState(conn net.Conn, state http.ConnState) {
	if t == nil {
		return
	}
	if state == http.StateNew {
		t.mu.Lock()
		t.live++
		t.mu.Unlock()
		return
	}
	if state != http.StateClosed && state != http.StateHijacked {
		return
	}
	t.mu.Lock()
	_, served := t.served[conn]
	delete(t.served, conn)
	t.mu.Unlock()
	if !served {
		t.count(t.source)
	}
	t.mu.Lock()
	t.live--
	if t.live == 0 && t.idle != nil {
		close(t.idle)
		t.idle = nil
	}
	t.mu.Unlock()
}

// drain blocks until every connection the listener accepted has finished its terminal
// state callback, or ctx ends.
//
// 🔴 http.Server.Shutdown RETURNING DOES NOT MEAN THAT. net/http runs a connection's
// StateClosed callback from a deferred call on the connection's own goroutine, which can
// still be running after Shutdown has seen the connection go idle and returned. Without
// this wait a stopped source can still count an early close (touching its metric) after
// Stop has returned, which a restart or a test tearing down shared state then races with.
func (t *connTracker) drain(ctx context.Context) error {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	if t.live <= 0 {
		t.mu.Unlock()
		return nil
	}
	if t.idle == nil {
		t.idle = make(chan struct{})
	}
	idle := t.idle
	t.mu.Unlock()
	select {
	case <-idle:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
