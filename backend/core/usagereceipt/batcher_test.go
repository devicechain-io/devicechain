// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package usagereceipt

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
)

// lossCount records what a batcher reported lost, by reason.
type lossCount struct {
	mu sync.Mutex
	by map[string]int
}

func (l *lossCount) record(reason string, n int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.by == nil {
		l.by = map[string]int{}
	}
	l.by[reason] += n
}

func (l *lossCount) get(reason string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.by[reason]
}

// blockingStore holds every write until released (or its context ends), recording the calls.
type blockingStore struct {
	release chan struct{}
	started chan struct{}
	mu      sync.Mutex
	calls   map[string][]int
}

func newBlockingStore() *blockingStore {
	return &blockingStore{release: make(chan struct{}), started: make(chan struct{}, 1024), calls: map[string][]int{}}
}

func (s *blockingStore) WriteReceipts(ctx context.Context, keys []string) error {
	tenant, _ := core.TenantFromContext(ctx)
	s.mu.Lock()
	s.calls[tenant] = append(s.calls[tenant], len(keys))
	s.mu.Unlock()
	s.started <- struct{}{}
	select {
	case <-s.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *blockingStore) total() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, calls := range s.calls {
		for _, c := range calls {
			n += c
		}
	}
	return n
}

// TestAdmitDoesNotWaitForTheStore pins that capture is off the action path: with the store
// hung, Admit returns at once for a full batch and far beyond it, no write carries more than
// BatchMax receipts, and what piles up past PendingMax is dropped and counted rather than held.
func TestAdmitDoesNotWaitForTheStore(t *testing.T) {
	store := newBlockingStore()
	lost := &lossCount{}
	b := NewBatcher(store, lost.record, "test")

	start := time.Now()
	for i := range BatchMax {
		tenant := "a"
		if i%2 == 1 {
			tenant = "b"
		}
		b.Admit(tenant, "k"+strconv.Itoa(i))
	}
	<-store.started // the full batch started a write, which is now hung
	for i := range PendingMax + 1 {
		b.Admit("a", "more-"+strconv.Itoa(i))
	}
	require.Less(t, time.Since(start), 2*time.Second, "Admit must never wait on the store")
	require.Equal(t, 1, lost.get(LostQueueFull), "beyond the bound one receipt is dropped and counted")

	close(store.release)
	b.Flush(context.Background())
	require.Equal(t, BatchMax+PendingMax, store.total(), "every receipt admitted within the bound was written")
	store.mu.Lock()
	defer store.mu.Unlock()
	for tenant, calls := range store.calls {
		for _, n := range calls {
			require.LessOrEqual(t, n, BatchMax, "tenant %s: one write never carries more than a batch", tenant)
		}
	}
}

// TestALingeringReceiptIsWrittenWithoutAFullBatch pins the linger and the de-duplication of a
// key admitted twice before it is written.
func TestALingeringReceiptIsWrittenWithoutAFullBatch(t *testing.T) {
	store := newBlockingStore()
	close(store.release)
	b := NewBatcher(store, nil, "test")
	b.SetLinger(10 * time.Millisecond)
	b.Admit("a", "k1")
	b.Admit("a", "k1")
	select {
	case <-store.started:
	case <-time.After(5 * time.Second):
		t.Fatal("a lone receipt was never written")
	}
	b.Flush(context.Background())
	store.mu.Lock()
	defer store.mu.Unlock()
	require.Equal(t, []int{1}, store.calls["a"])
}

func TestPendingReceiptDeduplicationIsTenantLocal(t *testing.T) {
	store := newBlockingStore()
	close(store.release)
	b := NewBatcher(store, nil, "test")
	b.SetLinger(time.Hour)
	for _, tenant := range []string{"a", "b"} {
		b.Admit(tenant, "shared-key")
		b.Admit(tenant, "shared-key")
	}
	b.Flush(t.Context())

	store.mu.Lock()
	defer store.mu.Unlock()
	require.Equal(t, map[string][]int{"a": {1}, "b": {1}}, store.calls)
}

// TestFlushHonoursItsDeadlineAgainstAHungStore pins that a stop cannot be held by the
// database: with the store hung, Flush returns at its deadline, the background write is
// cancelled, and everything unwritten is counted as lost. A later admission still writes.
func TestFlushHonoursItsDeadlineAgainstAHungStore(t *testing.T) {
	store := newBlockingStore()
	lost := &lossCount{}
	b := NewBatcher(store, lost.record, "test")
	for i := range BatchMax + 10 {
		b.Admit("t"+strconv.Itoa(i%40), "k"+strconv.Itoa(i))
	}
	<-store.started
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	b.Flush(ctx)
	require.Less(t, time.Since(start), 2*time.Second, "Flush must return at its deadline, not after every tenant's timeout")
	require.Equal(t, BatchMax+10, lost.get(LostWriteFailed), "everything unwritten is counted")

	close(store.release)
	b.Admit("a", "after")
	b.Flush(context.Background())
	require.Equal(t, BatchMax+10, lost.get(LostWriteFailed), "a batcher whose stop timed out still writes later receipts")
}

// TestLossIsCountedByReason pins the reasons: the erasure fence is not a database fault.
func TestLossIsCountedByReason(t *testing.T) {
	lost := &lossCount{}
	b := NewBatcher(StoreFunc(func(ctx context.Context, keys []string) error {
		if tenant, _ := core.TenantFromContext(ctx); tenant == "erased" {
			return rdb.ErrTenantPurged
		}
		return errors.New("database unavailable")
	}), lost.record, "test")
	b.Admit("erased", "k1")
	b.Admit("erased", "k2")
	b.Admit("live", "k3")
	b.Flush(context.Background())
	require.Equal(t, 2, lost.get(LostTenantPurged))
	require.Equal(t, 1, lost.get(LostWriteFailed))
}

// TestANilBatcherCapturesNothing pins that a service built without receipts acts as before.
func TestANilBatcherCapturesNothing(t *testing.T) {
	var b *Batcher
	b.Admit("a", "k")
	b.Flush(context.Background())
}

// BenchmarkAdmit measures what a receipt adds to the action path: the in-memory admission
// alone, since the write happens on the batcher's own goroutine.
func BenchmarkAdmit(b *testing.B) {
	r := NewBatcher(StoreFunc(func(context.Context, []string) error { return nil }), nil, "bench")
	keys := make([]string, b.N)
	for i := range keys {
		keys[i] = "dispatch-" + strconv.Itoa(i)
	}
	tenants := []string{"t0", "t1", "t2", "t3", "t4", "t5", "t6", "t7"}
	b.ResetTimer()
	for i := range b.N {
		r.Admit(tenants[i%8], keys[i])
	}
	b.StopTimer()
	r.Flush(context.Background())
}
