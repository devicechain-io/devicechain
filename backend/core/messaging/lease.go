// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/devicechain-io/dc-microservice/kv"
	"github.com/google/uuid"
	nats "github.com/nats-io/nats.go"
	"github.com/rs/zerolog/log"
)

// leaseBucket is the JetStream KV bucket holding partition-ownership leases for
// an instance. It names its entry in the kv inventory, which selects its disk
// ceiling (kv.BucketLeases, a State bucket — a refused write fails an Acquire).
const leaseBucket = kv.BucketLeases

// DefaultLeaseTTL is the platform fencing window every Class-3 lease user passes
// to NewDistributedLease. It MUST be identical across all of them, because they
// share one instance bucket and the bucket's TTL is a single value (a divergent
// TTL is rejected at construction; see NewDistributedLease). It does not need to
// exceed the consumer AckWait: renewal runs on its own goroutine (KeepAlive), so
// a processing-loop stall clearing a batch does not starve renewal — the TTL only
// has to survive a GC pause or a brief NATS blip, which this comfortably does,
// with a renewal interval of <= TTL/3 (~10s).
//
// 🔴 THAT LAST SENTENCE IS LOAD-BEARING FOR DETECT IN A WAY IT IS NOT FOR THE OTHERS.
// A blip longer than this window now ends DETECT's leadership term and rebuilds it —
// a snapshot restore, three view builds and a full replay — where the NATS client
// would previously have ridden the outage out transparently and the durable position
// (which is server-side) would have needed nothing replayed. A 30s broker failover is
// exactly the event the messaging HA rig exercises. Raising this TTL widens the
// handover window a fresh leader must wait out before it reads any state; lowering it
// makes an ordinary blip a rebuild. Neither is free, and both move every Class-3
// operator at once, since the bucket carries one TTL.
const DefaultLeaseTTL = 30 * time.Second

var (
	// ErrLeaseHeld is returned by Acquire when another replica already owns the
	// partition. It is not a failure: the caller becomes a WARM STANDBY that binds
	// no input consumer and does nothing but retry acquisition, which is the
	// intended HA posture (ADR-070 decision 4a). Distinguishing it from a real
	// error is why it is a sentinel.
	ErrLeaseHeld = errors.New("messaging: partition lease already held by another owner")
	// ErrNotHolder is returned once this lease is DEFINITIVELY no longer ours — its
	// validity window (last successful renewal + TTL) has elapsed, or it was released.
	// The caller must stop consuming and tear down its keyed state (ADR-070 M3
	// self-eviction), then RELEASE this lease and Acquire a fresh one to recover
	// (Release clears our own now-stale entry so the re-Acquire is not blocked by it).
	// A single failed Renew is NOT this: see Renew. Release and ReleaseWithin also wrap
	// it, to say there was no entry of ours left to delete.
	ErrNotHolder = errors.New("messaging: lease is no longer held by this owner")
	// ErrStaleEpoch is returned by Fence.RejectIfStale for a downstream write whose
	// epoch predates the newest owner seen for the partition (ADR-070 decision 4b).
	ErrStaleEpoch = errors.New("messaging: write carries a stale ownership epoch")
)

// DistributedLease mints fenced single-owner leases across all replicas of a
// service, backed by NATS JetStream KV optimistic concurrency — the same
// substrate as DistributedLock, but built for a DIFFERENT shape of coordination.
//
// A lock (lock.go) is a short critical section held for the duration of one
// guarded call; a lease is LONG-LIVED partition ownership held for the lifetime
// of a leader, kept alive by renewal and carrying a fence token so a handover
// race cannot corrupt downstream state (ADR-070). Only Class-3 stateful operators
// (DETECT, the Sparkplug adapter) take leases; Class 1/2 services must not — a
// lease there is pure SPOF and a throughput ceiling. The one exception is
// event-sources' external MQTT source, which is single-owner per SOURCE rather than
// per service: one MQTT session receives every message on its filter and that path
// carries no dedup id, so a second reader would store everything twice. A pod that
// does not own the source still serves everything else, and one session was that
// source's throughput ceiling already.
//
// Acquisition is a KV Create, which fails when the key already exists, so exactly
// one replica per partition wins; the bucket's TTL auto-expires a lease whose
// holder crashed or stalled past renewal, freeing the partition for a standby.
type DistributedLease struct {
	kv  nats.KeyValue
	ttl time.Duration
	// m is the owning manager's lease instrumentation; nil (a no-op) for a
	// DistributedLease built as a struct literal.
	m *leaseMetrics
	// afterHistory, when non-nil, is called by Acquire between the history read and the
	// write. It exists so a test can park in the window between observing a release and
	// acquiring over it — the window a clean verdict must not survive a change in. nil
	// in production, and set before the DistributedLease is shared.
	afterHistory func()
}

// NewDistributedLease returns a DistributedLease over the instance lease bucket,
// creating it with the given TTL if needed.
//
// The lease bucket is SHARED across every Class-3 operator in the instance, and a
// KV bucket has one TTL — the fencing window everything is sized against — so all
// callers must pass the SAME ttl (DefaultLeaseTTL). KeyValueStore reconciles only
// an existing bucket's byte ceiling, not its TTL, so a second caller requesting a
// different TTL would otherwise SILENTLY inherit the first's window — a wrong,
// unenforceable fencing window. We fail closed on that instead: a divergent TTL is
// a loud startup error, not a silent misconfiguration.
func (nmgr *NatsManager) NewDistributedLease(ttl time.Duration) (*DistributedLease, error) {
	bucket := LeaseBucketName(nmgr.Microservice.InstanceId)
	store, err := nmgr.KeyValueStore(leaseBucket, bucket, ttl)
	if err != nil {
		return nil, err
	}
	status, err := store.Status()
	if err != nil {
		return nil, err
	}
	if status.TTL() != ttl {
		return nil, fmt.Errorf("messaging: lease bucket %q already exists with TTL %s but this caller "+
			"requested %s — every Class-3 lease user in an instance must agree on the lease TTL, since "+
			"it is the shared fencing window. Align the TTL (DefaultLeaseTTL) or drain the bucket",
			bucket, status.TTL(), ttl)
	}
	var m *leaseMetrics
	if nmgr.metrics != nil {
		m = nmgr.metrics.leases
	}
	return &DistributedLease{kv: store, ttl: ttl, m: m}, nil
}

// Acquire attempts to take ownership of a partition. On success it returns a held
// Lease carrying the ownership epoch; if another replica already owns the
// partition it returns ErrLeaseHeld and the caller becomes a warm standby.
//
// The partition key namespaces ownership within the shared instance bucket, so it
// must be globally unique across every Class-3 operator in the instance (e.g.
// "detect:<tenant>", "sparkplug"), the same discipline DistributedLock.WithLock
// applies to lock names.
//
// The returned Lease carries the handover verdict for THIS acquisition
// (Lease.HandoverClean): whether the entry it replaced was an explicit release.
//
// HOW IT IS COUNTED (lease_metrics.go). A partition another replica holds is answered
// by ONE read, a Get, and counted as a standby refusal, never as ownership. Only a
// partition that read finds empty goes on to the history read and then the write, so a
// successful acquisition is counted with whether its predecessor released (a clean
// handover) or not (an unclean one). The history cannot be read afterwards — our write
// replaces the marker it looks for — and asking it on every standby retry would put a
// consumer creation on each, which is why the Get comes first: it is also one round
// trip fewer than a Create refused on a held key, which reads the entry after its write
// is refused.
//
// 🔴 A CLEAN VERDICT IS BOUND TO THE REVISION IT WAS READ AT. Reading the history and
// then writing is two round trips, and the key can move between them: another replica
// can acquire the partition and then EXPIRE under a still-running owner, after which a
// plain Create succeeds on an empty key — and a verdict read before that would call the
// handover clean while that intervening owner may still be writing. So when the history
// shows a release at revision R, the write is a revision-checked Update against R: it
// lands only if that very release marker is still the key's last state, which is the
// proof. If it is refused, the key moved; the acquisition falls back to a Create and is
// classified UNCLEAN, never clean.
//
// Either write leaves the same entry — the holder uuid as a Put — that a Create over a
// delete marker leaves (nats.go's Create is itself an Update against the marker's
// revision in that case), so a replica on an older release contending for the same key
// sees nothing different.
//
// The write stays the decision. A Get answered by a lagging replica can only make a
// free partition look held for one retry, or a held one look free, in which case the
// write is refused and the standby is counted as one.
func (l *DistributedLease) Acquire(partition string) (*Lease, error) {
	key := kvKey(partition)
	label := leaseLabel(partition)
	l.m.see(label)
	if _, err := l.kv.Get(key); err == nil {
		l.m.standby(label)
		return nil, ErrLeaseHeld
	} else if !errors.Is(err, nats.ErrKeyNotFound) {
		l.m.acquireError(label)
		return nil, err
	}
	markerRev, released := l.priorRelease(key)
	if l.afterHistory != nil {
		l.afterHistory()
	}
	holder := uuid.NewString()
	// NOT COVERED: a write applied with its reply lost. The entry carries a uuid that
	// no Lease remembers, so the next Acquire mints a fresh one, reads ErrLeaseHeld
	// until the entry expires, and then pays the handover wait. ownRevision cannot
	// claim it, because holder identity is per call. Renew and Release, whose lease
	// knows its uuid, do recover the same lost-reply case.
	// Anchor before sending: the broker applies the write before its reply arrives.
	sent := time.Now()
	clean := false
	var rev uint64
	var err error
	if released {
		rev, err = l.kv.Update(key, []byte(holder), markerRev)
		clean = err == nil
		if errors.Is(err, nats.ErrKeyRevisionMismatch) {
			// The release we read is no longer the key's last state. Whatever replaced
			// it — another owner's entry, live or expired, or a later release — is not
			// evidence this acquisition can lean on, so it is taken as unclean.
			sent = time.Now()
			rev, err = l.kv.Create(key, []byte(holder))
		}
	} else {
		rev, err = l.kv.Create(key, []byte(holder))
	}
	if errors.Is(err, nats.ErrKeyExists) {
		l.m.standby(label)
		return nil, ErrLeaseHeld
	}
	if err != nil {
		l.m.acquireError(label)
		return nil, err
	}
	lease := &Lease{kv: l.kv, key: key, holder: holder, epoch: rev, ttl: l.ttl, rev: rev, lastRenew: sent,
		m: l.m, label: label, handoverClean: clean}
	l.m.acquired(lease, clean)
	return lease, nil
}

// priorRelease reads the key's history and, when its most recent state is an explicit
// release (a Delete or Purge marker), returns that marker's revision. Anything else —
// a never-held key, an aged-out marker, a live or expired entry, an error reaching the
// history — answers false: see PriorOwnerReleasedCleanly for why that is the safe way
// to fail.
func (l *DistributedLease) priorRelease(key string) (rev uint64, released bool) {
	entries, err := l.kv.History(key)
	if err != nil || len(entries) == 0 {
		return 0, false
	}
	last := entries[len(entries)-1]
	if op := last.Operation(); op != nats.KeyValueDelete && op != nats.KeyValuePurge {
		return 0, false
	}
	return last.Revision(), true
}

// PriorOwnerReleasedCleanly reports whether the partition's most recent state is an
// EXPLICIT release rather than an entry that expired underneath a running owner.
//
// 🔴 IT IS AN OBSERVATION, NOT A HANDOVER VERDICT. It is bound to no acquisition:
// between this read and a later Acquire another replica can take the partition and
// expire under a still-running owner, and this answer would still say clean. A caller
// deciding whether to skip its handover wait asks the Lease that Acquire returned
// (Lease.HandoverClean), whose verdict is conditional on the very revision it read.
//
// The lease bucket does not set History, so it keeps a depth of one: an acquisition
// replaces the delete marker this looks for, and after acquiring there is nothing left
// to read.
//
// 🔴 WHY THE QUESTION MATTERS. An absent key has THREE causes, not two: nothing ever
// held the partition, the previous owner released it, or the previous owner's entry
// TTL-EXPIRED WHILE IT WAS STILL RUNNING. Only the middle one proves there is no
// zombie, because a release happens last — after that owner has stopped every loop
// and flushed. The third is the dangerous case and it is invisible to Acquire, which
// succeeds first try in all three: a replica partitioned from NATS but still
// processing holds its own validity window past the moment the server forgot it, so
// a successor that skipped its handover wait would read state that owner is still
// writing.
//
// Get cannot separate them either — it answers ErrKeyNotFound for a released key and
// an expired one alike (measured). The history can: a Release leaves a DELETE
// operation, an expiry leaves nothing.
//
// It fails toward WAITING. A never-held partition, a delete marker that has itself
// aged out (it expires on the same TTL), and any error reaching the history all read
// as unclean — each costing a handover wait that was not strictly needed, which is
// the safe direction.
func (l *DistributedLease) PriorOwnerReleasedCleanly(partition string) bool {
	_, released := l.priorRelease(kvKey(partition))
	return released
}

// Lease is one acquired ownership of a partition. It is safe for concurrent use by
// a KeepAlive renewer goroutine alongside a processing loop gating on WatchHolder's
// Holder.
//
// ONE renewer is the intended shape (KeepAlive is that goroutine), but since renewMu
// began serializing the whole read-rev/write/store-rev sequence, that is DESIGN
// INTENT rather than a correctness constraint: a second concurrent Renew now waits
// and then reads the revision the first stored, so its CAS lands rather than losing
// to a revision it never saw. This comment used to say "do NOT call Renew from more
// than one goroutine" and meant it — before renewMu, two renewers could read the same
// rev and one would take a CAS failure indistinguishable from a takeover.
//
// Holder.Held() is the ONLY supported way to ask "do I still own this?" on a
// processing loop, and the reason is a performance one that a second, more obvious
// spelling would quietly break: Held() answers from an atomic flag ANDed with the
// validity window, so it never blocks and never makes a round trip, and a term
// evaluates it once per message. A "just Get the key and compare" accessor reads
// like the natural alternative and is not one — it puts a KV request on that path.
// The Lease deliberately does not offer one.
//
// RELEASE AND RENEW ARE SERIALIZED HERE, NOT BY THE CALLER (renewMu). Both write
// under a CAS on rev, and Renew necessarily performs its KV round trip holding the
// revision it read before the write landed, so a Release running in that gap would
// delete against a revision the server had already superseded — the CAS fails, the
// just-renewed entry survives, and the partition is claimed by nobody until it
// expires. Release therefore WAITS for an in-flight renew instead of requiring
// every call site to stop its renewer first. Pinned by
// TestReleaseWaitsForAnInFlightRenew.
type Lease struct {
	kv     nats.KeyValue
	key    string
	holder string        // uuid identifying THIS acquisition; a takeover writes a different one
	ttl    time.Duration // the fencing window, for validity checks (see stillValid)

	// m and label are the lease's instrumentation and its bounded series label (never
	// the holder or the epoch; see leaseLabel). m is nil for a Lease built as a struct
	// literal, and every use of it is then a no-op.
	m     *leaseMetrics
	label string
	// termEnded is set by the FIRST of a release or a loss of ownership, and whichever
	// sets it decides how the term is counted: a release is never counted as a loss, a
	// loss is counted once however many paths notice it (the holder watch, then
	// KeepAlive), and the holder watch seeing our own release's delete is not a loss.
	termEnded atomic.Bool

	// epoch is the KV revision at Acquire, and it is IMMUTABLE for this ownership
	// (ADR-070 M1). It is the token stamped onto every downstream write and checked
	// by Fence.RejectIfStale. It must NOT track the current KV revision: Renew
	// writes to refresh the TTL and thereby increments the revision, so advertising
	// the current revision would make the owner's own renewals fence its own
	// in-flight writes. KV revisions are monotonic within one stream incarnation,
	// so a later owner's Acquire epoch always exceeds an earlier owner's — a stream
	// recreate / KV restore resets that and is a fence-invalidation event (quiesce
	// and re-stamp; see ADR-070 decision 4b DR caveat). Written once at
	// construction, so Epoch() reads it without the mutex.
	epoch uint64

	// handoverClean is Acquire's verdict on the entry this acquisition replaced (see
	// HandoverClean). Written once at construction.
	handoverClean bool

	// renewMu serializes the two CAS WRITERS of the entry — Renew's Update and
	// Release's Delete — across their whole read-rev/write/store-rev sequence, so
	// neither can observe rev mid-flight (see the type comment).
	//
	// 🔴 IT IS A SECOND MUTEX ON PURPOSE, AND THE RENEW ROUND TRIP MUST NOT MOVE UNDER
	// mu. mu is the READ lock on the term-gate path: Holder.Held() takes it through
	// stillValid() for every term-gated message (the DETECT reader gate, ADR-070), and
	// Held() itself never blocks or makes a round trip. Widening mu to cover an Update
	// would stall every gated read for as long as that request takes — up to the NATS
	// request timeout — on each renew.
	//
	// The claim is now unqualified — NO Lease method holds mu across a round trip —
	// and what enforces it is a pair of tests rather than this comment. A Lease has
	// exactly two KV WRITERS, the two named above, and there is one test per writer:
	// TestHeldDoesNotBlockOnARenewRoundTrip and TestHeldDoesNotBlockOnAReleaseRoundTrip
	// park one each and assert Holder.Held() still answers while it is outstanding.
	// Both fail if that write moves under mu. A third writer added to this type needs
	// its own park-and-answer case, or it is covered by review only. (A writer may
	// write a second time in one call, at a revision ownRevision adopted after a
	// refused CAS; that write is the same call, under the same renewMu and outside mu.)
	//
	// Writers, not round trips, is the right count to check against: WatchHolder and
	// the rebind in Holder.run also make one (kv.Watch creates a consumer), and so does
	// ownRevision's READ, which runs under renewMu only, on the refused-CAS path. None
	// of them takes mu, so the claim above holds for them too — but a reader auditing
	// "two" against the source should be counting the CAS writers, or the number will
	// not add up.
	//
	// LOCK ORDER IS renewMu THEN mu, NEVER THE REVERSE. Only Renew and Release take
	// renewMu, and each takes it first and releases it by defer; every other path
	// (stillValid, Holder.Held) takes mu alone and never reaches for renewMu, so the
	// two cannot cycle. Were a path ever to hold mu across a round trip it could make a
	// renewMu holder WAIT, but still never deadlock it.
	renewMu sync.Mutex

	// afterUpdate, when non-nil, is called by Renew after the KV Update has RETURNED
	// and before the mu that stores the new revision is taken. It exists so a test can
	// park on the one interleaving a KV interposer structurally cannot reach: an
	// interposer can only park INSIDE the store's call, and by the time this point is
	// reached the store has already returned. Both halves of the renewMu span need a
	// park point, or half the invariant is pinned by review only.
	//
	// nil in production, and set once before the Lease is shared with any goroutine.
	// See TestReleaseWaitsForRenewToStoreItsRevision.
	afterUpdate func()

	mu sync.Mutex
	// rev is the latest KV revision of our entry, used for the CAS on the next
	// Renew/Release. Unlike epoch it ADVANCES on every successful Renew.
	rev uint64
	// lastRenew anchors the validity window: we still hold the lease until
	// lastRenew+ttl even when NATS is briefly unreachable, because no standby can
	// Acquire our partition until the server-side entry TTL-expires. Refreshed on
	// every successful Renew, anchored at the send so reply latency cannot extend
	// our window past the broker's expiry.
	lastRenew time.Time
	released  bool
}

// Epoch returns the immutable ownership epoch to stamp onto downstream writes.
func (lease *Lease) Epoch() uint64 { return lease.epoch }

// HandoverClean reports whether THIS acquisition replaced an explicit release by the
// previous owner — the proof that owner stopped before letting go, so a successor may
// skip its handover wait. It is false for everything else: a never-held partition, an
// entry that expired under its owner, an aged-out release marker, and any acquisition
// whose key moved between its history read and its write (see Acquire). Fixed at
// Acquire, so it reads no lock.
func (lease *Lease) HandoverClean() bool { return lease.handoverClean }

// Renew refreshes the lease TTL, extending ownership. It is a revision-checked KV
// Update: on success it resets the entry's age (and thus its TTL), advances the
// CAS revision for the next Renew, and re-anchors the validity window — but it
// PRESERVES the advertised epoch (M1).
//
// A non-nil return means the renewal did not land. That is NOT by itself proof of
// lost ownership: it may be a transient NATS blip, during which we still hold the
// lease until our validity window elapses (no standby can Acquire until the
// server expires the entry). KeepAlive is what converts a persistent failure into
// definitive loss at the window boundary; a caller renewing by hand should do the
// same rather than self-evict on one failed Renew.
func (lease *Lease) Renew() error {
	// renewMu spans reading rev, the write, and storing the new revision, so a
	// concurrent Release cannot delete against a revision this Update has already
	// superseded. mu is taken only around the field accesses — never across the round
	// trip, which would block Holder.Held() (see the Lease type comment).
	lease.renewMu.Lock()
	defer lease.renewMu.Unlock()

	lease.mu.Lock()
	if lease.released {
		lease.mu.Unlock()
		return ErrNotHolder
	}
	rev := lease.rev
	lease.mu.Unlock()

	sent := time.Now()
	newRev, err := lease.kv.Update(lease.key, []byte(lease.holder), rev)
	if errors.Is(err, nats.ErrKeyRevisionMismatch) && lease.withinWindow() {
		// 🔴 A REFUSED CAS IS NOT PROOF SOMEONE ELSE OWNS THE ENTRY. A JetStream publish
		// can be applied and then lose its reply — a server shutting JetStream down for
		// lame-duck mode, a stream leader moving mid-request, or a write buffered across
		// a disconnect that the client flushes on reconnect long after it gave up waiting.
		// The write landed and rev still names the revision before it, so without this
		// every later Renew (and the Release) fails its CAS against our OWN entry: the
		// owner loses at its window end a partition nobody else holds, cannot release
		// it, and the successor waits for expiry and then for its handover period.
		//
		// The holder id is the proof (ownRevision). Adoption runs only after a
		// MISMATCH — a fast answer from a broker that is up — never after a timeout or a
		// missing responder, so a Renew failing during an outage makes no extra read.
		// The window is checked again after the read, so the adopting Update STARTS
		// inside the window: a Renew still overruns the window end by at most one API
		// timeout, the same bound a plain Renew has, which is what DETECT's termSlack
		// budgets for.
		if cur, ours, gerr := lease.ownRevision(); gerr == nil && ours && lease.withinWindow() {
			sent = time.Now()
			newRev, err = lease.kv.Update(lease.key, []byte(lease.holder), cur)
		}
	}
	if err != nil {
		lease.m.renewFailed(lease.label)
		return err
	}
	if lease.afterUpdate != nil {
		lease.afterUpdate()
	}

	lease.mu.Lock()
	lease.rev = newRev
	lease.lastRenew = sent
	lease.mu.Unlock()
	return nil
}

// KeepAlive renews the lease on this goroutine at the given interval until ctx is
// cancelled (returns nil) or ownership is DEFINITIVELY lost (returns ErrNotHolder).
// Callers run it in a DEDICATED goroutine, never inline on the processing loop
// (ADR-070 M4): a loop that stalls clearing a batch must not also starve renewal.
// interval must be well under the lease TTL (<= TTL/3).
//
// A single failed renewal does not end it: a transient NATS blip is ridden out —
// we keep the lease until its validity window (last success + TTL) elapses,
// retrying on each tick — so a shared broker hiccup does not evict every owner at
// once (which, together with re-Acquire hitting our own not-yet-expired entry,
// would be a fleet-wide, TTL-long outage). Only once the window has elapsed with
// no successful renewal is loss certain. On a genuine takeover, renewals keep
// failing and this converges within one TTL; the Holder watch (WatchHolder) sees a
// successor's Put and flips the gate sooner.
func (lease *Lease) KeepAlive(ctx context.Context, interval time.Duration) error {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if err := lease.Renew(); err != nil && !lease.stillValid() {
				lease.endTerm(leaseLostExpired)
				return ErrNotHolder
			}
		}
	}
}

// stillValid reports whether the lease is within its validity window: held, not
// released, and last successfully renewed less than a TTL ago. It is the window half
// of Holder.Held(), so it is evaluated per term-gated message: field reads under mu
// only, no round trip.
func (lease *Lease) stillValid() bool {
	lease.mu.Lock()
	defer lease.mu.Unlock()
	return !lease.released && lease.withinWindowLocked()
}

// termOpen is the held gauge's question: the term has not ended (no release, no loss
// recorded) and the validity window is open.
func (lease *Lease) termOpen() bool {
	return !lease.termEnded.Load() && lease.stillValid()
}

// endTerm ends this lease's term for the metrics, once. cause is a leaseLost* value
// for a loss of ownership, or "" for a release; only the first call counts.
func (lease *Lease) endTerm(cause string) {
	if lease.termEnded.CompareAndSwap(false, true) {
		lease.m.ended(lease, cause)
	}
}

// withinWindow reports whether the last successful renewal is less than a TTL old,
// whether or not the lease has been released. Release's retries and Renew's
// own-revision adoption ask this rather than stillValid: a release in progress has
// already set released, and the question they need answered is whether the entry on
// the server can still be ours, not whether we still claim it.
func (lease *Lease) withinWindow() bool {
	lease.mu.Lock()
	defer lease.mu.Unlock()
	return lease.withinWindowLocked()
}

// windowRemaining is how long until the validity window closes (<= 0 once it has).
// A retrying release sleeps no longer than this, so a window closing mid-backoff ends
// the backoff.
func (lease *Lease) windowRemaining() time.Duration {
	lease.mu.Lock()
	defer lease.mu.Unlock()
	return lease.windowRemainingLocked()
}

// withinWindowLocked reports whether the validity window is still open; mu must be held.
func (lease *Lease) withinWindowLocked() bool { return lease.windowRemainingLocked() > 0 }

// windowRemainingLocked is the one spelling of the window arithmetic; mu must be held.
func (lease *Lease) windowRemainingLocked() time.Duration {
	return lease.ttl - time.Since(lease.lastRenew)
}

// ownRevision answers, after a CAS write was refused, whether the entry on the server
// is still OURS — carries this acquisition's holder id — and at which revision.
//
// 🔴 THE HOLDER ID IS THE PROOF, NOT THE REVISION. A JetStream publish can be applied
// and lose its acknowledgement (see Renew), so a refused CAS may be refusing a
// revision we ourselves superseded. The value is a uuid minted per Acquire: no other
// acquisition can have written it, so an entry carrying it is ours whatever its
// revision. Anything else — a foreign holder, a missing or deleted key — is NOT ours,
// and an error reaching the server is reported as an error, never as an answer.
//
// It takes no lock. Its callers hold renewMu, and mu is never held across this round
// trip (see the Lease type comment).
func (lease *Lease) ownRevision() (rev uint64, ours bool, err error) {
	entry, err := lease.kv.Get(lease.key)
	if errors.Is(err, nats.ErrKeyNotFound) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	if string(entry.Value()) != lease.holder {
		return 0, false, nil
	}
	return entry.Revision(), true, nil
}

// releaseRetryMin and releaseRetryMax pace ReleaseWithin's retries while the broker
// does not answer. They are not a correctness input: every attempt is a CAS on a
// revision that carries our own holder id. The tests of a bound ending mid-backoff use
// releaseRetryMin as their "returned before the backoff elapsed" limit against bounds of
// 20-30 ms, so shrinking it narrows their margin over a loaded runner's scheduling.
const (
	releaseRetryMin = 100 * time.Millisecond
	releaseRetryMax = time.Second
)

// Release relinquishes the lease in ONE attempt. It is a revision-checked delete of
// exactly the entry we created, so if our lease already expired and a standby took
// over, this is a no-op that cannot drop the new owner's hold — the same guard
// DistributedLock uses on release. It is idempotent (a second call is a no-op).
//
// A refused CAS is followed by ONE read: if the entry still carries this
// acquisition's holder id at a newer revision — a renewal that landed and lost its
// reply (see Renew) — the delete is made once more at that revision. An entry that is
// gone or carries another holder's id is left alone, and Release returns an error
// wrapping ErrNotHolder.
//
// Call it on BOTH the normal shutdown path and the self-eviction path (after
// KeepAlive returns ErrNotHolder or the Holder reports loss): it clears our own
// now-stale entry so a subsequent Acquire is not blocked by it. A returned error is
// informational — our own hold is relinquished regardless; a transient delete
// failure leaves the entry to age out via its TTL (the crash-path handover, no
// corruption). A caller that can afford to wait for the broker uses ReleaseWithin.
//
// It is safe to call while a renewer is still running: renewMu makes it WAIT for an
// in-flight Renew rather than deleting against the revision that renew is in the
// middle of replacing (see the Lease type comment). Callers may still stop their
// renewer first — and the Class-3 operators do, because stopping the readers and the
// renewer before releasing is also what keeps a departing leader from overlapping its
// successor — but correctness here no longer depends on their doing so.
func (lease *Lease) Release() error { return lease.release(nil) }

// ReleaseWithin is Release for a caller that can afford to wait for the broker — a
// shutting-down partition owner. It retries an attempt the broker did not answer
// until one lands, ctx ends, or the lease's validity window closes, whichever is
// first. The point is the successor: a release that lands leaves the delete marker
// PriorOwnerReleasedCleanly reads, so the next owner skips its handover wait instead
// of waiting for the entry to expire and then for that wait.
//
// The FIRST attempt is unconditional — exactly Release's — whatever ctx or the window
// say. A caller handed an already-expired budget does no worse than Release, and a
// lease whose window has closed may still have an entry of ours on the server (a
// renewal applied with its reply lost leaves the entry fresher than our window),
// which that attempt can still find and delete. Only the RETRIES are bounded, by ctx
// and by the window, and both are checked immediately before EACH retry starts, after
// its backoff: either can end during the backoff, which itself ends at whichever comes
// first. Once the window has closed, the entry has expired or is about to, outside
// that lost-reply case, which the first attempt has already covered — so a retry that
// would start after it is not made, even if the broker has come back by then.
//
// 🔴 WHAT IT MUST NEVER DO: delete an entry that is not ours. Every attempt is a CAS
// on a revision whose value carried this acquisition's holder id (ownRevision). An
// entry that is gone or carries another holder's id ends it at once with ErrNotHolder;
// that answer is never retried. Each attempt adopts a new revision at most once, so a
// read served by a lagging replica cannot spin it outside the backoff and the bounds.
//
// An attempt that starts before ctx's deadline can run past it by one JetStream API
// timeout; a caller budgets for that.
//
// It returns nil when the release landed; an error wrapping ErrNotHolder when nothing
// of ours was left to delete (an earlier attempt of ours landed and lost its reply,
// the entry expired, or another owner took the partition) or when the window closed
// while the broker did not answer; and an error wrapping ctx's error when ctx ended
// first. In the last two cases the entry ages out on its TTL, the crash-path handover.
func (lease *Lease) ReleaseWithin(ctx context.Context) error {
	if ctx == nil {
		panic("messaging: ReleaseWithin needs a context; Release is the single attempt")
	}
	return lease.release(ctx)
}

// release is Release (ctx == nil: one attempt) and ReleaseWithin (retries bounded by
// ctx and by the validity window, both checked after each backoff, right before the
// retry).
func (lease *Lease) release(ctx context.Context) error {
	// renewMu covers reading rev AND the delete: taking it only around the delete
	// would move the race rather than close it, since a rev read outside it can
	// already be stale by the time the delete runs.
	lease.renewMu.Lock()
	defer lease.renewMu.Unlock()

	// released is set BEFORE the first round trip, so Holder.Held() reads false for
	// the whole of a release, retries included.
	lease.mu.Lock()
	if lease.released {
		lease.mu.Unlock()
		return nil
	}
	// A window that has already closed is a loss of ownership the caller noticed first
	// (Holder.Held went false between KeepAlive's ticks and the term tore down), so it
	// is counted as one, not as an ordinary end of term.
	cause := ""
	if !lease.withinWindowLocked() {
		cause = leaseLostExpired
	}
	lease.released = true
	rev := lease.rev
	lease.mu.Unlock()
	// Before the first round trip, so the holder watch seeing this release's own delete
	// finds the term already ended and does not count it as a loss.
	lease.endTerm(cause)

	result, err := lease.releaseAttempts(ctx, rev)
	lease.m.released(lease.label, result)
	return err
}

// releaseAttempts is release's attempt loop: one attempt when ctx is nil, otherwise
// retries bounded by ctx and by the validity window. renewMu is held by the caller.
// It also says how the release ended, as a leaseRelease* value: the error alone does not,
// because a window that closed while the broker did not answer wraps ErrNotHolder like a
// broker that answered "nothing of yours is here", and only the second is confirmed.
func (lease *Lease) releaseAttempts(ctx context.Context, rev uint64) (string, error) {
	backoff := releaseRetryMin
	for {
		var err error
		rev, err = lease.deleteOwn(rev)
		switch {
		case err == nil:
			return leaseReleaseReleased, nil
		case errors.Is(err, ErrNotHolder):
			return leaseReleaseNotHeld, err
		case ctx == nil:
			return leaseReleaseUnconfirmed, err
		}
		log.Debug().Err(err).Str("lease_key", lease.key).Msg("Unconfirmed lease release entered retry backoff")
		// The broker did not answer. Back off, for no longer than the window has left
		// (an ended ctx or a closed window ends the pause at once), then retry only
		// while both bounds still allow it. They are checked HERE, after the pause and
		// immediately before the retry, because either can end during the pause.
		// ctx is checked first, so a caller whose deadline passed is told so even when
		// the window closed as well.
		select {
		case <-ctx.Done():
		case <-time.After(min(backoff, lease.windowRemaining())):
		}
		if ctx.Err() != nil {
			return leaseReleaseUnconfirmed, releaseNotConfirmed(ctx.Err(), err)
		}
		if !lease.withinWindow() {
			return leaseReleaseUnconfirmed, fmt.Errorf("%w: the validity window closed before the broker confirmed the release, so the "+
				"entry has expired or is about to; the broker's last answer was: %v", ErrNotHolder, err)
		}
		if backoff *= 2; backoff > releaseRetryMax {
			backoff = releaseRetryMax
		}
	}
}

// Withhold gives up this lease WITHOUT releasing it: the lease stops counting as held
// here and renews no more, and its entry is left on the server to EXPIRE on its TTL. No
// delete marker is written, so the next owner's acquisition is an unclean handover and
// it waits out its own handover period.
//
// 🔴 IT IS FOR AN OWNER THAT CANNOT VOUCH FOR ITS PREDECESSOR. A release says "nothing
// before me is still writing": Acquire reads the marker it leaves as proof of exactly
// that. An owner that took the partition over an unclean handover and stops before its
// own wait for the previous owner has run out has not established that, so releasing
// would hand its successor a clean verdict about a predecessor that may still be
// writing. Leaving the entry to expire passes the obligation on instead.
//
// It makes no round trip and cannot fail. The caller stops its renewer first, as for
// Release; a Renew racing it waits on renewMu and then finds the lease released. It is
// idempotent, and a no-op after Release.
func (lease *Lease) Withhold() {
	lease.renewMu.Lock()
	defer lease.renewMu.Unlock()
	lease.mu.Lock()
	if lease.released {
		lease.mu.Unlock()
		return
	}
	// As in release: a window that already closed is a loss the caller noticed first.
	cause := ""
	if !lease.withinWindowLocked() {
		cause = leaseLostExpired
	}
	lease.released = true
	lease.mu.Unlock()
	lease.endTerm(cause)
	lease.m.released(lease.label, leaseReleaseWithheld)
}

func releaseNotConfirmed(ctxErr, last error) error {
	return fmt.Errorf("messaging: lease release not confirmed before the caller's deadline (%w); "+
		"the broker's last answer was: %v", ctxErr, last)
}

// deleteOwn makes one release attempt at rev and returns the revision the next
// attempt should use. A refused CAS reads the entry once (ownRevision): our own entry
// at a newer revision is deleted at that revision, once; anything else ends the
// release with ErrNotHolder. Every other failure is returned as the broker's answer,
// for the caller to retry or report.
func (lease *Lease) deleteOwn(rev uint64) (uint64, error) {
	err := lease.kv.Delete(lease.key, nats.LastRevision(rev))
	if !errors.Is(err, nats.ErrKeyRevisionMismatch) {
		return rev, err
	}
	cur, ours, gerr := lease.ownRevision()
	if gerr != nil {
		return rev, gerr
	}
	if !ours {
		return rev, fmt.Errorf("%w: no entry of this owner's is left to delete — an earlier attempt landed "+
			"and lost its reply, the entry expired, or another owner took the partition", ErrNotHolder)
	}
	lease.mu.Lock()
	lease.rev = cur
	lease.mu.Unlock()
	return cur, lease.kv.Delete(lease.key, nats.LastRevision(cur))
}

// Fence is the write-side handover-race guard (ADR-070 decision 4b). It lives on a
// DOWNSTREAM consumer of a Class-3 operator's output and remembers the highest
// ownership epoch it has admitted per partition, rejecting any write carrying an
// older epoch — so a zombie old owner waking from a GC pause after a standby has
// taken over cannot flush a stale write past the new owner's.
//
// IMPORTANT — this is an IN-PROCESS, NON-DURABLE fast guard. Its high-water lives
// in memory and does NOT survive a restart, so for a durable downstream (an ALARM
// row, the DeviceState projection) it is not sufficient on its own: a rollout
// would reset the high-water and re-admit a stale write. The AUTHORITATIVE fence
// there must be DURABLE — persist the owning epoch alongside the state and make
// the write conditional on it (e.g. accept only when epoch >= the stored epoch).
// That durable check is the ADR-070 B1 work threaded into RaiseAlarmRequest /
// alarm_contributor and the DeviceState SessionId guard; this Fence is the
// in-memory reference for the same comparison, usable ahead of a durable write.
type Fence struct {
	mu   sync.Mutex
	high map[string]uint64
}

// NewFence returns an empty Fence.
func NewFence() *Fence {
	return &Fence{high: make(map[string]uint64)}
}

// RejectIfStale admits a write for a partition at the given ownership epoch,
// advancing the partition's high-water mark, or returns ErrStaleEpoch if a newer
// owner's epoch has already been admitted. A write AT the current high-water is
// admitted, not rejected: that is the current owner's own in-flight stream at a
// stable epoch, and admitting it is exactly why Renew must preserve the epoch (M1)
// rather than re-stamp a higher one. Partitions are independent.
func (f *Fence) RejectIfStale(partition string, epoch uint64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if epoch < f.high[partition] {
		return ErrStaleEpoch
	}
	f.high[partition] = epoch
	return nil
}

// Holder is the single-writer signal a leadership term gates its reads and its
// writes on. It answers one question — "is this replica still the owner right
// now?" — and it answers it as an AND of two independent facts:
//
//	held = the last KV state we SAW was ours   AND   we are inside the validity window
//
// Both halves are load-bearing and neither is sufficient alone.
//
// 🔴 THE WATCH ALONE IS FAIL-OPEN, BECAUSE A TTL EXPIRY IS WATCH-SILENT. JetStream
// KV does not emit an update when an entry ages out; measured, a watch on a 2s-TTL
// key sat silent for 3.5s past expiry. So with no successor pod to overwrite the
// key, a watch-only flag stays "mine" forever after the server has already forgotten
// us — the exact zombie this type exists to stop. The window (last successful Renew
// + TTL) is what expires on our side.
//
// 🔴 THE WINDOW ALONE IS TOO SLOW. It only closes a TTL after the last renewal, and
// a genuine takeover — a successor that Created the key after our entry expired —
// is visible on the watch immediately. The flag is what makes a live handover
// prompt rather than TTL-bounded.
//
// FLIPS COME FROM A NON-PUT OR A FOREIGN PUT, NEVER FROM EXPIRY: a Put whose value
// is not our uuid (a successor took over), a Delete (someone released), or a Purge.
// Anything else leaves the flag alone and lets the window arbitrate.
type Holder struct {
	lease *Lease
	// mine is the last KV state the watcher SAW for our key: true while the newest
	// observed value is our own uuid. Written only by the watch goroutine, read by
	// every gated reader and by the checkpoint path, hence atomic.
	mine atomic.Bool
	// lost closes on the first definitive flip. It exists so a term can cancel
	// PROMPTLY on a takeover rather than waiting for the next KeepAlive tick — the
	// window end has no such signal (see the type comment) and is converted into a
	// cancel by KeepAlive instead.
	lost     chan struct{}
	lostOnce sync.Once
}

// Held reports whether this replica owns the partition right now: the last KV state
// we saw was ours AND we are inside the validity window. It is the predicate every
// term-gated reader and the checkpoint path evaluate; it never blocks and never
// performs a round trip, so it is safe to call per message.
//
// A term must tear down its consumer and its keyed state the instant this goes false
// (ADR-070 M3 self-eviction), not merely stop writing: the epoch fence stops a stale
// WRITE, but only self-eviction stops a zombie owner from going on CONSUMING half of
// a shared durable substream, which no downstream fence can undo.
func (h *Holder) Held() bool {
	return h.mine.Load() && h.lease.stillValid()
}

// Lost is closed on the first definitive loss the WATCH can see — a foreign Put, a
// Delete, or a Purge. It is not closed by the validity window elapsing: an expiry
// emits no watch event at all, so that path is detected by KeepAlive's next tick
// and reported as ErrNotHolder. A term should select on both.
func (h *Holder) Lost() <-chan struct{} { return h.lost }

func (h *Holder) markLost() {
	h.mine.Store(false)
	h.lostOnce.Do(func() { close(h.lost) })
}

// WatchHolder starts a KV watch on this lease's key and returns the Holder signal
// described above. The watch goroutine runs until ctx is cancelled; cancelling it
// does NOT release the lease (Release does that) and does not make Held report
// true — a Holder whose watch has stopped keeps its last flag and still ANDs the
// window, so it decays closed rather than open.
//
// A watch that dies is RE-CREATED rather than abandoned, and the flag is NOT
// downgraded to "window only" for the rest of the term. That matters because a
// fresh watch cannot reconstruct history: JetStream delivers the current value and
// then a nil init marker, so a watch restarted after our entry expired sees only
// the marker and cannot distinguish "expired" from "never existed". Treating that
// as loss would evict a healthy leader on a broker blip; treating it as ownership
// would be fail-open. It is neither: the flag holds and the window arbitrates,
// which is the second reason the AND exists.
func (lease *Lease) WatchHolder(ctx context.Context) (*Holder, error) {
	h := &Holder{lease: lease, lost: make(chan struct{})}
	// Seed from the state at term start: we have just Created (or renewed) the key,
	// so it is ours until the watch says otherwise. Seeding false would make the
	// gate block until the watch's first delivery lands, turning every term start
	// into a round trip that can fail.
	h.mine.Store(true)

	watcher, err := lease.kv.Watch(lease.key)
	if err != nil {
		return nil, err
	}
	go h.run(ctx, watcher)
	return h, nil
}

// watchRebindBackoff is how long the holder watch waits before re-creating a watcher
// whose update channel closed. It is short relative to the lease TTL on purpose: the
// window is what protects correctness while the watch is down, so the only cost of a
// slow re-create is a late flip, and the only cost of a fast one is a KV request.
const watchRebindBackoff = time.Second

func (h *Holder) run(ctx context.Context, watcher nats.KeyWatcher) {
	defer func() { _ = watcher.Stop() }()
	for {
		select {
		case <-ctx.Done():
			return
		case entry, open := <-watcher.Updates():
			if !open {
				// The subscription died. Re-create it rather than falling back to the
				// window for the rest of the term — see WatchHolder for why a restarted
				// watch cannot be read as loss.
				_ = watcher.Stop()
				select {
				case <-ctx.Done():
					return
				case <-time.After(watchRebindBackoff):
				}
				next, err := h.lease.kv.Watch(h.lease.key)
				if err != nil {
					continue
				}
				watcher = next
				continue
			}
			if entry == nil {
				// The end-of-initial-values marker, not a state change.
				continue
			}
			if entry.Operation() == nats.KeyValuePut && string(entry.Value()) == h.lease.holder {
				h.mine.Store(true)
				continue
			}
			// A foreign Put, a Delete or a Purge: someone else owns the partition or
			// the entry is gone. Definitive. Counted as a loss unless this replica's own
			// release ended the term first (endTerm is a no-op then).
			h.lease.endTerm(leaseLostDisplaced)
			h.markLost()
		}
	}
}
