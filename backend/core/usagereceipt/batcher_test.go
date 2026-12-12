// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package usagereceipt

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/test"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
)

var receiptLogs *test.LogSink

func TestMain(m *testing.M) {
	receiptLogs = test.InstallLogSink()
	os.Exit(m.Run())
}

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
	tenants := []string{"a", "b", "c"}
	for i := range PendingMax - firstReceiptReserve {
		b.Admit(tenants[i%len(tenants)], "more-"+strconv.Itoa(i))
	}
	for i := range firstReceiptReserve + 1 {
		b.Admit("first-"+strconv.Itoa(i), "one")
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

func TestPendingShareLeavesSpaceForAnotherTenant(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := newBlockingStore()
		release := sync.OnceFunc(func() { close(store.release) })
		defer release()
		lost := &lossCount{}
		b := NewBatcher(store, lost.record, "test")
		b.SetLinger(time.Hour)
		for i := range BatchMax {
			b.Admit("busy", "batch-"+strconv.Itoa(i))
		}
		<-store.started

		for i := range PendingMax {
			b.Admit("busy", "pending-"+strconv.Itoa(i))
		}
		b.Admit("busy", "pending-0") // Duplicates use no space, even at the tenant's cap.
		b.Admit("quiet", "one")
		release()
		b.Flush(t.Context())

		require.Equal(t, []int{1}, store.calls["quiet"], "the busy tenant left space for the quiet tenant")
		require.Equal(t, PendingMax/2, lost.get(LostQueueFull))
		require.Equal(t, BatchMax+PendingMax/2+1, store.total())
	})
}

func TestTwoBusyTenantsLeaveRoomForFirstReceipts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := newBlockingStore()
		release := sync.OnceFunc(func() { close(store.release) })
		defer release()
		lost := &lossCount{}
		b := NewBatcher(store, lost.record, "test")
		b.SetLinger(time.Hour)
		for i := range BatchMax {
			b.Admit("busy-a", "batch-"+strconv.Itoa(i))
		}
		<-store.started

		for i := range PendingMax / 2 {
			b.Admit("busy-a", "pending-"+strconv.Itoa(i))
			b.Admit("busy-b", "pending-"+strconv.Itoa(i))
		}
		b.Admit("quiet-a", "first")
		b.Admit("quiet-a", "first")
		b.Admit("quiet-a", "second")
		b.Admit("quiet-b", "first")
		release()
		b.Flush(t.Context())

		require.Equal(t, []int{1}, store.calls["quiet-a"], "the first receipt has room and its duplicate takes no space")
		require.Equal(t, []int{1}, store.calls["quiet-b"], "room remains for another tenant's first receipt")
		require.Equal(t, BatchMax+1, lost.get(LostQueueFull), "the reserve is for first receipts")
		require.Equal(t, PendingMax+2, store.total())
	})
}

func TestAdmitDoesNotWaitForAnotherTenantsBatch(t *testing.T) {
	store := newBlockingStore()
	close(store.release)
	b := NewBatcher(store, nil, "test")
	b.SetLinger(time.Hour)
	const tenantB = "b"
	shardB := b.shardFor(tenantB)
	tenantA := "a"
	for b.shardFor(tenantA) == shardB {
		tenantA += "a"
	}
	b.Admit(tenantB, "for-b")

	// Hold B's shard so the scheduler cannot finish taking its batch.
	shardB.mu.Lock()
	building := make(chan struct{})
	built := make(chan struct{})
	go func() {
		b.mu.Lock()
		close(building)
		b.startLocked()
		b.mu.Unlock()
		close(built)
	}()
	<-building

	admitted := make(chan struct{})
	go func() {
		b.Admit(tenantA, "for-a")
		close(admitted)
	}()
	var blocked bool
	select {
	case <-admitted:
	case <-time.After(time.Second):
		blocked = true
	}
	shardB.mu.Unlock()
	<-built
	<-admitted
	b.Flush(context.Background())
	require.False(t, blocked, "tenant A's admission waited for tenant B's batch")
	require.Equal(t, map[string][]int{tenantA: {1}, tenantB: {1}}, store.calls)
}

func TestConcurrentAdmissionsOnDistinctShardsProceedIndependently(t *testing.T) {
	store := newBlockingStore()
	close(store.release)
	b := NewBatcher(store, nil, "test")
	b.SetLinger(time.Hour)
	const tenantB = "b"
	tenantA := "a"
	for b.shardFor(tenantA) == b.shardFor(tenantB) {
		tenantA += "a"
	}
	entered, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	b.now = func() time.Time {
		if calls.Add(1) == 1 {
			close(entered)
			<-release
		}
		return time.Now()
	}
	bDone, aDone := make(chan struct{}), make(chan struct{})
	go func() {
		b.Admit(tenantB, "for-b")
		close(bDone)
	}()
	<-entered // B is inside Admit with its shard locked.
	go func() {
		b.Admit(tenantA, "for-a")
		close(aDone)
	}()
	blocked := false
	select {
	case <-aDone:
	case <-time.After(2 * time.Second):
		blocked = true
	}
	close(release)
	<-bDone
	<-aDone
	b.Flush(t.Context())
	require.False(t, blocked, "tenant A's admission waited for tenant B's admission")
	require.Equal(t, map[string][]int{tenantA: {1}, tenantB: {1}}, store.calls)
}

func TestConcurrentShardsCannotBothReserveTheLastPendingSlot(t *testing.T) {
	// Give the two contenders and the barrier releaser their own processors.
	procs := runtime.GOMAXPROCS(max(3, runtime.GOMAXPROCS(0)))
	defer runtime.GOMAXPROCS(procs)
	started, release := make(chan struct{}), make(chan struct{})
	var firstWrite sync.Once
	store := StoreFunc(func(context.Context, []string) error {
		firstWrite.Do(func() {
			close(started)
			<-release
		})
		return nil
	})
	lost := &lossCount{}
	b := NewBatcher(store, lost.record, "test")
	defer func() {
		close(release)
		b.Flush(context.Background())
	}()
	const firstTenant = "first"
	secondTenant := "second"
	for b.shardFor(firstTenant) == b.shardFor(secondTenant) {
		secondTenant += "2"
	}
	for i := range BatchMax {
		b.Admit(firstTenant, "batch-"+strconv.Itoa(i))
	}
	<-started
	for i := range PendingMax - firstReceiptReserve {
		b.Admit("backlog-"+strconv.Itoa(i%2), "pending-"+strconv.Itoa(i))
	}
	for i := range firstReceiptReserve - 1 {
		b.Admit("first-"+strconv.Itoa(i), "one")
	}
	require.EqualValues(t, PendingMax-1, b.n.Load())

	// Both shards have exactly one slot to compete for. Repeat because the
	// interval between reading the count and reserving the slot is very short.
	const key = "last-slot"
	for attempt := 1; attempt <= 4096; attempt++ {
		var ready, done sync.WaitGroup
		ready.Add(2)
		done.Add(2)
		var start atomic.Bool
		for _, tenant := range []string{firstTenant, secondTenant} {
			go func() {
				defer done.Done()
				ready.Done()
				for !start.Load() {
				}
				b.Admit(tenant, key)
			}()
		}
		ready.Wait()
		start.Store(true)
		done.Wait()
		require.EqualValues(t, PendingMax, b.n.Load(), "attempt %d", attempt)
		require.Equal(t, attempt, lost.get(LostQueueFull))

		admitted := 0
		for _, tenant := range []string{firstTenant, secondTenant} {
			shard := b.shardFor(tenant)
			shard.mu.Lock()
			keys := shard.tenants[tenant]
			if _, ok := keys[key]; ok {
				delete(keys, key)
				b.n.Add(-1)
				admitted++
			}
			shard.mu.Unlock()
		}
		require.Equal(t, 1, admitted)
	}
}

func TestAdmitChecksThePendingCountInTheReservation(t *testing.T) {
	// The concurrent test can only observe an overlap the scheduler gives it.
	// Pin the checked reservation as well, so an unconditional increment
	// fails even when both admissions happen to run in sequence.
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "batcher.go", nil, 0)
	require.NoError(t, err)
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "Admit" {
			continue
		}
		for node := range ast.Preorder(fn.Body) {
			if check, ok := node.(*ast.IfStmt); ok {
				var condition bytes.Buffer
				require.NoError(t, printer.Fprint(&condition, fset, check.Cond))
				if condition.String() == "b.n.CompareAndSwap(n, n+1)" {
					return
				}
			}
		}
	}
	t.Fatal("Admit must conditionally reserve space against the pending count it checked")
}

func TestBatchDrainRotatesPastABusyShard(t *testing.T) {
	b := NewBatcher(nil, nil, "test")
	at := time.Unix(1, 0)
	busy := make(map[string]time.Time, 2*BatchMax)
	for i := range 2 * BatchMax {
		busy[strconv.Itoa(i)] = at
	}
	b.mu.Lock()
	b.pending[0].tenants = map[string]map[string]time.Time{"busy": busy}
	b.pending[1].tenants = map[string]map[string]time.Time{"quiet": {"one": at}}
	b.n.Store(2*BatchMax + 1)
	first, nFirst := b.takeLocked(BatchMax)
	second, nSecond := b.takeLocked(BatchMax)
	b.mu.Unlock()

	require.Equal(t, BatchMax, nFirst)
	require.Len(t, first, 1)
	require.Len(t, first["busy"].keys, BatchMax)
	require.Equal(t, BatchMax, nSecond)
	require.Contains(t, second, "quiet", "the busy shard must not starve the next shard")
	require.Equal(t, []string{"one"}, second["quiet"].keys)
	require.Len(t, busy, 1, "the quiet shard was served while the busy shard still had work")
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

func TestFlushReturnsWhileAWriteIgnoresCancellation(t *testing.T) {
	for _, name := range []string{"background write", "write started by Flush"} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				started := make(chan context.Context, 1)
				release := make(chan struct{})
				releaseStore := sync.OnceFunc(func() { close(release) })
				defer releaseStore()
				lost := &lossCount{}
				var written []string
				b := NewBatcher(StoreFunc(func(ctx context.Context, keys []string) error {
					if keys[0] == "stalled" {
						started <- ctx
						<-release
						return errors.New("late write failure")
					}
					written = append(written, keys...)
					return nil
				}), lost.record, "test")

				b.SetLinger(time.Hour)
				if name == "background write" {
					b.SetLinger(time.Millisecond)
				}
				b.Admit("a", "stalled")
				var writeCtx context.Context
				if name == "background write" {
					writeCtx = <-started
				}
				ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
				defer cancel()
				flushed := make(chan struct{})
				go func() {
					b.Flush(ctx)
					close(flushed)
				}()
				if writeCtx == nil {
					writeCtx = <-started
				}
				b.Admit("b", "queued")
				select {
				case <-flushed:
				case <-time.After(time.Second):
					t.Fatal("Flush waited for a store that ignored cancellation")
				}
				require.Error(t, writeCtx.Err())
				require.Equal(t, 2, lost.get(LostWriteFailed), "the in-flight and queued receipts are counted")

				b.Admit("b", "after")
				releaseStore()
				b.Flush(context.Background())
				require.Equal(t, []string{"after"}, written, "only new admissions are written after the abandoned call returns")
				require.Equal(t, 2, lost.get(LostWriteFailed), "a late result does not count the same receipt twice")
			})
		})
	}
}

func TestExpiredFlushWaitsForFailedShareLoss(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		reg := prometheus.NewPedanticRegistry()
		ms := &core.Microservice{FunctionalArea: "ai-inference"}
		ms.UseMetricsRegistry(reg)
		total := ms.NewCounterVec("receipts_lost_total", "Aggregate receipt losses.", []string{"reason"})
		recording, release := make(chan struct{}), make(chan struct{})
		releaseRecorder := sync.OnceFunc(func() { close(release) })
		defer releaseRecorder()
		b := NewMeteredBatcher(StoreFunc(func(context.Context, []string) error {
			return errors.New("store unavailable")
		}), ms, "receipts_lost_by_tenant_total", "test", func(reason string, n int) {
			close(recording)
			<-release
			total.WithLabelValues(reason).Add(float64(n))
		})
		b.SetLinger(time.Hour)
		for i := range BatchMax {
			b.Admit("failed", strconv.Itoa(i))
		}
		<-recording

		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		flushed := make(chan struct{})
		go func() {
			b.Flush(ctx)
			close(flushed)
		}()
		synctest.Wait()
		select {
		case <-flushed:
			t.Fatal("Flush returned before the failed share's loss was recorded")
		default:
		}
		releaseRecorder()
		<-flushed

		require.EqualValues(t, BatchMax, testutil.ToFloat64(total.WithLabelValues(LostWriteFailed)))
		require.NoError(t, testutil.GatherAndCompare(reg, strings.NewReader(fmt.Sprintf(`
# HELP devicechain_aiinference_receipts_lost_by_tenant_total Usage receipts not written, by tenant and reason.
# TYPE devicechain_aiinference_receipts_lost_by_tenant_total counter
devicechain_aiinference_receipts_lost_by_tenant_total{reason="write_failed",tenant="failed"} %d
`, BatchMax)), "devicechain_aiinference_receipts_lost_by_tenant_total"))
	})
}

func TestAStalledTenantLeavesTimeForTheNextTenant(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		lost := &lossCount{}
		var attempts []string
		var written string
		b := NewBatcher(StoreFunc(func(ctx context.Context, _ []string) error {
			tenant, _ := core.TenantFromContext(ctx)
			attempts = append(attempts, tenant)
			if len(attempts) == 1 {
				<-ctx.Done()
				return ctx.Err()
			}
			if ctx.Err() == nil {
				written = tenant
			}
			return ctx.Err()
		}), lost.record, "test")
		b.Admit("a", "k1")
		b.Admit("b", "k2")
		b.Flush(context.Background())

		require.ElementsMatch(t, []string{"a", "b"}, attempts)
		require.Equal(t, attempts[1], written, "the next tenant had time to write")
		require.Equal(t, 1, lost.get(LostWriteFailed), "only the stalled tenant's receipt was lost")
	})
}

func TestTenantShareRedistributesUnusedBatchTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var tenants []string
		var budgets []time.Duration
		b := NewBatcher(StoreFunc(func(ctx context.Context, _ []string) error {
			tenant, _ := core.TenantFromContext(ctx)
			deadline, _ := ctx.Deadline()
			tenants = append(tenants, tenant)
			budgets = append(budgets, time.Until(deadline))
			return nil
		}), nil, "test")
		b.SetLinger(time.Hour)
		for _, tenant := range []string{"a", "b", "c"} {
			b.Admit(tenant, "receipt")
		}
		b.Flush(t.Context())

		require.ElementsMatch(t, []string{"a", "b", "c"}, tenants)
		require.Equal(t, []time.Duration{WriteTimeout / 3, WriteTimeout / 2, WriteTimeout}, budgets)
	})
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

func TestLossMetricsKeepTenantAndReasonLabels(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		reg := prometheus.NewPedanticRegistry()
		ms := &core.Microservice{FunctionalArea: "ai-inference"}
		ms.UseMetricsRegistry(reg)
		total := ms.NewCounterVec("ai_inference_usage_receipts_lost_total", "Aggregate receipt losses.", []string{"reason"})
		started, release := make(chan struct{}), make(chan struct{})
		releaseStore := sync.OnceFunc(func() { close(release) })
		defer releaseStore()
		store := StoreFunc(func(ctx context.Context, _ []string) error {
			tenant, _ := core.TenantFromContext(ctx)
			switch tenant {
			case "erased":
				return rdb.ErrTenantPurged
			case "flight-a", "flight-b":
				close(started)
				<-release // The late result must not count the same receipts again.
			}
			return errors.New("store unavailable")
		})
		b := NewMeteredBatcher(store, ms, "ai_inference_usage_receipts_lost_by_tenant_total", "test", func(reason string, n int) {
			total.WithLabelValues(reason).Add(float64(n))
		})
		b.SetLinger(time.Hour)
		b.now = func() time.Time { return time.Unix(1, 0) }
		b.Admit("failed", "one")
		b.Admit("erased", "one")
		b.Admit("erased", "two")
		b.Flush(t.Context())

		flightTenants := []string{"flight-a", "flight-b"}
		for i := range BatchMax {
			b.Admit(flightTenants[i%len(flightTenants)], strconv.Itoa(i))
		}
		<-started
		queuedTenants := []string{"queued-a", "queued-b"}
		const queuedPerBusyTenant = (PendingMax - firstReceiptReserve) / 2
		for i := range 2 * queuedPerBusyTenant {
			b.Admit(queuedTenants[i%len(queuedTenants)], strconv.Itoa(i))
		}
		b.Admit("queued-a", "overflow")
		b.Admit("queued-c", "first")
		b.Admit("queued-c", "overflow")
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		b.Flush(ctx)
		releaseStore()
		b.Flush(t.Context())

		want := fmt.Sprintf(`
# HELP devicechain_aiinference_ai_inference_usage_receipts_lost_total Aggregate receipt losses.
# TYPE devicechain_aiinference_ai_inference_usage_receipts_lost_total counter
devicechain_aiinference_ai_inference_usage_receipts_lost_total{reason="queue_full"} 2
devicechain_aiinference_ai_inference_usage_receipts_lost_total{reason="tenant_purged"} 2
devicechain_aiinference_ai_inference_usage_receipts_lost_total{reason="write_failed"} %d
# HELP devicechain_aiinference_ai_inference_usage_receipts_lost_by_tenant_total Usage receipts not written, by tenant and reason.
# TYPE devicechain_aiinference_ai_inference_usage_receipts_lost_by_tenant_total counter
devicechain_aiinference_ai_inference_usage_receipts_lost_by_tenant_total{reason="queue_full",tenant="queued-a"} 1
devicechain_aiinference_ai_inference_usage_receipts_lost_by_tenant_total{reason="queue_full",tenant="queued-c"} 1
devicechain_aiinference_ai_inference_usage_receipts_lost_by_tenant_total{reason="tenant_purged",tenant="erased"} 2
devicechain_aiinference_ai_inference_usage_receipts_lost_by_tenant_total{reason="write_failed",tenant="failed"} 1
devicechain_aiinference_ai_inference_usage_receipts_lost_by_tenant_total{reason="write_failed",tenant="flight-a"} %d
devicechain_aiinference_ai_inference_usage_receipts_lost_by_tenant_total{reason="write_failed",tenant="flight-b"} %d
devicechain_aiinference_ai_inference_usage_receipts_lost_by_tenant_total{reason="write_failed",tenant="queued-a"} %d
devicechain_aiinference_ai_inference_usage_receipts_lost_by_tenant_total{reason="write_failed",tenant="queued-b"} %d
devicechain_aiinference_ai_inference_usage_receipts_lost_by_tenant_total{reason="write_failed",tenant="queued-c"} 1
`, 2+BatchMax+2*queuedPerBusyTenant, BatchMax/2, BatchMax/2, queuedPerBusyTenant, queuedPerBusyTenant)
		require.NoError(t, testutil.GatherAndCompare(reg, strings.NewReader(want)))
	})
}

func TestTenantLossMetricsBoundCardinalityUnderChurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const tenantLimit = 256
		const churn = 2 * tenantLimit
		const overflow = "__overflow__"
		reg := prometheus.NewPedanticRegistry()
		ms := &core.Microservice{FunctionalArea: "ai-inference"}
		ms.UseMetricsRegistry(reg)
		failure := errors.New("store unavailable")
		b := NewMeteredBatcher(StoreFunc(func(_ context.Context, keys []string) error {
			if keys[0] == "purged" {
				return rdb.ErrTenantPurged
			}
			return failure
		}), ms, "receipts_lost_by_tenant_total", "test", nil)
		b.SetLinger(time.Hour)
		lose := func(tenant, key string) {
			b.Admit(tenant, key)
			b.Flush(t.Context())
		}
		for i := range tenantLimit + churn {
			lose("tenant-"+strconv.Itoa(i), "receipt")
		}
		lose("tenant-0", "receipt")
		lose("tenant-0", "purged")
		lose("another-tenant", "purged")

		families, err := reg.Gather()
		require.NoError(t, err)
		require.Len(t, families, 1)
		require.Equal(t, tenantLimit+3, len(families[0].Metric), "churn must not grow the counter's tenant labels")
		counts := map[string]map[string]float64{LostWriteFailed: {}, LostTenantPurged: {}}
		for _, metric := range families[0].Metric {
			labels := map[string]string{}
			for _, label := range metric.Label {
				labels[label.GetName()] = label.GetValue()
			}
			counts[labels["reason"]][labels["tenant"]] = metric.GetCounter().GetValue()
		}
		require.EqualValues(t, 2, counts[LostWriteFailed]["tenant-0"], "a named tenant keeps its series")
		for i := 1; i < tenantLimit; i++ {
			require.EqualValues(t, 1, counts[LostWriteFailed]["tenant-"+strconv.Itoa(i)])
		}
		require.EqualValues(t, churn, counts[LostWriteFailed][overflow])
		require.Equal(t, map[string]float64{"tenant-0": 1, overflow: 1}, counts[LostTenantPurged])
	})
}

func TestFailedShareWarningsAreRateLimitedWithoutLosingCounts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		logs := receiptLogs.Capture(t)
		warnings := func() int { return strings.Count(logs.String(), "Could not write rate-test usage receipts") }
		lost := &lossCount{}
		b := NewBatcher(StoreFunc(func(ctx context.Context, _ []string) error {
			if tenant, _ := core.TenantFromContext(ctx); tenant == "erased" {
				return rdb.ErrTenantPurged
			}
			return errors.New("database unavailable")
		}), lost.record, "rate-test")
		b.Admit("erased", "k1")
		b.Flush(context.Background())
		require.Zero(t, warnings())

		b.Admit("a", "k1")
		b.Admit("a", "k2")
		b.Admit("b", "k1")
		b.Flush(context.Background())
		require.Equal(t, 1, warnings(), "only one failed share warns across tenants")
		require.Equal(t, 3, lost.get(LostWriteFailed))

		time.Sleep(writeWarningInterval - time.Nanosecond)
		b.Admit("c", "k1")
		b.Flush(context.Background())
		require.Equal(t, 1, warnings(), "another batch inside the interval is still suppressed")
		require.Equal(t, 4, lost.get(LostWriteFailed))

		time.Sleep(time.Nanosecond)
		b.Admit("c", "k2")
		b.Flush(context.Background())
		require.Equal(t, 2, warnings(), "warnings resume at the interval boundary")
		require.Equal(t, 5, lost.get(LostWriteFailed))
		require.Equal(t, 1, lost.get(LostTenantPurged))
	})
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
