// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

// The tests in this file pin when a tenant's reads past its first ones start. A further read is
// only worth a statement if it cannot make a batch smaller than two reads a tenant would have
// sealed: with two reads running, two-reads-a-tenant seals everything queued when one of them
// returns. So a further read starts only when nothing more can be queued before then, because
// every resolver is already waiting on this tenant, or when what is queued fills a batch anyway.
// Every time here is the synctest clock.

func idsFrom(first, last uint) []uint {
	var out []uint
	for id := first; id <= last; id++ {
		out = append(out, id)
	}
	return out
}

// 🔴 EIGHT QUEUED CHECKS ARE ONE STATEMENT, AS TWO READS A TENANT MAKES THEM. Ten resolvers: two
// checks run the tenant's first reads, and the other eight queue distinct devices behind them.
// Two-reads-a-tenant seals all eight into one statement when either read returns. While any
// resolver is still free, one more check could join that batch, so no further read starts; the
// eighth makes every resolver wait on the tenant, nothing more can be queued, and one read starts
// at once for all eight.
func TestAFurtherReadWaitsForEveryResolverThenTakesEverything(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := newHeldTokenReads()
		defer close(source.stop)
		reads := newDeviceCurrentReads(source.read)
		require.Equal(t, 10, reads.askers, "the default resolver pool")

		running, checks := startImmediate(t, reads, source, "acme", 1)
		start := time.Now()
		for id := uint(10); id < 17; id++ {
			checks = append(checks, reads.asyncCheck(t.Context(), tenantDevice("acme", id, "tok")))
			source.noneStarted(t, "a resolver is still free: the batch the next return seals could still grow")
		}
		checks = append(checks, reads.asyncCheck(t.Context(), tenantDevice("acme", 17, "tok")))
		extra := source.nextRead(t, "acme")
		require.Zero(t, time.Since(start), "it starts the moment the last resolver asks")
		require.Equal(t, idsFrom(10, 17), extra.ids, "one statement for all eight")
		finishAll(t, source, append(running, extra), checks)
	})
}

// 🔴 STAGGERED CHECKS ARE NEVER READ ONE BY ONE. The same eight checks arrive 3ms apart, longer
// than any hold, while the tenant's two first reads run. None of them starts a read on its own:
// with a resolver free, the batch could still grow, however long the oldest has waited.
func TestStaggeredChecksDoNotStartReadsOfTheirOwn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := newHeldTokenReads()
		defer close(source.stop)
		reads := newDeviceCurrentReads(source.read)

		running, checks := startImmediate(t, reads, source, "acme", 1)
		for id := uint(10); id < 17; id++ {
			checks = append(checks, reads.asyncCheck(t.Context(), tenantDevice("acme", id, "tok")))
			time.Sleep(3 * time.Millisecond)
			source.noneStarted(t, "a staggered check does not start a read for itself")
		}
		close(running[0].finish)
		taken := source.nextRead(t, "acme")
		require.Equal(t, idsFrom(10, 16), taken.ids, "the returning read's slot takes them all, as two reads a tenant does")
		finishAll(t, source, []heldTokenRead{running[1], taken}, checks)
	})
}

// A resolver waiting on another tenant could still be freed and ask for this one, so it is not
// counted. Four resolvers: acme runs its two first reads, another tenant's check takes the third
// resolver, and acme's check from the fourth waits: every resolver is waiting, but one of them on
// the other tenant. When the other tenant's read returns and that resolver asks for acme, every
// resolver waits on acme, and one read takes both queued checks at once.
func TestOnlyResolversWaitingOnTheTenantCount(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := newHeldTokenReads()
		defer close(source.stop)
		reads := newDeviceCurrentReads(source.read)
		reads.askers = 4

		running, checks := startImmediate(t, reads, source, "acme", 1)
		other := reads.asyncCheck(t.Context(), tenantDevice("other", 100, "tok"))
		o := source.next(t, "other", 100)
		checks = append(checks, reads.asyncCheck(t.Context(), tenantDevice("acme", 10, "tok")))
		source.noneStarted(t, "every resolver waits, but one on the other tenant")
		close(o.finish)
		require.Equal(t, checkResult{current: true}, settledCheck(t, other))
		source.noneStarted(t, "a resolver is free")
		checks = append(checks, reads.asyncCheck(t.Context(), tenantDevice("acme", 11, "tok")))
		extra := source.nextRead(t, "acme")
		require.Equal(t, []uint{10, 11}, extra.ids)
		finishAll(t, source, append(running, extra), checks)
	})
}

// A full batch is what two reads a tenant would seal too, so a further read starts for one at
// once, whatever the resolvers are doing.
func TestAFullBatchStartsAFurtherReadAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := newHeldTokenReads()
		defer close(source.stop)
		reads := newDeviceCurrentReads(source.read)
		reads.askers = 1000

		running, checks := startImmediate(t, reads, source, "acme", 1)
		for id := uint(100); id < 100+maxDeviceCurrentBatch-1; id++ {
			checks = append(checks, reads.asyncCheck(t.Context(), tenantDevice("acme", id, "tok")))
		}
		source.noneStarted(t, "one short of a batch")
		checks = append(checks, reads.asyncCheck(t.Context(), tenantDevice("acme", 100+maxDeviceCurrentBatch-1, "tok")))
		extra := source.nextRead(t, "acme")
		require.Len(t, extra.ids, maxDeviceCurrentBatch)
		finishAll(t, source, append(running, extra), checks)
	})
}

// lateCancel is a context that reports itself cancelled before its caller has noticed: Err says
// Canceled while Done is still open, the moment between a cancellation and its caller taking the
// lock to leave the queue.
type lateCancel struct {
	context.Context
	cancelled atomic.Bool
	done      chan struct{}
}

func (c *lateCancel) Done() <-chan struct{} { return c.done }
func (c *lateCancel) Err() error {
	if c.cancelled.Load() {
		return context.Canceled
	}
	return nil
}

// 🔴 A CANCELLED CHECK IS NEITHER A RESOLVER WAITING NOR READ FOR, EVEN BEFORE ITS CALLER LEAVES.
// Four resolvers: acme runs its two first reads and queues a check whose context is cancelled
// before its caller has taken the lock to leave. The next check would make four waiting only by
// counting the cancelled one, so it waits; when a read returns, the read that takes its slot
// names only the live check.
func TestACancelledCheckDoesNotCountOrGetRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := newHeldTokenReads()
		defer close(source.stop)
		reads := newDeviceCurrentReads(source.read)
		reads.askers = 4

		running, checks := startImmediate(t, reads, source, "acme", 1)
		ctx := &lateCancel{Context: t.Context(), done: make(chan struct{})}
		gone := reads.asyncCheck(ctx, tenantDevice("acme", 10, "tok"))
		synctest.Wait()
		ctx.cancelled.Store(true)
		live := reads.asyncCheck(t.Context(), tenantDevice("acme", 11, "tok"))
		time.Sleep(3 * time.Millisecond)
		source.noneStarted(t, "three live resolvers wait on acme, not four")
		close(running[0].finish)
		require.Equal(t, checkResult{current: true}, settledCheck(t, checks[0]))
		taken := source.nextRead(t, "acme")
		require.Equal(t, []uint{11}, taken.ids, "the cancelled check is never read for")
		close(ctx.done)
		require.ErrorIs(t, settledCheck(t, gone).err, context.Canceled)
		finishAll(t, source, []heldTokenRead{running[1], taken}, []<-chan checkResult{checks[1], live})
	})
}

// countStatements runs one check from each of len(arrivals) resolvers, all for one tenant, each
// asked at its arrival time, against reads that each take latency. It returns the statements.
func countStatements(t *testing.T, arrivals []time.Duration, latency time.Duration, arm tokenReadArm) int {
	t.Helper()
	var statements atomic.Int64
	synctest.Test(t, func(t *testing.T) {
		read := func(_ context.Context, _ string, ids []uint) (map[uint]string, error) {
			statements.Add(1)
			time.Sleep(latency)
			tokens := make(map[uint]string, len(ids))
			for _, id := range ids {
				tokens[id] = "tok"
			}
			return tokens, nil
		}
		reads := newDeviceCurrentReads(read)
		reads.askers = len(arrivals)
		reads.setReadCap(deviceCurrentReadCap(len(arrivals), 20))
		arm(reads)
		var wg sync.WaitGroup
		for i, at := range arrivals {
			wg.Go(func() {
				time.Sleep(at)
				current, err := reads.check(context.Background(), tenantDevice("acme", uint(i+1), "tok"))
				if !current || err != nil {
					t.Errorf("current = %t, err = %v", current, err)
				}
			})
		}
		wg.Wait()
	})
	return int(statements.Load())
}

// 🔴 NEVER MORE STATEMENTS THAN TWO READS A TENANT. Ten resolvers, reads taking 20ms: two checks
// at once, then eight either together or 2.2ms apart (each longer than any hold, all before the
// first reads return). Two reads a tenant reads them in three statements; so must this.
func TestFurtherReadsCostNoMoreStatementsThanTwoReadsATenant(t *testing.T) {
	together := []time.Duration{0, 0}
	staggered := []time.Duration{0, 0}
	for i := range 8 {
		together = append(together, time.Microsecond)
		staggered = append(staggered, time.Duration(i+1)*2200*time.Microsecond)
	}
	for name, arrivals := range map[string][]time.Duration{"eight queued": together, "staggered": staggered} {
		k2 := countStatements(t, arrivals, 20*time.Millisecond, armTwoReads)
		got := countStatements(t, arrivals, 20*time.Millisecond, armCoalesced)
		eager := countStatements(t, arrivals, 20*time.Millisecond, armEager)
		t.Logf("%s: two reads a tenant %d statements, this %d, eager %d", name, k2, got, eager)
		require.Equal(t, 3, k2, "%s: two first reads, then one for the rest", name)
		require.LessOrEqual(t, got, k2, "%s", name)
		require.Greater(t, eager, k2, "%s: control: reads started for whatever is queued cost more", name)
	}
}

// A caller that has left is not waiting. Four resolvers: acme runs its two first reads, and a
// queued check's caller gives up and leaves. The next check makes three resolvers waiting on
// acme, not four, so it waits for a return.
func TestACallerThatLeftIsNotCounted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := newHeldTokenReads()
		defer close(source.stop)
		reads := newDeviceCurrentReads(source.read)
		reads.askers = 4

		running, checks := startImmediate(t, reads, source, "acme", 1)
		ctx, cancel := context.WithCancel(t.Context())
		gone := reads.asyncCheck(ctx, tenantDevice("acme", 10, "tok"))
		synctest.Wait()
		cancel()
		require.ErrorIs(t, settledCheck(t, gone).err, context.Canceled)
		live := reads.asyncCheck(t.Context(), tenantDevice("acme", 11, "tok"))
		source.noneStarted(t, "three resolvers wait on acme")
		close(running[0].finish)
		taken := source.nextRead(t, "acme")
		require.Equal(t, []uint{11}, taken.ids)
		finishAll(t, source, []heldTokenRead{running[1], taken}, append(checks, live))
	})
}

// The callers of an abandoned read have their answer (the deadline's error) and are free, so they
// are not waiting. Four resolvers: acme's two first reads hang past their deadline. Two more
// checks start acme's next first reads, since the abandoned reads are nothing to wait on, and a
// third waits: three resolvers wait on acme, not five.
func TestTheCallersOfAnAbandonedReadAreNotCounted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := newHeldTokenReads()
		defer close(source.stop)
		reads := newDeviceCurrentReads(source.read)
		reads.askers = 4

		stuck, stuckChecks := startImmediate(t, reads, source, "acme", 1)
		time.Sleep(deviceCurrentReadTimeout + time.Second)
		for _, ch := range stuckChecks {
			require.ErrorIs(t, settledCheck(t, ch).err, errDeviceCurrentReadTimedOut)
		}
		running, checks := startImmediate(t, reads, source, "acme", 10)
		checks = append(checks, reads.asyncCheck(t.Context(), tenantDevice("acme", 20, "tok")))
		source.noneStarted(t, "three resolvers wait on acme")
		close(running[0].finish)
		taken := source.nextRead(t, "acme")
		require.Equal(t, []uint{20}, taken.ids)
		finishAll(t, source, []heldTokenRead{running[1], taken}, checks)
		for _, s := range stuck {
			close(s.finish)
		}
	})
}

// The callers of a read that returned have their answers, so they are not waiting. Four
// resolvers: one of acme's two first reads returns, the next check starts a first read in its
// place, and the check after that waits: three resolvers wait on acme, not four.
func TestTheCallersOfAReturnedReadAreNotCounted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := newHeldTokenReads()
		defer close(source.stop)
		reads := newDeviceCurrentReads(source.read)
		reads.askers = 4

		running, checks := startImmediate(t, reads, source, "acme", 1)
		close(running[0].finish)
		require.Equal(t, checkResult{current: true}, settledCheck(t, checks[0]))
		checks = append(checks[1:], reads.asyncCheck(t.Context(), tenantDevice("acme", 10, "tok")))
		r10 := source.next(t, "acme", 10)
		checks = append(checks, reads.asyncCheck(t.Context(), tenantDevice("acme", 20, "tok")))
		source.noneStarted(t, "three resolvers wait on acme")
		close(r10.finish)
		taken := source.nextRead(t, "acme")
		require.Equal(t, []uint{20}, taken.ids)
		finishAll(t, source, []heldTokenRead{running[1], taken}, checks)
	})
}

// The callers of checks failed as stalled have their answer, so they are not waiting. The pod's
// cap is 5, so acme may run 4 reads; while every check starts a read, acme starts four, and all
// four hang past their deadline, every slot acme may take abandoned. Its next check fails at once
// as stalled. Three of the abandoned reads then return, and with four resolvers, two checks start
// acme's next first reads and a third waits: three resolvers wait on acme, not four.
func TestTheCallersOfStalledChecksAreNotCounted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := newHeldTokenReads()
		defer close(source.stop)
		reads := newDeviceCurrentReads(source.read)
		reads.setReadCap(5)
		require.Equal(t, 4, reads.maxPerTenant)
		reads.askers = 1 // every check is all the resolvers: each starts a read alone

		var stuck []heldTokenRead
		var stuckChecks []<-chan checkResult
		for id := uint(1); id <= 4; id++ {
			stuckChecks = append(stuckChecks, reads.asyncCheck(t.Context(), tenantDevice("acme", id, "tok")))
			stuck = append(stuck, source.next(t, "acme", id))
		}
		time.Sleep(deviceCurrentReadTimeout + time.Second)
		for _, ch := range stuckChecks {
			require.ErrorIs(t, settledCheck(t, ch).err, errDeviceCurrentReadTimedOut)
		}
		reads.mu.Lock()
		reads.askers = 4
		reads.mu.Unlock()
		stalled := reads.asyncCheck(t.Context(), tenantDevice("acme", 5, "tok"))
		require.ErrorIs(t, settledCheck(t, stalled).err, errDeviceCurrentReadsStalled)
		for _, s := range stuck[:3] {
			close(s.finish)
		}
		synctest.Wait()

		running, checks := startImmediate(t, reads, source, "acme", 10)
		checks = append(checks, reads.asyncCheck(t.Context(), tenantDevice("acme", 20, "tok")))
		source.noneStarted(t, "three resolvers wait on acme")
		close(running[0].finish)
		taken := source.nextRead(t, "acme")
		require.Equal(t, []uint{20}, taken.ids)
		finishAll(t, source, []heldTokenRead{running[1], taken}, checks)
		close(stuck[3].finish)
	})
}
