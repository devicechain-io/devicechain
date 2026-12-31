// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package calcfield

import (
	"math"
	"math/big"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func checkAverage(t *testing.T, w *AverageWindow, minute int, value, want float64, emit bool) {
	t.Helper()
	got, ok := w.Add(time.Unix(int64(minute)*60, 0), value)
	require.Equal(t, emit, ok, "minute %d, value %g", minute, value)
	if emit {
		require.Equal(t, want, got, "minute %d", minute)
	}
}

func TestAverageWorkedExample(t *testing.T) {
	w := NewAverageWindow(15 * time.Minute)
	checkAverage(t, w, 0, 20, 20, true)
	checkAverage(t, w, 5, 40, 30, true)
	// No temperature at :07. The :03 zero arrives at :08.
	checkAverage(t, w, 3, 0, 0, false)
	checkAverage(t, w, 10, 20, 20, true)
	checkAverage(t, w, 15, 30, 22.5, true)
	require.Equal(t, uint64(1), w.Snapshot().Late)
}

func TestAverageOpenLeft(t *testing.T) {
	w := NewAverageWindow(time.Minute)
	checkAverage(t, w, 0, 2, 2, true)
	checkAverage(t, w, 1, 6, 6, true)
	checkAverage(t, w, 0, 8, 0, false)
	checkAverage(t, w, -1, 9, 0, false)
	s := w.Snapshot()
	require.Equal(t, uint64(2), s.TooOld)
	require.Zero(t, s.Late)
}

func TestAverageTiesAndLateContribution(t *testing.T) {
	w := NewAverageWindow(5 * time.Minute)
	checkAverage(t, w, 2, 4, 4, true)
	checkAverage(t, w, 2, 8, 6, true)
	checkAverage(t, w, 1, 0, 0, false)
	checkAverage(t, w, 2, 12, 6, true)
	checkAverage(t, w, 6, 16, 10, true)
}

func TestAverageRejectsNonFinite(t *testing.T) {
	w := NewAverageWindow(5 * time.Minute)
	checkAverage(t, w, 0, 5, 5, true)
	before := w.Snapshot()
	for _, bad := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		checkAverage(t, w, 10, bad, 0, false)
		require.Equal(t, before, w.Snapshot())
	}
	checkAverage(t, w, 1, 7, 6, true)
}

func TestAverageShuffledAgainstBruteForce(t *testing.T) {
	const minutes = 15
	w := NewAverageWindow(minutes * time.Minute)
	r := rand.New(rand.NewPCG(19, 42))
	values := []float64{math.MaxFloat64, -math.MaxFloat64, 1e30, -1e30, 0.1, -7, math.SmallestNonzeroFloat64}
	var history []WindowSample
	var late, tooOld uint64
	high := -100
	for i := range 500 {
		minute := i/4 - r.IntN(26)
		at := time.Unix(int64(minute)*60, 0)
		value := values[r.IntN(len(values))]
		history = append(history, WindowSample{at, value})
		got, emit := w.Add(at, value)
		require.Equal(t, minute >= high, emit, "input %d", i)
		if minute < high {
			if minute <= high-minutes {
				tooOld++
			} else {
				late++
			}
			continue
		}
		high = minute
		var sum big.Rat
		var count int64
		for _, x := range history {
			if at.Sub(x.Time) < minutes*time.Minute {
				sum.Add(&sum, new(big.Rat).SetFloat64(x.Value))
				count++
			}
		}
		want, _ := sum.Quo(&sum, big.NewRat(count, 1)).Float64()
		require.Equal(t, want, got, "input %d", i)
	}
	s := w.Snapshot()
	require.Equal(t, late, s.Late)
	require.Equal(t, tooOld, s.TooOld)
}

func TestAverageExactEviction(t *testing.T) {
	w := NewAverageWindow(2 * time.Minute)
	checkAverage(t, w, 0, math.MaxFloat64, math.MaxFloat64, true)
	checkAverage(t, w, 0, math.MaxFloat64, math.MaxFloat64, true)
	checkAverage(t, w, 1, 1, math.MaxFloat64/1.5, true)
	restored, err := w.Snapshot().Restore()
	require.NoError(t, err)
	checkAverage(t, restored, 2, 3, 2, true)
	checkAverage(t, w, 2, 3, 2, true)
}

func TestAverageInvalidSnapshot(t *testing.T) {
	at := time.Unix(0, 0)
	later := at.Add(time.Minute)
	for _, samples := range [][]WindowSample{
		{{at, math.Inf(1)}},
		{{later, 1}, {at, 2}},
		{{at, 1}, {later, 2}},
		make([]WindowSample, 1025),
	} {
		_, err := (AverageState{Length: time.Minute, Samples: samples}).Restore()
		require.Error(t, err)
	}
}

func TestAverageOverflowRecovery(t *testing.T) {
	w := NewAverageWindow(10 * time.Minute)
	checkAverage(t, w, 0, 2, 2, true)
	for range 1023 {
		checkAverage(t, w, 5, 2, 2, true)
	}
	checkAverage(t, w, 6, 4, 0, false)  // lose :00
	checkAverage(t, w, 3, 99, 0, false) // lose :03, extending the gap
	checkAverage(t, w, 1, 99, 0, false) // cannot shorten it
	s := w.Snapshot()
	require.Len(t, s.Samples, 1024)
	require.Equal(t, uint64(3), s.OverLimit)
	require.Equal(t, uint64(2), s.Late)
	require.Equal(t, time.Unix(3*60, 0).UTC(), *s.LostThrough)
	restored, err := s.Restore()
	require.NoError(t, err)
	require.Equal(t, s, restored.Snapshot())
	s.Samples[0].Value = 999
	require.Equal(t, 2.0, restored.Snapshot().Samples[0].Value)
	for _, window := range []*AverageWindow{w, restored} {
		checkAverage(t, window, 10, 7, 0, false) // loses a :05
		checkAverage(t, window, 14, 8, 0, false)
		checkAverage(t, window, 15, 9, 7, true)
	}
	require.Equal(t, w.Snapshot(), restored.Snapshot())
	require.Nil(t, w.Snapshot().LostThrough)
}

func TestAverageOverflowLateRecovery(t *testing.T) {
	w := NewAverageWindow(10 * time.Minute)
	for range 1024 {
		checkAverage(t, w, 5, 2, 2, true)
	}
	checkAverage(t, w, 3, 99, 0, false)
	checkAverage(t, w, 13, 1027, 0, false) // still full, now lose a :05
	checkAverage(t, w, 15, 1, 514, true)
}
