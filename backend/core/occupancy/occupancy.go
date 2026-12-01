// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package occupancy bounds how many of something one tenant holds at once across every
// replica that serves it: a count of things that are OPEN (a live subscription), where a
// rate limiter bounds things that HAPPEN.
//
// A Ledger admits one holding at a time and hands back the function that gives it up. With
// no Store it counts inside one process. With a Store, every replica writes the number it
// holds into one document per tenant, by compare-and-set, so an admission is refused when
// the tenant's holdings on ALL replicas would pass the allowance, and two replicas that
// admit at the same instant cannot both take the last place: one of the two writes loses
// and is decided again against the other's.
//
// 🔑 A REPLICA THAT DIES TAKES NOTHING WITH IT FOR LONGER THAN THE LEASE. Each replica keeps
// one liveness key alive by rewriting it, and the store expires a key nobody rewrites
// (the bucket's entry lifetime, which is LeaseTTL). A replica's line in a tenant document
// counts only while its liveness key exists, so what a killed pod held is given back at
// most LeaseTTL after its last beat, plus the short time a peer may go on trusting a key it
// has just seen (RecoveryBound). No replica compares another's clock: expiry is the store's.
//
// 🔴 WHAT IT DOES WHEN THE STORE CANNOT BE REACHED IS THE OTHER HALF OF THE CONTRACT. An
// admission then is decided against what THIS replica holds alone (Unshared), which is the
// bound that existed before the store did: never unlimited, and never a refusal of every
// tenant because a bucket is missing or a broker is slow. The replica keeps the truth of
// what it holds and writes it back, unconditionally, when the store answers again. So
// after an outage the document can read above the allowance; nothing is taken away from
// whoever was admitted, and no new holding is admitted until the total is back under it.
package occupancy

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/limit"
)

// ErrNotFound is what a Store answers for a key that is absent, deleted or expired.
var ErrNotFound = errors.New("occupancy: key not found")

// ErrConflict is what a Store answers when a Create found the key present or an Update
// found another revision: somebody else wrote first, and the caller decides again.
var ErrConflict = errors.New("occupancy: revision conflict")

// Store is the shared, linearizable key-value surface replicas meet on. Every entry must
// expire a fixed time after its last write (the Ledger's LeaseTTL), on the store's own
// clock: that expiry is the whole of the dead-replica recovery.
type Store interface {
	// Get returns a key's value and revision, or ErrNotFound.
	Get(ctx context.Context, key string) ([]byte, uint64, error)
	// Create writes a key that does not exist and returns its revision, or ErrConflict.
	Create(ctx context.Context, key string, value []byte) (uint64, error)
	// Update replaces a key whose revision is still rev and returns the new one, or
	// ErrConflict.
	Update(ctx context.Context, key string, value []byte, rev uint64) (uint64, error)
	// Put writes a key whatever it holds.
	Put(ctx context.Context, key string, value []byte) error
	// Delete removes a key; a key that is already absent is not an error.
	Delete(ctx context.Context, key string) error
}

// Outcome is how one admission ended.
type Outcome string

const (
	// Admitted: the holding fits the tenant's allowance across every replica.
	Admitted Outcome = "admitted"
	// Refused: the tenant already holds its allowance.
	Refused Outcome = "refused"
	// Unshared: admitted against this replica's own count, because the store could not
	// be reached. Counted apart so an instance running without its shared count shows.
	Unshared Outcome = "admitted_unshared"
)

// DefaultLeaseTTL is the entry lifetime of the bucket a Store is normally built over.
const DefaultLeaseTTL = 30 * time.Second

// Config builds a Ledger.
type Config struct {
	// What names the bounded thing in a refusal ("subscriptions per tenant").
	What string
	// Limit answers a tenant's allowance. It must be positive: a ledger takes the number
	// as given, so the caller floors a missing one to its default.
	Limit func(tenant string) int
	// Store is where replicas meet. Nil counts inside this process only.
	Store Store
	// LeaseTTL is the store's entry lifetime. Zero means DefaultLeaseTTL.
	LeaseTTL time.Duration
	// Now is the clock for this replica's OWN intervals (it is never compared with
	// another replica's). Nil means time.Now.
	Now func() time.Time

	// OnAdmission, OnSync and OnHeld report to the caller's metrics; each may be nil.
	// OnSync is called once per store round trip that ended in success or failure
	// (a lost compare-and-set is neither). OnHeld is given +1 and -1.
	OnAdmission func(Outcome)
	OnSync      func(ok bool)
	OnHeld      func(delta int)
}

// Ledger counts one kind of holding per tenant. See the package comment.
type Ledger struct {
	cfg     Config
	replica string

	leaseTTL   time.Duration
	heartbeat  time.Duration // how often this replica rewrites its liveness key and its lines
	flushEvery time.Duration // how soon a release reaches the store
	peerTrust  time.Duration // how long a peer's liveness, once read, is not read again
	opTimeout  time.Duration // one admission's whole budget at the store
	retryAfter time.Duration // how long a failed store is left alone

	mu      sync.Mutex
	tenants map[string]*tenant
	peers   map[string]peer // other replicas' liveness, as last read
	down    time.Time       // the store is not asked again before this
	beatAt  time.Time       // when this replica's liveness key was last written
	stop    chan struct{}
	done    chan struct{}

	// lookedUp, when set, is called by lock between fetching a tenant's entry and locking
	// it. Nil in production; a test parks an admission there to drive the forget-vs-admit
	// race deterministically (see export_test.go).
	lookedUp func(name string)
}

type tenant struct {
	// mu serializes everything about one tenant on this replica, including its store
	// round trip: two admissions deciding against the same number is the race this
	// package exists to close, so they do not run side by side.
	mu sync.Mutex
	// gone marks an entry already dropped from the directory. A caller that fetched the
	// pointer before the drop must fetch again, or the tenant would be counted in two
	// places and each would admit a full allowance.
	gone bool
	// held is what this replica holds for the tenant now. published is this replica's
	// line in the tenant document as of its last successful write, at publishedAt.
	held, published int
	publishedAt     time.Time
	// doc and rev are the document as this replica last wrote or read it. They are only
	// ever a guess to be proven by a compare-and-set, never grounds for a refusal.
	doc    document
	rev    uint64
	cached bool
}

type peer struct {
	alive bool
	at    time.Time
}

// document is one tenant's record: what each live replica holds.
type document struct {
	Replicas map[string]int `json:"r"`
}

var (
	errFull        = errors.New("occupancy: allowance reached")
	errUnavailable = errors.New("occupancy: store unavailable")
)

// New builds a ledger. It makes no store call; Start does.
func New(cfg Config) *Ledger {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.What == "" {
		cfg.What = "holdings per tenant"
	}
	ttl := cfg.LeaseTTL
	if ttl <= 0 {
		ttl = DefaultLeaseTTL
	}
	id := make([]byte, 12)
	// crypto/rand.Read does not fail on any supported platform (it aborts the process).
	_, _ = rand.Read(id)
	return &Ledger{
		cfg:        cfg,
		replica:    hex.EncodeToString(id),
		leaseTTL:   ttl,
		heartbeat:  ttl / 3,
		flushEvery: min(time.Second, ttl/3),
		peerTrust:  ttl / 6,
		opTimeout:  2 * time.Second,
		retryAfter: 5 * time.Second,
		tenants:    make(map[string]*tenant),
		peers:      make(map[string]peer),
	}
}

// RecoveryBound is the longest a dead replica's holdings go on counting against a tenant:
// the lease, after which its liveness key is gone, plus how long a peer trusts a liveness
// it has already read.
func (l *Ledger) RecoveryBound() time.Duration { return l.leaseTTL + l.peerTrust }

// Shared reports whether this ledger counts across replicas at all.
func (l *Ledger) Shared() bool { return l.cfg.Store != nil }

// Admit takes one holding for tenant, or refuses with a *limit.Error when the tenant
// already holds its allowance. The returned function gives the holding back; it may be
// called from anywhere and any number of times, and only the first call counts.
func (l *Ledger) Admit(ctx context.Context, name string) (func(), error) {
	t := l.lock(name)
	defer t.mu.Unlock()

	max := l.cfg.Limit(name)
	if t.held >= max {
		l.admission(Refused)
		l.forgetIfIdle(name, t)
		return nil, limit.Exceeded(l.cfg.What, t.held+1, max)
	}
	outcome := Admitted
	switch {
	case l.cfg.Store == nil:
	case t.held < t.published && l.reservationFresh(t):
		// A place this replica already holds in the document and has not yet given back.
	default:
		others, err := l.write(ctx, name, t, t.held+1, max)
		if errors.Is(err, errFull) {
			l.admission(Refused)
			// A refused tenant that holds nothing here leaves no entry behind, or a
			// tenant held at its allowance elsewhere would grow this directory by
			// asking.
			l.forgetIfIdle(name, t)
			return nil, limit.Exceeded(l.cfg.What, others+t.held+1, max)
		}
		if err != nil {
			// The store did not answer. t.held < max was checked above, which is the
			// bound this replica can still vouch for.
			outcome = Unshared
		}
	}
	t.held++
	l.heldChanged(1)
	l.admission(outcome)
	var once sync.Once
	return func() { once.Do(func() { l.release(name, t) }) }, nil
}

func (l *Ledger) release(name string, t *tenant) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.held--
	l.heldChanged(-1)
	// With a store the line is rewritten by the next flush, which also drops the entry.
	if l.cfg.Store == nil {
		l.forgetIfIdle(name, t)
	}
}

// Held is what this replica holds for tenant now.
func (l *Ledger) Held(name string) int {
	l.mu.Lock()
	t := l.tenants[name]
	l.mu.Unlock()
	if t == nil {
		return 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.held
}

// lock returns tenant's entry, locked, creating it if needed.
func (l *Ledger) lock(name string) *tenant {
	for {
		l.mu.Lock()
		t := l.tenants[name]
		if t == nil {
			t = &tenant{}
			l.tenants[name] = t
		}
		l.mu.Unlock()
		if l.lookedUp != nil {
			l.lookedUp(name)
		}
		// 🔴 THE ENTRY MAY HAVE BEEN FORGOTTEN BETWEEN THE LOOKUP AND THIS LOCK, by the
		// release of the tenant's last holding. Counting on it then would count the
		// tenant in two places, this stale entry and the one the next admission creates,
		// and each would admit up to the allowance.
		t.mu.Lock()
		if !t.gone {
			return t
		}
		t.mu.Unlock()
	}
}

// forgetIfIdle drops an entry that holds nothing and has nothing in the store, so the
// directory is bounded by the tenants with something open. The caller holds t.mu.
func (l *Ledger) forgetIfIdle(name string, t *tenant) {
	if t.held != 0 || t.published != 0 {
		return
	}
	l.mu.Lock()
	if l.tenants[name] == t {
		delete(l.tenants, name)
	}
	l.mu.Unlock()
	t.gone = true
}

// reservationFresh reports whether this replica's line in the tenant document can still
// be relied on without asking: its liveness key and the document were both written
// recently enough that neither can have expired.
func (l *Ledger) reservationFresh(t *tenant) bool {
	now := l.cfg.Now()
	l.mu.Lock()
	beat := l.beatAt
	l.mu.Unlock()
	return now.Sub(beat) < l.leaseTTL/2 && now.Sub(t.publishedAt) < l.leaseTTL/2
}

// write sets this replica's line in tenant's document to want. With max >= 0 it does so
// only if the tenant's total stays within max, and answers errFull (with what the other
// replicas hold) otherwise; with max < 0 it writes whatever the total. The caller holds
// t.mu. Any failure of the store answers errUnavailable and leaves the store alone for
// retryAfter.
func (l *Ledger) write(ctx context.Context, name string, t *tenant, want, max int) (int, error) {
	if l.storeDown() {
		return 0, errUnavailable
	}
	caller := ctx
	ctx, cancel := context.WithTimeout(ctx, l.opTimeout)
	defer cancel()
	// A line counts only while its replica's liveness key exists, so the key comes first.
	if err := l.beat(ctx, caller, false); err != nil {
		return 0, errUnavailable
	}
	key := tenantKey(name)
	for {
		fromCache := t.cached
		if !t.cached {
			raw, rev, err := l.cfg.Store.Get(ctx, key)
			switch {
			case errors.Is(err, ErrNotFound):
				t.doc, t.rev = document{}, 0
			case err != nil:
				return 0, l.failed(caller)
			default:
				var d document
				// A document that cannot be read is replaced rather than obeyed: it
				// names no replica this ledger could ask about, and refusing on it
				// would wedge the tenant until the entry expired.
				_ = json.Unmarshal(raw, &d)
				t.doc, t.rev = d, rev
			}
			l.synced(true)
		}
		next := document{Replicas: make(map[string]int, len(t.doc.Replicas)+1)}
		others := 0
		for id, n := range t.doc.Replicas {
			if id == l.replica || n <= 0 || !l.peerAlive(ctx, id) {
				continue
			}
			next.Replicas[id] = n
			others += n
		}
		if max >= 0 && others+want > max {
			if fromCache {
				// Never refuse on a remembered document: read what is there now.
				t.cached = false
				continue
			}
			return others, errFull
		}
		if want > 0 {
			next.Replicas[l.replica] = want
		}
		raw, _ := json.Marshal(next)
		var rev uint64
		var err error
		if t.rev == 0 {
			rev, err = l.cfg.Store.Create(ctx, key, raw)
		} else {
			rev, err = l.cfg.Store.Update(ctx, key, raw, t.rev)
		}
		if errors.Is(err, ErrConflict) {
			t.cached = false
			if ctx.Err() != nil {
				// Out of time while losing to this tenant's own writes on other
				// replicas. Not the store's failure, so it is not left alone.
				return 0, errUnavailable
			}
			continue
		}
		if err != nil {
			t.cached = false
			return 0, l.failed(caller)
		}
		l.synced(true)
		t.doc, t.rev, t.cached = next, rev, true
		t.published, t.publishedAt = want, l.cfg.Now()
		return others, nil
	}
}

// beat rewrites this replica's liveness key if it is due (or regardless, when forced).
// ctx bounds the call; caller is the context the work was asked under (see failed).
func (l *Ledger) beat(ctx, caller context.Context, force bool) error {
	now := l.cfg.Now()
	l.mu.Lock()
	due := force || now.Sub(l.beatAt) >= l.heartbeat
	l.mu.Unlock()
	if !due {
		return nil
	}
	if err := l.cfg.Store.Put(ctx, replicaKey(l.replica), []byte("1")); err != nil {
		return l.failed(caller)
	}
	l.synced(true)
	l.mu.Lock()
	l.beatAt = now
	l.mu.Unlock()
	return nil
}

// peerAlive reports whether another replica's liveness key exists. An answer is reused
// for peerTrust. A read that fails counts as alive: holdings are only ever given back on
// the store's word that their holder is gone.
func (l *Ledger) peerAlive(ctx context.Context, id string) bool {
	now := l.cfg.Now()
	l.mu.Lock()
	p, ok := l.peers[id]
	l.mu.Unlock()
	if ok && now.Sub(p.at) < l.peerTrust {
		return p.alive
	}
	_, _, err := l.cfg.Store.Get(ctx, replicaKey(id))
	if err != nil && !errors.Is(err, ErrNotFound) {
		return true
	}
	alive := err == nil
	l.mu.Lock()
	l.peers[id] = peer{alive: alive, at: now}
	l.mu.Unlock()
	return alive
}

func (l *Ledger) storeDown() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cfg.Now().Before(l.down)
}

// failed records a store failure and answers errUnavailable.
//
// A call that failed because its CALLER went away (a subscribe on a socket that closed
// while it was being decided) says nothing about the store, so it is not counted as a
// failure and the store is not left alone on its account. A call that ran out of this
// ledger's own time at the store does and is.
func (l *Ledger) failed(caller context.Context) error {
	if caller.Err() != nil {
		return errUnavailable
	}
	l.synced(false)
	l.mu.Lock()
	l.down = l.cfg.Now().Add(l.retryAfter)
	l.mu.Unlock()
	return errUnavailable
}

// Reconcile brings the store up to what this replica holds. Every call writes the lines
// that differ from what was last written (a release, or an admission made while the store
// was away); a full call also rewrites the liveness key and every line this replica has,
// which is what keeps them from expiring. Start runs it on a timer; it is exported so a
// test can drive the same code without one.
func (l *Ledger) Reconcile(ctx context.Context, full bool) {
	if l.cfg.Store == nil || l.storeDown() {
		return
	}
	if full {
		bctx, cancel := context.WithTimeout(ctx, l.opTimeout)
		err := l.beat(bctx, ctx, true)
		cancel()
		if err != nil {
			return
		}
		l.prunePeers()
	}
	l.mu.Lock()
	names := make([]string, 0, len(l.tenants))
	entries := make([]*tenant, 0, len(l.tenants))
	for name, t := range l.tenants {
		names = append(names, name)
		entries = append(entries, t)
	}
	l.mu.Unlock()
	for i, t := range entries {
		t.mu.Lock()
		if !t.gone {
			if t.held != t.published || (full && t.published > 0) {
				if _, err := l.write(ctx, names[i], t, t.held, -1); err != nil {
					t.mu.Unlock()
					if l.storeDown() {
						return
					}
					continue
				}
			}
			l.forgetIfIdle(names[i], t)
		}
		t.mu.Unlock()
	}
}

// prunePeers drops liveness answers too old to be reused, so the map is bounded by the
// replicas seen within one trust window.
func (l *Ledger) prunePeers() {
	now := l.cfg.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	for id, p := range l.peers {
		if now.Sub(p.at) >= l.peerTrust {
			delete(l.peers, id)
		}
	}
}

// Start begins the background reconcile. It is a no-op for a ledger with no store and
// for one already started, and may be called again after Close.
func (l *Ledger) Start() {
	if l.cfg.Store == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.stop != nil {
		return
	}
	stop, done := make(chan struct{}), make(chan struct{})
	l.stop, l.done = stop, done
	go func() {
		defer close(done)
		tick := time.NewTicker(l.flushEvery)
		defer tick.Stop()
		// The first pass is a full one, so the liveness key exists before any line does.
		last := time.Time{}
		for {
			full := time.Since(last) >= l.heartbeat
			if full {
				last = time.Now()
			}
			l.Reconcile(context.Background(), full)
			select {
			case <-stop:
				return
			case <-tick.C:
			}
		}
	}()
}

// Close stops the background reconcile, writes this replica's lines one last time (they
// are zero once every holding has been given back) and deletes its liveness key, so a
// replica that leaves in order gives its places back at once rather than at the lease.
// It is bounded by ctx.
func (l *Ledger) Close(ctx context.Context) {
	if l.cfg.Store == nil {
		return
	}
	l.mu.Lock()
	stop, done := l.stop, l.done
	l.stop, l.done = nil, nil
	l.mu.Unlock()
	if stop != nil {
		close(stop)
		select {
		case <-done:
		case <-ctx.Done():
		}
	}
	l.Reconcile(ctx, false)
	if l.storeDown() {
		return
	}
	dctx, cancel := context.WithTimeout(ctx, l.opTimeout)
	defer cancel()
	if err := l.cfg.Store.Delete(dctx, replicaKey(l.replica)); err != nil {
		l.synced(false)
		return
	}
	l.mu.Lock()
	l.beatAt = time.Time{}
	l.mu.Unlock()
}

func (l *Ledger) admission(o Outcome) {
	if l.cfg.OnAdmission != nil {
		l.cfg.OnAdmission(o)
	}
}

func (l *Ledger) synced(ok bool) {
	if l.cfg.OnSync != nil {
		l.cfg.OnSync(ok)
	}
}

func (l *Ledger) heldChanged(delta int) {
	if l.cfg.OnHeld != nil {
		l.cfg.OnHeld(delta)
	}
}

// tenantKey and replicaKey are the two kinds of key, told apart by their first segment.
// A tenant's name is encoded because a key-value store's key alphabet is narrower than a
// tenant token's.
func tenantKey(name string) string {
	return "t." + base64.RawURLEncoding.EncodeToString([]byte(name))
}

func replicaKey(id string) string { return "r." + id }
