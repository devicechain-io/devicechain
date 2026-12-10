// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

// startedReads drains the reads that have started, once every goroutine has settled.
func (s *heldTokenReads) startedReads(t *testing.T) []heldTokenRead {
	t.Helper()
	synctest.Wait()
	var out []heldTokenRead
	for len(s.started) > 0 {
		out = append(out, <-s.started)
	}
	return out
}

// readsOf counts the reads of a tenant.
func readsOf(reads []heldTokenRead, tenant string) int {
	n := 0
	for _, r := range reads {
		if r.tenant == tenant {
			n++
		}
	}
	return n
}

// A tenant runs every slot of the pod's cap but one at once, each read sealed for the checks
// queued before it. The slot it cannot take is another tenant's: while the hot tenant saturates
// its limit, another tenant's check starts its read at once, without waiting for any of the hot
// tenant's reads to return. The pod's cap still bounds the total, so a third tenant waits.
func TestAHotTenantTakesEveryPodSlotButOne(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := newHeldTokenReads()
		defer close(source.stop)
		reads := newDeviceCurrentReads(source.read)
		reads.askers = 1 // every check is all the resolvers: each starts a read alone
		podCap := reads.maxReads
		require.Equal(t, 10, podCap, "the default pools")
		require.Equal(t, podCap-1, reads.maxPerTenant, "derived from the pod's cap")

		var hot []<-chan checkResult
		for id := uint(1); id <= uint(podCap); id++ {
			hot = append(hot, reads.asyncCheck(t.Context(), tenantDevice("hot", id, "tok")))
			synctest.Wait()
		}
		running := source.startedReads(t)
		require.Len(t, running, podCap-1, "one hot tenant runs every pod slot but one")
		require.Equal(t, podCap-1, readsOf(running, "hot"))
		require.Empty(t, hot[podCap-1], "its next check waits for one of its own reads to return")

		quiet := reads.asyncCheck(t.Context(), tenantDevice("quiet", 100, "tok"))
		q := source.next(t, "quiet", 100)
		close(q.finish)
		require.Equal(t, checkResult{current: true}, settledCheck(t, quiet),
			"another tenant reads at once while the hot tenant saturates its limit")

		quiet = reads.asyncCheck(t.Context(), tenantDevice("quiet", 101, "tok"))
		q = source.next(t, "quiet", 101)
		third := reads.asyncCheck(t.Context(), tenantDevice("third", 200, "tok"))
		synctest.Wait()
		require.Empty(t, source.started, "the pod's cap bounds every tenant's reads together")
		require.Empty(t, third)

		close(q.finish)
		require.Equal(t, checkResult{current: true}, settledCheck(t, quiet))
		th := source.next(t, "third", 200)
		close(th.finish)
		require.Equal(t, checkResult{current: true}, settledCheck(t, third))

		for _, r := range running {
			close(r.finish)
		}
		last := source.next(t, "hot", uint(podCap))
		close(last.finish)
		for _, ch := range hot {
			require.Equal(t, checkResult{current: true}, settledCheck(t, ch))
		}
	})
}

// 🔴 FAIRNESS WHEN THE POD IS FULL. Two busy tenants hold every pod slot, both with checks
// queued, and a third tenant's check waits. The next read to return, whichever tenant it was
// for, starts the third tenant's read: a tenant with no read running is served within one read
// round trip, never behind a busier tenant's queue. Slots freed after that go to the waiting
// tenant with the fewest reads running.
func TestAFreedSlotGoesToTheTenantWithTheFewestReads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := newHeldTokenReads()
		defer close(source.stop)
		reads := newDeviceCurrentReads(source.read)
		reads.askers = 1 // every check is all the resolvers: each starts a read alone
		podCap := reads.maxReads

		var checks []<-chan checkResult
		for id := uint(1); id < uint(podCap); id++ {
			checks = append(checks, reads.asyncCheck(t.Context(), tenantDevice("hot", id, "tok")))
			synctest.Wait()
		}
		checks = append(checks, reads.asyncCheck(t.Context(), tenantDevice("busy", 50, "tok")))
		running := source.startedReads(t)
		require.Len(t, running, podCap)
		require.Equal(t, 1, readsOf(running, "busy"))

		// Both busy tenants queue more, before the quiet tenant asks.
		checks = append(checks, reads.asyncCheck(t.Context(), tenantDevice("hot", 99, "tok")))
		synctest.Wait()
		checks = append(checks, reads.asyncCheck(t.Context(), tenantDevice("busy", 51, "tok")))
		synctest.Wait()
		quiet := reads.asyncCheck(t.Context(), tenantDevice("quiet", 100, "tok"))
		synctest.Wait()
		require.Empty(t, source.started, "the pod is full")

		// The hot tenant's read returns: its own queued check, which asked first, waits.
		var hotRead, busyRead heldTokenRead
		for _, r := range running {
			if r.tenant == "busy" {
				busyRead = r
			} else {
				hotRead = r
			}
		}
		close(hotRead.finish)
		q := source.next(t, "quiet", 100)
		require.Empty(t, quiet)

		// The busy tenant's read returns. Hot still runs podCap-2 reads, busy none: busy goes next.
		close(busyRead.finish)
		b := source.next(t, "busy", 51)

		for _, r := range running {
			if r.finish != hotRead.finish && r.finish != busyRead.finish {
				close(r.finish)
			}
		}
		h := source.next(t, "hot", 99)
		for _, r := range []heldTokenRead{q, b, h} {
			close(r.finish)
		}
		require.Equal(t, checkResult{current: true}, settledCheck(t, quiet))
		for _, ch := range checks {
			require.Equal(t, checkResult{current: true}, settledCheck(t, ch))
		}
	})
}

// 🔴 NO WAITING TENANT IS PASSED OVER FOREVER. The pod's cap is 3, so a tenant runs at most 2.
// Tenant A's read is abandoned at its deadline and still holds its slot, and A asks again. B and
// C each run one read and keep a check queued behind it. Every read B or C finishes leaves that
// tenant with none running, fewer than A, so "fewest reads first" alone would hand the freed slot
// straight back to B or C for as long as A's abandoned read lasts, and A's check, never started,
// would not even start its own deadline. A tenant passed over deviceCurrentMaxBypass times wins
// the next freed slot.
func TestAWaitingTenantIsNotPassedOverForever(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := newHeldTokenReads()
		defer close(source.stop)
		reads := newDeviceCurrentReads(source.read)
		reads.setReadCap(3)
		require.Equal(t, 2, reads.maxPerTenant)

		stuck := reads.asyncCheck(t.Context(), tenantDevice("a", 1, "tok"))
		source.next(t, "a", 1) // never finished: the driver ignores the deadline
		time.Sleep(deviceCurrentReadTimeout / 2)
		live := map[string]heldTokenRead{}
		next := map[string]uint{"b": 10, "c": 20}
		var checks []<-chan checkResult
		for _, tenant := range []string{"b", "c"} {
			checks = append(checks, reads.asyncCheck(t.Context(), tenantDevice(tenant, next[tenant], "tok")))
			live[tenant] = source.next(t, tenant, next[tenant])
		}
		time.Sleep(deviceCurrentReadTimeout/2 + time.Second)
		require.ErrorIs(t, settledCheck(t, stuck).err, errDeviceCurrentReadTimedOut)
		reads.mu.Lock()
		require.Equal(t, 1, reads.abandoned, "A's read is abandoned but still holds its slot")
		reads.mu.Unlock()

		waiting := reads.asyncCheck(t.Context(), tenantDevice("a", 2, "tok"))
		synctest.Wait()
		for _, tenant := range []string{"b", "c"} {
			next[tenant]++
			checks = append(checks, reads.asyncCheck(t.Context(), tenantDevice(tenant, next[tenant], "tok")))
			synctest.Wait()
		}
		require.Empty(t, source.started, "the pod is full")

		// B and C finish in turn; each time, the tenant whose read started queues another check.
		started := false
		for round := 0; round <= deviceCurrentMaxBypass+1 && !started; round++ {
			finishing := []string{"b", "c"}[round%2]
			close(live[finishing].finish)
			delete(live, finishing)
			synctest.Wait()
			require.Len(t, source.started, 1, "round %d: the freed slot is handed on", round)
			got := <-source.started
			if got.tenant == "a" {
				require.Equal(t, []uint{2}, got.ids)
				require.LessOrEqual(t, round, deviceCurrentMaxBypass, "A was passed over more than the bound")
				close(got.finish)
				started = true
				continue
			}
			live[got.tenant] = got
			next[got.tenant]++
			checks = append(checks, reads.asyncCheck(t.Context(), tenantDevice(got.tenant, next[got.tenant], "tok")))
			synctest.Wait()
		}
		require.True(t, started, "A's queued check never started its read")
		require.Equal(t, checkResult{current: true}, settledCheck(t, waiting))

		// Drain: every read still running finishes, and so does each read it hands its slot to.
		for _, r := range live {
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
	})
}

// Between two waiting tenants that both run reads, a freed slot goes to the one running fewer,
// even though the busier one asked first; between tenants running equally many, it goes to the
// one whose oldest check asked first. The pod's cap is 7 (6 a tenant): x runs 3, y 2, z and w 1.
// Every check counts as all the resolvers, so a tenant's third read starts for it alone.
func TestAFreedSlotGoesToTheBusyTenantWithFewerReads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := newHeldTokenReads()
		defer close(source.stop)
		reads := newDeviceCurrentReads(source.read)
		reads.setReadCap(7)
		reads.askers = 1 // every check is all the resolvers: each starts a read alone

		var checks []<-chan checkResult
		ask := func(tenant string, id uint) {
			checks = append(checks, reads.asyncCheck(t.Context(), tenantDevice(tenant, id, "tok")))
			synctest.Wait()
		}
		running := map[string]heldTokenRead{}
		for _, d := range []struct {
			tenant string
			id     uint
		}{{"x", 1}, {"x", 2}, {"x", 3}, {"y", 11}, {"y", 12}, {"z", 21}, {"w", 31}} {
			ask(d.tenant, d.id)
			running[fmt.Sprint(d.tenant, d.id)] = source.next(t, d.tenant, d.id)
		}

		ask("x", 4)
		ask("y", 13)
		require.Empty(t, source.started, "the pod is full")

		// z's read returns. x (3 running) asked first, but y runs 2: y goes.
		close(running["z21"].finish)
		y := source.next(t, "y", 13)

		// Now x and y both run 3. y asks again; w's read returns and x, which asked first, goes.
		ask("y", 14)
		close(running["w31"].finish)
		x := source.next(t, "x", 4)

		close(y.finish)
		y = source.next(t, "y", 14)
		for _, r := range []heldTokenRead{x, y, running["x1"], running["x2"], running["x3"], running["y11"], running["y12"]} {
			close(r.finish)
		}
		require.Empty(t, source.startedReads(t))
		for _, ch := range checks {
			require.Equal(t, checkResult{current: true}, settledCheck(t, ch))
		}
	})
}

// Being passed over is forgotten once a tenant starts a read. Three tenants each run one read
// and keep a check queued, and their reads return in turn for many rounds: each round's freed
// slot goes to the tenant whose read returned, the only one with none running, and passes over
// the other two. Were the count kept across the reads a tenant starts, every tenant would soon
// count as passed over too often and the freed slot would go by age instead, to a tenant still
// running a read rather than to the one with none.
func TestBeingPassedOverIsForgottenOnceATenantReads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := newHeldTokenReads()
		defer close(source.stop)
		reads := newDeviceCurrentReads(source.read)
		reads.setReadCap(3)

		var checks []<-chan checkResult
		ask := func(tenant string, id uint) {
			checks = append(checks, reads.asyncCheck(t.Context(), tenantDevice(tenant, id, "tok")))
			synctest.Wait()
		}
		tenants := []string{"b", "c", "d"}
		live := map[string]heldTokenRead{}
		next := map[string]uint{"b": 100, "c": 200, "d": 300}
		for _, tenant := range tenants {
			ask(tenant, next[tenant])
			live[tenant] = source.next(t, tenant, next[tenant])
		}
		for _, tenant := range tenants {
			next[tenant]++
			ask(tenant, next[tenant])
		}
		require.Empty(t, source.started, "the pod is full")

		rounds := 4 * deviceCurrentMaxBypass
		for round := range rounds + 1 {
			// The last round returns the read that started last, so its tenant asked last.
			tenant := tenants[round%len(tenants)]
			if round == rounds {
				tenant = tenants[(round-1)%len(tenants)]
			}
			close(live[tenant].finish)
			live[tenant] = source.next(t, tenant, next[tenant])
			next[tenant]++
			ask(tenant, next[tenant])
		}

		for _, r := range live {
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
	})
}

// Two tenants passed over deviceCurrentMaxBypass times together cannot both take the next slot:
// one goes, and the other is passed over once more and takes the slot after. So the bound is
// deviceCurrentMaxBypass plus one for each other tenant passed over as often at the same time.
// The pod's cap is 3: a, b and c each run one read and queue a check (a's asked first). c's read
// returns four times, and c, running none, takes each slot, passing a and b over four times
// each. At the fifth return a takes the slot; when a's read returns, b, passed over five times,
// takes it ahead of c.
func TestTenantsPassedOverTogetherAreServedInTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := newHeldTokenReads()
		defer close(source.stop)
		reads := newDeviceCurrentReads(source.read)
		reads.setReadCap(3)

		var checks []<-chan checkResult
		ask := func(tenant string, id uint) {
			checks = append(checks, reads.asyncCheck(t.Context(), tenantDevice(tenant, id, "tok")))
			synctest.Wait()
		}
		live := map[string]heldTokenRead{}
		for _, d := range []struct {
			tenant string
			id     uint
		}{{"a", 1}, {"b", 10}, {"c", 20}} {
			ask(d.tenant, d.id)
			live[d.tenant] = source.next(t, d.tenant, d.id)
		}
		ask("a", 2)
		ask("b", 11)
		nextC := uint(21)
		ask("c", nextC)
		require.Empty(t, source.started, "the pod is full")

		for range deviceCurrentMaxBypass {
			close(live["c"].finish)
			live["c"] = source.next(t, "c", nextC)
			nextC++
			ask("c", nextC)
		}
		close(live["c"].finish)
		delete(live, "c")
		a2 := source.next(t, "a", 2)
		close(a2.finish)
		b11 := source.next(t, "b", 11)

		close(b11.finish)
		for _, r := range live {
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
	})
}
