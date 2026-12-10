// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package umstanding is the production commitpoint.Standing: it asks the provider's own
// user-management, on its admin plane, whether the sign-ins behind recorded approvals still
// stand (identitySessionStanding), under the fleet manager's service token.
//
// Every answer it cannot vouch for is an error, which the commit point refuses as
// authority-unavailable, never read as "stands": a token that cannot be had, a call that does
// not finish inside its bound or the caller's deadline, a status other than 200, a response over
// the read cap, a GraphQL error, and an answer that does not name each pair asked about exactly
// once, or names one not asked about, or is not well formed (a field given twice included, and a
// malformed sid answered as qualifying). A session from another issuer is refused before
// anything is sent, since this user-management cannot answer for it. The endpoint is https only.
//
// A session stands only when user-management says the sign-in qualifies AND the incarnation it
// returns is the one recorded on the session: an identity re-created under the same sign-in
// name, reset, disabled or signed out everywhere answers under another incarnation, or not at
// all.
//
// Nothing is cached and nothing is retried, by this client or by net/http: each call reads user-management at the moment of
// asking, which is what lets the commit point act on an answer for a fixed time after it asked.
// The token source owns any token caching. Unserved: nothing constructs this yet; the fleet
// manager's token is not minted anywhere in this release.
package umstanding

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/httptransport"

	"github.com/devicechain-io/dc-fleet/commitpoint"
)

const (
	// pairsPerRequest is the most pairs identitySessionStanding answers in one request.
	pairsPerRequest = 10
	// maxSessions bounds one SessionStanding call, so one call is at most a few requests.
	maxSessions = 100
	// maxResponseBytes caps a response read. Ten pairs answer in well under 4 KiB.
	maxResponseBytes = 64 << 10
	// defaultTimeout bounds a whole SessionStanding call, every request in it included.
	defaultTimeout = 5 * time.Second
)

// ErrUnavailable marks every answer this client refuses to vouch for.
var ErrUnavailable = errors.New("umstanding: session standing unavailable")

// TokenSource returns the fleet manager's service token for the admin plane.
type TokenSource func(ctx context.Context) (string, error)

// Client asks one user-management about sign-ins it issued. It is safe for concurrent use.
type Client struct {
	endpoint string
	issuer   string
	token    TokenSource
	http     *http.Client
	timeout  time.Duration
	roots    *x509.CertPool
	now      func() time.Time
}

var _ commitpoint.Standing = (*Client)(nil)

// transport is this package's connection pool: no proxy, and shared by every Client that
// trusts the system roots.
var transport = httptransport.New()

// Option adjusts a Client at construction.
type Option func(*Client)

// WithTimeout bounds each SessionStanding call at d instead of five seconds. The caller's own
// deadline still applies when it is earlier.
func WithTimeout(d time.Duration) Option {
	return func(c *Client) { c.timeout = d }
}

// WithRootCAs trusts roots, instead of the system's, for the admin plane's certificate.
func WithRootCAs(roots *x509.CertPool) Option {
	return func(c *Client) { c.roots = roots }
}

// New returns a Client for the admin plane at endpoint (user-management's /admin/graphql URL)
// of the user-management whose identity tokens carry issuer. issuer is the provider's issuer,
// the same one the Committer the client serves is bound to: a session of any other issuer is
// refused, never asked about. endpoint must be https: the request carries the fleet manager's
// token, and an answer read over plain HTTP could be one replayed from before a sign-out.
func New(endpoint, issuer string, token TokenSource, opts ...Option) (*Client, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return nil, fmt.Errorf("umstanding: the admin plane endpoint must be an absolute https URL")
	}
	if issuer == "" || token == nil {
		return nil, fmt.Errorf("umstanding: an issuer and a token source are required")
	}
	c := &Client{endpoint: endpoint, issuer: issuer, token: token, timeout: defaultTimeout, now: time.Now}
	for _, opt := range opts {
		opt(c)
	}
	if c.timeout <= 0 {
		return nil, fmt.Errorf("umstanding: the timeout must be positive")
	}
	// The call's context bounds every request. A redirect is answered as it stands, never
	// followed: the request carries the token.
	rt := transport
	if c.roots != nil {
		rt = transport.Clone()
		rt.TLSClientConfig = &tls.Config{RootCAs: c.roots, MinVersion: tls.VersionTLS12}
	}
	c.http = &http.Client{Transport: rt,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return c, nil
}

// canonicalSid is the only sid form user-management lets qualify.
var canonicalSid = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// pair is what identitySessionStanding is asked about and answers by.
type pair struct {
	Principal string `json:"principal"`
	Sid       string `json:"sid"`
}

// SessionStanding answers, for each session, whether it still stands. It returns an error,
// and no answer, for anything it cannot vouch for.
func (c *Client) SessionStanding(ctx context.Context, sessions []commitpoint.Session) ([]commitpoint.SessionStanding, error) {
	if len(sessions) == 0 {
		return nil, nil
	}
	if len(sessions) > maxSessions {
		return nil, fmt.Errorf("%w: %d sessions asked about, at most %d", ErrUnavailable, len(sessions), maxSessions)
	}
	var pairs []pair
	seen := map[pair]bool{}
	for _, s := range sessions {
		if s.Issuer != c.issuer {
			return nil, fmt.Errorf("%w: a session of another issuer", ErrUnavailable)
		}
		if s.Subject == "" {
			return nil, fmt.Errorf("%w: a session without a subject", ErrUnavailable)
		}
		p := pair{Principal: s.Subject, Sid: s.Sid}
		if !seen[p] {
			seen[p] = true
			pairs = append(pairs, p)
		}
	}

	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	answers := make(map[pair]answer, len(pairs))
	for start := 0; start < len(pairs); start += pairsPerRequest {
		chunk := pairs[start:min(start+pairsPerRequest, len(pairs))]
		if err := c.ask(ctx, chunk, answers); err != nil {
			return nil, err
		}
	}
	// An answer finished at or after the deadline is not used, even if it arrived whole.
	if ctx.Err() != nil || !c.now().Before(deadline) {
		return nil, fmt.Errorf("%w: user-management answered too late", ErrUnavailable)
	}

	// One row per distinct session: the commit point refuses an answer naming one twice.
	out := make([]commitpoint.SessionStanding, 0, len(sessions))
	answered := make(map[commitpoint.Session]bool, len(sessions))
	for _, s := range sessions {
		if answered[s] {
			continue
		}
		answered[s] = true
		a := answers[pair{Principal: s.Subject, Sid: s.Sid}]
		out = append(out, commitpoint.SessionStanding{Session: s,
			Standing: a.qualifies && s.Incarnation != "" && a.incarnation == s.Incarnation})
	}
	return out, nil
}

type answer struct {
	qualifies   bool
	incarnation string
}

// ask asks about chunk and records each answer in answers. Every pair of chunk must be
// answered exactly once, and nothing else.
func (c *Client) ask(ctx context.Context, chunk []pair, answers map[pair]answer) error {
	token, err := c.token(ctx)
	if err != nil || token == "" {
		return fmt.Errorf("%w: no service token", ErrUnavailable)
	}
	body, err := json.Marshal(map[string]any{
		"query":     auth.IdentitySessionStandingDocument,
		"variables": map[string]any{"sessions": chunk},
	})
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	// Never resent: without GetBody, net/http cannot replay the request on a fresh connection.
	req.GetBody = nil
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("%w: user-management did not answer", ErrUnavailable)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%w: user-management answered %d", ErrUnavailable, resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return fmt.Errorf("%w: reading the answer failed", ErrUnavailable)
	}
	if len(raw) > maxResponseBytes {
		return fmt.Errorf("%w: the answer is over %d bytes", ErrUnavailable, maxResponseBytes)
	}
	// encoding/json keeps the last of two same-named fields, so an "errors" or "qualifies"
	// given twice could hide the first: an answer that repeats a field is not read.
	if err := noDuplicateFields(raw); err != nil {
		return fmt.Errorf("%w: the answer is not well formed", ErrUnavailable)
	}
	var envelope struct {
		Data struct {
			Rows []struct {
				Principal   *string `json:"principal"`
				Sid         *string `json:"sid"`
				Qualifies   *bool   `json:"qualifies"`
				Incarnation *string `json:"incarnation"`
			} `json:"identitySessionStanding"`
		} `json:"data"`
		Errors []json.RawMessage `json:"errors"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return fmt.Errorf("%w: the answer is not well formed", ErrUnavailable)
	}
	if len(envelope.Errors) > 0 {
		return fmt.Errorf("%w: user-management answered with an error", ErrUnavailable)
	}
	asked := make(map[pair]bool, len(chunk))
	for _, p := range chunk {
		asked[p] = true
	}
	// No data, or no rows, answers nothing and is refused by the count below.
	answered := 0
	for _, r := range envelope.Data.Rows {
		if r.Principal == nil || r.Sid == nil || r.Qualifies == nil {
			return fmt.Errorf("%w: an answer is not well formed", ErrUnavailable)
		}
		p := pair{Principal: *r.Principal, Sid: *r.Sid}
		if !asked[p] {
			return fmt.Errorf("%w: user-management answered about a sign-in not asked about", ErrUnavailable)
		}
		if _, dup := answers[p]; dup {
			return fmt.Errorf("%w: user-management answered twice about one sign-in", ErrUnavailable)
		}
		a := answer{qualifies: *r.Qualifies}
		switch {
		case a.qualifies && (r.Incarnation == nil || *r.Incarnation == ""):
			return fmt.Errorf("%w: a qualifying sign-in without an incarnation", ErrUnavailable)
		case !a.qualifies && r.Incarnation != nil:
			return fmt.Errorf("%w: a sign-in that does not qualify carries an incarnation", ErrUnavailable)
		case a.qualifies && !canonicalSid.MatchString(p.Sid):
			return fmt.Errorf("%w: a malformed sign-in id answered as qualifying", ErrUnavailable)
		case a.qualifies:
			a.incarnation = *r.Incarnation
		}
		answers[p] = a
		answered++
	}
	if answered != len(chunk) {
		return fmt.Errorf("%w: user-management did not answer about every sign-in", ErrUnavailable)
	}
	return nil
}

// noDuplicateFields reports an object anywhere in raw that names one field twice.
func noDuplicateFields(raw []byte) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := walk(dec); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("trailing data")
	}
	return nil
}

func walk(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	switch tok {
	case json.Delim('{'):
		seen := map[string]bool{}
		for dec.More() {
			key, err := dec.Token()
			if err != nil {
				return err
			}
			// Matched as encoding/json matches a field to a name: without regard to case.
			name, _ := key.(string)
			name = strings.ToUpper(strings.ToLower(name))
			if seen[name] {
				return fmt.Errorf("field %q given twice", name)
			}
			seen[name] = true
			if err := walk(dec); err != nil {
				return err
			}
		}
		_, err = dec.Token()
		return err
	case json.Delim('['):
		for dec.More() {
			if err := walk(dec); err != nil {
				return err
			}
		}
		_, err = dec.Token()
		return err
	}
	return nil
}
