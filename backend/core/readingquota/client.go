// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package readingquota

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	randv2 "math/rand/v2"
	"net/http"
	"net/url"
	"sync"
	"sync/atomic"
	"time"
)

// LeaseTTL is measured from before issuance, giving the ledger its failover hold.
const LeaseTTL = 5 * time.Second

const attemptTimeout = time.Second

type Client struct {
	endpoint    string
	source      Source
	incarnation string
	registered  atomic.Bool
	expires     time.Time
	http        *http.Client
	admitted    chan struct{}
	active      chan struct{}
}

// NewClient owns a transport and bounds requests in flight and waiting.
func NewClient(endpoint, instance string, identity tls.Certificate, roots *x509.CertPool, concurrent, queued int) (*Client, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" ||
		len(identity.Certificate) == 0 || identity.PrivateKey == nil || roots == nil ||
		concurrent < 1 || concurrent > 64 || queued < 0 || queued > 64 {
		return nil, errors.New("invalid reading quota control endpoint, credentials or bounds")
	}
	cert, err := x509.ParseCertificate(identity.Certificate[0])
	if err != nil {
		return nil, err
	}
	source, ok := certificateSource(cert, instance)
	if !ok {
		return nil, ErrPermission
	}
	transport := &http.Transport{
		TLSClientConfig: &tls.Config{Certificates: []tls.Certificate{identity}, RootCAs: roots,
			MinVersion: tls.VersionTLS13},
		MaxConnsPerHost: concurrent, MaxIdleConns: concurrent, MaxIdleConnsPerHost: concurrent,
		IdleConnTimeout: 30 * time.Second, MaxResponseHeaderBytes: maxControlBytes,
	}
	return &Client{
		endpoint: "https://" + u.Host, source: source, incarnation: newIncarnation(), expires: cert.NotAfter,
		http: &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}},
		admitted: make(chan struct{}, concurrent+queued), active: make(chan struct{}, concurrent),
	}, nil
}

func newIncarnation() string { return rand.Text() }

func (c *Client) Source() Source {
	source := c.source
	source.Incarnation = c.incarnation
	return source
}

func (c *Client) CloseIdleConnections() { c.http.CloseIdleConnections() }

func (c *Client) register(ctx context.Context) error {
	if c.registered.Load() {
		return nil
	}
	if err := c.call(ctx, "/register", nil, nil); err != nil {
		return err
	}
	c.registered.Store(true)
	return nil
}

func (c *Client) Probe(ctx context.Context) error {
	_, err := c.probe(ctx)
	return err
}

func (c *Client) probe(ctx context.Context) (Policy, error) {
	var policy Policy
	if err := c.register(ctx); err != nil {
		return policy, err
	}
	if err := c.call(ctx, "/probe", nil, &policy); err != nil {
		return policy, err
	}
	if policy.Generation == 0 || policy.Burst < 0 {
		return policy, ErrUnavailable
	}
	return policy, nil
}

func (c *Client) Reserve(ctx context.Context, tokens int64) (*Reservation, error) {
	return c.reserve(ctx, tokens, tokens)
}

func (c *Client) reserve(ctx context.Context, tokens, minimum int64) (*Reservation, error) {
	if minimum < 1 || minimum > tokens || tokens > MaxGrant {
		return nil, errors.New("invalid reading quota grant size")
	}
	ctx, cancel := context.WithTimeout(ctx, LeaseTTL)
	defer cancel()
	deadline, _ := ctx.Deadline()
	if c.expires.Before(deadline) {
		deadline = c.expires
	}
	if err := c.register(ctx); err != nil {
		return nil, err
	}
	req := Issue{RequestID: rand.Text(), Tokens: tokens, MinTokens: minimum}
	var grant Grant
	if err := c.call(ctx, "/issue", req, &grant); err != nil {
		return nil, err
	}
	if !grant.Open || !validID(grant.ID) || grant.RequestID != req.RequestID ||
		grant.Generation == 0 || grant.Generation > 1<<63-1 || grant.Tokens < minimum ||
		grant.Tokens > req.Tokens || grant.Tokens > int64(grant.Burst) {
		return nil, ErrStale
	}
	return &Reservation{client: c, grant: grant, deadline: deadline, state: new(reservationState)}, nil
}

func (c *Client) call(ctx context.Context, path string, body, result any) error {
	ctx, cancel := context.WithTimeout(ctx, 2*attemptTimeout)
	defer cancel()
	select {
	case c.admitted <- struct{}{}:
		defer func() { <-c.admitted }()
	default:
		return ErrBusy
	}
	select {
	case c.active <- struct{}{}:
		defer func() { <-c.active }()
	case <-ctx.Done():
		return ctx.Err()
	}
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	for attempt := range 2 {
		err = c.attempt(ctx, path, data, result)
		if attempt == 1 || !errors.Is(err, ErrUnavailable) {
			break
		}
		timer := time.NewTimer(25*time.Millisecond + randv2.N(25*time.Millisecond))
		select {
		case <-ctx.Done():
			timer.Stop()
			return err
		case <-timer.C:
		}
	}
	return err
}

func (c *Client) attempt(ctx context.Context, path string, data []byte, result any) error {
	ctx, cancel := context.WithTimeout(ctx, attemptTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint+path, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(incarnationHeader, c.incarnation)
	reply, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	defer reply.Body.Close()
	switch reply.StatusCode {
	case http.StatusOK:
		if result == nil || json.NewDecoder(io.LimitReader(reply.Body, maxControlBytes)).Decode(result) != nil {
			return ErrUnavailable
		}
		return nil
	case http.StatusNoContent:
		if result != nil {
			return ErrUnavailable
		}
		return nil
	case http.StatusForbidden:
		c.registered.Store(false)
		return ErrPermission
	case http.StatusConflict:
		return ErrStale
	case http.StatusTooManyRequests:
		return ErrExhausted
	case http.StatusRequestEntityTooLarge:
		return ErrOversize
	case http.StatusServiceUnavailable:
		return ErrBusy
	default:
		return ErrUnavailable
	}
}

// Reservation never makes an RPC on the publish path.
type Reservation struct {
	client   *Client
	grant    Grant
	deadline time.Time
	state    *reservationState
}

type reservationState struct {
	mu      sync.Mutex
	spent   int64
	stopped bool
}

func (r *Reservation) available(now time.Time) int {
	r.state.mu.Lock()
	defer r.state.mu.Unlock()
	if r.state.stopped || !now.Before(r.deadline) {
		return 0
	}
	return int(r.grant.Tokens - r.state.spent)
}

func (r *Reservation) used(now time.Time) bool {
	available := r.available(now)
	return available > 0 && available < int(r.grant.Tokens)
}

func (r *Reservation) Spend(tenant, scope string, tokens int) bool {
	return r.spendAt(time.Now(), tenant, scope, tokens)
}

func (r *Reservation) spendAt(now time.Time, tenant, scope string, tokens int) bool {
	if r == nil || r.state == nil || tenant != r.client.source.Tenant || scope != r.client.source.Scope || tokens < 1 {
		return false
	}
	r.state.mu.Lock()
	defer r.state.mu.Unlock()
	if r.state.stopped || !now.Before(r.deadline) || int64(tokens) > r.grant.Tokens-r.state.spent {
		return false
	}
	r.state.spent += int64(tokens)
	return true
}

// Close stops spending before sending an idempotent close.
func (r *Reservation) Close(ctx context.Context) error {
	if r == nil || r.state == nil {
		return ErrUnavailable
	}
	r.state.mu.Lock()
	r.state.stopped = true
	req := Close{ID: r.grant.ID, Spent: r.state.spent, Generation: r.grant.Generation}
	r.state.mu.Unlock()
	return r.client.call(ctx, "/close", req, nil)
}
