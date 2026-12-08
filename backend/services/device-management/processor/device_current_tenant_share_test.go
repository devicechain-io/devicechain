// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"testing"
	"testing/synctest"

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
