// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/rs/zerolog/log"
)

// Receipt loss reasons — the reason label of connector_usage_receipts_lost_total (bounded enum).
const (
	// receiptLostQueueFull — the batcher already held receiptPendingMax receipts, so this one
	// was dropped rather than grow memory without bound while the database is slow or down.
	receiptLostQueueFull = "queue_full"
	// receiptLostWriteFailed — the batch write failed (database unavailable, timeout, ...).
	receiptLostWriteFailed = "write_failed"
	// receiptLostTenantPurged — the erasure fence refused the write: the tenant is being erased,
	// so there is nothing to bill it for. Counted apart so it never reads as a database fault.
	receiptLostTenantPurged = "tenant_purged"
)

const (
	// receiptBatchMax starts a write as soon as this many receipts are pending, without waiting
	// for the linger.
	receiptBatchMax = 256
	// receiptLinger is how long a receipt may wait for its batch to fill. A receipt is dated by
	// the database when its batch is written, so this is also the most a receipt's admission
	// instant can trail its dispatch (plus the write itself).
	receiptLinger = 250 * time.Millisecond
	// receiptPendingMax bounds the memory the batcher holds while writes fail or lag.
	receiptPendingMax = 8192
	// receiptWriteTimeout bounds one tenant's batch write.
	receiptWriteTimeout = 5 * time.Second
)

// receiptStore is the write the batcher drives; *model.Api implements it.
type receiptStore interface {
	RecordDispatchReceipts(ctx context.Context, dispatchKeys []string) error
}

// DispatchReceipts captures one usage receipt per logical REACT connector dispatch, BEST EFFORT.
//
// 🔴 IT IS OFF THE SEND PATH, AND THAT IS THE POINT. Admit only records the dispatch key in
// memory and returns; a background write commits pending receipts in batches, one multi-row
// insert per tenant, every receiptLinger or as soon as receiptBatchMax are pending. Nothing a
// receipt write does — fail, time out, meet the erasure fence — can delay, refuse or retry a
// delivery: those outcomes are counted on connector_usage_receipts_lost_total by reason and
// the dispatch goes out exactly as it did before receipts existed. A receipt blocking delivery
// would let the metering store take down a customer's integrations, and add a database round
// trip to every dispatch.
//
// What best effort costs, stated so nothing downstream assumes more: a receipt the batcher has
// not written yet is lost if the process is killed (at most receiptLinger of admissions; a
// graceful stop drains with Flush), and any loss the counter records is a dispatch with no
// receipt. A usage figure built from these rows is therefore a lower bound, and whoever reads
// it as complete must also consult the loss counter.
//
// A nil *DispatchReceipts captures nothing.
type DispatchReceipts struct {
	store  receiptStore
	lost   func(reason string, n int)
	linger time.Duration

	mu       sync.Mutex
	pending  map[string]map[string]struct{} // tenant -> dispatch keys
	n        int
	timer    *time.Timer
	flushing bool
	inflight sync.WaitGroup
}

// NewDispatchReceipts builds the batcher over store. lost is told how many receipts were lost
// and why; nil counts nothing. It is process-scoped: build it once and hand it to every
// executor the NATS manager's oncreate callback builds, so a reconnect does not strand the
// receipts the previous executor admitted.
func NewDispatchReceipts(store receiptStore, lost func(reason string, n int)) *DispatchReceipts {
	if lost == nil {
		lost = func(string, int) {}
	}
	return &DispatchReceipts{store: store, lost: lost, linger: receiptLinger,
		pending: map[string]map[string]struct{}{}}
}

// Admit records that tenant's dispatch under its logical key is being handed to a sender. It
// never blocks on I/O and never fails the caller.
func (r *DispatchReceipts) Admit(tenant, dispatchKey string) {
	if r == nil || tenant == "" || dispatchKey == "" {
		return
	}
	r.mu.Lock()
	keys := r.pending[tenant]
	if _, dup := keys[dispatchKey]; dup {
		r.mu.Unlock()
		return
	}
	if r.n >= receiptPendingMax {
		r.mu.Unlock()
		r.lost(receiptLostQueueFull, 1)
		return
	}
	if keys == nil {
		keys = map[string]struct{}{}
		r.pending[tenant] = keys
	}
	keys[dispatchKey] = struct{}{}
	r.n++
	r.scheduleLocked()
	r.mu.Unlock()
}

// scheduleLocked starts a write now when a batch is full, or arms the linger timer. While a
// write is in flight it does neither: the write re-schedules what accumulated when it ends.
func (r *DispatchReceipts) scheduleLocked() {
	if r.flushing || r.n == 0 {
		return
	}
	if r.n >= receiptBatchMax {
		if r.timer != nil {
			r.timer.Stop()
			r.timer = nil
		}
		r.startLocked()
		return
	}
	if r.timer == nil {
		r.timer = time.AfterFunc(r.linger, r.onLinger)
	}
}

func (r *DispatchReceipts) onLinger() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.timer = nil
	if !r.flushing && r.n > 0 {
		r.startLocked()
	}
}

// startLocked takes the pending set and writes it on a goroutine of its own.
func (r *DispatchReceipts) startLocked() {
	batch := r.takeLocked()
	r.flushing = true
	r.inflight.Add(1)
	go func() {
		defer r.inflight.Done()
		r.write(context.Background(), batch)
		r.mu.Lock()
		r.flushing = false
		r.scheduleLocked()
		r.mu.Unlock()
	}()
}

func (r *DispatchReceipts) takeLocked() map[string]map[string]struct{} {
	batch := r.pending
	r.pending = map[string]map[string]struct{}{}
	r.n = 0
	return batch
}

// write commits a batch, one statement group per tenant, counting what it could not write.
func (r *DispatchReceipts) write(parent context.Context, batch map[string]map[string]struct{}) {
	for tenant, set := range batch {
		keys := make([]string, 0, len(set))
		for k := range set {
			keys = append(keys, k)
		}
		ctx, cancel := context.WithTimeout(core.WithTenant(parent, tenant), receiptWriteTimeout)
		err := r.store.RecordDispatchReceipts(ctx, keys)
		cancel()
		switch {
		case err == nil:
		case errors.Is(err, rdb.ErrTenantPurged):
			r.lost(receiptLostTenantPurged, len(keys))
		default:
			r.lost(receiptLostWriteFailed, len(keys))
			log.Warn().Err(err).Str("tenant", tenant).Int("receipts", len(keys)).
				Msg("Could not write connector usage receipts; the dispatches were delivered unaffected and the receipts are counted as lost.")
		}
	}
}

// Flush writes every pending receipt and waits for any write already in flight. The service
// calls it on stop, after the dispatch consumer has stopped admitting; ctx bounds the drain, and
// what it cannot write in time is counted as lost like any other failed write.
func (r *DispatchReceipts) Flush(ctx context.Context) {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.timer != nil {
		r.timer.Stop()
		r.timer = nil
	}
	batch := r.takeLocked()
	r.mu.Unlock()
	r.write(ctx, batch)
	r.inflight.Wait()
}
