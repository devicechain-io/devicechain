// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devicechain-io/dc-device-management/config"
	dmodel "github.com/devicechain-io/dc-device-management/model"
	dcconfig "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
)

// The tests in this file run a tenant with a limit of two reads, where the tests that set
// maxPerTenant to 1 cannot reach: a tenant with more than one slot and EVERY slot taken. The
// shipped limit is derived from the pod's cap (deviceCurrentTenantReadCap); two is the smallest
// limit with that shape, and the behaviour at the limit does not depend on its size.

// With both of a tenant's slots held by abandoned reads there is no live read to wait on, so
// its next check fails at once and starts no statement. Another tenant still reads, and the
// first abandoned read to return gives the tenant a slot back.
func TestBothAbandonedTenantSlotsFailItsChecksWithoutAStatement(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := newHeldTokenReads()
		defer close(source.stop)
		reads := newDeviceCurrentReads(source.read)
		reads.maxPerTenant = 2
		device := tenantDevice("acme", 1, "tok")

		var held []heldTokenRead
		for range reads.maxPerTenant {
			ch := reads.asyncCheck(t.Context(), device)
			held = append(held, source.next(t, "acme", 1))
			got := <-ch // synctest advances the clock to the deadline
			require.ErrorIs(t, got.err, errDeviceCurrentReadTimedOut)
			require.False(t, got.current)
		}

		got := settledCheck(t, reads.asyncCheck(t.Context(), device))
		require.ErrorIs(t, got.err, errDeviceCurrentReadsStalled, "no live read to wait on: fail fast")
		require.False(t, got.current)
		synctest.Wait()
		require.Empty(t, source.started, "a stalled tenant starts no statement")

		other := reads.asyncCheck(t.Context(), tenantDevice("other", 2, "tok"))
		o := source.next(t, "other", 2)
		close(o.finish)
		require.Equal(t, checkResult{current: true}, settledCheck(t, other), "another tenant is not stalled")

		close(held[0].finish)
		synctest.Wait()
		next := reads.asyncCheck(t.Context(), device)
		c := source.next(t, "acme", 1)
		close(c.finish)
		require.Equal(t, checkResult{current: true}, settledCheck(t, next), "a returned read frees its slot")
	})
}

// With both slots busy, a queued check whose caller goes away is taken out of the queue: it is
// never read for, and the tenant is forgotten once its reads return. The check that started a
// read also stops waiting when its own context ends, without freeing that read's slot.
func TestCancelledChecksWithBothTenantSlotsBusy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := newHeldTokenReads()
		defer close(source.stop)
		reads := newDeviceCurrentReads(source.read)
		reads.maxPerTenant = 2
		device := tenantDevice("acme", 1, "tok")

		leaderCtx, cancelLeader := context.WithCancel(t.Context())
		first := reads.asyncCheck(leaderCtx, device)
		a := source.next(t, "acme", 1)
		second := reads.asyncCheck(t.Context(), device)
		b := source.next(t, "acme", 1)

		cancelLeader()
		require.ErrorIs(t, settledCheck(t, first).err, context.Canceled, "the leader is not held by its read")

		ctx, cancel := context.WithCancel(t.Context())
		gone := reads.asyncCheck(ctx, device)
		synctest.Wait()
		require.Empty(t, source.started, "the cancelled leader's read still holds its slot")
		require.Empty(t, gone)
		cancel()
		got := settledCheck(t, gone)
		require.ErrorIs(t, got.err, context.Canceled)
		require.False(t, got.current)

		close(a.finish)
		synctest.Wait()
		require.Empty(t, source.started, "the cancelled check is not read for")
		close(b.finish)
		require.Equal(t, checkResult{current: true}, settledCheck(t, second))
		reads.mu.Lock()
		require.Empty(t, reads.tenants, "nothing is left behind")
		reads.mu.Unlock()
	})
}

// Checks queued behind two busy reads are batched into the read that starts when a slot frees,
// at most maxDeviceCurrentBatch to a statement, and the rest wait for the next slot. Every one
// is answered by a read that started after it asked: the retoken made while the first two reads
// were in flight is what they see, never the earlier reads' matching tokens.
func TestQueuedChecksBatchIntoTheNextFreeSlot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := newHeldTokenReads()
		defer close(source.stop)
		reads := newDeviceCurrentReads(source.read)
		reads.maxPerTenant = 2

		first := reads.asyncCheck(t.Context(), tenantDevice("acme", 1, "tok"))
		a := source.next(t, "acme", 1)
		second := reads.asyncCheck(t.Context(), tenantDevice("acme", 1, "tok"))
		b := source.next(t, "acme", 1)
		source.token = "replacement"

		const queued = maxDeviceCurrentBatch + 1
		var waiting []<-chan checkResult
		var want []uint
		for id := uint(2); id < 2+queued; id++ {
			waiting = append(waiting, reads.asyncCheck(t.Context(), tenantDevice("acme", id, "tok")))
			want = append(want, id)
			synctest.Wait() // queued in this order
		}
		synctest.Wait()
		require.Empty(t, source.started, "both tenant slots are occupied")

		close(a.finish)
		require.Equal(t, checkResult{current: true}, settledCheck(t, first))
		require.Len(t, source.started, 1)
		c := <-source.started
		got := slices.Clone(c.ids)
		slices.Sort(got)
		require.Equal(t, want[:maxDeviceCurrentBatch], got, "one statement takes a full batch")

		close(b.finish)
		require.Equal(t, checkResult{current: true}, settledCheck(t, second))
		d := source.next(t, "acme", want[maxDeviceCurrentBatch])
		for _, ch := range waiting {
			require.Empty(t, ch, "neither earlier read answers a check queued after it started")
		}

		close(c.finish)
		synctest.Wait()
		for _, ch := range waiting[:maxDeviceCurrentBatch] {
			require.Equal(t, checkResult{current: false}, settledCheck(t, ch))
		}
		require.Empty(t, waiting[maxDeviceCurrentBatch], "the last check waits for its own read")
		close(d.finish)
		require.Equal(t, checkResult{current: false}, settledCheck(t, waiting[maxDeviceCurrentBatch]))
	})
}

// A failed batch fails every check in it, never "current", even when the failing read handed
// back tokens beside its error. The tenant's other read, still in flight, answers its own check,
// and the next check is read afresh.
func TestAFailedBatchBesideALiveRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := newHeldTokenReads()
		defer close(source.stop)
		reads := newDeviceCurrentReads(source.read)
		reads.maxPerTenant = 2

		first := reads.asyncCheck(t.Context(), tenantDevice("acme", 1, "tok"))
		a := source.next(t, "acme", 1)
		second := reads.asyncCheck(t.Context(), tenantDevice("acme", 2, "tok"))
		b := source.next(t, "acme", 2)

		boom := errors.New("boom")
		source.err = boom
		third := reads.asyncCheck(t.Context(), tenantDevice("acme", 3, "tok"))
		fourth := reads.asyncCheck(t.Context(), tenantDevice("acme", 4, "tok"))
		synctest.Wait()
		require.Empty(t, source.started)

		close(a.finish)
		require.Equal(t, checkResult{current: true}, settledCheck(t, first), "a read started before the failure is unaffected")
		require.Len(t, source.started, 1)
		c := <-source.started
		require.ElementsMatch(t, []uint{3, 4}, c.ids)
		close(c.finish)
		for _, ch := range []<-chan checkResult{third, fourth} {
			got := settledCheck(t, ch)
			require.ErrorIs(t, got.err, boom)
			require.False(t, got.current, "a failed read never confirms a token")
		}
		require.Empty(t, second, "the failed batch does not answer the live read's check")

		source.err = nil
		close(b.finish)
		require.Equal(t, checkResult{current: true}, settledCheck(t, second))
		fifth := reads.asyncCheck(t.Context(), tenantDevice("acme", 5, "tok"))
		e := source.next(t, "acme", 5)
		close(e.finish)
		require.Equal(t, checkResult{current: true}, settledCheck(t, fifth))
	})
}

// The pod's cap is one read per resolver, less whatever would eat into the pool's headroom, and
// never a fixed number below the resolver count.
func TestDeviceCurrentReadCap(t *testing.T) {
	for _, tc := range []struct {
		resolvers, pool, want int
	}{
		{config.DefaultResolutionWorkers, 20, 10}, // the defaults
		{16, 40, 16},                       // more resolvers than ten, a pool to match
		{16, 20, 20 - config.PoolHeadroom}, // the pool, not the resolvers, binds
		{10, 11, 11 - config.PoolHeadroom}, // a small pool beside the default resolvers
		{3, 20, 3},                         // few resolvers
		{1, 2, 1},                          // too small for the headroom: still one read
		{4, config.PoolHeadroom, 1},        // the same, at exactly the headroom
		{18, 19, 19 - config.PoolHeadroom}, // the most resolvers a pool of 19 starts
		{64, 100, 64},                      // no hidden ceiling
		{config.DefaultResolutionWorkers, 14, 14 - config.PoolHeadroom}, // the default resolvers, pool-bound
	} {
		require.Equal(t, tc.want, deviceCurrentReadCap(tc.resolvers, tc.pool), "%d resolvers, pool %d", tc.resolvers, tc.pool)
	}
}

// A tenant's limit is the pod's cap less the slot kept for other tenants, never below one read.
func TestDeviceCurrentTenantReadCap(t *testing.T) {
	for podCap, want := range map[int]int{1: 1, 2: 1, 3: 2, 10: 9, 16: 15, 64: 63} {
		require.Equal(t, want, deviceCurrentTenantReadCap(podCap), "pod cap %d", podCap)
	}
}

// The processor applies the cap of the resolver pool and the database pool it was configured
// with to its token-current reads, defaulting either when it was not given one.
// Each tenant's limit is derived from that cap.
func TestTheProcessorCapsItsTokenReadsByItsPools(t *testing.T) {
	for _, tc := range []struct {
		name string
		opts []InboundOption
		want int
	}{
		{"defaults", nil, 10},
		{"more resolvers and a pool to match", []InboundOption{WithResolvers(16),
			WithConnectionPool(dcconfig.MicroserviceDatastoreConfiguration{MaxOpenConnections: 40})}, 16},
		{"a small pool", []InboundOption{WithResolvers(10),
			WithConnectionPool(dcconfig.MicroserviceDatastoreConfiguration{MaxOpenConnections: 11})}, 7},
		{"the default pool binds", []InboundOption{WithResolvers(19)}, 16},
		{"few resolvers", []InboundOption{WithResolvers(3)}, 3},
		{"one resolver", []InboundOption{WithResolvers(1)}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ms := &core.Microservice{InstanceId: "test", FunctionalArea: "device-management"}
			ms.UseMetricsRegistry(prometheus.NewRegistry())
			opts := append([]InboundOption{WithDeviceGenerationCheck(&dmodel.Api{}, 16, time.Minute)}, tc.opts...)
			iproc := NewInboundEventsProcessor(ms, nil, nil, nil, core.NewNoOpLifecycleCallbacks(), nil,
				config.AuthModeOptional, time.Minute, NewResolveMetrics(ms), opts...)
			require.Equal(t, tc.want, iproc.DeviceCurrentReadCap())
			require.Equal(t, max(1, tc.want-1), iproc.deviceCurrentReads.maxPerTenant)
		})
	}
}
