// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const lockedTailBudget = 200 * time.Microsecond

func lockedTailMedian(samples []time.Duration) time.Duration {
	slices.Sort(samples)
	middle := len(samples) / 2
	if len(samples)%2 == 0 {
		lower, upper := samples[middle-1], samples[middle]
		return lower + (upper-lower)/2
	}
	return samples[middle]
}

func lockedTailVerdict(repeats [3]time.Duration) (delta time.Duration, met bool) {
	delta = lockedTailMedian(repeats[:])
	return delta, delta <= lockedTailBudget
}

func TestFleetPostLockedTailBudget(t *testing.T) {
	const us = time.Microsecond
	require.Equal(t, 200*us, lockedTailMedian([]time.Duration{900 * us, 220 * us, 150 * us, 180 * us}))

	repeats := [3]time.Duration{100 * us, 1500 * us, 200 * us}
	delta, met := lockedTailVerdict(repeats)
	require.Equal(t, 200*us, delta)
	require.True(t, met)

	for i := range repeats {
		repeats[i] += 2 * time.Millisecond
	}
	delta, met = lockedTailVerdict(repeats)
	require.Equal(t, 2200*us, delta)
	require.False(t, met)
}
