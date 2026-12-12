// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package usagereceipt captures per-tenant usage receipts BEST EFFORT and OFF the path of the
// action they count.
//
// A receipt records that a metered action (a REACT connector dispatch, a tenant inference) was
// handed to the thing that performs it. Nothing a receipt write does may delay, refuse or retry
// that action: a metering store that is slow, down, locked or behind the erasure fence must not
// be able to take a customer's integrations or AI features down with it. So the action only
// ADMITS a receipt to an in-memory Batcher and goes on; a background write commits batches,
// through connections of its own (Pools) so a stalled write cannot hold a connection the action
// path is waiting for; and whatever is not written is counted as lost, by reason and, within
// the metric's label budget, by tenant.
//
// The cost of that is stated so nothing downstream assumes more: a receipt not yet written is
// lost if the process is killed (at most Linger of admissions; a graceful stop drains with
// Flush). The loss counter includes writes whose result is still unknown when the drain
// deadline passes. A usage figure built from these rows is a LOWER BOUND, and whoever reads
// it as complete must also consult the loss counter.
package usagereceipt

import (
	"context"
	"errors"
	"hash/maphash"
	"sync"
	"sync/atomic"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/rs/zerolog/log"
)

// Loss reasons — the bounded reason label of a service's receipts-lost counter.
const (
	// LostQueueFull — the batcher or the tenant's share of its pending queue was full.
	LostQueueFull = "queue_full"
	// LostWriteFailed — the write failed or ran out of time (database unavailable, a lock, a
	// stop whose drain deadline passed).
	LostWriteFailed = "write_failed"
	// LostTenantPurged — the erasure fence refused the write: the tenant is being erased, so
	// there is nothing to bill it for. Counted apart so it never reads as a database fault.
	LostTenantPurged = "tenant_purged"
)

// LossReasons lists every value of the reason label on a service's receipt loss counters.
// A reader that certifies usage as complete for a period
// must have seen every one of them, each at zero for that period; a reason it was not told
// about is a loss it cannot rule out. Add a new reason here as well as above.
func LossReasons() []string {
	return []string{LostQueueFull, LostWriteFailed, LostTenantPurged}
}

const (
	// BatchMax caps one batch, and so one write: a write starts as soon as this many receipts
	// are pending, and never carries more. Every tenant's share of a batch is therefore one
	// statement, and one batch is bounded by one WriteTimeout.
	BatchMax = 256
	// Linger is how long a receipt may wait for its batch to fill. A receipt is dated by the
	// database when its batch is written, so this is also the most its admission instant
	// trails the action it counts (plus the write itself).
	Linger = 250 * time.Millisecond
	// PendingMax bounds the receipts held in memory while writes fail or lag.
	PendingMax = 8192
	// A single tenant can occupy at most half the pending queue.
	tenantPendingMax = PendingMax / 2
	// Reserve the last batch of slots for tenants with no pending receipts.
	firstReceiptReserve = BatchMax
	// WriteTimeout bounds one batch's write, every tenant in it together.
	WriteTimeout = 5 * time.Second

	pendingShards        = 64
	writeWarningInterval = time.Minute
	tenantLossLabelMax   = 256
	tenantLossOverflow   = "__overflow__"
)

// Store writes one tenant's receipts; the tenant is the context's. A Store must write all of
// keys or none of them, so a failure is counted exactly. The context also carries the instant
// the receipts were admitted (WithAdmittedAt), and a Store must refuse the write, inside its
// transaction, with RefuseErasedSinceAdmission: the tenant at that token may have been erased
// since.
type Store interface {
	WriteReceipts(ctx context.Context, keys []string) error
}

// StoreFunc adapts a function to Store.
type StoreFunc func(ctx context.Context, keys []string) error

// WriteReceipts calls f.
func (f StoreFunc) WriteReceipts(ctx context.Context, keys []string) error { return f(ctx, keys) }

// Batcher holds admitted receipts and writes them in the background. A nil *Batcher captures
// nothing. It is process-scoped: build it once, so a reconnect does not strand what an earlier
// connection's workers admitted.
type Batcher struct {
	store  Store
	lost   func(tenant, reason string, n int)
	what   string
	linger time.Duration
	now    func() time.Time

	seed    maphash.Seed
	pending [pendingShards]pendingShard
	n       atomic.Int64 // total pending across shards, excluding the active write

	mu        sync.Mutex // scheduler and active write; never taken by Admit
	timer     *time.Timer
	nextShard int

	idle         chan struct{} // non-nil while a writer runs, closed when it exits
	cancel       context.CancelFunc
	inFlight     map[string]*tenantBatch // shares whose write results are unresolved
	lossRecorded chan struct{}           // non-nil while the writer records a resolved share's loss

	nextWriteFailedWarning time.Time // owned by the single writer
}

type pendingShard struct {
	mu      sync.Mutex
	tenants map[string]map[string]time.Time // tenant -> key -> first admitted
}

// NewBatcher builds a batcher over store. lost is told how many receipts were lost and why;
// nil counts nothing. what names the receipts in log lines ("connector dispatch").
func NewBatcher(store Store, lost func(reason string, n int), what string) *Batcher {
	if lost == nil {
		return newBatcher(store, nil, what)
	}
	return newBatcher(store, func(_, reason string, n int) { lost(reason, n) }, what)
}

// NewMeteredBatcher builds a batcher that reports losses by tenant and reason alongside
// the service's existing reason-only recorder. Tenants beyond the fixed label budget share
// an overflow label. Call it once when the service initializes.
func NewMeteredBatcher(store Store, ms *core.Microservice, tenantMetric, what string, lost func(reason string, n int)) *Batcher {
	byTenant := ms.NewCounterVec(tenantMetric, "Usage receipts not written, by tenant and reason.", []string{"tenant", "reason"})
	var mu sync.Mutex
	tenants := make(map[string]struct{})
	return newBatcher(store, func(tenant, reason string, n int) {
		if lost != nil {
			lost(reason, n)
		}
		mu.Lock()
		if _, known := tenants[tenant]; !known {
			if len(tenants) < tenantLossLabelMax {
				tenants[tenant] = struct{}{}
			} else {
				tenant = tenantLossOverflow
			}
		}
		mu.Unlock()
		byTenant.WithLabelValues(tenant, reason).Add(float64(n))
	}, what)
}

func newBatcher(store Store, lost func(tenant, reason string, n int), what string) *Batcher {
	if lost == nil {
		lost = func(string, string, int) {}
	}
	return &Batcher{store: store, lost: lost, what: what, linger: Linger, now: time.Now, seed: maphash.MakeSeed()}
}

// SetLinger overrides Linger; for tests.
func (b *Batcher) SetLinger(d time.Duration) { b.linger = d }

// Admit records one receipt. It never blocks on I/O and never fails the caller. The same key
// admitted twice for a tenant before it is written is one receipt, admitted the first time.
//
// The admission instant is kept with the receipt, and binds it to the tenant incarnation that
// held the token then: a receipt whose tenant is erased before it is written is refused and
// counted as LostTenantPurged, never written for the token's next holder.
func (b *Batcher) Admit(tenant, key string) {
	if b == nil || tenant == "" || key == "" {
		return
	}
	shard := b.shardFor(tenant)
	shard.mu.Lock()
	keys := shard.tenants[tenant]
	if _, dup := keys[key]; dup {
		shard.mu.Unlock()
		return
	}
	var n int64
	for {
		n = b.n.Load()
		if len(keys) >= tenantPendingMax || n >= PendingMax ||
			(len(keys) > 0 && n >= PendingMax-firstReceiptReserve) {
			shard.mu.Unlock()
			b.lost(tenant, LostQueueFull, 1)
			return
		}
		if b.n.CompareAndSwap(n, n+1) {
			break
		}
	}
	if keys == nil {
		keys = map[string]time.Time{}
		if shard.tenants == nil {
			shard.tenants = map[string]map[string]time.Time{}
		}
		shard.tenants[tenant] = keys
	}
	keys[key] = b.now()
	shard.mu.Unlock()

	// Wake the scheduler on empty-to-pending and when a batch fills. The writer
	// also rechecks pending work when it finishes. Admission never builds a batch.
	if n == 0 || n+1 == BatchMax {
		go func() {
			b.mu.Lock()
			b.scheduleLocked()
			b.mu.Unlock()
		}()
	}
}

func (b *Batcher) shardFor(tenant string) *pendingShard {
	return &b.pending[maphash.String(b.seed, tenant)%pendingShards]
}

// scheduleLocked starts a write now when a batch is full, or arms the linger timer. While a
// write runs it does neither: the write re-schedules what accumulated when it ends.
func (b *Batcher) scheduleLocked() {
	n := b.n.Load()
	if b.idle != nil || n == 0 {
		return
	}
	if n >= BatchMax {
		if b.timer != nil {
			b.timer.Stop()
			b.timer = nil
		}
		b.startLocked()
		return
	}
	if b.timer == nil {
		var timer *time.Timer
		timer = time.AfterFunc(b.linger, func() {
			b.mu.Lock()
			defer b.mu.Unlock()
			if b.timer != timer {
				return // a flush or full batch stopped this timer
			}
			b.timer = nil
			if b.idle == nil && b.n.Load() > 0 {
				b.startLocked()
			}
		})
		b.timer = timer
	}
}

// startLocked takes one batch and writes it on a goroutine of its own.
func (b *Batcher) startLocked() {
	batch, _ := b.takeLocked(BatchMax)
	ctx, cancel := context.WithTimeout(context.Background(), WriteTimeout)
	b.cancel = cancel
	b.inFlight = batch
	b.idle = make(chan struct{})
	go func() {
		b.write(ctx, batch)
		cancel()
		b.mu.Lock()
		close(b.idle)
		b.idle = nil
		b.cancel = nil
		b.inFlight = nil
		b.scheduleLocked()
		b.mu.Unlock()
	}()
}

// tenantBatch is one tenant's share of a batch: its keys, and the earliest instant any of them
// was admitted. The write is checked against the earliest, so a share holding receipts from
// both sides of an erasure is refused whole rather than let the older ones through.
type tenantBatch struct {
	keys     []string
	admitted time.Time
}

// takeLocked removes up to max pending receipts, holding only one shard lock at a time.
func (b *Batcher) takeLocked(max int) (map[string]*tenantBatch, int) {
	batch := map[string]*tenantBatch{}
	taken := 0
	for range b.pending {
		shard := &b.pending[b.nextShard]
		b.nextShard = (b.nextShard + 1) % pendingShards
		shard.mu.Lock()
		n := shard.take(batch, max-taken)
		if n > 0 {
			b.n.Add(-int64(n))
		}
		shard.mu.Unlock()
		taken += n
		if taken == max {
			break
		}
	}
	return batch, taken
}

// take moves one shard's pending receipts into the batch. Its caller holds the shard lock.
func (s *pendingShard) take(batch map[string]*tenantBatch, max int) int {
	taken := 0
	for tenant, keys := range s.tenants {
		for k, at := range keys {
			if taken == max {
				return taken
			}
			share := batch[tenant]
			if share == nil {
				share = &tenantBatch{admitted: at}
				batch[tenant] = share
			}
			share.keys = append(share.keys, k)
			if at.Before(share.admitted) {
				share.admitted = at
			}
			delete(keys, k)
			taken++
		}
		delete(s.tenants, tenant)
	}
	return taken
}

// write shares the remaining batch time among the remaining tenants. A tenant that finishes
// early leaves its unused time for the others.
func (b *Batcher) write(ctx context.Context, batch map[string]*tenantBatch) {
	deadline, _ := ctx.Deadline()
	tenants := len(batch)
	for tenant, share := range batch {
		keys := share.keys
		err := ctx.Err()
		attempted := err == nil
		if attempted {
			tenantCtx, cancel := context.WithTimeout(ctx, time.Until(deadline)/time.Duration(tenants))
			err = b.store.WriteReceipts(WithAdmittedAt(core.WithTenant(tenantCtx, tenant), share.admitted), keys)
			cancel()
		}
		tenants--

		var reason string
		switch {
		case err == nil:
		case errors.Is(err, rdb.ErrTenantPurged):
			reason = LostTenantPurged
		default:
			reason = LostWriteFailed
		}
		b.mu.Lock()
		if b.inFlight == nil { // Flush already counted the abandoned batch.
			b.mu.Unlock()
			return
		}
		// Transfer ownership of the loss to the writer before removing the share.
		// Flush waits for that accounting and can count the unresolved shares itself.
		if reason != "" {
			b.lossRecorded = make(chan struct{})
		}
		delete(b.inFlight, tenant)
		b.mu.Unlock()
		if reason != "" {
			b.lost(tenant, reason, len(keys))
			b.mu.Lock()
			close(b.lossRecorded)
			b.lossRecorded = nil
			b.mu.Unlock()
		}
		if reason == LostWriteFailed && attempted {
			if now := time.Now(); !now.Before(b.nextWriteFailedWarning) {
				b.nextWriteFailedWarning = now.Add(writeWarningInterval)
				log.Warn().Err(err).Str("tenant", tenant).Int("receipts", len(keys)).
					Msgf("Could not write %s usage receipts; the actions went ahead unaffected and the receipts are counted as lost.", b.what)
			}
		}
	}
}

// Flush drains receipts until ctx ends. At that point it cancels the active write and counts
// all outstanding receipts as lost, waiting for any loss the writer is already recording.
// A store that ignores cancellation can keep the single
// writer occupied, but Flush returns and the writer can resume with new admissions once that
// call returns. Call Flush once admissions have stopped.
func (b *Batcher) Flush(ctx context.Context) {
	if b == nil {
		return
	}
	for {
		b.mu.Lock()
		if b.timer != nil {
			b.timer.Stop()
			b.timer = nil
		}
		if ctx.Err() != nil {
			if b.cancel != nil {
				b.cancel()
			}
			lost := b.discardPendingLocked()
			for tenant, share := range b.inFlight {
				lost[tenant] += len(share.keys)
			}
			b.inFlight = nil
			lossRecorded := b.lossRecorded
			b.mu.Unlock()
			for tenant, n := range lost {
				b.lost(tenant, LostWriteFailed, n)
			}
			if lossRecorded != nil {
				<-lossRecorded
			}
			return
		}
		if b.idle == nil {
			if b.n.Load() == 0 {
				b.mu.Unlock()
				return
			}
			b.startLocked()
		}
		idle := b.idle
		b.mu.Unlock()
		select {
		case <-idle:
		case <-ctx.Done():
		}
	}
}

func (b *Batcher) discardPendingLocked() map[string]int {
	dropped := map[string]int{}
	for i := range b.pending {
		shard := &b.pending[i]
		shard.mu.Lock()
		n := 0
		for tenant, keys := range shard.tenants {
			dropped[tenant] = len(keys)
			n += len(keys)
		}
		clear(shard.tenants)
		if n > 0 {
			b.n.Add(-int64(n))
		}
		shard.mu.Unlock()
	}
	return dropped
}
