// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/devicechain-io/dc-microservice/tracing"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/prometheus/client_golang/prometheus"
)

type ContextKey string

const (
	ContextRdbKey ContextKey = "rdb"
	ContextApiKey ContextKey = "api"
	// ContextNatsKey carries the service's *messaging.NatsManager so subscription
	// resolvers can open a live tenant-scoped feed (SubscribeLive). Stored as an
	// opaque value here to avoid a core/graphql → messaging import.
	ContextNatsKey ContextKey = "nats"
	// contextRemoteAddrKey carries the caller's source address (see SourceAddr).
	contextRemoteAddrKey ContextKey = "remote-addr"
)

// CommandActorHeader carries the acting user's bearer separately from the
// service credential. Only verified claims are available to the resolver.
const CommandActorHeader = "X-DC-Command-Actor"

type commandActorKey struct{}

// CommandActor returns the same-tenant access claims accompanying a service
// call. The resolver must separately authorize the service and the actor.
func CommandActor(ctx context.Context) *auth.Claims {
	actor, _ := ctx.Value(commandActorKey{}).(*auth.Claims)
	return actor
}

// SourceAddr returns the network address a GraphQL request came from, as the handler
// recorded it, or "" outside a handler. It exists for the few unauthenticated operations
// that ration themselves per source.
//
// It is the address of the NEAREST hop that is not this process: the last entry of
// X-Forwarded-For when a proxy appended one, else the peer of the connection. Only that
// last entry is taken because it is the one the proxy nearest the service wrote; every
// earlier entry is whatever the client sent. A caller can still change what a
// directly-connected peer or an untrusted proxy puts there, so treat the value as a
// fairness key and never as an identity: anything that must hold against a determined
// sender needs a limit that does not depend on it.
//
// An endpoint that needs the proxy's word to be believed only from proxies the operator
// named uses TrustedSourceAddr instead (infrastructure.http.trustedProxies). This one is
// unchanged for its existing callers, which sit behind an ingress that always appends and
// would all share the ingress's address if it stopped reading the header before that list
// is rendered.
func SourceAddr(ctx context.Context) string {
	s, _ := ctx.Value(contextRemoteAddrKey).(string)
	return s
}

// RequestSourceAddr is the value SourceAddr returns for r, for the plain-HTTP endpoints that
// ration themselves per source the way the GraphQL ones do (same trust caveats).
func RequestSourceAddr(r *http.Request) string { return requestSourceAddr(r) }

// requestSourceAddr is the value SourceAddr returns for r.
func requestSourceAddr(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		parts := strings.Split(xff, ",")
		if last := strings.TrimSpace(parts[len(parts)-1]); last != "" {
			return last
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// authPolicy decides how a handler authenticates a request before dispatching to
// its schema. Its authenticate function verifies a present bearer token and
// returns the claims plus the tenant to stamp into context ("" for none). The two
// policies map to the request tiers:
//
//   - tenantPolicy (data plane): a bearer token is optional; when present it is
//     admitted as either a tenant *access* token (tenant taken from the signed
//     claim) or a *service* token (ADR-044 amendment — tenant taken from the
//     verified caller's explicit header). An absent token runs unauthenticated so
//     open entry points (the login mutation) stay reachable; every tenant-scoped
//     operation still fails closed at the DB.
//   - identityPolicy (admin plane): a bearer token is required and validated as an
//     instance-scoped identity token; its claims are attached without a tenant, so
//     admin operations run in the system context, across tenants.
type authPolicy struct {
	// required rejects a request that carries no bearer token (401).
	required bool
	// authenticate verifies the token for this policy's tier and returns its claims
	// and the tenant to stamp into context (empty stamps none). header resolves a
	// request header by name — used to read the service-token tenant; transports
	// with no such header (the WS subscription path) pass a resolver returning "",
	// which makes service tokens inapplicable there (their tenant resolves empty
	// and is rejected), leaving access/identity tokens working as before.
	authenticate func(v *auth.Validator, token string, header func(string) string) (*auth.Claims, string, error)
}

var (
	tenantPolicy   = authPolicy{required: false, authenticate: authenticateDataPlane}
	identityPolicy = authPolicy{required: true, authenticate: authenticateIdentity}
)

// authenticateDataPlane admits either tier the data plane accepts. It verifies the
// signature once (Parse), then branches on the token type: an access token supplies
// its own signed tenant; a service token (a verified machine caller) supplies the
// tenant via the ServiceTenantHeader — honored only *after* the signature checks
// out, so a client cannot forge tenancy with the header. Refresh/identity tokens
// are refused here.
func authenticateDataPlane(v *auth.Validator, token string, header func(string) string) (*auth.Claims, string, error) {
	claims, err := v.Parse(token)
	if err != nil {
		return nil, "", err
	}
	switch claims.TokenType {
	case auth.TokenTypeAccess:
		if claims.Tenant == "" {
			return nil, "", fmt.Errorf("auth: access token has no tenant claim")
		}
		return claims, claims.Tenant, nil
	case auth.TokenTypeService:
		tenant := header(auth.ServiceTenantHeader)
		if tenant == "" {
			return nil, "", fmt.Errorf("auth: service token presented without a %s header", auth.ServiceTenantHeader)
		}
		// The tenant flows into per-tenant NATS subject construction
		// ({instanceId}.{tenant}.…) downstream, where '.', '*', '>' are structural.
		// Enforce the token grammar
		// here so a malformed tenant is rejected at the boundary rather than
		// splicing into a subject — belt-and-suspenders even though only a verified
		// service token reaches this branch.
		if err := core.ValidateToken(tenant); err != nil {
			return nil, "", fmt.Errorf("auth: invalid %s value: %w", auth.ServiceTenantHeader, err)
		}
		return claims, tenant, nil
	default:
		return nil, "", fmt.Errorf("auth: token type %q is not accepted on the data plane", claims.TokenType)
	}
}

// authenticateIdentity validates an instance-scoped identity token and stamps no
// tenant (the admin plane runs in the system context, across tenants).
//
// It checks the signature, expiry and token type only. It does NOT compare the
// token's session epoch ("sep") with the identity's current one — that needs the
// identity store, which only user-management holds — so a password reset, disable
// or delete does not revoke an identity token already issued here: it keeps its
// authority on the admin plane until it expires (the access-token lifetime). What
// the reset does end is every exchange of it for anything longer-lived.
func authenticateIdentity(v *auth.Validator, token string, _ func(string) string) (*auth.Claims, string, error) {
	claims, err := v.ValidateIdentity(token)
	if err != nil {
		return nil, "", err
	}
	return claims, "", nil
}

// Adds extra context to http request.
type HttpHandler struct {
	// Schema is the work-limited schema (see Schema). It is the only kind a handler
	// can be built over, which is what makes the limit apply to every service.
	Schema           *Schema
	ContextProviders map[ContextKey]interface{}
	// Gate supplies the live JWT validator, which is bound late: a service starts
	// not-ready and the validator becomes available only once the auth bootstrap
	// succeeds (ADR-022 decision 3). While the gate is closed the validator is
	// nil, so a presented token is rejected (never silently trusted) and the
	// service's readiness probe keeps external traffic away in the first place.
	Gate *core.ReadinessGate

	// ExecTimeout is the wall-clock bound on executing one request. Zero means the
	// platform bound (DC_GRAPHQL_EXEC_TIMEOUT, default 60s); it is never unlimited.
	// A service whose operations legitimately run longer (an outbound model call)
	// raises it here rather than loosening the bound for every service.
	ExecTimeout time.Duration

	policy authPolicy
	// serviceDocuments admits named service callers on the admin plane's HTTP path, each for
	// one document (WithServiceDocument). Nil admits none.
	serviceDocuments map[string]string
	// plane labels this handler's token-audience observations (see auth.Plane).
	plane            auth.Plane
	mutationAttempts prometheus.Counter
}

// HandlerOption adjusts a handler at construction.
type HandlerOption func(*HttpHandler)

// WithPlane overrides the plane label the handler's token-audience observations carry. The
// admin constructor labels "admin"; the settings mount passes auth.PlaneSettings so the two
// are told apart in the metric. It changes the label only, never the rule.
func WithPlane(plane auth.Plane) HandlerOption {
	return func(h *HttpHandler) { h.plane = plane }
}

// Create new http handler for the data plane. gate may be nil only for a
// deliberately unauthenticated server (tests); production services pass the
// microservice readiness gate.
func NewHttpHandler(schema *Schema, providers map[ContextKey]interface{}, gate *core.ReadinessGate) *HttpHandler {
	return newHandler(schema, providers, gate, tenantPolicy, auth.PlaneGraphQL)
}

// NewAdminHttpHandler creates the instance-scoped admin handler (ADR-033): it
// requires an identity-tier token and runs in the system context (no tenant).
// Resolvers still gate each operation on a specific system authority.
func NewAdminHttpHandler(schema *Schema, providers map[ContextKey]interface{}, gate *core.ReadinessGate, opts ...HandlerOption) *HttpHandler {
	return newHandler(schema, providers, gate, identityPolicy, auth.PlaneAdmin, opts...)
}

func newHandler(schema *Schema, providers map[ContextKey]interface{}, gate *core.ReadinessGate, policy authPolicy, plane auth.Plane, opts ...HandlerOption) *HttpHandler {
	h := &HttpHandler{
		Schema:           schema,
		ContextProviders: providers,
		Gate:             gate,
		policy:           policy,
		plane:            plane,
	}
	for _, o := range opts {
		o(h)
	}
	if len(h.serviceDocuments) > 0 && h.plane != auth.PlaneAdmin {
		panic("graphql: WithServiceDocument is for the admin plane only")
	}
	return h
}

// validator returns the live validator, or nil when the gate is absent or still
// closed.
func (h *HttpHandler) validator() *auth.Validator {
	if h.Gate == nil {
		return nil
	}
	return h.Gate.Validator()
}

// Handles http request processing.
func (h *HttpHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Checked here, not inside tracing.HTTP, so the disabled path builds no method-value closure.
	if !tracing.Enabled() {
		h.serveHTTP(w, r)
		return
	}
	tracing.HTTP(w, r, "graphql.request", h.serveHTTP)
}

func (h *HttpHandler) serveHTTP(w http.ResponseWriter, r *http.Request) {
	// Cap the request body before anything reads it (ADR-029): serveExec's JSON
	// decode buffers the whole envelope — query + variables — into memory before
	// the query-length ceiling can reject an oversized query, so without this a
	// multi-hundred-MB body is a cheap memory-exhaustion vector. MaxBytesReader
	// stops the read at the ceiling and surfaces a decode error instead.
	if r.Body != nil {
		r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes())
	}

	for key, value := range h.ContextProviders {
		r = r.WithContext(context.WithValue(r.Context(), key, value))
	}
	r = r.WithContext(context.WithValue(r.Context(), contextRemoteAddrKey, requestSourceAddr(r)))
	// The few resolvers that bind a browser set a cookie on this response (SetResponseCookie).
	r = r.WithContext(WithResponseCookies(r.Context(), w.Header()))
	// One memo per request, never shared with another (see Memoize).
	r = r.WithContext(WithRequestMemo(r.Context()))

	// Authenticate via the verified JWT (ADR-008), which replaces the former
	// trusted X-DC-Tenant gateway header: a verified token's claims cannot be
	// forged because the signature covers them. The policy decides whether a
	// token is required, which tier it is validated as, and whether its tenant is
	// stamped into context (see authPolicy). A *present* token is always verified
	// — an invalid one is rejected with 401, never silently ignored.
	policy := h.policy
	if len(h.serviceDocuments) > 0 {
		policy = admitServiceDocuments(h.policy, h.serviceDocuments)
	}
	result, err := bearerAuth(policy, h.Gate, h.plane).Authenticate(r)
	if err != nil {
		msg := "invalid or expired token"
		switch err.(*auth.BearerError).Reason {
		case auth.BearerMissing:
			if !h.policy.required {
				if isSchemaCapabilityRequest(r) {
					http.Error(w, "authentication required", http.StatusUnauthorized)
					return
				}
				h.serveExec(w, r)
				return
			}
			msg = "authentication required"
		case auth.BearerUnavailable:
			msg = "authentication is not available"
		}
		http.Error(w, msg, http.StatusUnauthorized)
		return
	}
	claims, tenant, token := result.Claims, result.Tenant, result.Token

	ctx := r.Context()
	if tenant != "" {
		ctx = core.WithTenant(ctx, tenant)
	}
	ctx = auth.WithClaims(ctx, claims)
	// The token the claims were verified from, for a call made under the caller's own authority
	// (auth.WithBearer). Never a credential this process uses for itself.
	ctx = auth.WithBearer(ctx, token)
	ctx = h.withServiceDocument(ctx, claims)
	// Only a verified service caller may ask for the enqueue-time wait.
	if claims.TokenType == auth.TokenTypeService && r.Header.Get(core.EvidenceWaitHeader) == core.EvidenceWaitEnqueue {
		ctx = core.WithEvidenceWait(ctx)
	}
	// Missing or invalid evidence can only suppress the optional effect.
	if value := r.Header.Get(CommandActorHeader); value != "" && claims.TokenType == auth.TokenTypeService &&
		h.plane == auth.PlaneGraphQL {
		actor, err := bearerAuth(tenantPolicy, h.Gate, h.plane).AuthenticateValue(value, nil)
		if err == nil && actor.Claims.TokenType == auth.TokenTypeAccess && actor.Tenant == tenant {
			ctx = context.WithValue(ctx, commandActorKey{}, actor.Claims)
		}
	}
	h.serveExec(w, r.WithContext(ctx))
}

// execRequest is the GraphQL-over-HTTP request envelope.
type execRequest struct {
	Query         string         `json:"query"`
	OperationName string         `json:"operationName"`
	Variables     map[string]any `json:"variables"`
}

// serveExec decodes one GraphQL request and executes it through the work-limited
// Schema.
//
// It replaces graphql-go's relay.Handler, which took the RAW *graphql.Schema and so
// could only ever call the unlimited Exec. The wire contract is relay's, kept exactly
// because every client depends on it: a body that does not decode is a 400 with the
// decoder's message (which is also how the MaxBytesReader ceiling surfaces); anything
// that decodes gets HTTP 200 with a JSON GraphQL response, errors included — a GraphQL
// request error is a 200 with an `errors` array, never an HTTP status.
func (h *HttpHandler) serveExec(w http.ResponseWriter, r *http.Request) {
	document, restricted := serviceDocument(r.Context())
	if isSchemaCapabilityRequest(r) {
		if restricted {
			refuseServiceDocument(w)
			return
		}
		if r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
			w.Header().Set("Connection", "close")
			http.Error(w, "schema discovery does not accept a request body", http.StatusBadRequest)
			return
		}
		h.serveSchemaCapabilities(w)
		return
	}
	// A deadline on delivering the body, so a client that trickles it cannot hold the
	// connection. Cleared once the body is read, so it does not cut the response write.
	// A ResponseWriter that cannot set one (a test recorder) is served without it.
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(bodyReadTimeout))
	var params execRequest
	err := json.NewDecoder(r.Body).Decode(&params)
	if err == nil {
		// Read the body to its end under the same deadline. A client that sends a
		// complete value, declares a longer body and stalls would otherwise be waited
		// on by the server, with no deadline, when it discards the unread rest. The
		// read is already capped by the body-size ceiling.
		_, err = io.Copy(io.Discard, r.Body)
	}
	_ = rc.SetReadDeadline(time.Time{})
	if err != nil {
		// The body may be unfinished. Closing after the reply keeps the server from
		// waiting on the rest of it (with the deadline cleared) before answering.
		w.Header().Set("Connection", "close")
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if restricted && params.Query != document {
		refuseServiceDocument(w)
		return
	}
	// The execution bound: the context ends at the deadline, and pgx cancels the
	// statement in flight with it.
	timeout := h.ExecTimeout
	if timeout <= 0 {
		timeout = execTimeout()
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	if h.mutationAttempts != nil && strings.Contains(params.Query, "mutation") {
		kind, err := operationType(params.Query, params.OperationName, h.Schema.maxQueryLength)
		if err == nil && kind == opMutation {
			h.mutationAttempts.Inc()
		}
	}
	response := h.Schema.Exec(ctx, params.Query, params.OperationName, params.Variables)
	if tracing.Enabled() {
		tenant, _ := core.TenantFromContext(ctx)
		tracing.Operation(ctx, params.OperationName, tenant, len(response.Errors) > 0)
	}
	body, err := json.Marshal(response)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(body)
}

// bearerAuth preserves the data/identity tier policy across HTTP and WS.
func bearerAuth(policy authPolicy, gate *core.ReadinessGate, plane auth.Plane) auth.BearerAuth {
	return auth.BearerAuth{Plane: plane, Policy: func() *auth.PlanePolicy {
		if gate == nil {
			return nil
		}
		return gate.AudiencePolicy()
	}, Verify: func(token string, header func(string) string) (*auth.Claims, string, error) {
		var v *auth.Validator
		if gate != nil {
			v = gate.Validator()
		}
		if v == nil {
			return nil, "", auth.ErrValidatorUnavailable
		}
		return policy.authenticate(v, token, header)
	}}
}
