// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"math"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

// The tests in this file pin how a tenant's reads beyond its first ones are started: a tenant
// with fewer than immediateReads reads running starts one at once, whatever is queued; past
// that, a read starts only once its batch names coalesceDevices distinct devices, or its oldest
// check has waited coalesceWait. Every time here is the synctest clock, so "at once" means no
// time passed at all.

// nextRead takes the one read that has started, whichever devices it names.
func (s *heldTokenReads) nextRead(t *testing.T, tenant string) heldTokenRead {
	t.Helper()
	synctest.Wait()
	require.Len(t, s.started, 1, "expected one newly started read for %s", tenant)
	call := <-s.started
	require.Equal(t, tenant, call.tenant)
	return call
}

func (s *heldTokenReads) noneStarted(t *testing.T, msg string) {
	t.Helper()
	synctest.Wait()
	require.Empty(t, s.started, msg)
}

// startImmediate starts a tenant's first reads, one device each, and returns them running.
func startImmediate(t *testing.T, reads *deviceCurrentReads, source *heldTokenReads, tenant string, first uint) ([]heldTokenRead, []<-chan checkResult) {
	t.Helper()
	start := time.Now()
	var running []heldTokenRead
	var checks []<-chan checkResult
	for i := range uint(reads.immediateReads) {
		checks = append(checks, reads.asyncCheck(t.Context(), tenantDevice(tenant, first+i, "tok")))
		running = append(running, source.next(t, tenant, first+i))
	}
	require.Zero(t, time.Since(start), "a tenant's first reads start at once")
	return running, checks
}

func finishAll(t *testing.T, source *heldTokenReads, running []heldTokenRead, checks []<-chan checkResult) {
	t.Helper()
	for _, r := range running {
		close(r.finish)
	}
	for started := source.startedReads(t); len(started) > 0; started = source.startedReads(t) {
		for _, r := range started {
			close(r.finish)
		}
	}
	for _, ch := range checks {
		require.Equal(t, checkResult{current: true}, settledCheck(t, ch))
	}
}

// 🔴 A TENANT'S FIRST READS NEVER WAIT, AND AN EXTRA READ WAITS NO LONGER THAN THE HOLD. With
// none of its reads running, a tenant's first immediateReads checks each start a read at once,
// even a read for one device. The next check, for one device, waits: it may be joined by more
// before its read starts. It starts after exactly coalesceWait, with no other check asked, so the
// hold is bounded by the clock and not by the arrival of more work.
func TestAnExtraReadWaitsForTheHoldThenStarts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := newHeldTokenReads()
		defer close(source.stop)
		reads := newDeviceCurrentReads(source.read)
		require.Greater(t, reads.maxPerTenant, reads.immediateReads, "a tenant may run more reads than it starts at once")

		running, checks := startImmediate(t, reads, source, "acme", 1)
		start := time.Now()
		extra := reads.asyncCheck(t.Context(), tenantDevice("acme", 10, "tok"))
		source.noneStarted(t, "one device: the extra read waits to be joined")
		time.Sleep(reads.coalesceWait - time.Nanosecond)
		source.noneStarted(t, "the hold has not ended")
		time.Sleep(time.Nanosecond)
		e := source.next(t, "acme", 10)
		require.Equal(t, reads.coalesceWait, time.Since(start), "the extra read starts when the hold ends")
		finishAll(t, source, append(running, e), append(checks, extra))
	})
}

// 🔴 AN EXTRA READ THAT CARRIES ENOUGH DEVICES STARTS AT ONCE. Repeated checks for one device count
// once: two checks for device 10 and one for 11 name two devices and are held; the check for 12
// makes three, and their read starts with no time passed. Each check is still answered against
// its own token: device 10's check asked with a token the device no longer holds is not current.
func TestAnExtraReadStartsAtOnceWhenItCarriesEnoughDevices(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := newHeldTokenReads()
		defer close(source.stop)
		reads := newDeviceCurrentReads(source.read)
		require.Equal(t, 3, reads.coalesceDevices)

		running, checks := startImmediate(t, reads, source, "acme", 1)
		start := time.Now()
		a := reads.asyncCheck(t.Context(), tenantDevice("acme", 10, "tok"))
		synctest.Wait()
		stale := reads.asyncCheck(t.Context(), tenantDevice("acme", 10, "old"))
		synctest.Wait()
		b := reads.asyncCheck(t.Context(), tenantDevice("acme", 11, "tok"))
		source.noneStarted(t, "two distinct devices: held")
		c := reads.asyncCheck(t.Context(), tenantDevice("acme", 12, "tok"))
		extra := source.nextRead(t, "acme")
		require.Zero(t, time.Since(start), "the third distinct device starts the read at once")
		require.Equal(t, []uint{10, 11, 12}, extra.ids, "each device is named once")
		close(extra.finish)
		require.Equal(t, checkResult{current: false}, settledCheck(t, stale), "a check keeps its own token")
		finishAll(t, source, running, append(checks, a, b, c))
	})
}

// The hold's end is fixed by the oldest check waiting: a check asked halfway through the hold
// joins the batch and does not push the read out.
func TestALaterCheckDoesNotPushTheHoldOut(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := newHeldTokenReads()
		defer close(source.stop)
		reads := newDeviceCurrentReads(source.read)

		running, checks := startImmediate(t, reads, source, "acme", 1)
		start := time.Now()
		a := reads.asyncCheck(t.Context(), tenantDevice("acme", 10, "tok"))
		time.Sleep(reads.coalesceWait / 2)
		b := reads.asyncCheck(t.Context(), tenantDevice("acme", 11, "tok"))
		source.noneStarted(t, "two devices: held")
		time.Sleep(reads.coalesceWait / 2)
		extra := source.nextRead(t, "acme")
		require.Equal(t, reads.coalesceWait, time.Since(start))
		require.Equal(t, []uint{10, 11}, extra.ids)
		finishAll(t, source, append(running, extra), append(checks, a, b))
	})
}

// A held check does not wait out the hold when one of its tenant's reads returns: the tenant is
// back below its first reads, and the read starts at once.
func TestAReturningReadEndsTheHold(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := newHeldTokenReads()
		defer close(source.stop)
		reads := newDeviceCurrentReads(source.read)

		running, checks := startImmediate(t, reads, source, "acme", 1)
		start := time.Now()
		held := reads.asyncCheck(t.Context(), tenantDevice("acme", 10, "tok"))
		source.noneStarted(t, "held")
		close(running[0].finish)
		require.Equal(t, checkResult{current: true}, settledCheck(t, checks[0]))
		e := source.next(t, "acme", 10)
		require.Zero(t, time.Since(start), "the returned read's slot is taken at once")
		finishAll(t, source, []heldTokenRead{running[1], e}, []<-chan checkResult{checks[1], held})
	})
}

// 🔴 A HELD CHECK WHOSE CALLER LEAVES IS NEVER READ FOR, AND ITS HOLD DOES NOT START A LATER
// CHECK EARLY. The held check is cancelled halfway through its hold and another is asked; at the
// first check's deadline nothing starts, and the second starts a full hold after it was asked,
// naming only its own device.
func TestACancelledHeldCheckLeavesNoReadAndNoEarlyStart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := newHeldTokenReads()
		defer close(source.stop)
		reads := newDeviceCurrentReads(source.read)

		running, checks := startImmediate(t, reads, source, "acme", 1)
		ctx, cancel := context.WithCancel(t.Context())
		gone := reads.asyncCheck(ctx, tenantDevice("acme", 10, "tok"))
		time.Sleep(reads.coalesceWait / 2)
		cancel()
		got := settledCheck(t, gone)
		require.ErrorIs(t, got.err, context.Canceled)
		start := time.Now()
		later := reads.asyncCheck(t.Context(), tenantDevice("acme", 11, "tok"))
		time.Sleep(reads.coalesceWait / 2)
		source.noneStarted(t, "the cancelled check's deadline starts nothing")
		time.Sleep(reads.coalesceWait / 2)
		e := source.nextRead(t, "acme")
		require.Equal(t, reads.coalesceWait, time.Since(start))
		require.Equal(t, []uint{11}, e.ids, "the cancelled check is never read for")
		reads.mu.Lock()
		require.Equal(t, reads.immediateReads+1, reads.running, "a held check takes no slot")
		reads.mu.Unlock()
		finishAll(t, source, append(running, e), append(checks, later))
	})
}

// 🔴 A DRAINING POD HOLDS NOTHING. A shutdown starts a held batch at once, without the clock
// moving, and every later check starts its read as soon as a slot allows.
func TestDrainingStartsHeldReadsAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := newHeldTokenReads()
		defer close(source.stop)
		reads := newDeviceCurrentReads(source.read)

		running, checks := startImmediate(t, reads, source, "acme", 1)
		start := time.Now()
		held := reads.asyncCheck(t.Context(), tenantDevice("acme", 10, "tok"))
		source.noneStarted(t, "held")
		reads.drain()
		e := source.next(t, "acme", 10)
		later := reads.asyncCheck(t.Context(), tenantDevice("acme", 11, "tok"))
		l := source.next(t, "acme", 11)
		require.Zero(t, time.Since(start), "no hold while draining")
		finishAll(t, source, append(running, e, l), append(checks, held, later))
	})
}

// 🔴 A LOW POD CAP STILL KEEPS A SLOT FOR ANOTHER TENANT. With a pod cap of 2 a tenant runs one
// read, so while its read is in flight (or stuck) another tenant's check starts its own read at
// once, instead of waiting out the first tenant's reads.
func TestALowPodCapKeepsASlotForAnotherTenant(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := newHeldTokenReads()
		defer close(source.stop)
		reads := newDeviceCurrentReads(source.read)
		reads.setReadCap(2)
		require.Equal(t, 1, reads.maxPerTenant)

		first := reads.asyncCheck(t.Context(), tenantDevice("hot", 1, "tok"))
		h := source.next(t, "hot", 1)
		second := reads.asyncCheck(t.Context(), tenantDevice("hot", 2, "tok"))
		time.Sleep(reads.coalesceWait)
		source.noneStarted(t, "the hot tenant is at its limit")
		quiet := reads.asyncCheck(t.Context(), tenantDevice("quiet", 100, "tok"))
		q := source.next(t, "quiet", 100)
		close(q.finish)
		require.Equal(t, checkResult{current: true}, settledCheck(t, quiet))
		close(h.finish)
		h2 := source.next(t, "hot", 2)
		close(h2.finish)
		require.Equal(t, checkResult{current: true}, settledCheck(t, first))
		require.Equal(t, checkResult{current: true}, settledCheck(t, second))
	})
}

// A pod cap of 1 cannot keep a slot for anyone: the one tenant reads, and others wait for it.
func TestAPodCapOfOneStillReads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := newHeldTokenReads()
		defer close(source.stop)
		reads := newDeviceCurrentReads(source.read)
		reads.setReadCap(1)
		require.Equal(t, 1, reads.maxPerTenant)
		ch := reads.asyncCheck(t.Context(), tenantDevice("only", 1, "tok"))
		r := source.next(t, "only", 1)
		close(r.finish)
		require.Equal(t, checkResult{current: true}, settledCheck(t, ch))
	})
}

func TestDeviceCurrentTenantReadCap(t *testing.T) {
	for podCap, want := range map[int]int{1: 1, 2: 1, 3: 2, 10: 9, 16: 15} {
		require.Equal(t, want, deviceCurrentTenantReadCap(podCap), "pod cap %d", podCap)
	}
	reads := newDeviceCurrentReads(nil)
	require.Equal(t, 10, reads.maxReads, "the default pools")
	require.Equal(t, 9, reads.maxPerTenant)
	require.Equal(t, 2, reads.immediateReads)
	require.Equal(t, 2*time.Millisecond, reads.coalesceWait)
}

// A tenant holding its checks to gather devices could not have started a read, so a slot given to
// another tenant meanwhile does not pass it over. The pod's cap is 7: tenant h runs its two first
// reads and holds a check, and tenants b..f run one read each. Four times b's read returns and b's
// next check takes the slot while h holds. Then h's hold ends and a quiet tenant asks: the next
// freed slot goes to the quiet tenant, which runs no read, not to h, which was never passed over.
func TestAHeldTenantIsNotPassedOver(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := newHeldTokenReads()
		defer close(source.stop)
		reads := newDeviceCurrentReads(source.read)
		reads.setReadCap(7)
		// Every read here returns in no time but c's, which takes the hold: the latency gate
		// would close on it. The gate is not what this test is about.
		reads.latencyHeadroom = math.Inf(1)

		running, checks := startImmediate(t, reads, source, "h", 1)
		others := map[string]heldTokenRead{}
		for i, tenant := range []string{"b", "c", "d", "e", "f"} {
			id := uint(10 * (i + 1))
			checks = append(checks, reads.asyncCheck(t.Context(), tenantDevice(tenant, id, "tok")))
			others[tenant] = source.next(t, tenant, id)
		}
		checks = append(checks, reads.asyncCheck(t.Context(), tenantDevice("h", 3, "tok")))
		source.noneStarted(t, "the pod is full and h holds")

		nextB := uint(100)
		checks = append(checks, reads.asyncCheck(t.Context(), tenantDevice("b", nextB, "tok")))
		synctest.Wait()
		for range deviceCurrentMaxBypass {
			close(others["b"].finish)
			others["b"] = source.next(t, "b", nextB)
			nextB++
			checks = append(checks, reads.asyncCheck(t.Context(), tenantDevice("b", nextB, "tok")))
			synctest.Wait()
		}

		time.Sleep(reads.coalesceWait) // h's hold ends; the pod is still full
		synctest.Wait()
		checks = append(checks, reads.asyncCheck(t.Context(), tenantDevice("quiet", 500, "tok")))
		source.noneStarted(t, "the pod is full")
		close(others["c"].finish)
		quiet := source.next(t, "quiet", 500)
		delete(others, "c")
		for _, r := range others {
			running = append(running, r)
		}
		finishAll(t, source, append(running, quiet), checks)
	})
}

// 🔴 ABANDONED READS ARE NOT A TENANT'S FIRST READS. At the shipped caps (a pod of 10, 9 a
// tenant) and with the latency gate closed, a tenant's two first reads hang past their deadline
// and are abandoned. Its next check must still be read for (or fail fast once every slot it may
// take is abandoned), never wait for a read that will not return: counted as running, the two
// abandoned reads would leave it neither a first read nor a further one, with no wake set.
func TestAbandonedFirstReadsDoNotWedgeATenantWhileTheGateIsClosed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := newHeldTokenReads()
		defer close(source.stop)
		reads := newDeviceCurrentReads(source.read)
		require.Equal(t, 9, reads.maxPerTenant)

		warm := reads.asyncCheck(t.Context(), tenantDevice("acme", 100, "tok"))
		w := source.next(t, "acme", 100)
		time.Sleep(time.Millisecond)
		close(w.finish)
		require.Equal(t, checkResult{current: true}, settledCheck(t, warm))
		reads.latencyHeadroom = 0.5 // recent == floor > half the floor: the gate is closed
		reads.mu.Lock()
		require.False(t, reads.extrasOpen())
		reads.mu.Unlock()

		var stuck []heldTokenRead
		for id := uint(1); id <= uint(reads.immediateReads); id++ {
			ch := reads.asyncCheck(t.Context(), tenantDevice("acme", id, "tok"))
			stuck = append(stuck, source.next(t, "acme", id))
			defer func() { <-ch }()
		}
		time.Sleep(deviceCurrentReadTimeout + time.Second) // both are abandoned, still running
		synctest.Wait()

		next := reads.asyncCheck(t.Context(), tenantDevice("acme", 7, "tok"))
		r := source.next(t, "acme", 7)
		close(r.finish)
		require.Equal(t, checkResult{current: true}, settledCheck(t, next), "a tenant whose first reads are abandoned still reads")
		for _, s := range stuck {
			close(s.finish)
		}
	})
}

// 🔴 NO FURTHER READS WHILE THE DATABASE QUEUES. Reads that return in 1ms set the floor; with
// a tenant's first reads running, three distinct devices start a further read at once. Once
// reads take 2ms the recent latency is past latencyHeadroom times the floor: the same three
// devices, and a wait past the hold, start nothing until one of the tenant's own reads returns,
// and then one read takes them all. Reads fast again reopen the gate.
func TestFurtherReadsWaitWhileTheDatabaseQueues(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := newHeldTokenReads()
		defer close(source.stop)
		reads := newDeviceCurrentReads(source.read)
		next := uint(100)
		readsTaking := func(d time.Duration, n int) {
			for range n {
				next++
				ch := reads.asyncCheck(t.Context(), tenantDevice("acme", next, "tok"))
				r := source.next(t, "acme", next)
				time.Sleep(d)
				close(r.finish)
				require.Equal(t, checkResult{current: true}, settledCheck(t, ch))
			}
		}
		threeDevices := func() []<-chan checkResult {
			var out []<-chan checkResult
			for range 3 {
				next++
				out = append(out, reads.asyncCheck(t.Context(), tenantDevice("acme", next, "tok")))
				synctest.Wait()
			}
			return out
		}

		readsTaking(time.Millisecond, 2*deviceCurrentLatencySmoothing)
		running, checks := startImmediate(t, reads, source, "acme", 1)
		batch := threeDevices()
		extra := source.nextRead(t, "acme")
		require.Len(t, extra.ids, 3, "control: reads as fast as the floor, so the further read starts")
		finishAll(t, source, append(running, extra), append(checks, batch...))

		readsTaking(2*time.Millisecond, 2*deviceCurrentLatencySmoothing)
		reads.mu.Lock()
		require.False(t, reads.extrasOpen(), "recent reads are twice the floor")
		reads.mu.Unlock()
		running, checks = startImmediate(t, reads, source, "acme", 1)
		batch = threeDevices()
		time.Sleep(2 * reads.coalesceWait)
		source.noneStarted(t, "no further read while the database queues, whatever is waiting")
		close(running[0].finish)
		taken := source.nextRead(t, "acme")
		require.Len(t, taken.ids, 3, "the tenant's returning read hands its slot to everything queued")
		finishAll(t, source, []heldTokenRead{running[1], taken}, append(checks, batch...))

		readsTaking(time.Millisecond, 4*deviceCurrentLatencySmoothing)
		reads.mu.Lock()
		require.True(t, reads.extrasOpen(), "fast reads reopen the gate")
		reads.mu.Unlock()
	})
}

// 🔴 MORE READS RUN AT ONCE, AND THE STATEMENTS AN EVENT COSTS STAY NEAR TWO-READS-A-TENANT. A
// simulated pod checks the same events under three schedules: two reads a tenant (v1.14), every
// slot but one started for whatever is queued (the change that was reverted: nearly every
// statement named one device), and this one. Its database runs a statement in 1ms of CPU on a
// given number of cores and slows in proportion once more statements run than it has cores.
// With cores to spare, more reads run at once and more events are checked a second, at no more
// than a third more statements an event; on a database with fewer cores than reads, the latency
// gate keeps the statements near v1.14's. The eager schedule is the control: it costs at least
// twice the statements in every case. The synctest clock makes every arm deterministic.
func TestCoalescedReadsKeepDevicesPerStatement(t *testing.T) {
	for _, sc := range []struct {
		cores, burst, workers int
		spare                 bool // the database has cores to spare at two reads a tenant
	}{
		{cores: 8, burst: 32, workers: 10, spare: true},
		{cores: 8, burst: 32, workers: 16, spare: true},
		{cores: 8, burst: 64, workers: 16, spare: true},
		{cores: 4, burst: 32, workers: 10, spare: true},
		{cores: 2, burst: 32, workers: 10},
		{cores: 2, burst: 8, workers: 16},
		{cores: 3, burst: 16, workers: 16},
	} {
		k2 := simulateTokenReads(t, sc.cores, sc.burst, sc.workers, armTwoReads)
		eager := simulateTokenReads(t, sc.cores, sc.burst, sc.workers, armEager)
		coalesced := simulateTokenReads(t, sc.cores, sc.burst, sc.workers, armCoalesced)
		t.Logf("cores=%d burst=%d workers=%d  K=2: %.3f stmts/event, %.2f in flight, %.0f ev/s | eager: %.3f, %.2f, %.0f | coalesced: %.3f, %.2f, %.0f",
			sc.cores, sc.burst, sc.workers, k2.stmtsPerEvent, k2.inFlight, k2.eventsPerSec,
			eager.stmtsPerEvent, eager.inFlight, eager.eventsPerSec,
			coalesced.stmtsPerEvent, coalesced.inFlight, coalesced.eventsPerSec)
		require.GreaterOrEqual(t, eager.stmtsPerEvent, 2*k2.stmtsPerEvent, "control: eager reads cost the statements")
		if sc.spare {
			require.Greater(t, coalesced.inFlight, 1.2*k2.inFlight, "more reads run at once")
			require.Greater(t, coalesced.eventsPerSec, 1.2*k2.eventsPerSec, "and more events are checked")
			require.LessOrEqual(t, coalesced.stmtsPerEvent, 1.35*k2.stmtsPerEvent, "statements per event stay near two reads a tenant")
		} else {
			require.LessOrEqual(t, coalesced.stmtsPerEvent, 1.25*k2.stmtsPerEvent, "a queueing database closes the gate")
			require.GreaterOrEqual(t, coalesced.eventsPerSec, 0.8*k2.eventsPerSec)
		}
	}
}

type tokenReadArm func(r *deviceCurrentReads)

func armTwoReads(r *deviceCurrentReads) { r.maxPerTenant, r.immediateReads = 2, 2 }
func armEager(r *deviceCurrentReads)    { r.immediateReads = r.maxPerTenant }
func armCoalesced(*deviceCurrentReads)  {}

type tokenReadSim struct {
	stmtsPerEvent, inFlight, eventsPerSec float64
}

// simulateTokenReads runs a fixed workload through the reads on the synctest clock: each
// resolver spends 100µs on the rest of an event, then checks its device. Events arrive in runs
// of burst for one tenant, as a fetch from one tenant's subjects hands them out, and go to five
// tenants in turn; every event names a different device. A statement takes 1ms of CPU (and 10µs
// a device), stretched by the statements running beyond the database's cores.
func simulateTokenReads(t *testing.T, cores, burst, workers int, arm tokenReadArm) tokenReadSim {
	t.Helper()
	var out tokenReadSim
	synctest.Test(t, func(t *testing.T) {
		const events, tenants = 6000, 5
		tenantNames := []string{"t0", "t1", "t2", "t3", "t4"}
		var mu sync.Mutex
		var running, statements int
		var area time.Duration // reads running, integrated over time
		last := time.Now()
		account := func(delta int) int {
			mu.Lock()
			defer mu.Unlock()
			now := time.Now()
			area += time.Duration(running) * now.Sub(last)
			last = now
			before := running
			running += delta
			if delta > 0 {
				statements++
			}
			return before
		}
		read := func(_ context.Context, _ string, ids []uint) (map[uint]string, error) {
			before := account(1)
			cpu := time.Millisecond + time.Duration(len(ids))*10*time.Microsecond
			time.Sleep(cpu * time.Duration(max(cores, before+1)) / time.Duration(cores))
			account(-1)
			tokens := make(map[uint]string, len(ids))
			for _, id := range ids {
				tokens[id] = "tok"
			}
			return tokens, nil
		}
		reads := newDeviceCurrentReads(read)
		reads.setReadCap(deviceCurrentReadCap(workers, 20))
		arm(reads)

		start := time.Now()
		next := make(chan int, events)
		for e := range events {
			next <- e
		}
		close(next)
		var wg sync.WaitGroup
		for range workers {
			wg.Go(func() {
				for e := range next {
					time.Sleep(100 * time.Microsecond)
					d := tenantDevice(tenantNames[(e/burst)%tenants], uint(e+1), "tok")
					if current, err := reads.check(context.Background(), d); !current || err != nil {
						t.Errorf("current = %t, err = %v", current, err)
						return
					}
				}
			})
		}
		wg.Wait()
		elapsed := time.Since(start)
		account(0)
		out = tokenReadSim{
			stmtsPerEvent: float64(statements) / events,
			inFlight:      float64(area) / float64(elapsed),
			eventsPerSec:  events / elapsed.Seconds(),
		}
	})
	return out
}

// A straggler, such as an abandoned read returning long after its deadline, moves the recent
// latency by no more than deviceCurrentLatencyStraggler times it: one late return must not keep
// further reads closed for a hundred returns.
func TestOneStragglerMovesTheRecentLatencyBoundedly(t *testing.T) {
	reads := newDeviceCurrentReads(nil)
	now := time.Now()
	for range 2 * deviceCurrentLatencySmoothing {
		reads.observeLatency(now, time.Millisecond)
	}
	before := reads.recent
	reads.observeLatency(now, deviceCurrentReadTimeout+time.Second)
	limit := before + (deviceCurrentLatencyStraggler*before-before)/deviceCurrentLatencySmoothing
	require.LessOrEqual(t, reads.recent, limit, "the straggler is clamped")
	require.Greater(t, reads.recent, before, "control: it still counts")
}
