// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package parquet

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

func testTurn(t *testing.T) *Turn {
	pod := NewPod(func() bool { return false })
	ctx, cancel := turnContext(t.Context())
	t.Cleanup(cancel)
	turn := pod.turn(ctx, "a")
	time.Sleep(250 * time.Millisecond) // sleep-ok: every caller runs in a synctest bubble, on its fake clock
	return turn
}

func ok(context.Context) error { return nil }

func TestRetryCharged(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		turn := testTurn(t)
		timeout := errors.New("timeout")
		calls := 0
		send := func(ctx context.Context) error {
			calls++
			return timeout
		}
		for range 60 {
			require.ErrorIs(t, turn.Attempt(0, 0, send), timeout)
			time.Sleep(250 * time.Millisecond)
		}
		require.ErrorIs(t, turn.Attempt(0, 0, send), ErrYield)
		require.Equal(t, 60, calls)
	})
}

func TestOversizeNeverSent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		turn := testTurn(t)
		require.NoError(t, turn.Attempt(32<<20, 0, ok))
		time.Sleep(time.Second)
		require.NoError(t, turn.Attempt(0, 31<<20, ok))
		time.Sleep(time.Second)
		reject := func(context.Context) error {
			t.Fatal("sent over budget")
			return nil
		}
		for _, size := range [][2]int64{{1 << 20, 1}, {-1, 0}, {0, -1}, {1, 1<<63 - 1}} {
			require.Error(t, turn.Attempt(size[0], size[1], reject))
		}
		require.NoError(t, turn.Attempt(1<<20, 0, ok))
		time.Sleep(time.Second)
		require.ErrorIs(t, turn.Attempt(0, 1, reject), ErrYield)
	})
}

func TestParquetRollingSecond(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		turn := testTurn(t)
		for range 4 {
			require.NoError(t, turn.Attempt(0, 1, ok))
			time.Sleep(250 * time.Millisecond)
		}
		require.NoError(t, turn.Attempt(0, 1, ok))
		require.ErrorIs(t, turn.Attempt(0, 1, ok), ErrPaced)
	})
}

func TestTurnDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := turnContext(t.Context())
		defer cancel()
		turn := NewPod(func() bool { return false }).turn(ctx, "a")
		require.ErrorIs(t, turn.Attempt(0, 1, ok), ErrPaced)
		time.Sleep(time.Minute)
		require.Error(t, turn.Read(ok))
		require.Error(t, turn.State(ok))
		require.Error(t, turn.Attempt(0, 0, ok))
	})
}

func TestPodPressureAndConnections(t *testing.T) {
	busy := true
	pod := NewPod(func() bool { return busy })
	ctx, cancel := turnContext(t.Context())
	defer cancel()
	a, b := pod.turn(ctx, "a"), pod.turn(ctx, "b")
	require.ErrorIs(t, a.Read(ok), ErrYield)
	require.ErrorIs(t, a.Attempt(0, 0, ok), ErrYield)
	busy = false
	require.NoError(t, a.Read(func(context.Context) error {
		require.ErrorIs(t, b.Read(ok), ErrYield)
		return a.State(func(context.Context) error {
			require.ErrorIs(t, b.State(ok), ErrYield)
			return nil
		})
	}))
	require.NoError(t, b.Read(ok))
	require.NoError(t, b.State(ok))
	require.NoError(t, a.State(ok))
}

func TestRetryBounds(t *testing.T) {
	for step, seconds := range map[int]int{-1: 30, 0: 30, 1: 60, 6: 1920, 7: 3600, 1 << 30: 3600} {
		base := time.Duration(seconds) * time.Second
		require.Equal(t, base, RetryDelay(step, 0))
		require.Equal(t, min(time.Hour, base+base/4), RetryDelay(step, 1))
	}
}
