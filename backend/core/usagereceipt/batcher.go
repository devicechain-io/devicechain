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
// path is waiting for; and whatever is not written is counted as lost, by reason.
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
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/rs/zerolog/log"
)

// Loss reasons — the bounded reason label of a service's receipts-lost counter.
const (
	// LostQueueFull — the batcher already held PendingMax receipts, so this one was dropped
	// rather than grow memory without bound while the store is slow or down.
	LostQueueFull = "queue_full"
	// LostWriteFailed — the write failed or ran out of time (database unavailable, a lock, a
	// stop whose drain deadline passed).
	LostWriteFailed = "write_failed"
	// LostTenantPurged — the erasure fence refused the write: the tenant is being erased, so
	// there is nothing to bill it for. Counted apart so it never reads as a database fault.
	LostTenantPurged = "tenant_purged"
)

// LossReasons is every reason a Batcher counts a receipt lost under: the whole label set of
// a service's receipts-lost counter. A reader that certifies usage as complete for a period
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
	// WriteTimeout bounds one batch's write, every tenant in it together.
	WriteTimeout = 5 * time.Second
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
	lost   func(reason string, n int)
	what   string
	linger time.Duration
	now    func() time.Time

	mu      sync.Mutex
	pending map[string]map[string]time.Time // tenant -> key -> first admitted
	n       int
	timer   *time.Timer

	idle     chan struct{} // non-nil while a writer runs, closed when it exits
	cancel   context.CancelFunc
	inFlight int // receipts whose result the writer still needs to account for
}

// NewBatcher builds a batcher over store. lost is told how many receipts were lost and why;
// nil counts nothing. what names the receipts in log lines ("connector dispatch").
func NewBatcher(store Store, lost func(reason string, n int), what string) *Batcher {
	if lost == nil {
		lost = func(string, int) {}
	}
	return &Batcher{store: store, lost: lost, what: what, linger: Linger, now: time.Now,
		pending: map[string]map[string]time.Time{}}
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
	b.mu.Lock()
	keys := b.pending[tenant]
	if _, dup := keys[key]; dup {
		b.mu.Unlock()
		return
	}
	if b.n >= PendingMax {
		b.mu.Unlock()
		b.lost(LostQueueFull, 1)
		return
	}
	if keys == nil {
		keys = map[string]time.Time{}
		b.pending[tenant] = keys
	}
	keys[key] = b.now()
	b.n++
	b.scheduleLocked()
	b.mu.Unlock()
}

// scheduleLocked starts a write now when a batch is full, or arms the linger timer. While a
// write runs it does neither: the write re-schedules what accumulated when it ends.
func (b *Batcher) scheduleLocked() {
	if b.idle != nil || b.n == 0 {
		return
	}
	if b.n >= BatchMax {
		if b.timer != nil {
			b.timer.Stop()
			b.timer = nil
		}
		b.startLocked()
		return
	}
	if b.timer == nil {
		b.timer = time.AfterFunc(b.linger, b.onLinger)
	}
}

func (b *Batcher) onLinger() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.timer = nil
	if b.idle == nil && b.n > 0 {
		b.startLocked()
	}
}

// startLocked takes one batch and writes it on a goroutine of its own.
func (b *Batcher) startLocked() {
	pending := b.n
	batch := b.takeLocked(BatchMax)
	ctx, cancel := context.WithTimeout(context.Background(), WriteTimeout)
	b.cancel = cancel
	b.inFlight = pending - b.n
	b.idle = make(chan struct{})
	go func() {
		b.write(ctx, batch)
		cancel()
		b.mu.Lock()
		close(b.idle)
		b.idle = nil
		b.cancel = nil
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

// takeLocked removes up to max pending receipts, by tenant.
func (b *Batcher) takeLocked(max int) map[string]*tenantBatch {
	batch := map[string]*tenantBatch{}
	taken := 0
	for tenant, keys := range b.pending {
		for k, at := range keys {
			if taken == max {
				return batch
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
			b.n--
			taken++
		}
		delete(b.pending, tenant)
	}
	return batch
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

		b.mu.Lock()
		if b.inFlight == 0 { // Flush already counted the abandoned batch.
			b.mu.Unlock()
			return
		}
		b.inFlight -= len(keys)
		b.mu.Unlock()
		switch {
		case err == nil:
		case errors.Is(err, rdb.ErrTenantPurged):
			b.lost(LostTenantPurged, len(keys))
		default:
			b.lost(LostWriteFailed, len(keys))
			if attempted {
				log.Warn().Err(err).Str("tenant", tenant).Int("receipts", len(keys)).
					Msgf("Could not write %s usage receipts; the actions went ahead unaffected and the receipts are counted as lost.", b.what)
			}
		}
	}
}

// Flush drains receipts until ctx ends. At that point it cancels the active write and counts
// all outstanding receipts as lost. A store that ignores cancellation can keep the single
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
			lost := b.n + b.inFlight
			clear(b.pending)
			b.n = 0
			b.inFlight = 0
			b.mu.Unlock()
			if lost > 0 {
				b.lost(LostWriteFailed, lost)
			}
			return
		}
		if b.idle == nil {
			if b.n == 0 {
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
