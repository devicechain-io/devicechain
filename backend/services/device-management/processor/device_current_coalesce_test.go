// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

// The tests in this file pin a tenant's first reads, the per-tenant cap, and what further reads
// cost in statements against two reads a tenant (see device_current_further_reads_test.go for
// when a further read starts). Every time here is the synctest clock, so "at once" means no time
// passed at all.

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

// 🔴 A TENANT'S FIRST READS NEVER WAIT, AND A QUEUED CHECK WAITS NO LONGER THAN ITS TENANT'S NEXT
// RETURN. Its first immediateReads checks each start a read at once, even for one device. The next
// waits while a resolver is free, and when one of the tenant's reads returns the tenant is back
// below its first reads: the read starts at once.
func TestAReturningReadStartsTheQueuedChecks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := newHeldTokenReads()
		defer close(source.stop)
		reads := newDeviceCurrentReads(source.read)

		running, checks := startImmediate(t, reads, source, "acme", 1)
		start := time.Now()
		held := reads.asyncCheck(t.Context(), tenantDevice("acme", 10, "tok"))
		source.noneStarted(t, "queued behind the first reads")
		close(running[0].finish)
		require.Equal(t, checkResult{current: true}, settledCheck(t, checks[0]))
		e := source.next(t, "acme", 10)
		require.Zero(t, time.Since(start), "the returned read's slot is taken at once")
		finishAll(t, source, []heldTokenRead{running[1], e}, []<-chan checkResult{checks[1], held})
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
		time.Sleep(time.Second)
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
	require.Equal(t, 10, reads.askers, "the default resolver pool")
}

// A tenant waiting for one of its own reads to return could not have started a read, so a slot
// given to another tenant meanwhile does not pass it over. The pod's cap is 7: tenant h runs its
// two first reads and queues a check (a resolver is still free, so it waits for h's return), and
// tenants b..f run one read each. Four times b's read returns and b's next check takes the slot.
// Then a quiet tenant asks, and one of h's reads returns: h could now start a read, but the slot
// goes to the quiet tenant, which runs none, because h was never passed over.
func TestATenantWaitingForItsOwnReturnIsNotPassedOver(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := newHeldTokenReads()
		defer close(source.stop)
		reads := newDeviceCurrentReads(source.read)
		reads.setReadCap(7)

		running, checks := startImmediate(t, reads, source, "h", 1)
		others := map[string]heldTokenRead{}
		for i, tenant := range []string{"b", "c", "d", "e", "f"} {
			id := uint(10 * (i + 1))
			checks = append(checks, reads.asyncCheck(t.Context(), tenantDevice(tenant, id, "tok")))
			others[tenant] = source.next(t, tenant, id)
		}
		checks = append(checks, reads.asyncCheck(t.Context(), tenantDevice("h", 3, "tok")))
		source.noneStarted(t, "the pod is full and h waits for its own return")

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

		checks = append(checks, reads.asyncCheck(t.Context(), tenantDevice("quiet", 500, "tok")))
		source.noneStarted(t, "the pod is full")
		close(running[0].finish)
		quiet := source.next(t, "quiet", 500)
		rest := []heldTokenRead{running[1], quiet}
		for _, r := range others {
			rest = append(rest, r)
		}
		finishAll(t, source, rest, checks)
	})
}

// 🔴 ABANDONED READS ARE NOT A TENANT'S FIRST READS. At the shipped caps (a pod of 10, 9 a
// tenant), a tenant's two first reads hang past their deadline and are abandoned. Its next check
// must still be read for (or fail fast once every slot it may take is abandoned), never wait for
// a read that will not return: counted as running, the two abandoned reads would leave it no
// first read, and with a resolver free no further one either.
func TestAbandonedFirstReadsDoNotWedgeATenant(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := newHeldTokenReads()
		defer close(source.stop)
		reads := newDeviceCurrentReads(source.read)
		require.Equal(t, 9, reads.maxPerTenant)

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

// 🔴 MORE READS RUN AT ONCE, AND NEVER MORE STATEMENTS AN EVENT THAN TWO READS A TENANT. A
// simulated pod checks the same events under three schedules: two reads a tenant (v1.14), every
// slot but one started for whatever is queued (the change that was reverted: nearly every
// statement named one device), and this one. Its database runs a statement in 1ms of CPU on a
// given number of cores and slows in proportion once more statements run than it has cores, so
// the cases with fewer cores than reads are a saturated database. In every case this schedule
// costs no more statements an event than two reads a tenant; with cores to spare it checks more
// events a second, and on a saturated database about as many. The eager schedule is the control: it costs at
// least twice the statements in every case. The synctest clock fixes every time, but which worker
// takes which event when several wake at one instant is the Go scheduler's, so the figures move by
// a fraction of a percent between runs, and "no more" allows half a percent of it.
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
		require.LessOrEqual(t, coalesced.stmtsPerEvent, 1.005*k2.stmtsPerEvent, "never more statements an event than two reads a tenant")
		if sc.spare {
			require.Greater(t, coalesced.inFlight, k2.inFlight, "more reads run at once")
			require.Greater(t, coalesced.eventsPerSec, 1.2*k2.eventsPerSec, "and more events are checked")
		} else {
			// The model charges a statement the slowdown it starts under for its whole run, so
			// reads past the cores cost a little more here than the same work does on a database.
			require.GreaterOrEqual(t, coalesced.eventsPerSec, 0.9*k2.eventsPerSec)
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
		reads.askers = workers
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
