// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"net/http"
	"net/url"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	coreauth "github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	sdkauth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// serverName / serverVersion identify this MCP server to clients (initialize).
const serverName = "devicechain"

var serverVersion = moduleBuildVersion()

func moduleBuildVersion() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	return versionFromBuildInfo(info)
}

// Service images have no shared linker version stamp. Follow event-processing's
// EngineBuild: prefer the module version, then the embedded source revision.
// An unstamped development build retains its module version, without inventing one.
func versionFromBuildInfo(info *debug.BuildInfo) string {
	if info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	for _, setting := range info.Settings {
		if setting.Key == "vcs.revision" && setting.Value != "" {
			return setting.Value
		}
	}
	return info.Main.Version
}

// sessionTimeout bounds idle MCP sessions. The SDK never reaps sessions when this
// is zero, so an authenticated client that repeatedly re-initializes (exactly what
// long-lived LLM agents do) would grow the in-memory session map without bound and
// OOM the pod. Reaping idle sessions frees slots in the live-session cap.
const sessionTimeout = 30 * time.Minute

// maxRequestBodyBytes is the body ceiling on the MCP endpoint, given both to the SDK
// and to the buffering in front of it, so a larger body is refused by the SDK as too
// large (413) rather than cut into a parse error. JSON-RPC tool calls are a few KiB; the
// SDK's own default (4 MiB) is sized for servers that accept uploads, which this one
// does not.
const maxRequestBodyBytes = 1 << 20

// maxMetadataBodyBytes is the body ceiling on the metadata documents, which take none.
const maxMetadataBodyBytes = 1 << 16

// bodyReadTimeout and execTimeout are the deadlines Routes puts in front of every
// handler; zero means core's defaults. Variables only so a test can shorten them;
// nothing else assigns them.
var bodyReadTimeout, execTimeout time.Duration

// bounds is the deadline configuration every handler here runs under.
func bounds(maxBodyBytes int64, stream bool) core.RequestBounds {
	return core.RequestBounds{
		MaxBodyBytes:    maxBodyBytes,
		BodyReadTimeout: bodyReadTimeout,
		ExecTimeout:     execTimeout,
		NoExecTimeout:   stream,
	}
}

// New builds the MCP server's HTTP surface (ADR-047): the MCP endpoint over
// Streamable HTTP, wrapped in the OAuth 2.1 Resource Server bearer-token
// middleware, plus the RFC 9728 protected-resource metadata handler.
//
//   - resourceID is this server's identifier (the audience tokens must be bound to).
//   - issuer is the Authorization Server that issues tokens for it.
//   - validator is the late-bound JWKS validator (nil until the readiness gate opens).
//   - gql reaches the per-area GraphQL endpoints the tools read through.
//   - limits bounds batch size and per-caller call rate (limits.go).
//
// gql is a PARAMETER rather than something this function builds, and that is what makes
// a tool call testable end to end. Every assertion about what a tool RETURNS used to be
// made by invoking the tool's Go method directly, because the only way to reach a fake
// upstream was to construct a Tools by hand — which meant no test could call a tool
// through the handler this function serves. calltool_wire_test.go is what that enables.
//
// It returns (mcpHandler, metadataHandler) as bare handlers. WHERE they get mounted is
// Routes' business, not the caller's — the paths are load-bearing (they have to match
// what the ingress delivers and what the 401 challenge advertises), and leaving them to
// each caller is how the endpoint came to be served at a path nothing published.
func New(resourceID, issuer string, validator func() *coreauth.Validator, gql *GraphQLClient, limits Limits, opts ...Option) (mcpHandler, metadataHandler http.Handler) {
	// newServer owns registration, per-caller scope filtering and auditing.
	mcpServer, _ := newServer(gql, append(slices.Clone(opts), func(o *options) { o.console = consoleOrigin(resourceID) })...)

	streamable := mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return mcpServer },
		&mcp.StreamableHTTPOptions{SessionTimeout: sessionTimeout, MaxRequestBodyBytes: maxRequestBodyBytes},
	)
	caps := sessionCaps{total: maxSessions, caller: maxCallerSessions}
	o := options{}
	for _, opt := range opts {
		opt(&o)
	}
	if o.sessionCaps != nil {
		caps = *o.sessionCaps
	}
	sessionLimited := limitSessions(streamable, mcpServer, caps)

	// The RS middleware verifies the bearer (signature + audience, via the verifier)
	// and on failure emits the RFC 9728
	// WWW-Authenticate challenge pointing at the protected-resource metadata.
	// Leave Scopes unset: the SDK also advertises that list in challenges, which
	// would pin client discovery to read-only. Enforce admission separately below.
	protected := sdkauth.RequireBearerToken(
		NewTokenVerifier(validator, resourceID),
		&sdkauth.RequireBearerTokenOptions{
			ResourceMetadataURL: metadataURL(resourceID),
		},
	)(requireReadOnly(bufferRequestBody(limitMessages(sessionLimited, limits)), resourceID))
	// limitMessages sits inside the buffering because it reads the body, and inside the
	// bearer check because it keys on the verified subject.
	// The body is buffered INSIDE the bearer check, so a caller with no valid token is
	// refused before any of it is held in memory. The deadlines go outside it, in
	// Routes, so that caller still cannot stall the connection.

	return endpointCORS(protected), ProtectedResourceMetadataHandler(resourceID, issuer, opts...)
}

// endpointCORS runs before bearer authentication, but under Routes' deadlines.
// Browser preflights carry no bearer token and must not read a body or consume
// caller limits. All other requests retain the complete authentication chain.
// Bearer headers are the only credentials supported; cookies are never enabled.
func endpointCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Expose-Headers", "Mcp-Session-Id, WWW-Authenticate")
		if r.Method == http.MethodOptions && r.Header.Get("Origin") != "" && r.Header.Get("Access-Control-Request-Method") != "" {
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Mcp-Session-Id, Mcp-Protocol-Version, Last-Event-ID")
			// Cache preflight permission for ten minutes, without new configuration.
			w.Header().Set("Access-Control-Max-Age", "600")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// requireReadOnly keeps the admission floor independent of discovery's optional
// scopes. Challenges omit scope so clients use metadata's full scopes_supported.
func requireReadOnly(next http.Handler, resourceID string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		info := sdkauth.TokenInfoFromContext(r.Context())
		if info == nil || !slices.Contains(info.Scopes, coreauth.ScopeReadOnly) {
			w.Header().Set("WWW-Authenticate", `Bearer error="insufficient_scope", resource_metadata="`+quotedStringValue(metadataURL(resourceID))+`"`)
			http.Error(w, "insufficient scope", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// quotedStringValue escapes s for use inside an HTTP quoted-string (RFC 9110 §5.6.4):
// a backslash or double quote is sent as a quoted-pair, so a resource identifier that
// carries either cannot end the parameter early and inject another.
func quotedStringValue(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	return strings.ReplaceAll(s, `"`, `\"`)
}

// newServer builds the MCP server this process serves, together with the catalog of the
// risk declarations made while registering its tools.
//
// 🔴 IT EXISTS SO THE SERVER UNDER TEST IS THE SERVER THAT GETS SERVED. New used to
// construct its own mcp.Server inline and every ratchet in this package constructed a
// SECOND one, which made "register is the only registration path" a property of
// registerTools' SOURCE rather than of anything served: an mcp.AddTool call placed in New,
// one line after the registration, compiled, served an undeclared tool, and left every
// test green. Construction lives here now, New only wires HTTP in front of it, and the
// ratchet lists what New's own handler offers a real session — so the gap has to be
// visible from the outside to exist at all.
func newServer(gql *GraphQLClient, opts ...Option) (*mcp.Server, *Catalog) {
	o := options{}
	for _, opt := range opts {
		opt(&o)
	}
	s := mcp.NewServer(&mcp.Implementation{Name: serverName, Version: serverVersion},
		&mcp.ServerOptions{Instructions: serverInstructions, Capabilities: serverCapabilities()})
	t := NewTools(gql)
	c := registerTools(s, t)
	c.console = o.console
	// Platform skills (skills.go): the same static catalog for every caller, served as
	// prompts and skill:// resources from the embedded files. No downstream call.
	registerSkills(s, platformSkills, o.skillReads)
	registerViews(s, platformViews, c.console)
	registerProposals(s, c, t, o.actuation)
	registerBulkChangeProposals(s, c, t, o.actuation)
	registerIntentProposals(s, c, t, o.actuation)
	registerCommandProposals(s, c, t, o.actuation && o.commandProposals)
	s.AddReceivingMiddleware(filterActionScopes(c))
	s.AddReceivingMiddleware(limitToolExecution)
	// Every tools/call this server answers writes one audit record (audit.go). It is a
	// middleware on the served server rather than a wrapper inside register, so a call
	// that never reaches a handler — an unknown tool, arguments that fail validation — is
	// recorded too.
	registered := map[string]bool{}
	for _, name := range c.Names() {
		registered[name] = true
	}
	s.AddReceivingMiddleware(auditToolCalls(registered))
	return s, c
}

// registerTools wires every read tool onto the server, each with its declared risk
// metadata, and returns the catalog of those declarations.
//
// 🔴 EVERY TOOL GOES THROUGH register, NOT mcp.AddTool. That is what makes the risk
// declaration impossible to forget: it is an argument to the only registration path, not
// an entry in a second list that has to be kept in step. A tool added the long way round —
// here, or anywhere else that can reach the served server — compiles and serves, so the
// ratchet in risk_test.go closes that last gap by listing the tools New's OWN handler
// offers a real session. Its negative control adds exactly such a tool to prove the
// ratchet goes red.
func registerTools(s *mcp.Server, t *Tools) *Catalog {
	c := NewCatalog()
	register(s, c, &mcp.Tool{
		Name:        "list_devices",
		Description: "List the devices in the caller's tenant (paged). Returns each device's token and device-type token, with its name, description and external id under `untrusted`. Includes recorded eSIM inventory when available, with identifiers masked according to the caller's permissions. Address devices by token in follow-up tools.",
	}, ToolRisk{
		Exposure: ExposureConfiguration, Scale: ScalePage,
		Discloses: "the tenant's device inventory a page at a time, including external ids and recorded eSIM identifiers subject to the caller's permissions",
	}, t.ListDevices)
	register(s, c, &mcp.Tool{
		Name:        "get_device",
		Description: "Look up one or more devices by token. Returns each device's token and device-type token, with its name, description and external id under `untrusted`. Includes recorded eSIM inventory when available, with identifiers masked according to the caller's permissions. Unknown tokens are omitted, so compare the returned tokens against the ones requested.",
	}, ToolRisk{
		Exposure: ExposureConfiguration, Scale: ScaleAddressed,
		Discloses: "the registry entry for devices the caller names, recorded eSIM identifiers subject to the caller's permissions, and whether a guessed device token exists",
	}, t.GetDevice)
	register(s, c, &mcp.Tool{
		Name:        "get_device_state",
		Description: "Read the live last-known connectivity state of one or more devices by token: whether active, last connect/disconnect/activity times (RFC3339), the inactivity timeout in seconds, and `presenceSource`. A device with no state yet (never reported) is omitted from the result. `presenceSource` says WHERE `active` came from, and the two values do not support the same conclusion. ASSERTED means the device's transport reported its connection state directly (a broker session opening or dropping), so `active` is authoritative: false means the device is known to be disconnected. INFERRED means the state was derived from data arriving — or not arriving within the inactivity timeout — so `active` false means only that nothing has been heard recently, NOT that the device is known to be down; a healthy device that reports less often than the timeout reads inactive. Describe an inferred inactive device as not reporting, never as offline or down, and say which of the two you are reading whenever the difference could change what someone does. Treat any `presenceSource` that is not exactly ASSERTED, including an empty one, as inferred.",
	}, ToolRisk{
		Exposure: ExposureOperational, Scale: ScaleAddressed,
		Discloses: "whether named devices are connected and when they were last heard from, which for a single-device installation is a proxy for whether its site is occupied or running",
	}, t.GetDeviceState)
	register(s, c, &mcp.Tool{
		Name:        "get_latest_measurements",
		Description: "Read the latest (last-known) value of every metric for a device, with its data type and time; the metric name, unit, and a STRING metric's text are under `untrusted`. Prefer this over querying raw history for a current snapshot.",
	}, ToolRisk{
		Exposure: ExposureTelemetry, Scale: ScaleAddressed,
		Discloses: "the current value of every metric a named device reports — the tenant's live product data for that device, though only its present state and not its history",
	}, t.GetLatestMeasurements)
	register(s, c, &mcp.Tool{
		Name:        "get_device_status",
		Description: "Preview. One answer to \"how is this device?\": its registry entry, connection state, latest readings (up to 50) and open alarms (up to 5), read together. Use it for one device; use the separate tools for several devices, for history or for all alarms. A part that could not be read is named in `unavailable`: say it is unknown, never that it is empty. `suppressionUnavailable` means maintenance holds on the alarms are unknown. `state` is absent when the device has never reported. Its `presenceSource` means what it means in get_device_state: unless it is exactly ASSERTED, `active` false means not reporting, never offline.",
	}, ToolRisk{
		Exposure: ExposureTelemetry, Scale: ScaleAddressed,
		Discloses: "for one named device: its registry entry, whether it is connected, its current readings and its open alarms, each only when the caller may read it",
	}, t.GetDeviceStatus)
	register(s, c, &mcp.Tool{
		Name:        "get_device_capabilities",
		Description: "Report what a device can measure and what it can be told to do. `commands` is the device's PUBLISHED command vocabulary — the platform accepts exactly these, with `parameterSchema` (under `untrusted`, with the key, name and description) describing each one's arguments. `commandsConstrained` says whether the vocabulary is enforced at all: when it is false the platform accepts ANY command key and `commands` is empty, so an empty list means the vocabulary is OPEN, not that the device takes no commands. `metrics` are the profile's DRAFT metric definitions (data type, with the key, name and unit under `untrusted`) and may name metrics the device does not yet report; `activeVersion` is the published profile version the device resolves, and when it is null the profile has never been published, so treat the listed metrics as not yet active.",
	}, ToolRisk{
		Exposure: ExposureConfiguration, Scale: ScaleAddressed,
		Discloses: "a named device's metric definitions and its published command vocabulary — what the platform would accept being told to do to it, though this server can never issue any of it",
	}, t.GetDeviceCapabilities)
	register(s, c, &mcp.Tool{
		Name:        "query_measurements",
		Description: "Query raw measurement history for a device over an optional time window (paged); the metric name, unit, and a STRING reading's text are under `untrusted`. A page of large text readings can exceed the response limit and is then refused whole: narrow the request (a shorter window or a smaller page). For trends over a window prefer aggregate_measurements — it returns far fewer rows for the same insight.",
	}, ToolRisk{
		Exposure: ExposureTelemetry, Scale: ScalePage,
		Discloses: "a device's raw reading history, a page at a time, from which an operating pattern over time can be reconstructed rather than only a current state",
	}, t.QueryMeasurements)
	register(s, c, &mcp.Tool{
		Name:        "aggregate_measurements",
		Description: "Return time-bucketed avg/min/max/sum/count of a device's measurements over a window (intervalSeconds sets the bucket width, e.g. 3600 for hourly). The token-efficient way to read trends — prefer this over query_measurements for anything but a small exact-value lookup. Always bound the query with startTime/endTime: without a window it returns a bucket for the entire history. `window` is the range answered; an interval with no readings has no bucket. `units` gives the unit each metric has NOW, as last reported; earlier readings may have used another, so do not convert or relabel history from it, and unitsUnavailable means units could not be read.",
	}, ToolRisk{
		Exposure: ExposureTelemetry, Scale: ScaleWindow,
		Discloses: "a statistical summary of a device's readings that, called with no window, spans everything the platform still retains — the one tool here whose single call is bounded by the retention rather than by a page",
	}, t.AggregateMeasurements)
	register(s, c, &mcp.Tool{
		Name:        "query_locations",
		Description: "Query a device's reported positions over an optional time window (paged). Results are NEWEST FIRST, so the first one is the device's last known position — to answer only \"where is it now\", call with pageSize 1 and no window. Each position carries latitude/longitude and, when the receiver reported them, elevation (metres), accuracy (metres, horizontal), speed (metres per second) and heading (degrees clockwise from true north). A field that is absent was not reported: treat it as unknown, never as zero — a missing speed is not a stationary device and a missing heading is not due north. Reading positions needs BOTH the separate `location` OAuth scope (which the client must have been authorized for, alongside `read-only`) and the caller's own location permission, so this can be refused for a caller whose other read tools all work.",
	}, ToolRisk{
		Exposure: ExposurePosition, Scale: ScalePage,
		Discloses: "where a device has physically been over time, which for anything carried by a person is a record of that person's movements rather than of equipment",
	}, t.QueryLocations)
	register(s, c, &mcp.Tool{
		Name:        "list_alarms",
		Description: "List alarms in the caller's tenant (paged), optionally filtered by originating device token, state, severity, alarm key, or acknowledged flag. Returns each alarm's token, state, severity, acknowledged flag, raised/cleared times, and last value, with its key, metric and acknowledger under `untrusted`. Live suppression is best-effort: windowToken may be the opaque literal restricted for scoped callers; suppressionUnavailable means suppression is unknown.",
	}, ToolRisk{
		Exposure: ExposureOperational, Scale: ScalePage,
		Discloses: "a tenant-wide list of what has been going wrong and where, a page at a time, including the value that raised each alarm",
	}, t.ListAlarms)
	register(s, c, &mcp.Tool{
		Name:        "get_alarm",
		Description: "Look up one or more alarms by token, returning full alarm detail. Live suppression is best-effort: windowToken may be the opaque literal restricted for scoped callers; suppressionUnavailable means suppression is unknown.",
	}, ToolRisk{
		Exposure: ExposureOperational, Scale: ScaleAddressed,
		Discloses: "full detail of alarms the caller already names, including the value that raised each one",
	}, t.GetAlarm)
	register(s, c, &mcp.Tool{
		Name:        "list_suppression_windows",
		Description: "List maintenance suppression windows visible to the caller (paged), optionally filtered by status SCHEDULED, ACTIVE or ENDED and targetToken. Returns targets, alarm keys, severity bypass, schedule bounds, early end and creator; recurring slots are omitted. Operator text is under untrusted. Requires alarm:read; unavailable servers return a tool error.",
	}, ToolRisk{
		Exposure: ExposureOperational, Scale: ScalePage,
		Discloses: "the caller-visible maintenance windows, their target populations, schedules, reasons and creators, a page at a time",
	}, t.ListSuppressionWindows)
	register(s, c, &mcp.Tool{
		Name:        "list_commands",
		Description: "List dispatched commands in the caller's tenant (paged), optionally filtered by device token or status. Returns each command's token, device, status, and delivery-lifecycle timestamps, with its name and any device error under `untrusted` (payloads are omitted). A command an automation sent carries its `cause`: the rule and detection that fired and, for kind ALARM, the alarm key (under `untrusted`) the rule targeted; find that alarm with list_alarms by the command's deviceToken and the key, keeping one whose originatorId equals the cause's deviceId. A cause needs device:read (and alarm:read for ALARM, location:read for a geofence rule) and is otherwise absent; causeUnavailable means causes could not be read at all.",
	}, ToolRisk{
		Exposure: ExposureOperational, Scale: ScalePage,
		Discloses: "what a tenant has been telling its fleet to do and whether each instruction landed — the command names and lifecycle, though never the payloads",
	}, t.ListCommands)
	register(s, c, &mcp.Tool{
		Name:        "list_intents",
		Description: "List automation intents in the caller's tenant, newest first, with an optional lifecycle filter. Requires the intents OAuth scope and tenant-wide intent:read.",
	}, ToolRisk{
		Exposure: ExposureIntents, Scale: ScalePage,
		Discloses: "the tenant's intent inventory, lifecycle states, owners and current published version numbers, a page at a time",
	}, t.ListIntents)
	register(s, c, &mcp.Tool{
		Name:        "get_intent",
		Description: "Read an automation intent by token, including its lifecycle, draft and current published version number. Requires the intents OAuth scope and tenant-wide intent:read.",
	}, ToolRisk{
		Exposure: ExposureIntents, Scale: ScaleAddressed,
		Discloses: "the named intent's draft configuration and lifecycle details",
	}, t.GetIntent)
	register(s, c, &mcp.Tool{
		Name:        "get_intent_versions",
		Description: "List one automation intent's published versions by token, newest first and paged, including published specs under untrusted. Requires the intents OAuth scope and tenant-wide intent:read.",
	}, ToolRisk{
		Exposure: ExposureIntents, Scale: ScalePage,
		Discloses: "a page of the named intent's published configurations, version numbers and publishers",
	}, t.GetIntentVersions)
	register(s, c, &mcp.Tool{
		Name:        "list_intent_plans",
		Description: "List one automation intent's recorded plans by token, newest first and paged, across its published versions. Each plan is one shadow evaluation: the published version and epoch evaluated, any target refusal code, whether the ceiling was exceeded, the devices by outcome, and the size of the bulk change the intent would have created. Nothing in a plan was changed on a device. Counts come from the desired configuration record, and a null count was not read: treat it as unknown, never as zero. Requires the intents OAuth scope and tenant-wide intent:read.",
	}, ToolRisk{
		Exposure: ExposureIntents, Scale: ScalePage,
		Discloses: "a page of the named intent's recorded evaluations: how many devices its target held and how many did not hold the intended configuration, kept for up to 90 days",
	}, t.ListIntentPlans)
	register(s, c, &mcp.Tool{
		Name:        "get_intent_shadow_report",
		Description: "Read a shadow evaluation report for one automation intent. Pass RFC 3339 timestamps for from (inclusive) and optional to (exclusive). Omit to to end at the time of the answer. Returns would-be changes based on the desired configuration record. Requires the intents OAuth scope and tenant-wide intent:read.",
	}, ToolRisk{
		Exposure: ExposureIntents, Scale: ScaleWindow,
		Discloses: "the named intent's retained shadow evaluation counts, would-be status durations and owner-standing changes over a window of up to 20,000 recorded status and lifecycle changes",
	}, t.GetIntentShadowReport)
	register(s, c, &mcp.Tool{
		Name:        "get_intent_configuration_counts",
		Description: "Read desired and reported configuration counts for a published intent's frozen group, optionally limited to one current profile. An unavailable result may include a labelled last-good snapshot. Requires the intents OAuth scope and tenant-wide intent:read and device:read.",
	}, ToolRisk{
		Exposure: ExposureIntents, Scale: ScaleAddressed,
		Discloses: "cohort size, desired-state counts and the distribution of last accepted configuration reports for one named intent",
	}, t.GetIntentConfigurationCounts)
	register(s, c, &mcp.Tool{
		Name:        "list_intent_events",
		Description: "Pull a page of an intent's journal with an optional cursor. Requires the intents OAuth scope and tenant-wide intent:read.",
	}, ToolRisk{
		Exposure: ExposureIntents, Scale: ScalePage,
		Discloses: "the named intent's lifecycle, evaluation status and owner-standing changes, a page at a time",
	}, t.ListIntentEvents)
	return c
}

// metadataURL is the absolute URL of the RFC 9728 protected-resource metadata,
// advertised in the 401 WWW-Authenticate challenge (§5.1's `resource_metadata`) so a
// client can discover the Authorization Server.
//
// 🔴 IT IS THE §3.1 PATH-INSERTED LOCATION, and it used to be the resource
// identifier's ORIGIN with the path thrown away. Both halves of that were wrong: it
// named a different resource's document, and — because the ingress routes /api/<area>
// and the console owns "/" — a client that did the correct thing, hit the endpoint and
// followed the challenge, was handed the console's index.html. The challenge is the
// discovery path the MCP specification requires a client to use, so a challenge that
// points at the SPA is the whole flow, not an edge case.
//
// 🔑 THE PATH COMES FROM THE SAME FUNCTION THE MUX AND THE 404 USE, so the URL this
// advertises cannot disagree with the path this server answers on. It used to have
// its own error branch that concatenated the raw identifier onto the bare suffix
// while its sibling returned the suffix alone — two fallbacks for one unparseable
// input, giving two different answers. There is one now: an identifier with no
// recoverable origin contributes no origin, and the path is whatever the sibling
// says. Unreachable in any case, since config.Validate refuses an identifier that is
// not an absolute URL long before New is called.
func metadataURL(resourceID string) string {
	origin := ""
	if u, err := url.Parse(resourceID); err == nil {
		origin = (&url.URL{Scheme: u.Scheme, Host: u.Host}).String()
	}
	return origin + ProtectedResourceMetadataPathFor(resourceID)
}

// Routes registers this service's entire MCP surface on mux: the endpoint and every
// location the protected-resource metadata has to answer on.
//
// 🔴 IT EXISTS SO THE ROUTING IS TESTABLE, and that is not a stylistic preference.
// The two defects it fixes were both defects of WIRING — which path the handler was
// mounted at, and which URL the challenge named — and every one of this package's
// tests drove a handler directly, so nothing in the package could see either. main.go
// is not covered by any test, so a mux built there is a mux nothing measures. A test
// now builds this exact mux and drives the exact URLs a client uses.
//
// 🔴 THE ENDPOINT IS AT THE ROOT, NOT AT /mcp. The ingress routes /api/<area> and
// STRIPS that prefix, so the advertised resource identifier https://host/api/mcp
// arrives here as "/". Mounted at /mcp, the advertised URL 404ed — unauthenticated,
// so it did not even look like an auth problem — and the working URL was
// https://host/api/mcp/mcp, which was written down nowhere. Mounting at the root
// makes the advertised URL and the working URL the same string, which is also what
// RFC 8707 audience binding needs them to be: the identifier tokens are minted for is
// the identifier a client POSTs to.
//
// Probe and metrics handlers are served separately on the operations mux;
// this catch-all belongs only to the public listener.
func Routes(mux *http.ServeMux, resourceID, issuer string, validator func() *coreauth.Validator,
	gql *GraphQLClient, limits Limits, opts ...Option) {
	mcpHandler, metadataHandler := New(resourceID, issuer, validator, gql, limits, opts...)

	// Every handler here runs with a body-delivery deadline and an execution deadline;
	// without them only the server's header timeout applies, and a client that stalls
	// its body holds the connection for as long as it likes. The one exception to the
	// execution deadline is a GET to the endpoint: in Streamable HTTP that opens the
	// session's server-to-client SSE stream, which is long-lived by design and which a
	// deadline would sever. A tool call is a POST, and is bounded.
	// The body itself is buffered inside the bearer check (see New), so only the
	// deadlines are applied here.
	call := core.RequestDeadlines(mcpHandler, bounds(maxRequestBodyBytes, false))
	stream := core.RequestDeadlines(mcpHandler, bounds(maxRequestBodyBytes, true))
	mux.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			stream.ServeHTTP(w, r)
			return
		}
		call.ServeHTTP(w, r)
	}))

	// TWO metadata locations, deliberately, because two different things reach this
	// pod at two different paths:
	//
	//   - ProtectedResourceMetadataPathFor(resourceID) — the RFC 9728 §3.1 location,
	//     which is what metadataURL advertises and what a client constructs on its
	//     own. The chart routes the whole well-known PREFIX here with no rewrite, so
	//     the path a client asks for is the path that arrives.
	//   - ProtectedResourceMetadataPath — the bare suffix. It is what the §3.1 base
	//     case needs for a path-less resource identifier, AND what the /api/mcp
	//     ingress rule delivers when a lenient client APPENDS the suffix to the
	//     resource identifier instead of inserting it, since that rule strips
	//     /api/mcp. Serving it costs one line and covers a client the RFC does not
	//     describe but the ecosystem contains.
	//
	// They are the same document: RFC 9728 §3.3 has the client check the `resource`
	// field against the identifier it expects, so a document fetched from either
	// location identifies itself, and a mismatch is the client's to reject.
	//
	// 🔴 THE SUBTREE IS CLAIMED, NOT JUST THE TWO PATHS, AND THAT IS WHAT LETS THE
	// CHART STOP IMPLEMENTING §3.1. The ingress cannot route one exact well-known
	// path without computing the insertion itself — a second implementation of the
	// rule, in another language, that nothing compares against this one. So it routes
	// the constant SUFFIX as a prefix instead and this service decides which path
	// under it is correct. Everything else in the subtree is refused HERE, with a
	// message naming the right location, rather than falling through to the catch-all
	// above and being answered with an authentication challenge for a document
	// request.
	mux.Handle(ProtectedResourceMetadataPath, core.BoundRequests(metadataHandler, bounds(maxMetadataBodyBytes, false)))
	served := ProtectedResourceMetadataPathFor(resourceID)
	mux.Handle(ProtectedResourceMetadataPath+"/", core.BoundRequests(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == served {
				metadataHandler.ServeHTTP(w, r)
				return
			}
			http.Error(w, "no protected resource is served at this path; this server's "+
				"metadata is at "+served, http.StatusNotFound)
		}), bounds(maxMetadataBodyBytes, false)))
}
