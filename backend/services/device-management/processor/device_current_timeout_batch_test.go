// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/require"
)

func TestTokenReadDeadlineFailsTheBatchAndUnblocksOtherTenantsAtThePodCap(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := newHeldTokenReads()
		defer close(source.stop)
		reads := newDeviceCurrentReads(source.read)
		reads.maxReads = 1

		first := reads.asyncCheck(t.Context(), tenantDevice("first", 1, "tok"))
		occupied := source.next(t, "first", 1)
		a := reads.asyncCheck(t.Context(), tenantDevice("batch", 2, "tok"))
		b := reads.asyncCheck(t.Context(), tenantDevice("batch", 3, "tok"))
		synctest.Wait()
		require.Empty(t, source.started)
		close(occupied.finish)
		require.Equal(t, checkResult{current: true}, settledCheck(t, first))
		require.Len(t, source.started, 1)
		batch := <-source.started
		require.Equal(t, "batch", batch.tenant)
		require.ElementsMatch(t, []uint{2, 3}, batch.ids)

		waiting := reads.asyncCheck(t.Context(), tenantDevice("waiting", 4, "tok"))
		synctest.Wait()
		require.Empty(t, waiting, "there is still a live read to wait for")

		got := <-a // Advances the synctest clock to the batch deadline.
		for _, result := range []checkResult{got, settledCheck(t, b)} {
			require.ErrorIs(t, result.err, errDeviceCurrentReadTimedOut)
			require.False(t, result.current)
		}
		got = settledCheck(t, waiting)
		require.ErrorIs(t, got.err, errDeviceCurrentReadsStalled)
		require.False(t, got.current)
		require.Empty(t, source.started, "the abandoned read still occupies the pod's only slot")
	})
}
