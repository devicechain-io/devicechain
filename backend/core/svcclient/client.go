// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package svcclient is the synchronous cross-service call primitive (ADR-044
// amendment). It lets one service call another's existing GraphQL endpoint when
// it must validate an invariant it does not own at the moment of an action —
// e.g. "does this device exist right now, before I enqueue a command?" — the case
// an eventually-consistent async projection cannot answer honestly.
//
// Identity reuses the platform JWT machinery whole: the client mints a short-lived
// service token from user-management (presenting the shared service secret), caches
// it until shortly before expiry, and attaches it as a bearer plus an explicit
// tenant header on each call. Because user-management signs the token with its
// normal key, the target service's existing JWKS validator accepts it with no new
// trust configuration; the callee gates the call on the token's authorities.
//
// Use this only for read-time invariant checks. A fact that has already happened
// and flows outward from its owner (an entity deletion) belongs on the async event
// path, not here (the ADR-044 decision rule: propagate facts async, validate
// invariants sync).
package svcclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/httptransport"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"golang.org/x/sync/singleflight"
)

// requestTimeout bounds a single mint, and a query unless WithQueryTimeout says
// otherwise. A variable only so a test can shorten it; nothing else assigns it.
var requestTimeout = 10 * time.Second

const (
	// refreshSkew re-mints this far ahead of the cached token's expiry so a call
	// never rides a token that expires mid-flight.
	refreshSkew = 1 * time.Minute
	// MaxResponseBytes caps a response read so a misbehaving peer cannot exhaust
	// memory.
	//
	// It is EXPORTED because a caller whose read can outgrow it has to page, and a
	// paging caller's test has to be able to prove the page it built is actually
	// smaller than the wall it was built for. Written as a literal in that test
	// instead, the two numbers drift apart the day this one moves and the test goes
	// on passing while measuring nothing.
	MaxResponseBytes = 1 << 20
)

// ErrServiceToken marks a Query that failed before reaching its target, while obtaining
// the service token from user-management: the mint failed, timed out, or the caller's
// context ended while waiting on it. The target was never asked, so a caller must not
// read this as the target's answer — a slow mint is not a slow peer.
var ErrServiceToken = errors.New("svcclient: could not obtain a service token")

// ErrResponseTooLarge reports that a peer's response exceeded MaxResponseBytes.
//
// 🔴 IT EXISTS BECAUSE THE ALTERNATIVE IS A LIE ABOUT WHOSE FAULT IT IS. io.LimitReader
// returns no error at the cap — it simply stops — so a response that outgrew the cap
// used to arrive here as half a JSON document and fail to parse. The caller then saw
// "decode response: unexpected end of JSON input", which reads as "the peer is broken"
// when the truth is "this query asks for more than the transport carries". Those need
// opposite responses: one is somebody else's bug, the other is a caller that must page.
//
// The read is capped at MaxResponseBytes+1 so that overflow is DETECTED rather than
// inferred; the extra byte is never used for anything else.
var ErrResponseTooLarge = errors.New("svcclient: response exceeded the read cap")

// responsesTruncated counts reads that hit the cap, labelled by the peer that produced
// them.
//
// 🔴 LABELLED BY PEER, NEVER BY TENANT. The tenant is the interesting dimension and it
// is exactly the one that cannot be used: a per-tenant label on a platform-wide client
// is unbounded cardinality, i.e. a self-inflicted denial of service on the metrics
// stack. The peer set is fixed by the deployment.
//
// It is worth a metric of its own rather than leaving this to each caller's error
// counter, because the cap is a limit nobody thinks about until a fleet crosses it, and
// an error counter that also counts timeouts cannot say which happened.
var responsesTruncated = promauto.NewCounterVec(prometheus.CounterOpts{
	Namespace: "devicechain", Subsystem: "svcclient",
	Name: "responses_truncated_total",
	Help: "Cross-service responses that exceeded the client's read cap, by peer.",
}, []string{"peer"})

// readCapped reads a response body up to the cap, reporting separately whether the
// peer had MORE to say. It reads one byte past the cap: at exactly the cap a response
// is complete and must be treated as ordinary, and the only way to tell "exactly full"
// from "overflowing" is to ask for one more byte than can legitimately arrive.
func readCapped(body io.Reader) ([]byte, bool, error) {
	raw, err := io.ReadAll(io.LimitReader(body, MaxResponseBytes+1))
	if err != nil {
		return nil, false, err
	}
	if len(raw) > MaxResponseBytes {
		return raw[:MaxResponseBytes], true, nil
	}
	return raw, false, nil
}

// Client makes authenticated GraphQL calls to other services on behalf of one
// calling service identity (subject + authorities). It is safe for concurrent use
// and caches the minted service token across calls. Construct one per calling
// service and share it.
type Client struct {
	// http carries Query; mintHTTP carries the service-token mint. WithQueryTimeout
	// adjusts the query's overall and response-header timeouts: a peer whose answer
	// is slow by nature (an inference call) must not stretch the bound on the mint, which goes to
	// user-management and is shared by every Query.
	http        *http.Client
	mintHTTP    *http.Client
	mintURL     string
	secret      string
	subject     string
	authorities []string
	// credentialFile is set for a BOUND subject (auth.IsBoundCaller: an area-bound area or a bound
	// service caller): the client mints at
	// auth.AreaServiceTokenPath with the credential read from this file, and secret is empty — it
	// is never sent, whatever the caller passed.
	credentialFile string
	// refused is set when the subject is a near miss of a bound name (areaBoundNearMiss). Such
	// a client holds neither the secret nor a credential file and never contacts user-management:
	// every token request returns this error.
	refused error

	// group single-flights concurrent mints so a burst of first calls (or a
	// simultaneous refresh) collapses to one round-trip to user-management.
	group singleflight.Group

	mu        sync.RWMutex
	token     string
	expiresAt time.Time
}

// sharedTransport is this package's mint and default-query connection pool, shared
// across Clients. Leaving http.Client.Transport nil would dial through http.DefaultTransport
// instead: the environment's proxy settings would apply to the service-token mint and
// to every bearer-carrying cross-service query, and the pool would be the process-wide
// one, two idle connections per host, shared with code that has nothing to do with
// auth. httptransport states both.
//
// Shared rather than one per Client on purpose. A service constructs several Clients
// (different subjects and authorities) that all mint from the SAME user-management
// endpoint, so one pool is what lets the second Client reuse the first's connection.
// The isolation that matters is from the rest of the process, and that is what this
// gets.
var sharedTransport = httptransport.New()

// Longer queries share a pool per distinct timeout, without changing the transport
// used by mints and default clients. Clone preserves the internal routing and pool
// settings; never mutate a transport that may already be serving requests.
var (
	queryTransportMu sync.Mutex
	queryTransports  = make(map[time.Duration]*http.Transport)
)

func transportForQuery(d time.Duration) *http.Transport {
	if d <= sharedTransport.ResponseHeaderTimeout {
		return sharedTransport
	}
	queryTransportMu.Lock()
	defer queryTransportMu.Unlock()
	if tr := queryTransports[d]; tr != nil {
		return tr
	}
	tr := sharedTransport.Clone()
	tr.ResponseHeaderTimeout = d
	queryTransports[d] = tr
	return tr
}

// refuseRedirect is the redirect policy of every client this package builds: a 3xx is
// answered as it stands and never followed. Both requests carry a credential and both
// are POSTs, and net/http's default policy would re-send a POST body on a 307 or 308 to
// wherever the Location names. For the mint that body travels with the shared service
// secret in a custom header, which net/http does NOT strip on a cross-host hop (it
// strips only Authorization, WWW-Authenticate and Cookie). No in-cluster peer redirects
// a GraphQL POST or a mint, so a 3xx is a misconfiguration to surface, and it does: as a
// StatusError, or the mint's own status error, naming the status.
func refuseRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// New builds a Client that mints tokens carrying subject (the calling service's
// name, for audit) and authorities (the least-privilege capabilities its calls
// need). umCfg locates user-management's mint endpoint; secret is the shared
// service secret (config.ServiceAuthConfiguration.Secret). An empty secret yields
// a Client that fails closed on first use.
//
// 🔴 AN AREA-BOUND SUBJECT NEVER USES THE SHARED SECRET. For a subject in auth.AreaBoundCallers
// the secret argument is DISCARDED, and the client mints at the area-bound endpoint with the
// area's own mounted credential. There is no fallback: against a user-management that does not
// serve that endpoint (a previous release answers 404) the mint fails and the call gets no token,
// rather than retrying the endpoint that would let the caller name any subject and any authority.
//
// A bound SERVICE caller (auth.IsBoundServiceCaller, such as the fleet manager) mints the same way,
// with its own mounted credential. Only the fleet OTA and board-report subjects also support tenant queries.
// NewExplicitToken returns a client that never mints. It sends only a credential its
// caller issued, through QueryWithServiceToken; Query and QueryOnBehalfOfScopedCaller
// fail with ErrServiceToken rather than fall back to a minted token. subject labels
// its metrics and the bound-caller check only.
func NewExplicitToken(subject string) *Client {
	c := New(config.UserManagementConfiguration{}, "", subject, nil)
	c.refused = errors.New("svcclient: this client sends only an explicitly issued credential and never mints")
	return c
}

func New(umCfg config.UserManagementConfiguration, secret, subject string, authorities []string, opts ...Option) *Client {
	c := &Client{
		http:        &http.Client{Timeout: requestTimeout, Transport: sharedTransport, CheckRedirect: refuseRedirect},
		mintHTTP:    &http.Client{Timeout: requestTimeout, Transport: sharedTransport, CheckRedirect: refuseRedirect},
		mintURL:     "http://" + umCfg.InternalAddr() + auth.ServiceTokenPath,
		secret:      secret,
		subject:     subject,
		authorities: authorities,
	}
	if auth.IsBoundCaller(subject) {
		c.secret = ""
		c.mintURL = "http://" + umCfg.InternalAddr() + auth.AreaServiceTokenPath
		c.credentialFile = auth.AreaMintCredentialFile(areaCredentialDir, subject)
	} else if area, near := areaBoundNearMiss(subject); near {
		// Neither path: not the shared one (that would mint the misspelled name with the secret),
		// and not the area-bound one (the credential belongs to the exact name, which is not this).
		c.secret = ""
		c.mintURL = "http://" + umCfg.InternalAddr() + auth.AreaServiceTokenPath
		kind := "area-bound"
		if auth.IsBoundServiceCaller(area) {
			kind = "bound service"
		}
		c.refused = fmt.Errorf("svcclient: subject %q is not the %s caller %q; a misspelled %s subject never mints", subject, kind, area, kind)
	}
	for _, opt := range opts {
		opt(c)
	}
	grant := mintGrantLabel(c.authorities)
	for _, result := range []string{"ok", "error"} {
		serviceTokenGrantMints.WithLabelValues(c.subject, grant, result)
	}
	return c
}

// Option adjusts a Client at construction.
type Option func(*Client)

// WithQueryTimeout bounds each Query round-trip at d instead of the default (10s). It is
// for a peer that does slow work on purpose and enforces its OWN deadline on it: the
// caller has to outwait that deadline, or it cuts the peer off before the peer can say
// what happened. The response-header timeout is raised to at least d as well.
// The mint keeps the default bounds.
//
// A non-positive d panics: http.Client reads a zero Timeout as "no timeout", so
// passing one through would quietly make the call unbounded.
func WithQueryTimeout(d time.Duration) Option {
	if d <= 0 {
		panic(fmt.Sprintf("svcclient: WithQueryTimeout(%v): the timeout must be positive", d))
	}
	return func(c *Client) {
		c.http = &http.Client{Timeout: d, Transport: transportForQuery(d), CheckRedirect: refuseRedirect}
	}
}

// QueryTimeout is the bound on each Query round-trip: the default, or what WithQueryTimeout set.
// It lets a caller's test pin the timeout its call site depends on.
func (c *Client) QueryTimeout() time.Duration { return c.http.Timeout }

// Query executes a GraphQL operation against baseURL (a target service's GraphQL
// endpoint) in the given tenant and decodes the response "data" object into out.
// It obtains a service token (from cache or a fresh mint), sets it as the bearer,
// and passes the tenant in the ServiceTenantHeader. A non-empty GraphQL "errors"
// array is returned as an error.
//
// 🔴 IT REFUSES TO ACT FOR A SCOPED CALLER (ADR-081). The service token it presents
// carries no scope — service tokens never do — so a call made while serving a scoped
// member's request reads the WHOLE tenant on that member's behalf: the confused deputy
// the scope exists to prevent. Refusing by default turns a call site that has not thought
// about scoped callers into a FORBIDDEN (auth.ErrScopeUnsupported) rather than a leak.
// A call site that HAS thought about it calls QueryOnBehalfOfScopedCaller instead.
func (c *Client) Query(ctx context.Context, baseURL, tenant, query string, variables map[string]any, out any) error {
	if _, scoped := auth.ScopeFromContext(ctx); scoped {
		return fmt.Errorf("svcclient: %w (a service call on a scoped member's behalf)", auth.ErrScopeUnsupported)
	}
	return c.query(ctx, baseURL, tenant, query, variables, out, "")
}

// QueryOnBehalfOfScopedCaller is Query for the one call site that has decided, in
// writing, why the answer it is about to receive under the service's own — unscoped —
// identity cannot reach a SCOPED member (ADR-081) beyond their scope: for example, a
// lookup whose result is compared against the member's scope before anything is
// returned or written. For an unscoped caller it is exactly Query.
//
// 🔴 THE PERMISSION IS THE CALL, NOT THE CONTEXT, AND THAT IS THE WHOLE DESIGN. It used to
// be a mark on the context (OnBehalfOfScopedCaller), and a context is inherited by
// everything below the point that marked it: one deliberate lookup opened the door for
// every svcclient call that request made afterwards, including ones written later by
// someone who never saw the decision. A method opens it for exactly the call it names.
func (c *Client) QueryOnBehalfOfScopedCaller(ctx context.Context, baseURL, tenant, query string, variables map[string]any, out any) error {
	return c.query(ctx, baseURL, tenant, query, variables, out, "")
}

// QueryWithServiceToken presents an explicitly issued service credential. An
// empty token is an error so the call cannot fall back to the shared mint.
func (c *Client) QueryWithServiceToken(ctx context.Context, baseURL, tenant, query string, variables map[string]any, out any, token string) error {
	if _, scoped := auth.ScopeFromContext(ctx); scoped {
		return fmt.Errorf("svcclient: %w (a service call on a scoped member's behalf)", auth.ErrScopeUnsupported)
	}
	if strings.TrimSpace(token) == "" {
		return ErrServiceToken
	}
	return c.query(ctx, baseURL, tenant, query, variables, out, token)
}

// query is the call itself, with the scoped-caller decision already made by the caller.
func (c *Client) query(ctx context.Context, baseURL, tenant, query string, variables map[string]any, out any, token string) (err error) {
	defer observeQuery(time.Now(), &err)
	if auth.IsBoundServiceCaller(c.subject) && c.subject != auth.FleetOTACaller && c.subject != auth.BoardReportCaller {
		return fmt.Errorf("%w: %s", ErrNoTenantPlane, c.subject)
	}
	if strings.TrimSpace(tenant) == "" {
		return fmt.Errorf("svcclient: tenant is required")
	}
	if token == "" {
		token, err = c.serviceToken(ctx)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrServiceToken, err)
		}
	}

	body, err := json.Marshal(struct {
		Query     string         `json:"query"`
		Variables map[string]any `json:"variables,omitempty"`
	}{Query: query, Variables: variables})
	if err != nil {
		return fmt.Errorf("svcclient: marshal request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("svcclient: build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set(auth.ServiceTenantHeader, tenant)
	if core.EvidenceWaitFromContext(ctx) {
		req.Header.Set(core.EvidenceWaitHeader, core.EvidenceWaitEnqueue)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("svcclient: call %s: %w", baseURL, err)
	}
	defer resp.Body.Close()

	raw, truncated, err := readCapped(resp.Body)
	if err != nil {
		return fmt.Errorf("svcclient: read response: %w", err)
	}
	// 🔑 STATUS IS DECIDED FIRST, SIZE SECOND. The same capped read feeds this error
	// message, so answering ErrResponseTooLarge ahead of the status check would hide a
	// peer's 500 behind a complaint about how long its error page was. A large error
	// page is a peer that is failing, not a caller that is asking for too much.
	if resp.StatusCode != http.StatusOK {
		return &StatusError{URL: baseURL, Status: resp.StatusCode, Body: strings.TrimSpace(string(raw))}
	}
	if truncated {
		responsesTruncated.WithLabelValues(baseURL).Inc()
		return fmt.Errorf("%w: %s returned more than %d bytes; the caller must page this query",
			ErrResponseTooLarge, baseURL, MaxResponseBytes)
	}

	var envelope struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Message    string `json:"message"`
			Extensions struct {
				Code              string `json:"code"`
				RetryAfterSeconds int    `json:"retryAfterSeconds"`
			} `json:"extensions"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return fmt.Errorf("svcclient: decode response: %w", err)
	}
	if len(envelope.Errors) > 0 {
		gqlErr := &GraphQLError{URL: baseURL, Messages: make([]string, 0, len(envelope.Errors))}
		for _, e := range envelope.Errors {
			gqlErr.Messages = append(gqlErr.Messages, e.Message)
			gqlErr.RetryAfterSeconds = max(gqlErr.RetryAfterSeconds, e.Extensions.RetryAfterSeconds)
			if e.Extensions.Code != "" {
				gqlErr.Codes = append(gqlErr.Codes, e.Extensions.Code)
			}
		}
		return gqlErr
	}
	if out != nil && len(envelope.Data) > 0 {
		if err := json.Unmarshal(envelope.Data, out); err != nil {
			return fmt.Errorf("svcclient: decode data: %w", err)
		}
	}
	return nil
}

// mintStatusError is the token endpoint answering with a status other than 200. It reads exactly
// as it always did ("svcclient: mint returned 503: ...") and unwraps to a StatusError.
type mintStatusError struct {
	Status int
	Body   string
}

func (e *mintStatusError) Error() string {
	return fmt.Sprintf("svcclient: mint returned %d: %s", e.Status, e.Body)
}

func (e *mintStatusError) Unwrap() error { return &StatusError{Status: e.Status, Body: e.Body} }

// StatusError is Query's answer when the target returned an HTTP status other than 200: the peer
// was reached and said it could not serve the request. Its text is the one this error always had.
type StatusError struct {
	URL    string
	Status int
	Body   string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("svcclient: %s returned %d: %s", e.URL, e.Status, e.Body)
}

// GraphQLError is Query's answer when the target served a GraphQL response carrying a
// non-empty "errors" array: the peer was reached and answered, and the answer was a
// refusal. Codes holds each error's extensions.code where it set one, which is how a
// caller tells one refusal from another without matching message text — governance
// reads it to tell "no such tenant" from "could not ask".
type GraphQLError struct {
	URL      string
	Messages []string
	Codes    []string
	// RetryAfterSeconds is the longest retry hint supplied by the peer, or zero if absent.
	RetryAfterSeconds int
}

func (e *GraphQLError) Error() string {
	return fmt.Sprintf("svcclient: %s: %s", e.URL, strings.Join(e.Messages, "; "))
}

type cachedTokenOnlyKey struct{}

// WithCachedTokenOnly restricts service calls to tokens already usable from cache.
// Background workers can use it to avoid starting a mint that would outlive their context.
func WithCachedTokenOnly(ctx context.Context) context.Context {
	return context.WithValue(ctx, cachedTokenOnlyKey{}, true)
}

// CachedToken is the service token currently usable from cache, or "" when there
// is none. It never mints and never blocks.
func (c *Client) CachedToken() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.token != "" && time.Now().Before(c.expiresAt.Add(-refreshSkew)) {
		return c.token
	}
	return ""
}

// Warm mints or renews the service token if the cached one is not usable.
func (c *Client) Warm(ctx context.Context) error {
	_, err := c.serviceToken(ctx)
	return err
}

// serviceToken returns a valid cached token, or mints a fresh one. A still-valid
// cached token is served under a read lock without ever blocking on a refresh; only
// when the cache is empty or within refreshSkew of expiry does it mint. The mint is
// single-flighted (one round-trip for a concurrent burst) and the wait is
// context-aware, so a caller whose deadline elapses returns promptly instead of
// blocking on a lock. The mint itself runs on a detached context so one caller
// cancelling does not abort a refresh shared by others (its own timeout bounds it).
// WithCachedTokenOnly makes a cache miss return immediately.
func (c *Client) serviceToken(ctx context.Context) (string, error) {
	c.mu.RLock()
	tok, exp := c.token, c.expiresAt
	c.mu.RUnlock()
	if tok != "" && time.Now().Before(exp.Add(-refreshSkew)) {
		return tok, nil
	}
	if c.refused != nil {
		return "", c.refused
	}
	if c.credentialFile == "" && c.secret == "" {
		return "", fmt.Errorf("svcclient: service-to-service auth is not configured (empty service secret)")
	}
	if cachedOnly, _ := ctx.Value(cachedTokenOnlyKey{}).(bool); cachedOnly {
		return "", errors.New("svcclient: no current cached service token")
	}

	ch := c.group.DoChan("mint", func() (any, error) {
		minted, expiresAt, err := c.mint(context.Background())
		result := "ok"
		if err != nil {
			result = "error"
		}
		serviceTokenMints.WithLabelValues(result).Inc()
		serviceTokenGrantMints.WithLabelValues(c.subject, mintGrantLabel(c.authorities), result).Inc()
		if err != nil {
			return "", err
		}
		c.mu.Lock()
		c.token, c.expiresAt = minted, expiresAt
		c.mu.Unlock()
		return minted, nil
	})
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return "", res.Err
		}
		return res.Val.(string), nil
	}
}

// mint exchanges the shared secret for a fresh service token at user-management's
// mint endpoint. It returns the token and its expiry; the caller stores them.
func (c *Client) mint(ctx context.Context) (string, time.Time, error) {
	started := time.Now()
	defer func() { mintDuration.Observe(time.Since(started).Seconds()) }()
	var (
		body                []byte
		err                 error
		header, credentials string
	)
	if c.credentialFile != "" {
		if credentials, err = readAreaCredential(c.credentialFile); err != nil {
			return "", time.Time{}, err
		}
		header = auth.AreaCredentialHeader
		body, err = json.Marshal(auth.AreaServiceTokenRequest{Authorities: c.authorities})
	} else {
		header, credentials = auth.ServiceSecretHeader, c.secret
		body, err = json.Marshal(auth.ServiceTokenRequest{Subject: c.subject, Authorities: c.authorities})
	}
	if err != nil {
		return "", time.Time{}, fmt.Errorf("svcclient: marshal mint request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.mintURL, bytes.NewReader(body))
	if err != nil {
		return "", time.Time{}, fmt.Errorf("svcclient: build mint request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(header, credentials)
	// Every mint goes out on a connection of its own, closed once the answer is read. A pooled one
	// stays pinned to whichever user-management pod first answered it: during a rolling upgrade that
	// can be a previous-release pod with no credential for the area, which answers 503 for as long as
	// it lives, and a retry every few seconds keeps the connection from ever going idle long enough
	// to be dropped, so the client would never reach the upgraded pods beside it. A mint is rare (once
	// per token lifetime, or once per retry while refused), so the extra dial costs nothing that matters.
	req.Close = true

	resp, err := c.mintHTTP.Do(req)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("svcclient: mint token: %w", err)
	}
	defer resp.Body.Close()
	// A token response is a few hundred bytes, so the cap is not a paging question here
	// — but it is read through the same helper so the two paths cannot diverge, and so
	// a mint endpoint that starts answering with something enormous says what happened.
	raw, truncated, err := readCapped(resp.Body)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("svcclient: read mint response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		// Typed, with the same text, so a 503 or 429 from the mint endpoint is recognised as an
		// outage by IsUnavailable the way one from the target is.
		return "", time.Time{}, &mintStatusError{Status: resp.StatusCode, Body: strings.TrimSpace(string(raw))}
	}
	if truncated {
		responsesTruncated.WithLabelValues(c.mintURL).Inc()
		return "", time.Time{}, fmt.Errorf("%w: the mint endpoint returned more than %d bytes",
			ErrResponseTooLarge, MaxResponseBytes)
	}
	var minted auth.ServiceTokenResponse
	if err := json.Unmarshal(raw, &minted); err != nil {
		return "", time.Time{}, fmt.Errorf("svcclient: decode mint response: %w", err)
	}
	if minted.Token == "" {
		return "", time.Time{}, fmt.Errorf("svcclient: mint returned an empty token")
	}
	return minted.Token, time.Unix(minted.ExpiresAt, 0), nil
}
