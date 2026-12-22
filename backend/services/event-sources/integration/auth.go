// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package integration

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/integrationcodec"
)

// The refusals Check can return. The route maps them to 401, 403, 429 and 503.
var (
	// ErrUnauthorized: no such integration, or the bearer token did not match. One answer to
	// both, as device-management gives them.
	ErrUnauthorized = errors.New("integration authentication failed")
	// ErrDisabled means a device lookup confirmed disablement while Check was refreshing.
	ErrDisabled = errors.New("this integration is disabled")
	// ErrLimited: the integration's bad-credential budget is spent, so the credential was not
	// even checked.
	ErrLimited = errors.New("too many failed authentications for this integration")
	// ErrBudget: this replica's budget for asking device-management about names it has not vouched
	// for is spent, so it was not asked.
	ErrBudget = errors.New("the budget for unrecognised integrations is spent")
	// ErrUnavailable: device-management could not answer and nothing last-known-good is held.
	ErrUnavailable = errors.New("integration authentication is unavailable")
)

// AuthConfig tunes the pre-check. Every zero field takes its default, which is the number the
// design fixes; the fields exist so a test can move the clock and shrink the bounds.
type AuthConfig struct {
	// Fresh is how long a positive answer is served without asking device-management again.
	Fresh time.Duration
	// StaleMax is the longest a positive answer is served when device-management cannot be
	// asked (or the bad-credential budget is spent). Device-management still authenticates every
	// event, so serving an old answer cannot authorize what it refuses.
	StaleMax time.Duration
	// BadBurst and BadRate are each integration's bad-credential bucket.
	BadBurst int
	BadRate  float64
	// Buckets bounds the per-integration buckets held; past it, names share one overflow
	// bucket. An integration name is a string a sender chose before any credential was checked.
	Buckets int
	// UnvouchedBurst and UnvouchedRate are this replica's total budget for questions to
	// device-management about an integration name nobody has vouched for (no positive answer for
	// it is held). Names are strings a sender chose, so a spray of invented ones gets a fresh
	// bad-credential bucket each and the per-integration bound alone never closes; this is the
	// bound on all of them together. A name that device-management HAS accepted is not charged.
	UnvouchedBurst int
	UnvouchedRate  float64
	// Entries bounds the positive cache.
	Entries int
	Now     func() time.Time
}

func (c AuthConfig) withDefaults() AuthConfig {
	if c.Fresh <= 0 {
		c.Fresh = 60 * time.Second
	}
	if c.StaleMax <= 0 {
		c.StaleMax = 15 * time.Minute
	}
	if c.BadBurst <= 0 {
		c.BadBurst = 30
	}
	if c.BadRate <= 0 {
		c.BadRate = 1
	}
	if c.UnvouchedBurst <= 0 {
		c.UnvouchedBurst = 100
	}
	if c.UnvouchedRate <= 0 {
		c.UnvouchedRate = 20
	}
	if c.Buckets <= 0 {
		c.Buckets = 1024
	}
	if c.Entries <= 0 {
		c.Entries = 4096
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	return c
}

// Authenticator is the integration pre-check: it proves a request's bearer token belongs to the
// integration its URL names, before a byte of the body is read or the tenant's ingest allowance
// is spent.
//
// 🔴 A BAD TOKEN IS CHARGED BEFORE DEVICE-MANAGEMENT IS ASKED. A wrong token cannot be cached by
// value (there is no end to the values), so every distinct wrong token is a call to
// device-management; the per-integration bucket is what bounds how many such calls one sender
// who knows the URL can cause, and it is taken first so the bound holds while device-management
// is slow. A call that turns out to carry the right token, or that fails for a reason that is
// not the sender's, gives its token back, so good traffic that happens to miss the cache is not
// what drains it.
//
// A token that WAS right is served from memory for Fresh, and for up to StaleMax when the
// question cannot be asked: the last-known-good answer. That is also what keeps the integration's
// good traffic flowing through a spray of bad tokens that has emptied its bucket.
type Authenticator struct {
	cfg     AuthConfig
	backend Backend

	mu       sync.Mutex
	entries  map[string]authEntry
	flights  map[string]*authFlight
	buckets  map[string]*bucket
	overflow *bucket
	// budget is the replica-wide allowance for questions about unvouched names, kept as a bucket
	// whose bounds are budgetCfg's.
	budget    *bucket
	budgetCfg AuthConfig
	failed    map[string]time.Time
	// proven holds, per integration name, when a positive answer for it was last stored. Only
	// device-management can create one, so a name in it belongs to a real integration.
	proven map[string]time.Time
}

type authEntry struct {
	desc *integrationcodec.Descriptor
	at   time.Time
}

// Each token has at most one current refresh. Forget detaches it even if all
// its waiters have cancelled and the backend is still answering.
type authFlight struct {
	done    chan struct{}
	checked Checked
	err     error
}

// NewAuthenticator builds the pre-check over a backend.
func NewAuthenticator(backend Backend, cfg AuthConfig) *Authenticator {
	cfg = cfg.withDefaults()
	a := &Authenticator{
		cfg: cfg, backend: backend,
		entries:   make(map[string]authEntry),
		flights:   make(map[string]*authFlight),
		buckets:   make(map[string]*bucket),
		overflow:  newBucket(cfg.BadBurst, cfg.Now()),
		budget:    newBucket(cfg.UnvouchedBurst, cfg.Now()),
		budgetCfg: AuthConfig{BadBurst: cfg.UnvouchedBurst, BadRate: cfg.UnvouchedRate},
		failed:    make(map[string]time.Time),
		proven:    make(map[string]time.Time),
	}
	return a
}

// Checked is a successful pre-check.
type Checked struct {
	// Descriptor is what the integration is. Enabled may be false: a switched-off integration's
	// token is valid, and the caller refuses its traffic without calling it a bad credential.
	Descriptor *integrationcodec.Descriptor
	// Stale says the answer is older than Fresh and was served because device-management could
	// not be asked (or the budget was spent).
	Stale bool
}

func cacheKey(tenant, integration, bearer string) string {
	sum := sha256.Sum256([]byte(bearer))
	return tenant + "\x00" + integration + "\x00" + hex.EncodeToString(sum[:])
}

// Check authenticates a bearer token for an integration.
func (a *Authenticator) Check(ctx context.Context, tenant, integration, bearer string) (Checked, error) {
	key := cacheKey(tenant, integration, bearer)
	a.mu.Lock()
	now := a.cfg.Now()
	e, have := a.lookupLocked(key, now)
	if have && now.Sub(e.at) < a.cfg.Fresh {
		a.mu.Unlock()
		return Checked{Descriptor: e.desc}, nil
	}
	f := a.flights[key]
	if f == nil {
		f = &authFlight{done: make(chan struct{})}
		a.flights[key] = f
		go a.refresh(context.WithoutCancel(ctx), f, key, tenant, integration, bearer, have)
	}
	a.mu.Unlock()
	// A waiter whose request is gone stops waiting while the flight carries on.
	select {
	case <-f.done:
		return f.checked, f.err
	case <-ctx.Done():
		return Checked{}, ctx.Err()
	}
}

func (a *Authenticator) refresh(ctx context.Context, f *authFlight, key, tenant, integration, bearer string, haveStale bool) {
	ctx, cancel := context.WithTimeout(ctx, flightTimeout)
	defer cancel()
	desc, err := a.ask(ctx, tenant, integration, bearer, haveStale)

	// Publish the result under the same lock as Forget. A detached flight
	// must neither serve its waiters nor change a later flight's entry.
	a.mu.Lock()
	defer a.mu.Unlock()
	defer close(f.done)
	if !flightIsCurrent(a.flights, key, f) {
		// Forget already recorded why this flight was detached.
		return
	}
	delete(a.flights, key)
	f.err = err
	switch {
	case err == nil:
		a.storeLocked(tenant, integration, key, authEntry{desc: desc, at: a.cfg.Now()})
		f.checked = Checked{Descriptor: desc}
	case errors.Is(err, ErrUnauthorized):
		delete(a.entries, key)
	case errors.Is(err, ErrUnavailable):
		if stale, ok := a.lookupLocked(key, a.cfg.Now()); ok {
			f.checked = Checked{Descriptor: stale.desc, Stale: true}
			f.err = nil
		}
	}
}

func (a *Authenticator) ask(ctx context.Context, tenant, integration, bearer string, haveStale bool) (*integrationcodec.Descriptor, error) {
	now := a.cfg.Now()

	// 🔴 A TOKEN DEVICE-MANAGEMENT HAS ALREADY ACCEPTED IS NOT CHARGED. Only device-management can
	// create a positive entry, so holding one proves this exact bearer was right, and re-asking is
	// the integration's own good traffic, not a guess. Charging it would let a spray of bad tokens
	// empty the bucket and then lock out the sender the bucket exists to protect, for as long as
	// the spray lasts. A token that is NOT remembered (a first sight, or one rotated since) is
	// charged before the question, because it may be a guess: during an active spray a right token
	// never seen before is therefore answered 429 until the spray stops or the bucket refills.
	//
	// 🔴 A NAME NOBODY HAS VOUCHED FOR ALSO DRAWS ON THE REPLICA-WIDE BUDGET, taken first so a spray
	// of invented names neither reaches device-management nor allocates a bucket each. Over it, the
	// request is refused without a call. A vouched name (device-management accepted a token for it
	// within StaleMax) never touches it, so real integrations keep their path while a spray runs.
	took, budgeted := false, false
	var b *bucket
	if !haveStale {
		if !a.Vouched(tenant, integration, now) {
			if !a.budget.take(now, a.budgetCfg) {
				return nil, ErrBudget
			}
			budgeted = true
		}
		b = a.bucketFor(tenant, integration, now)
		if !b.take(now, a.cfg) {
			if budgeted {
				a.budget.give(a.budgetCfg)
			}
			return nil, ErrLimited
		}
		took = true
	}
	desc, err := a.backend.Auth(ctx, tenant, integration, bearer)
	switch {
	case err != nil:
		if took {
			b.give(a.cfg)
		}
		if budgeted {
			a.budget.give(a.budgetCfg)
		}
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	case desc == nil:
		a.noteFailure(tenant, integration, now)
		return nil, ErrUnauthorized
	}
	if took {
		b.give(a.cfg)
	}
	if budgeted {
		a.budget.give(a.budgetCfg)
	}
	return desc, nil
}

// Vouched reports whether device-management has accepted a token for this integration name
// within StaleMax. Only it can create that record, so a name in it belongs to a real integration.
func (a *Authenticator) Vouched(tenant, integration string, now time.Time) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	at, ok := a.proven[tenant+"\x00"+integration]
	return ok && now.Sub(at) <= a.cfg.StaleMax
}

// WouldAsk reports whether Check on this exact token would have to ask device-management: no
// answer for it is held that is still fresh. A request for which it is false costs the pre-check
// one map read, so a caller rationing by source charges only the requests for which it is true.
func (a *Authenticator) WouldAsk(tenant, integration, bearer string) bool {
	now := a.cfg.Now()
	e, ok := a.lookup(cacheKey(tenant, integration, bearer), now)
	return !ok || now.Sub(e.at) >= a.cfg.Fresh
}

// Forget drops a token's positive answer after device-management rejects the credential.
func (a *Authenticator) Forget(tenant, integration, bearer string) {
	a.forget(tenant, integration, bearer, ErrUnauthorized)
}

// ForgetDisabled refuses pending checks without reporting a bad credential.
func (a *Authenticator) ForgetDisabled(tenant, integration, bearer string) {
	a.forget(tenant, integration, bearer, ErrDisabled)
}

func (a *Authenticator) forget(tenant, integration, bearer string, reason error) {
	key := cacheKey(tenant, integration, bearer)
	a.mu.Lock()
	delete(a.entries, key)
	if f := a.flights[key]; f != nil {
		f.err = reason
		delete(a.flights, key)
	}
	a.mu.Unlock()
}

func (a *Authenticator) lookup(key string, now time.Time) (authEntry, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.lookupLocked(key, now)
}

func (a *Authenticator) lookupLocked(key string, now time.Time) (authEntry, bool) {
	e, ok := a.entries[key]
	if !ok {
		return authEntry{}, false
	}
	if now.Sub(e.at) > a.cfg.StaleMax {
		delete(a.entries, key)
		return authEntry{}, false
	}
	return e, true
}

func (a *Authenticator) storeLocked(tenant, integration, key string, e authEntry) {
	if _, ok := a.entries[key]; !ok && len(a.entries) >= a.cfg.Entries {
		evictSome(a.entries, a.cfg.Entries/16+1, func(old authEntry) bool { return e.at.Sub(old.at) > a.cfg.StaleMax })
	}
	a.entries[key] = e
	a.proven[tenant+"\x00"+integration] = e.at
	if len(a.proven) > a.cfg.Entries {
		evictSome(a.proven, a.cfg.Entries/16+1, func(t time.Time) bool { return e.at.Sub(t) > a.cfg.StaleMax })
	}
}

// evictSome removes up to n entries from m with a bounded amount of work: it looks at no more than
// 4n of them, preferring those expired says are dead, and removes arbitrary ones to make room if it
// finds fewer. A full-map scan under the lock on every insert would let a flood of distinct keys
// hold the lock for the whole table each time.
func evictSome[V any](m map[string]V, n int, expired func(V) bool) {
	removed, looked := 0, 0
	for k, v := range m {
		looked++
		if expired(v) {
			delete(m, k)
			removed++
		}
		if removed >= n || looked >= 4*n {
			break
		}
	}
	for k := range m {
		if removed >= n {
			break
		}
		delete(m, k)
		removed++
	}
}

// bucketFor returns the bad-credential bucket for an integration name. A name past the bound shares
// the overflow bucket, EXCEPT a name device-management has vouched for (a live positive entry): a
// real integration is never pushed into the pool a spray of invented names has emptied, and makes
// room instead by evicting a bucket of a name nobody has vouched for.
func (a *Authenticator) bucketFor(tenant, integration string, now time.Time) *bucket {
	name := tenant + "\x00" + integration
	a.mu.Lock()
	defer a.mu.Unlock()
	if b, ok := a.buckets[name]; ok {
		return b
	}
	if len(a.buckets) >= a.cfg.Buckets {
		// Idle full buckets carry no state worth keeping: a fresh one is the same bucket. Only a
		// bounded number are looked at.
		looked := 0
		for k, b := range a.buckets {
			if looked++; looked > 64 {
				break
			}
			if b.idle(now, a.cfg) {
				delete(a.buckets, k)
			}
		}
	}
	if len(a.buckets) >= a.cfg.Buckets {
		at, vouched := a.proven[name]
		if !vouched || now.Sub(at) > a.cfg.StaleMax {
			return a.overflow
		}
		looked := 0
		for k := range a.buckets {
			if looked++; looked > 64 {
				break
			}
			if v, ok := a.proven[k]; !ok || now.Sub(v) > a.cfg.StaleMax {
				delete(a.buckets, k)
				break
			}
		}
	}
	b := newBucket(a.cfg.BadBurst, now)
	a.buckets[name] = b
	return b
}

// noteFailure asks device-management to stamp the integration's last-failure marker, at most
// once a minute per integration and never from more than a bounded set of names.
func (a *Authenticator) noteFailure(tenant, integration string, now time.Time) {
	name := tenant + "\x00" + integration
	a.mu.Lock()
	last, seen := a.failed[name]
	if seen && now.Sub(last) < time.Minute {
		a.mu.Unlock()
		return
	}
	if !seen && len(a.failed) >= a.cfg.Buckets {
		evictSome(a.failed, 16, func(t time.Time) bool { return now.Sub(t) >= time.Minute })
		if len(a.failed) >= a.cfg.Buckets {
			a.mu.Unlock()
			return
		}
	}
	a.failed[name] = now
	a.mu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		// Best effort: the marker is for an operator to read, and a failure to write it must not
		// change an answer already given.
		_ = a.backend.RecordAuthFailure(ctx, tenant, integration)
	}()
}

// bucket is a token bucket whose tokens can be given back, which a rate.Limiter reservation
// cannot do once the time it was taken at has passed.
type bucket struct {
	mu     sync.Mutex
	tokens float64
	at     time.Time
}

func newBucket(burst int, now time.Time) *bucket { return &bucket{tokens: float64(burst), at: now} }

func (b *bucket) refill(now time.Time, cfg AuthConfig) {
	if now.After(b.at) {
		b.tokens += now.Sub(b.at).Seconds() * cfg.BadRate
		if max := float64(cfg.BadBurst); b.tokens > max {
			b.tokens = max
		}
		b.at = now
	}
}

func (b *bucket) take(now time.Time, cfg AuthConfig) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.refill(now, cfg)
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

func (b *bucket) give(cfg AuthConfig) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.tokens++; b.tokens > float64(cfg.BadBurst) {
		b.tokens = float64(cfg.BadBurst)
	}
}

func (b *bucket) idle(now time.Time, cfg AuthConfig) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.refill(now, cfg)
	return b.tokens >= float64(cfg.BadBurst)
}
