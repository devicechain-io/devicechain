// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	nats "github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/rs/zerolog/log"
)

// cacheOpTimeout bounds every Get and Set a Cache makes. A healthy direct get or KV put
// answers in single-digit milliseconds, and the cache only ever saves one indexed database
// read, so waiting longer than this is pure loss. A caller's own deadline still wins when
// it is sooner.
const cacheOpTimeout = 500 * time.Millisecond

// cacheDeleteTimeout bounds an eviction, and it is deliberately NOT cacheOpTimeout.
//
// A Get can be answered by any replica, so a short budget only gives up on one that has
// gone silent. A Delete is a write, which only the bucket's LEADER can accept, and a
// leader moving takes the better part of a second on its own. An eviction that gives up
// there leaves the entry it was meant to remove in place, and that entry is then SERVED
// until its TTL runs out: a wrong answer, where a skipped read is only a slower one. An
// eviction is not on the per-event path (it runs after a mutation commits), so it keeps
// the 5 s a JetStream request always had. The fan-out evictions run one after another, so
// this is a bound per entry, not per mutation.
const cacheDeleteTimeout = 5 * time.Second

// cacheBypassFor is how long a cache that timed out or could not be reached is skipped
// before one operation is let through to probe it.
const cacheBypassFor = 5 * time.Second

// cacheOpenTimeout bounds opening the bucket handle in NewCache (one stream-info request).
const cacheOpenTimeout = 10 * time.Second

// ErrCacheUnavailable is what Get and Set return, without a round trip, while the cache is
// bypassed. It is an error and not a miss, so no caller can read a skipped lookup as "the
// key is absent".
var ErrCacheUnavailable = errors.New("messaging: cache unavailable; bypassed after an operation timed out or could not reach it")

// Cache is a distributed key/value cache backed by a NATS JetStream KV bucket
// (ADR-007: NATS KV replaces Redis). One Cache wraps one bucket; the bucket's
// per-entry TTL bounds staleness, so a positive entry is evicted automatically
// even if its source row changes between explicit invalidations.
//
// Values are JSON-encoded, so any json-serializable value round-trips. Cache
// keys are arbitrary caller strings (e.g. "tenant|token"); they are base64url-
// encoded before use because the NATS KV key charset is restricted and the
// caller's keys are not guaranteed to fall within it.
//
// 🔑 EVERY OPERATION IS BOUNDED, AND A CACHE THAT STOPS ANSWERING IS SKIPPED. The ctx on
// every method is honoured: a Get or Set gives up at the sooner of the caller's deadline
// and cacheOpTimeout, and a Delete at cacheDeleteTimeout (see there for why it differs).
//
// The breaker exists because of how a replicated bucket answers a read. Every replica
// serves direct gets, and a request goes to one of them at random. A NATS server that
// drops off the network without closing its connections stays in that draw until the
// other servers stop hearing its pings — a route pings at most every 30 s and is dropped
// after two unanswered pings, so a minute to a minute and a half — and every read sent to
// it in that time is never answered. Bounding each read is not enough on its own: with
// several reads per event and a share of them each costing the whole budget, resolution
// still crawls. So the first timeout opens the breaker, and for cacheBypassFor every Get
// and Set returns ErrCacheUnavailable at once and the caller goes to the database, which
// holds the same data. Then one operation is let through as a probe; only the probe's
// success closes the breaker. Delete is never skipped: see Delete.
//
// Only a failure that says the cache is unreachable opens it: the budget running out, a
// JetStream request timeout, or nobody answering. An error the bucket ANSWERS with — a
// full bucket refusing a write, say — is counted but opens nothing, because the bucket is
// there and its reads are fine. Neither does the CALLER giving up: a request whose own
// context was cancelled or ran out says nothing about the cache, and letting it open the
// breaker would let one slow client switch the cache off for everyone.
//
// 🔑 TWO TIERS: PROCESS MEMORY IN FRONT OF THE BUCKET. A hit in the bucket is still a
// network round trip, and the device-management resolver makes several of them for every
// event. So a Cache also keeps each value it reads from or writes to
// the bucket in process memory for DefaultLocalCacheTTL (5 s, capped at the bucket's TTL),
// and a Get it can answer from there never asks the bucket at all. What that costs:
//
//   - A change made through ANOTHER replica reaches this one up to 5 s later than it
//     would through the bucket alone, unless the Cache is built WithCrossReplicaEviction,
//     which makes Delete tell every replica to drop its copy (and lets the time be minutes,
//     as the bound then only covers a lost message). The bucket has only ever been cache-aside (a read
//     racing a mutation can store the old value until the TTL), so every adopter already
//     tolerates TTL-bounded staleness; this adds at most 5 s to it. A cache whose readers
//     cannot tolerate that is built WithoutLocalCache.
//   - On the replica that made the change, Delete clears the bucket first and then memory,
//     and a Get that was reading the bucket across a Set or Delete does not refill memory
//     with what it read. So this replica's memory never holds a value older than the
//     change it made, beyond the cache-aside race the bucket already had.
//   - A miss is never kept in memory: only what the bucket returned, or accepted from Set.
//   - A memory hit is served whatever the breaker's state. It is within its TTL, and it
//     never touched the bucket the breaker protects. A memory miss while the breaker is
//     open returns ErrCacheUnavailable, as before.
//   - Memory holds encoded bytes and decodes them for each Get, so callers never share an
//     object. (GetCloned also keeps the decoded form and hands out a caller-supplied deep
//     clone, counted against the byte cap.) It is bounded per Cache by entry count and bytes (4,096 entries and 4 MiB
//     unless built WithLocalBounds), evicting least recently used first, and entries past
//     their time are dropped from the least recently used end as new ones are stored.
type Cache struct {
	kv      cacheStore
	name    string        // the bucket's entry in the kv inventory, for logs and metrics
	timeout time.Duration // cacheOpTimeout; a field only so unit tests can shorten it
	delete  time.Duration // cacheDeleteTimeout; likewise
	bypass  time.Duration // cacheBypassFor; likewise
	now     func() time.Time
	obs     *cacheObserver     // nil-safe
	local   *localCache        // nil when the in-process tier is off
	evict   *EvictionBroadcast // nil unless built WithCrossReplicaEviction through NewCache

	// gen moves on every eviction this Cache learns of, its own Delete, another replica's
	// broadcast, a tenant's erasure and a reconnect flush. A cache-aside fill takes it before
	// it reads the database and writes only if it has not moved (SetIfUnchanged), so a read
	// that overlapped a change cannot put what it read before the change into the SHARED
	// bucket, where every replica would then serve it for the bucket's whole time to live.
	gen atomic.Uint64

	// onEvict hears of every entry this Cache drops because something changed (OnEviction).
	onEvict atomic.Pointer[func(CacheEviction)]

	// followUpDelay is how long after a Delete the key is deleted AGAIN (and broadcast
	// again); see scheduleFollowUp. A field only so unit tests can shorten it.
	followUpDelay time.Duration
	fuMu          sync.Mutex
	fuPending     map[string]struct{}
	fuTimer       *time.Timer
	fuClosed      bool
	fuRunning     sync.WaitGroup
	// fuCtx is what a timer-driven follow-up deletes under. flushFollowUps cancels it when
	// the stop deadline passes, so a follow-up already running cannot outlive the drain.
	fuCtx    context.Context
	fuCancel context.CancelFunc

	mu        sync.Mutex
	openUntil time.Time // zero while the cache is answering (the breaker is closed)
	probing   bool      // a probe is in flight; every other caller is still bypassed
	since     time.Time // when the breaker opened
	bypassed  int64     // operations skipped since it opened
}

// cacheStore is the part of the jetstream KeyValue a Cache actually uses: three methods
// out of the interface's twenty-odd. jetstream.KeyValue satisfies it structurally, so
// NewCache hands the real bucket straight in.
//
// 🔑 IT IS NARROWED SO THE CACHE CAN BE TESTED AT ALL. Wrapping the full KeyValue meant a
// Cache could only exist with a live JetStream connection behind it, which is why nothing
// in the repository had ever tested a Cache, or any of the decorators built on one — and a
// caching override that silently stopped overriding would have gone on passing every
// test. Depending on the three methods actually called is what makes an in-memory double
// a dozen lines instead of a JetStream server.
type cacheStore interface {
	Get(ctx context.Context, key string) (jetstream.KeyValueEntry, error)
	Put(ctx context.Context, key string, value []byte) (uint64, error)
	Delete(ctx context.Context, key string, opts ...jetstream.KVDeleteOpt) error
}

// NewCacheOver builds a Cache over any store providing the three methods a Cache uses.
//
// It exists for tests: production goes through NewCache, which supplies the real
// JetStream bucket. It is exported because the decorators worth testing this way live in
// the service modules, not in core.
//
// With no options it has the in-process tier ON, as production does, so a decorator test
// exercises what production runs. A test that measures what reaches the bucket passes
// WithoutLocalCache, by name.
func NewCacheOver(store cacheStore, opts ...CacheOption) *Cache {
	return newCache("test", store, nil, 0, opts...)
}

// newCache builds a Cache. bucketTTL is the bucket's entry TTL, which caps the in-process
// TTL: memory never holds a value longer than the bucket would have. Zero means no cap.
func newCache(name string, store cacheStore, m *streamMetrics, bucketTTL time.Duration, opts ...CacheOption) *Cache {
	o := defaultCacheOptions()
	for _, opt := range opts {
		opt(&o)
	}
	if bucketTTL > 0 && o.localTTL > bucketTTL {
		o.localTTL = bucketTTL
	}
	c := &Cache{
		kv:      store,
		name:    name,
		timeout: cacheOpTimeout,
		delete:  cacheDeleteTimeout,
		bypass:  cacheBypassFor,
		now:     time.Now,
		obs:     m.cacheObserver(name),

		followUpDelay: evictFollowUpDelay,
	}
	c.fuCtx, c.fuCancel = context.WithCancel(context.Background())
	c.obs.init()
	c.local = newLocalCache(o, c.obs)
	if c.local != nil {
		c.obs.initLocal(o.maxEntries, o.maxBytes)
	}
	return c
}

// NewCache returns a Cache over a JetStream KV bucket named for this instance,
// functional area, and the given cache name, creating it with the given TTL if
// it does not yet exist. The name is sanitized into the bucket-name charset.
//
// The bucket is created, bounded and tracked through KeyValueStore like every other
// bucket; only the handle the Cache reads and writes through is the jetstream package's,
// because that is the one whose calls take a context.
//
// The Cache keeps what it reads and writes in process memory for DefaultLocalCacheTTL, or
// ttl if that is shorter; opts change that per cache (see the Cache doc comment).
func (nmgr *NatsManager) NewCache(name string, ttl time.Duration, opts ...CacheOption) (*Cache, error) {
	bucket := CacheBucketName(nmgr.Microservice.InstanceId, nmgr.Microservice.FunctionalArea, name)
	if _, err := nmgr.KeyValueStore(name, bucket, ttl); err != nil {
		return nil, err
	}
	js, err := jetstream.New(nmgr.nc)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), cacheOpenTimeout)
	defer cancel()
	store, err := js.KeyValue(ctx, bucket)
	if err != nil {
		return nil, err
	}
	c := newCache(name, store, nmgr.metrics, ttl, opts...)
	o := defaultCacheOptions()
	for _, opt := range opts {
		opt(&o)
	}
	if o.crossReplica && c.local != nil {
		if err := c.subscribeEvictions(nmgr.NewEvictionBroadcast(name)); err != nil {
			return nil, err
		}
		nmgr.OnReconnect(c.flushLocal)
	}
	nmgr.registerCache(c)
	return c, nil
}

func (nmgr *NatsManager) registerCache(c *Cache) {
	nmgr.cacheMu.Lock()
	nmgr.caches = append(nmgr.caches, c)
	nmgr.cacheMu.Unlock()
}

func (nmgr *NatsManager) flushCacheFollowUps(ctx context.Context) {
	nmgr.cacheMu.Lock()
	caches := append([]*Cache(nil), nmgr.caches...)
	nmgr.cacheMu.Unlock()
	for _, c := range caches {
		c.flushFollowUps(ctx)
	}
}

// subscribeEvictions wires b as this cache's cross-replica eviction channel: Delete
// publishes to it, and what other replicas publish drops entries from this one's memory.
// The subscription is made before the Cache is returned, so no entry is held on a replica
// that cannot yet hear an eviction.
func (c *Cache) subscribeEvictions(b *EvictionBroadcast) error {
	if err := b.Subscribe(c.applyEviction); err != nil {
		return err
	}
	c.evict = b
	return nil
}

// applyEviction drops what a broadcast names from this replica's memory only. It never
// touches the bucket: the replica that made the change already cleared that.
func (c *Cache) applyEviction(e CacheEviction) {
	c.gen.Add(1)
	if e.All {
		c.local.invalidateTenant(e.Tenant)
	}
	for _, k := range e.Keys {
		c.local.invalidate(k)
	}
	c.gen.Add(1)
	c.notifyEviction(e)
}

// flushLocal drops everything held in memory, for a replica that may have missed evictions.
func (c *Cache) flushLocal() {
	c.gen.Add(1)
	c.local.clear()
	c.gen.Add(1)
	c.notifyEviction(CacheEviction{All: true})
}

// OnEviction registers fn to hear of every entry this Cache drops because something changed:
// its own Delete and DeleteMany (their follow-up deletes included), another replica's
// broadcast, a tenant's erasure (All with that Tenant), and a reconnect flush, which is
// reported as All with NO Tenant: every tenant. It is for a caller that keeps an in-process
// answer DERIVED from an entry, so the derived answer is dropped by exactly what drops the
// entry, on this replica and on every other one, rather than by a timer of its own.
//
// fn is told after the entry is gone from memory. It runs inline, on the deleting goroutine
// or the broadcast's subscription, so it must be cheap and must not call back into this
// Cache. A second call replaces the first; nil stops the notices.
func (c *Cache) OnEviction(fn func(CacheEviction)) {
	if fn == nil {
		c.onEvict.Store(nil)
		return
	}
	c.onEvict.Store(&fn)
}

func (c *Cache) notifyEviction(e CacheEviction) {
	if fn := c.onEvict.Load(); fn != nil {
		(*fn)(e)
	}
}

// LocalTTL is how long this Cache keeps a value in process memory, or 0 when the in-process
// tier is off. It exists for the tests that check a service builds its caches as configured.
func (c *Cache) LocalTTL() time.Duration {
	if c.local == nil {
		return 0
	}
	return c.local.ttl
}

// Generation is the eviction counter a cache-aside fill takes BEFORE it reads the database;
// see SetIfUnchanged.
func (c *Cache) Generation() uint64 { return c.gen.Load() }

// SetIfUnchanged is Set for a fill that read its value from the database after taking gen
// from Generation: it writes only if no eviction has been learned of since, and takes the
// write back if one arrived while it was being made. A skipped fill costs one database read
// on the next event and never a wrong answer, which is the direction to fail in.
//
// 🔴 THIS IS WHAT KEEPS A MINUTES-LONG TIME TO LIVE SAFE AGAINST THE CACHE-ASIDE RACE: a
// reader that missed and read the OLD row, overtaken by a commit and its eviction, would
// otherwise write the old value back into the shared bucket AFTER the eviction cleared it.
// The check covers an eviction that reached this replica before the write (its own, or a
// broadcast) and the re-check covers one that arrived during it. A broadcast that arrives
// only after both is covered by the follow-up delete every Delete schedules.
func (c *Cache) SetIfUnchanged(ctx context.Context, key string, value interface{}, gen uint64) error {
	if c.gen.Load() != gen {
		return nil
	}
	if err := c.Set(ctx, key, value); err != nil {
		return err
	}
	if c.gen.Load() != gen {
		opctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), c.delete)
		defer cancel()
		_ = c.kv.Delete(opctx, kvKey(key))
		c.local.invalidate(key)
	}
	return nil
}

// evictFollowUpDelay is how long after a change the evicted keys are deleted a second time.
// It must exceed the longest a fill can take between taking its generation and writing: a
// database read and one bucket write (cacheOpTimeout), which is milliseconds when healthy.
// Two seconds covers a loaded replica without keeping the work pending long.
const evictFollowUpDelay = 2 * time.Second

// evictFollowUpMax bounds the keys waiting for their second delete. Past it a key is not
// followed up: its entry is bounded by the time to live, as it was before the follow-up.
const evictFollowUpMax = 1 << 16

// deleteManyWorkers is how many bucket deletes DeleteMany keeps in flight.
const deleteManyWorkers = 16

// scheduleFollowUp arranges a second delete of keys after followUpDelay, coalescing every
// key evicted in the meantime into one pass. Only a Cache with a cross-replica broadcast does
// it: the race it covers is one replica's late write after another's eviction, and a Cache
// with no other replica cannot have it (its generation check is enough).
func (c *Cache) scheduleFollowUp(keys ...string) {
	if c.evict == nil || c.followUpDelay <= 0 {
		return
	}
	c.fuMu.Lock()
	defer c.fuMu.Unlock()
	if c.fuClosed {
		return
	}
	if c.fuPending == nil {
		c.fuPending = map[string]struct{}{}
	}
	for _, k := range keys {
		if len(c.fuPending) >= evictFollowUpMax {
			break
		}
		c.fuPending[k] = struct{}{}
	}
	if c.fuTimer == nil && len(c.fuPending) > 0 {
		c.fuTimer = time.AfterFunc(c.followUpDelay, c.runFollowUp)
	}
}

// flushFollowUps claims pending keys before the connection drains. Stop can lose to
// an already-started callback, but fuMu gives the pending batch to exactly one of
// them: a callback that has not claimed it yet finds it empty. A callback that
// already claimed it is joined below, within the caller's shutdown budget.
func (c *Cache) flushFollowUps(ctx context.Context) {
	c.fuMu.Lock()
	c.fuClosed = true
	if c.fuTimer != nil {
		c.fuTimer.Stop()
		c.fuTimer = nil
	}
	keys := make([]string, 0, len(c.fuPending))
	for k := range c.fuPending {
		keys = append(keys, k)
	}
	c.fuPending = nil
	c.fuMu.Unlock()
	stop := context.AfterFunc(ctx, c.fuCancel)
	defer stop()
	c.deleteKeys(ctx, keys, false)
	joined := make(chan struct{})
	go func() {
		c.fuRunning.Wait()
		close(joined)
	}()
	select {
	case <-joined:
	case <-ctx.Done():
		// The deadline cancelled fuCtx, so a running follow-up's deletes are returning; give
		// it one delete timeout to unwind rather than draining underneath it.
		c.fuCancel()
		select {
		case <-joined:
		case <-time.After(c.delete):
		}
	}
}

func (c *Cache) runFollowUp() {
	c.fuMu.Lock()
	if c.fuClosed {
		c.fuMu.Unlock()
		return
	}
	// Add under fuMu so closing follow-ups also closes admission to the join.
	c.fuRunning.Add(1)
	defer c.fuRunning.Done()
	keys := make([]string, 0, len(c.fuPending))
	for k := range c.fuPending {
		keys = append(keys, k)
	}
	c.fuPending = nil
	c.fuTimer = nil
	c.fuMu.Unlock()
	c.deleteKeys(c.fuCtx, keys, false)
}

// DeleteMany evicts many entries as Delete evicts one, with up to deleteManyWorkers bucket
// deletes in flight and one broadcast per tenant (split into messages of MaxCacheEvictionKeys),
// so evicting every entry a change touched takes seconds rather than one round trip per key.
func (c *Cache) DeleteMany(ctx context.Context, keys []string) error {
	return c.deleteKeys(ctx, keys, true)
}

func (c *Cache) deleteKeys(ctx context.Context, keys []string, followUp bool) error {
	if len(keys) == 0 {
		return nil
	}
	c.gen.Add(1)
	var wg sync.WaitGroup
	work := make(chan string)
	var mu sync.Mutex
	var first error
	workers := min(deleteManyWorkers, len(keys))
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for k := range work {
				// Ordinary evictions survive caller cancellation; shutdown follow-ups
				// must instead finish within the stop context's remaining budget.
				parent := ctx
				if followUp {
					parent = context.WithoutCancel(ctx)
				}
				opctx, cancel := context.WithTimeout(parent, c.delete)
				start := time.Now()
				err := c.kv.Delete(opctx, kvKey(k))
				cancel()
				c.local.invalidate(k)
				c.obs.observe("delete", time.Since(start))
				c.settle(context.Background(), "delete", false, err)
				if err != nil && !isNotFound(err) {
					mu.Lock()
					if first == nil {
						first = err
					}
					mu.Unlock()
				}
			}
		}()
	}
	for _, k := range keys {
		work <- k
	}
	close(work)
	wg.Wait()
	c.gen.Add(1)
	byTenant := map[string][]string{}
	for _, k := range keys {
		t := tenantOfKey(k)
		byTenant[t] = append(byTenant[t], k)
	}
	for t, ks := range byTenant {
		c.notifyEviction(CacheEviction{Tenant: t, Keys: ks})
	}
	if c.evict != nil {
		for t, ks := range byTenant {
			if err := c.evict.Publish(t, ks); err != nil {
				log.Warn().Err(err).Str("cache", c.name).Int("keys", len(ks)).
					Msg("A key-value cache eviction could not be broadcast; other replicas serve the entries " +
						"from memory until they expire")
			}
		}
	}
	if followUp {
		c.scheduleFollowUp(keys...)
	}
	if first != nil {
		log.Warn().Err(first).Str("cache", c.name).Int("keys", len(keys)).
			Msg("A key-value cache eviction failed; the entry is served until its TTL expires")
	}
	return first
}

// tenantOfKey is the tenant a cache key is filed under: the text before the first
// separator, or the whole key when it has none (see WithCrossReplicaEviction).
func tenantOfKey(key string) string {
	if i := strings.Index(key, kvTenantSeparator); i >= 0 {
		return key[:i]
	}
	return key
}

// Set stores value under key, JSON-encoding it. The entry expires after the
// bucket TTL configured at construction. While the cache is bypassed it returns
// ErrCacheUnavailable without trying. Only a write the bucket accepted is also kept in
// process memory, so memory never holds what the bucket would not return; a write that
// failed drops what memory held for the key, since it may have landed anyway.
func (c *Cache) Set(ctx context.Context, key string, value interface{}) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	probe, ok := c.admit()
	if !ok {
		c.obs.bypassed("set")
		return ErrCacheUnavailable
	}
	opctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	start := time.Now()
	_, err = c.kv.Put(opctx, kvKey(key), data)
	c.obs.observe("set", time.Since(start))
	c.settle(ctx, "set", probe, err)
	if err == nil {
		// data is this call's own encoding, which no caller can reach.
		c.local.put(key, data, c.now())
	} else {
		// A failed Put may still have landed (a timeout the bucket applied anyway), so what
		// memory held for the key is no longer known to match the bucket. Drop it.
		c.local.invalidate(key)
	}
	return err
}

// Get loads the entry for key into dest (a pointer) and reports whether it was
// present. A miss returns (false, nil). Any other outcome that did not find the value
// returns an error — a transport or decode error, or ErrCacheUnavailable while the cache
// is bypassed — so callers can degrade a miss-or-error to a DB lookup and no failure is
// ever mistaken for the key being absent.
//
// A value held in process memory and not yet expired is answered from there, before the
// breaker is consulted and without a round trip. Otherwise the bucket is asked, and a value
// it returns is kept in memory for the next Get (a miss is not).
func (c *Cache) Get(ctx context.Context, key string, dest interface{}) (bool, error) {
	if data, ok := c.local.get(key, c.now()); ok {
		if err := json.Unmarshal(data, dest); err != nil {
			return false, err
		}
		return true, nil
	}
	value, gen, found, err := c.fetch(ctx, key)
	if err != nil || !found {
		return false, err
	}
	// A decode error is returned but not fed to the breaker: the bucket answered.
	if err := json.Unmarshal(value, dest); err != nil {
		return false, err
	}
	// A copy: the entry's buffer belongs to the client library, and memory must hold
	// bytes nothing else can write to.
	c.local.fill(key, bytes.Clone(value), c.now(), gen)
	return true, nil
}

// fetch asks the bucket for key, after a miss in memory: the half of Get that is the same
// whatever the caller decodes into. found is false, with a nil error, for a miss. gen is
// the in-process tier's generation from before the read, to be handed to fill.
func (c *Cache) fetch(ctx context.Context, key string) (value []byte, gen uint64, found bool, err error) {
	// Read before asking the bucket: a Set or Delete that lands while the read is in
	// flight moves it, and the fill is then dropped.
	gen = c.local.generation()
	probe, ok := c.admit()
	if !ok {
		c.obs.bypassed("get")
		return nil, gen, false, ErrCacheUnavailable
	}
	opctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	start := time.Now()
	entry, err := c.kv.Get(opctx, kvKey(key))
	c.obs.observe("get", time.Since(start))
	c.settle(ctx, "get", probe, err)
	if err != nil {
		if isNotFound(err) {
			return nil, gen, false, nil
		}
		return nil, gen, false, err
	}
	return entry.Value(), gen, true, nil
}

// GetFromMemory is Get answered from process memory alone: it never asks the bucket and
// never waits. found reports a value held in memory and not expired, decoded into dest.
// When it is false, the caller asks Get, and Get counts the lookup: a miss here is not
// counted, so a key read through GetFromMemory and then Get counts one lookup, as a Get
// alone would. A value that does not decode is returned as Get returns it, as an error.
//
// It is for a caller about to read several keys from different caches: the keys memory
// holds cost no goroutine, and only the rest are worth asking the bucket for at once.
func (c *Cache) GetFromMemory(key string, dest interface{}) (bool, error) {
	data, ok := c.local.peek(key, c.now())
	if !ok {
		return false, nil
	}
	if err := json.Unmarshal(data, dest); err != nil {
		return false, err
	}
	return true, nil
}

// Delete evicts an entry, tolerating a miss. Used to invalidate a cached entry
// on mutation so a stale value is not served (bounded further by the TTL).
//
// It clears the bucket FIRST and this process's memory SECOND, whatever the bucket
// answered. The other order would let a Get running between the two read the old value
// from the bucket and put it back in memory. Other replicas' memory is not reached: they
// keep what they hold until it expires, at most DefaultLocalCacheTTL.
//
// 🔴 IT IS NEVER SKIPPED, AND IT OUTLIVES ITS CALLER. A skipped or abandoned eviction
// leaves a stale entry that is served, as a wrong answer, once the cache is read again —
// whereas a skipped read is only a slower one. So Delete ignores the breaker, runs on a
// context its caller cannot cancel (the mutation it follows has already committed; a
// client hanging up now must not leave the old value behind), and is bounded by
// cacheDeleteTimeout. Its outcome still feeds the breaker, and a failure is logged here
// because every call site discards it.
func (c *Cache) Delete(ctx context.Context, key string) error {
	opctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), c.delete)
	defer cancel()
	start := time.Now()
	c.gen.Add(1)
	err := c.kv.Delete(opctx, kvKey(key))
	c.local.invalidate(key)
	c.gen.Add(1)
	c.notifyEviction(CacheEviction{Tenant: tenantOfKey(key), Keys: []string{key}})
	c.publishEviction(key)
	c.scheduleFollowUp(key)
	c.obs.observe("delete", time.Since(start))
	c.settle(context.Background(), "delete", false, err)
	if err != nil && !isNotFound(err) {
		sum := sha256.Sum256([]byte(key))
		log.Warn().Err(err).Str("cache", c.name).Str("keyHash", hex.EncodeToString(sum[:8])).
			Msg("A key-value cache eviction failed; the entry is served until its TTL expires")
		return err
	}
	return nil
}

// publishEviction tells the other replicas to drop key from memory, when this cache has a
// broadcast. It never fails the Delete: the bucket is already clear, and a lost message
// leaves the other replicas' copies to expire, which is the in-process TTL.
func (c *Cache) publishEviction(key string) {
	if c.evict == nil {
		return
	}
	tenant := tenantOfKey(key)
	if err := c.evict.Publish(tenant, []string{key}); err != nil {
		sum := sha256.Sum256([]byte(key))
		log.Warn().Err(err).Str("cache", c.name).Str("keyHash", hex.EncodeToString(sum[:8])).
			Msg("A key-value cache eviction could not be broadcast; other replicas serve the entry from " +
				"memory until it expires")
	}
}

// admit decides whether an operation may go to the store. It lets everything through
// while the breaker is closed, nothing while it is open, and exactly one probe once the
// bypass has run out.
func (c *Cache) admit() (probe bool, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.openUntil.IsZero() {
		return false, true
	}
	if c.now().Before(c.openUntil) || c.probing {
		c.bypassed++
		return false, false
	}
	c.probing = true
	return true, true
}

// settle feeds one operation's outcome to the breaker. ctx is the CALLER's context,
// which is what tells a cache that did not answer apart from a caller that stopped
// waiting.
//
// 🔴 ONLY THE PROBE CLOSES THE BREAKER. Several resolvers share one Cache, so when one of
// them times out and opens it, the others usually have reads already in flight to
// replicas that are fine, and those come back in milliseconds, after the failure. If any
// success closed the breaker, one of them would close it almost at once, every caller
// would go back to drawing the silent replica a third of the time, and the log would
// flap between "stopped answering" and "answering again" on every failure.
func (c *Cache) settle(ctx context.Context, op string, probe bool, err error) {
	if err != nil && !isNotFound(err) {
		if ctx.Err() == nil {
			c.obs.failure(op, failureReason(err))
		}
	}
	fault := err != nil && !isNotFound(err) && ctx.Err() == nil && isCacheFault(err)

	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	switch {
	case fault && c.openUntil.IsZero():
		c.openUntil = now.Add(c.bypass)
		c.since = now
		c.bypassed = 0
		c.obs.setUnavailable(true)
		log.Warn().Err(err).Str("cache", c.name).Str("op", op).Dur("bypassFor", c.bypass).
			Msg("A key-value cache stopped answering; its lookups go to the database until it does")
	case fault && probe:
		c.openUntil = now.Add(c.bypass)
		c.probing = false
	case probe && err != nil && !isNotFound(err):
		// The probe failed for a reason that is not the cache's (the caller gave up, or
		// the bucket answered with an error): no verdict, so the next caller probes.
		c.probing = false
	case probe:
		// The probe got an answer, a miss included: the cache is answering again.
		c.obs.setUnavailable(false)
		log.Info().Str("cache", c.name).Dur("unavailableFor", now.Sub(c.since)).Int64("bypassed", c.bypassed).
			Msg("A key-value cache is answering again")
		c.openUntil = time.Time{}
		c.probing = false
	}
}

// isNotFound reports a miss, which is a healthy answer. The second arm is for test
// doubles written against the older sentinel.
func isNotFound(err error) bool {
	return errors.Is(err, jetstream.ErrKeyNotFound) || errors.Is(err, nats.ErrKeyNotFound)
}

// isCacheFault reports an error that says the cache could not be reached in time, as
// opposed to one the bucket answered with.
func isCacheFault(err error) bool {
	return isTimeout(err) ||
		errors.Is(err, nats.ErrNoResponders) ||
		errors.Is(err, jetstream.ErrNoStreamResponse) ||
		errors.Is(err, nats.ErrConnectionClosed) ||
		errors.Is(err, nats.ErrConnectionDraining)
}

func isTimeout(err error) bool {
	return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, nats.ErrTimeout)
}

// failureReason is the metric label for a failed operation: two values, on purpose.
func failureReason(err error) string {
	if isTimeout(err) {
		return "timeout"
	}
	return "error"
}
