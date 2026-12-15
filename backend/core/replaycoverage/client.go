// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package replaycoverage

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	randv2 "math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/readingquota"
	"github.com/rs/zerolog/log"
)

// Environment of a route owner's workload. Both are unset until replay activation provisions them;
// the identity directory is a dedicated mount, never a key in a shared configuration document.
const (
	EnvEndpoint    = "DC_REPLAY_COVERAGE_ENDPOINT"
	EnvIdentityDir = "DC_REPLAY_COVERAGE_IDENTITY_DIR"
	// EnvPodUID names the replica (Replica.Name) when it is set: the chart passes the pod's UID
	// (downward API), which, unlike a hostname, two live pods never share (hostNetwork, a pinned
	// hostname) and a restarted container keeps. The hostname is the fallback.
	EnvPodUID = "DC_POD_UID"
)

const (
	attemptTimeout = serverDeadline + time.Second
	retryFloor     = 100 * time.Millisecond
	retryCeiling   = 2 * time.Second
)

// Client is a route owner's handle on the coverage ledger.
//
// HOW AN OWNER USES IT. Every method is a "before" call: the owner calls it, and makes the route
// change only when it returns nil. Any error means the ledger has not confirmed the invalidation,
// and the owner must NOT make the change; it reports the failure to whatever asked for the change
// (an API caller gets an error, a reconciler requeues), so the route stays as it was and its proof
// stays valid. There is no path on which an error lets the change through.
//
// Blocking and retrying. A call retries an unavailable ledger (unreachable, busy, failed, or an
// older event-management that does not serve the path) with capped, jittered backoff until it
// succeeds or ctx ends; ctx must carry a deadline (ErrNoDeadline otherwise), which is how the owner
// chooses how long a route change may wait. Retrying is safe because every operation is
// idempotent in effect: a repeat after a lost reply drops the same proofs again and declares the
// same route. ErrPermission, ErrTenantGone and ErrInvalidRoute are answers, not outages, and are
// returned at once.
//
// The owner is fixed by the mounted certificate (Owner). Routes passed in must name it, and the
// server takes the owner from the certificate, never from the request.
type Client struct {
	endpoint string
	dir      string
	instance string
	owner    Owner
	replica  Replica

	// Census and Depart for one tenant run one at a time, and once this replica has departed a
	// tenant it takes no further census for it. Otherwise a renewal racing the departure (in
	// flight, or retrying an unavailable ledger) lands after it and the ledger holds the departed
	// process again: its lease lapses and it blocks its owner's coverage until the quarantine.
	mu       sync.Mutex
	gates    map[string]chan struct{}
	departed map[string]bool
	// censused is when each tenant's census last succeeded, by this process's clock.
	censused map[string]time.Time
}

// ErrDeparted refuses a census for a tenant this replica has already departed.
var ErrDeparted = errors.New("replay coverage: this replica has departed the tenant")

// LoadActivatedClient is how an owner loads its client at startup. It returns nil (and the owner
// calls nothing) while failed-event replay is locked off, whatever the environment says; once
// replay is activated it is LoadClient.
func LoadActivatedClient(instance string) (*Client, error) {
	if err := readingquota.RequireReplayActivation(); err != nil {
		if os.Getenv(EnvEndpoint) != "" || os.Getenv(EnvIdentityDir) != "" {
			log.Info().Msg("Ignoring replay coverage settings until failed-event replay is activated")
		}
		return nil, nil
	}
	return LoadClient(instance)
}

// LoadClient reads the endpoint and identity mount from the environment. Both unset returns nil;
// one without the other, or a mount that does not hold a coverage identity of this instance, is
// an error, so a half-provisioned owner fails at startup rather than at its first route change.
func LoadClient(instance string) (*Client, error) {
	endpoint, dir := os.Getenv(EnvEndpoint), os.Getenv(EnvIdentityDir)
	if endpoint == "" && dir == "" {
		return nil, nil
	}
	if endpoint == "" || dir == "" {
		return nil, errors.New("replay coverage requires an endpoint and a mounted owner identity")
	}
	return NewClient(endpoint, dir, instance)
}

// NewClient builds a client from an https endpoint (scheme, host and port only) and an identity
// directory holding tls.crt, tls.key and ledger-ca.crt. The mount is read again on every call, so
// a rotated identity is used at once; a rotation that names another owner or instance is refused.
func NewClient(endpoint, dir, instance string) (*Client, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" ||
		dir == "" || instance == "" {
		return nil, errors.New("invalid replay coverage endpoint, identity directory or instance")
	}
	replica, err := thisReplica()
	if err != nil {
		return nil, err
	}
	c := &Client{endpoint: "https://" + u.Host, dir: dir, instance: instance, replica: replica}
	_, _, owner, err := c.load(time.Now())
	if err != nil {
		return nil, err
	}
	c.owner = owner
	return c, nil
}

// Owner is the route owner this client authenticates as.
func (c *Client) Owner() Owner { return c.owner }

// Replica is the replica this client's census and departure speak for: this process. A process
// builds one client, at startup.
func (c *Client) Replica() Replica { return c.replica }

// lastIncarnation keeps the incarnations this process hands out strictly increasing, whatever
// the clock's resolution.
var lastIncarnation atomic.Int64

// thisReplica names this process: the pod's UID (EnvPodUID) or else its hostname, and the time
// the client was built.
func thisReplica() (Replica, error) {
	name := os.Getenv(EnvPodUID)
	if name == "" {
		host, err := os.Hostname()
		if err != nil {
			return Replica{}, fmt.Errorf("replay coverage: this replica has no name: %w", err)
		}
		name = host
	}
	incarnation := time.Now().UnixNano()
	for {
		last := lastIncarnation.Load()
		incarnation = max(incarnation, last+1)
		if lastIncarnation.CompareAndSwap(last, incarnation) {
			break
		}
	}
	replica := Replica{Name: name, Incarnation: incarnation}
	if err := replica.Validate(); err != nil {
		return Replica{}, err
	}
	return replica, nil
}

func (c *Client) load(now time.Time) (tls.Certificate, *x509.CertPool, Owner, error) {
	// A mount that cannot be read now (mid-rotation, say) is an outage: the call retries it.
	identity, err := tls.LoadX509KeyPair(filepath.Join(c.dir, CertFile), filepath.Join(c.dir, KeyFile))
	if err != nil {
		return tls.Certificate{}, nil, "", fmt.Errorf("%w: identity: %w", ErrUnavailable, err)
	}
	leaf, err := x509.ParseCertificate(identity.Certificate[0])
	if err != nil {
		return tls.Certificate{}, nil, "", fmt.Errorf("%w: identity: %w", ErrUnavailable, err)
	}
	owner, ok := ownerFromIdentity(leaf, c.instance)
	if !ok || (c.owner != "" && owner != c.owner) {
		return tls.Certificate{}, nil, "", ErrPermission
	}
	// The right identity outside its validity is a rotation not yet landed (an expired leaf
	// awaiting its replacement, or a replacement mounted a moment early): an outage the call
	// retries until its deadline, never a refusal.
	if !withinValidity(leaf, now) {
		return tls.Certificate{}, nil, "", fmt.Errorf("%w: identity is outside its validity (%s to %s)",
			ErrUnavailable, leaf.NotBefore.UTC().Format(time.RFC3339), leaf.NotAfter.UTC().Format(time.RFC3339))
	}
	roots, err := loadPool(filepath.Join(c.dir, LedgerCAFile))
	if err != nil {
		return tls.Certificate{}, nil, "", fmt.Errorf("%w: ledger trust: %w", ErrUnavailable, err)
	}
	return identity, roots, owner, nil
}

func (c *Client) checkRoute(route Route) error {
	if route.Owner != c.owner {
		return fmt.Errorf("%w: %s cannot act for %s", ErrPermission, c.owner, route.Owner)
	}
	return route.Validate()
}

// InvalidateRoute declares route as it will be after a change to the route, its class or its
// credential binding, and drops its proof. Call it BEFORE the change.
//
// The declaration stays PENDING for every replica of the owner until each replica's census lists
// the route exactly so, Binding included (a rebind must name the new binding, or a census taken
// before it would confirm it); a census taken before the replica applied the change cannot take it back.
// So if the change fails after this returned nil, call InvalidateRoute again with the route as it
// remains (or RetireRoute, for a route that was never added): otherwise the pending declaration
// stays, and the stricter of it and what the census lists holds the tenant's coverage.
func (c *Client) InvalidateRoute(ctx context.Context, tenant string, route Route) (int64, error) {
	if err := c.checkRoute(route); err != nil {
		return 0, err
	}
	return c.call(ctx, PathInvalidateRoute, tenant, InvalidateRouteRequest{Tenant: tenant, Route: wireRoute(route)})
}

// RetireRoute removes a route and its proof. Call it BEFORE the route is removed.
func (c *Client) RetireRoute(ctx context.Context, tenant, key string) (int64, error) {
	if err := ValidateKey(key); err != nil {
		return 0, err
	}
	return c.call(ctx, PathRetireRoute, tenant, RetireRouteRequest{Tenant: tenant, Key: key})
}

// InvalidateStream drops every proof on stream. Call it BEFORE the stream is recreated or its
// generation otherwise changes.
func (c *Client) InvalidateStream(ctx context.Context, tenant, stream string) (int64, error) {
	if err := ValidateKey(stream); err != nil {
		return 0, err
	}
	return c.call(ctx, PathInvalidateStream, tenant, InvalidateStreamRequest{Tenant: tenant, Stream: stream})
}

// Census restates the complete route set THIS REPLICA serves for the tenant: at startup, before
// it serves anything, and again at least every RenewEvery to renew its lease (ReplicaLease). The
// owner's inventory is the union of its replicas' sets, so a census never retires a route another
// replica still declares; an empty set declares nothing for this replica.
//
// A replica whose census for a tenant has LAPSED (Lapsed) cannot know what the ledger holds for
// it: once a replica has been unheard for ReplicaQuarantine, the ledger forgets it and the routes
// only it declared, though it may still be serving them. So while a tenant has lapsed, the
// replica reports that tenant's coverage blocked (it attests nothing for it, and says so in its
// health and metrics, for an operator to act on well inside the quarantine). It never drops the
// tenant's ingest over it.
func (c *Client) Census(ctx context.Context, tenant string, routes []Route) (int64, error) {
	if len(routes) > MaxCensusRoutes {
		return 0, fmt.Errorf("%w: a census lists at most %d routes", ErrInvalidRoute, MaxCensusRoutes)
	}
	wire := make([]WireRoute, 0, len(routes))
	for _, route := range routes {
		if err := c.checkRoute(route); err != nil {
			return 0, err
		}
		wire = append(wire, wireRoute(route))
	}
	release, err := c.hold(ctx, tenant, false)
	if err != nil {
		return 0, err
	}
	defer release()
	if c.hasDeparted(tenant) {
		return 0, ErrDeparted
	}
	started := time.Now()
	revision, err := c.call(ctx, PathCensus, tenant, CensusRequest{Tenant: tenant, Replica: c.replica.Name,
		Incarnation: c.replica.Incarnation, Routes: wire})
	if err == nil {
		c.mu.Lock()
		if c.censused == nil {
			c.censused = map[string]time.Time{}
		}
		// The lease runs from the ledger's commit, which is after the call started.
		c.censused[tenant] = started
		c.mu.Unlock()
	}
	return revision, err
}

// LastCensus is when this replica's last successful census for tenant began (zero if none).
func (c *Client) LastCensus(tenant string) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.censused[tenant]
}

// Lapsed reports whether this replica's lease for tenant may have run out by now: it has no
// successful census for the tenant, or the last one began ReplicaLease or more ago. See Census
// for what a replica does while a tenant has lapsed.
func (c *Client) Lapsed(tenant string, now time.Time) bool {
	last := c.LastCensus(tenant)
	return last.IsZero() || !now.Before(last.Add(ReplicaLease))
}

// Depart withdraws this replica's census for the tenant. Call it only AFTER the replica has
// stopped serving every route it declared (at shutdown, once its sources are stopped): the routes
// no other replica declares leave the inventory with it. A replica that never departs is held
// until its lease runs out, and then blocks its owner's coverage (see ReplicaLease).
// Once Depart has been called for a tenant, Census for it returns ErrDeparted, whether or not the
// departure was confirmed: the replica has stopped serving, so no later census can be true.
func (c *Client) Depart(ctx context.Context, tenant string) (int64, error) {
	release, err := c.hold(ctx, tenant, true)
	if err != nil {
		return 0, err
	}
	defer release()
	return c.call(ctx, PathDepart, tenant, DepartRequest{Tenant: tenant, Replica: c.replica.Name,
		Incarnation: c.replica.Incarnation})
}

// hold waits for the tenant's census/depart turn, until ctx ends.
func (c *Client) hold(ctx context.Context, tenant string, departing bool) (func(), error) {
	if err := core.ValidateToken(tenant); err != nil {
		return nil, fmt.Errorf("%w: tenant: %w", ErrInvalidRoute, err)
	}
	if _, ok := ctx.Deadline(); !ok {
		return nil, ErrNoDeadline
	}
	c.mu.Lock()
	// Stop future renewals even if the wait for an in-flight census times out.
	if departing {
		if c.departed == nil {
			c.departed = map[string]bool{}
		}
		c.departed[tenant] = true
	}
	if c.gates == nil {
		c.gates = map[string]chan struct{}{}
	}
	gate := c.gates[tenant]
	if gate == nil {
		gate = make(chan struct{}, 1)
		c.gates[tenant] = gate
	}
	c.mu.Unlock()
	select {
	case gate <- struct{}{}:
		return func() { <-gate }, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, ctx.Err())
	}
}

func (c *Client) hasDeparted(tenant string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.departed[tenant]
}

func (c *Client) call(ctx context.Context, path, tenant string, body any) (int64, error) {
	if err := core.ValidateToken(tenant); err != nil {
		return 0, fmt.Errorf("%w: tenant: %w", ErrInvalidRoute, err)
	}
	if _, ok := ctx.Deadline(); !ok {
		return 0, ErrNoDeadline
	}
	data, err := json.Marshal(body)
	if err != nil {
		return 0, err
	}
	if limit := requestLimit(path); int64(len(data)) > limit {
		return 0, fmt.Errorf("%w: the request encodes to %d bytes, more than the ledger accepts (%d)", ErrInvalidRoute, len(data), limit)
	}
	wait := retryFloor
	for {
		revision, err := c.attempt(ctx, path, data)
		if !errors.Is(err, ErrUnavailable) {
			return revision, err
		}
		jittered := wait/2 + randv2.N(wait/2+1)
		timer := time.NewTimer(jittered)
		select {
		case <-ctx.Done():
			timer.Stop()
			return 0, fmt.Errorf("%w: %w (last: %w)", ErrUnavailable, ctx.Err(), err)
		case <-timer.C:
		}
		wait = min(2*wait, retryCeiling)
	}
}

func (c *Client) attempt(ctx context.Context, path string, data []byte) (int64, error) {
	if ctx.Err() != nil {
		return 0, fmt.Errorf("%w: %w", ErrUnavailable, ctx.Err())
	}
	identity, roots, _, err := c.load(time.Now())
	if err != nil {
		return 0, err
	}
	ctx, cancel := context.WithTimeout(ctx, attemptTimeout)
	defer cancel()
	transport := &http.Transport{
		TLSClientConfig: &tls.Config{Certificates: []tls.Certificate{identity}, RootCAs: roots,
			MinVersion: tls.VersionTLS13},
		DisableKeepAlives: true, MaxResponseHeaderBytes: maxReplyBytes,
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint+path, bytes.NewReader(data))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	reply, err := client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	defer reply.Body.Close()
	switch reply.StatusCode {
	case http.StatusOK:
		var out Reply
		dec := json.NewDecoder(io.LimitReader(reply.Body, maxReplyBytes))
		dec.DisallowUnknownFields()
		if dec.Decode(&out) != nil || out.Revision <= 0 {
			return 0, fmt.Errorf("%w: malformed reply", ErrUnavailable)
		}
		return out.Revision, nil
	case http.StatusBadRequest:
		return 0, fmt.Errorf("%w: refused by the ledger", ErrInvalidRoute)
	case http.StatusForbidden:
		return 0, ErrPermission
	case http.StatusGone:
		return 0, ErrTenantGone
	default:
		return 0, fmt.Errorf("%w: status %d", ErrUnavailable, reply.StatusCode)
	}
}
