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
// Flush), and every loss the counter records is an action with no receipt. A usage figure built
// from these rows is a LOWER BOUND, and whoever reads it as complete must also consult the loss
// counter.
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
// keys or none of them, so a failure is counted exactly.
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

	// ctx is every background write's parent; Flush cancels it when its own deadline passes,
	// so a write stalled on the database cannot outlive the drain.
	ctx    context.Context
	cancel context.CancelFunc

	mu       sync.Mutex
	pending  map[string]map[string]struct{} // tenant -> keys
	n        int
	timer    *time.Timer
	flushing bool
	idle     chan struct{} // closed while no background write runs
}

// NewBatcher builds a batcher over store. lost is told how many receipts were lost and why;
// nil counts nothing. what names the receipts in log lines ("connector dispatch").
func NewBatcher(store Store, lost func(reason string, n int), what string) *Batcher {
	if lost == nil {
		lost = func(string, int) {}
	}
	ctx, cancel := context.WithCancel(context.Background())
	idle := make(chan struct{})
	close(idle)
	return &Batcher{store: store, lost: lost, what: what, linger: Linger, ctx: ctx, cancel: cancel,
		pending: map[string]map[string]struct{}{}, idle: idle}
}

// SetLinger overrides Linger; for tests.
func (b *Batcher) SetLinger(d time.Duration) { b.linger = d }

// Admit records one receipt. It never blocks on I/O and never fails the caller. The same key
// admitted twice for a tenant before it is written is one receipt.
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
		keys = map[string]struct{}{}
		b.pending[tenant] = keys
	}
	keys[key] = struct{}{}
	b.n++
	b.scheduleLocked()
	b.mu.Unlock()
}

// scheduleLocked starts a write now when a batch is full, or arms the linger timer. While a
// write runs it does neither: the write re-schedules what accumulated when it ends.
func (b *Batcher) scheduleLocked() {
	if b.flushing || b.n == 0 {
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
	if !b.flushing && b.n > 0 {
		b.startLocked()
	}
}

// startLocked takes one batch and writes it on a goroutine of its own.
func (b *Batcher) startLocked() {
	batch := b.takeLocked(BatchMax)
	parent := b.ctx
	b.flushing = true
	b.idle = make(chan struct{})
	go func() {
		b.write(parent, batch)
		b.mu.Lock()
		b.flushing = false
		close(b.idle)
		b.scheduleLocked()
		b.mu.Unlock()
	}()
}

// takeLocked removes up to max pending receipts, by tenant.
func (b *Batcher) takeLocked(max int) map[string][]string {
	batch := map[string][]string{}
	taken := 0
	for tenant, keys := range b.pending {
		for k := range keys {
			if taken == max {
				return batch
			}
			batch[tenant] = append(batch[tenant], k)
			delete(keys, k)
			b.n--
			taken++
		}
		delete(b.pending, tenant)
	}
	return batch
}

// write commits one batch under one WriteTimeout, one Store call per tenant, counting what it
// could not write. Once the deadline (or parent) is gone, the rest is counted without calling
// the store.
func (b *Batcher) write(parent context.Context, batch map[string][]string) {
	ctx, cancel := context.WithTimeout(parent, WriteTimeout)
	defer cancel()
	for tenant, keys := range batch {
		if ctx.Err() != nil {
			b.lost(LostWriteFailed, len(keys))
			continue
		}
		err := b.store.WriteReceipts(core.WithTenant(ctx, tenant), keys)
		switch {
		case err == nil:
		case errors.Is(err, rdb.ErrTenantPurged):
			b.lost(LostTenantPurged, len(keys))
		default:
			b.lost(LostWriteFailed, len(keys))
			log.Warn().Err(err).Str("tenant", tenant).Int("receipts", len(keys)).
				Msgf("Could not write %s usage receipts; the actions went ahead unaffected and the receipts are counted as lost.", b.what)
		}
	}
}

// Flush writes every pending receipt and waits for the background write, all within ctx. When
// ctx ends first, the background write is cancelled and whatever is left is counted as lost, so
// a stalled database cannot hold a stop past its deadline. Call it once admissions have
// stopped; receipts admitted after it are still written, unless ctx had already ended.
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
		idle := b.idle
		b.mu.Unlock()
		select {
		case <-idle:
		case <-ctx.Done():
			b.mu.Lock()
			b.cancel()
			// Later writes get a fresh parent: a service stopped past its deadline and
			// started again must not count every receipt it ever admits as lost.
			b.ctx, b.cancel = context.WithCancel(context.Background())
			b.mu.Unlock()
			<-idle
		}
		b.mu.Lock()
		if b.flushing { // another write started between the two locks
			b.mu.Unlock()
			continue
		}
		if b.n == 0 {
			b.mu.Unlock()
			return
		}
		batch := b.takeLocked(BatchMax)
		b.mu.Unlock()
		b.write(ctx, batch)
	}
}
