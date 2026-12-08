// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/require"
)

type heldTokenRead struct {
	tenant string
	ids    []uint
	finish chan struct{}
}

// Each read snapshots the row on entry, then waits for the test to release it.
type heldTokenReads struct {
	token   string
	err     error // returned, beside the tokens, by every read that starts while it is set
	started chan heldTokenRead
	stop    chan struct{}
}

func newHeldTokenReads() *heldTokenReads {
	return &heldTokenReads{token: "tok", started: make(chan heldTokenRead, 32), stop: make(chan struct{})}
}

func (s *heldTokenReads) read(_ context.Context, tenant string, ids []uint) (map[uint]string, error) {
	tokens := make(map[uint]string, len(ids))
	for _, id := range ids {
		tokens[id] = s.token
	}
	err := s.err
	call := heldTokenRead{tenant: tenant, ids: ids, finish: make(chan struct{})}
	s.started <- call
	select {
	case <-call.finish:
	case <-s.stop:
	}
	return tokens, err
}

func (s *heldTokenReads) next(t *testing.T, tenant string, id uint) heldTokenRead {
	t.Helper()
	synctest.Wait()
	require.Len(t, s.started, 1, "expected one newly started read for %s/%d", tenant, id)
	call := <-s.started
	require.Equal(t, tenant, call.tenant)
	require.Equal(t, []uint{id}, call.ids)
	return call
}

func settledCheck(t *testing.T, ch <-chan checkResult) checkResult {
	t.Helper()
	synctest.Wait()
	select {
	case got := <-ch:
		return got
	default:
		t.Fatal("the check has not answered")
		return checkResult{}
	}
}

func TestDeviceCurrentReadsOverlapWithFreshSnapshots(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := newHeldTokenReads()
		defer close(source.stop)
		reads := newDeviceCurrentReads(source.read)
		device := tenantDevice("acme", 1, "tok")

		first := reads.asyncCheck(t.Context(), device)
		a := source.next(t, "acme", 1)
		source.token = "replacement"
		second := reads.asyncCheck(t.Context(), device)
		b := source.next(t, "acme", 1)

		close(b.finish)
		require.Equal(t, checkResult{current: false}, settledCheck(t, second), "B must see the retoken")
		require.Empty(t, first, "B must not answer A's check")
		close(a.finish)
		require.Equal(t, checkResult{current: true}, settledCheck(t, first), "A keeps its own snapshot")
	})
}

func TestDeviceCurrentReadsWaitForNewSnapshotWhenBothSlotsBusy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := newHeldTokenReads()
		defer close(source.stop)
		reads := newDeviceCurrentReads(source.read)
		reads.maxPerTenant = 2 // a tenant with two slots, both taken
		device := tenantDevice("acme", 1, "tok")

		first := reads.asyncCheck(t.Context(), device)
		a := source.next(t, "acme", 1)
		second := reads.asyncCheck(t.Context(), device)
		b := source.next(t, "acme", 1)
		source.token = "replacement"
		third := reads.asyncCheck(t.Context(), device)
		synctest.Wait()
		require.Empty(t, source.started, "both tenant slots are occupied")
		require.Empty(t, third)

		close(a.finish)
		require.Equal(t, checkResult{current: true}, settledCheck(t, first))
		require.Empty(t, third, "A's matching snapshot cannot answer the check enqueued after it started")
		c := source.next(t, "acme", 1)
		close(b.finish)
		require.Equal(t, checkResult{current: true}, settledCheck(t, second))
		require.Empty(t, third, "B's matching snapshot cannot answer it either")
		close(c.finish)
		require.Equal(t, checkResult{current: false}, settledCheck(t, third))
	})
}

func TestDeviceCurrentReadsAbandonmentRetainsTenantSlot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := newHeldTokenReads()
		defer close(source.stop)
		reads := newDeviceCurrentReads(source.read)
		reads.maxPerTenant = 2 // a tenant with two slots, both taken
		device := tenantDevice("acme", 1, "tok")

		first := reads.asyncCheck(t.Context(), device)
		a := source.next(t, "acme", 1)
		got := <-first // synctest advances the clock to the deadline
		require.ErrorIs(t, got.err, errDeviceCurrentReadTimedOut)
		require.False(t, got.current)

		source.token = "replacement"
		second := reads.asyncCheck(t.Context(), device)
		b := source.next(t, "acme", 1)
		third := reads.asyncCheck(t.Context(), device)
		synctest.Wait()
		require.Empty(t, source.started, "the abandoned read still occupies a tenant slot")
		require.Empty(t, third)
		close(a.finish)
		c := source.next(t, "acme", 1)
		require.Empty(t, third, "the abandoned read's matching answer was discarded")
		close(c.finish)
		require.Equal(t, checkResult{current: false}, settledCheck(t, third))
		close(b.finish)
		require.Equal(t, checkResult{current: false}, settledCheck(t, second))
	})
}

func TestDeviceCurrentReadsPodLimitAcrossTenants(t *testing.T) {
	for _, abandon := range []bool{false, true} {
		name := "live"
		if abandon {
			name = "abandoned"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				source := newHeldTokenReads()
				defer close(source.stop)
				reads := newDeviceCurrentReads(source.read)
				reads.maxReads = 2

				first := reads.asyncCheck(t.Context(), tenantDevice("one", 1, "tok"))
				a := source.next(t, "one", 1)
				if abandon {
					got := <-first
					require.ErrorIs(t, got.err, errDeviceCurrentReadTimedOut)
					require.False(t, got.current)
				}
				second := reads.asyncCheck(t.Context(), tenantDevice("two", 2, "tok"))
				b := source.next(t, "two", 2)
				third := reads.asyncCheck(t.Context(), tenantDevice("three", 3, "tok"))
				synctest.Wait()
				require.Empty(t, source.started, "both pod slots are occupied")
				require.Empty(t, third)

				close(a.finish)
				c := source.next(t, "three", 3)
				if !abandon {
					require.Equal(t, checkResult{current: true}, settledCheck(t, first))
				}
				close(c.finish)
				require.Equal(t, checkResult{current: true}, settledCheck(t, third))
				close(b.finish)
				require.Equal(t, checkResult{current: true}, settledCheck(t, second))
			})
		})
	}
}
