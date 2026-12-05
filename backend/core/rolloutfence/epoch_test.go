// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rolloutfence

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestPendingRaiseHoldsEvenPreviouslyAllowedReaders(t *testing.T) {
	reader := &Reader{}
	reader.current.Store(&snapshot{
		floors:    map[string]int64{eventArea: 2, "other": 2},
		pending:   map[string]PendingRaise{eventArea: {Epoch: 31, Target: 3}},
		expiresAt: time.Now().Add(time.Minute),
	})
	require.False(t, reader.Allows(map[string]int64{eventArea: 2}))
	require.False(t, reader.Allows(map[string]int64{eventArea: 3, "other": 2}))
	require.True(t, reader.Allows(map[string]int64{"other": 2}))
	pending, ok := reader.Pending(eventArea)
	require.True(t, ok)
	require.Equal(t, PendingRaise{Epoch: 31, Target: 3}, pending)
}

func TestGuardAcknowledgementWaitIsBoundedAndRetryable(t *testing.T) {
	missing := []guardGap{{Area: eventArea, Guard: "history"}, {Area: "other"}}
	err := waitForGuardAcks(t.Context(), 31, 20*time.Millisecond, time.Millisecond, func(ctx context.Context) ([]guardGap, error) {
		_, bounded := ctx.Deadline()
		require.True(t, bounded)
		return missing, nil
	})
	require.ErrorIs(t, err, ErrGuardsNotAcknowledged)
	require.ErrorContains(t, err, "epoch 31")
	require.ErrorContains(t, err, eventArea+"/history")
	require.ErrorContains(t, err, "other (no guards registered)")

	polls := 0
	require.NoError(t, waitForGuardAcks(t.Context(), 31, time.Second, time.Millisecond, func(context.Context) ([]guardGap, error) {
		polls++
		if polls == 1 {
			return missing, nil
		}
		return nil, nil
	}))
	require.Equal(t, 2, polls)
}
