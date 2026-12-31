// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package calcfield

import (
	"fmt"
	"math"
	"math/big"
	"math/rand/v2"
	"slices"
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
		duplicate := slices.Contains(history, WindowSample{at, value}) && minute > high-minutes
		got, emit := w.Add(at, value)
		if duplicate {
			require.False(t, emit)
			continue
		}
		history = append(history, WindowSample{at, value})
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
	mean, emit := w.Add(time.Unix(0, -1), math.MaxFloat64)
	require.True(t, emit)
	require.Equal(t, math.MaxFloat64, mean)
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
	checkAverage(t, w, 0, 1, 1, true)
	for i := range 1023 {
		checkAverage(t, w, 5, float64(i+2), float64(i+3)/2, true)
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
	for i := range 1024 {
		checkAverage(t, w, 5, float64(i+2), 2+float64(i)/2, true)
	}
	checkAverage(t, w, 3, 99, 0, false)
	checkAverage(t, w, 13, 1027, 0, false) // still full, now lose a :05
	checkAverage(t, w, 15, 1, 514, true)
}

func TestAverageDuplicate(t *testing.T) {
	w := NewAverageWindow(5 * time.Minute)
	checkAverage(t, w, 0, 1, 1, true)
	checkAverage(t, w, 0, 3, 2, true)
	before := w.Snapshot()
	checkAverage(t, w, 0, 1, 0, false)
	checkAverage(t, w, 1, 8, 4, true)
	checkAverage(t, w, 0, 3, 0, false)
	after := w.Snapshot()
	require.Equal(t, before.Late, after.Late)
	require.Equal(t, uint64(2), after.Duplicates)
	require.Len(t, after.Samples, 3)
}

func TestHistoryWindowCountsDistinctRows(t *testing.T) {
	p, err := NewPlan(planMeasured, []Definition{def("mean", `window.avg(voltage, "1m")`, Double)})
	require.NoError(t, err)
	w := NewAverageWindow(time.Minute)
	for _, v := range []string{"1", "1", "4"} {
		s := fill(t, p, map[string]string{"voltage": v})
		r, ok := p.Step(0).Formula.EvalWindow(s, time.Unix(0, 0), w)
		s.Release()
		require.True(t, ok)
		if v == "4" {
			require.Equal(t, "2", r.Value)
		}
	}
}

func TestSharedWindowMean(t *testing.T) {
	p, err := NewPlan(planMeasured, []Definition{
		def("mean", `window.avg(voltage, "5m")`, Double),
		def("delta", `voltage - window.avg(voltage, "5m")`, Double),
	})
	require.NoError(t, err)
	require.Empty(t, p.Problems())
	w := NewAverageWindow(5 * time.Minute)
	var history []WindowSample
	for i, minute := range []int{0, 2, 1, 2, 5, 6} {
		at := time.Unix(int64(minute)*60, 0)
		value := float64(2 * (i + 1))
		history = append(history, WindowSample{at, value})
		mean, emit := w.Add(at, value)
		require.Equal(t, minute != 1, emit)
		if emit {
			var sum, count float64
			for _, x := range history {
				if at.Sub(x.Time) < 5*time.Minute {
					sum += x.Value
					count++
				}
			}
			want := sum / count
			require.Equal(t, want, mean)
			s := fill(t, p, map[string]string{"voltage": fmt.Sprint(value)})
			for j, expected := range []float64{value - want, want} {
				got := p.Step(j).Formula.EvalMean(s, mean)
				require.Equal(t, fmt.Sprint(expected), got.Value)
			}
			s.Release()
		}
		require.Len(t, w.Snapshot().Samples, min(i+1, 4))
		if i == 2 {
			data, err := w.MarshalBinary()
			require.NoError(t, err)
			w, err = RestoreAverageWindow(data, MaxWindowSamples)
			require.NoError(t, err)
		}
	}
}

func TestAverageRestoreLoss(t *testing.T) {
	w, err := NewAverageWindowWithLimit(10*time.Minute, 2)
	require.NoError(t, err)
	checkAverage(t, w, 0, 1, 1, true)
	checkAverage(t, w, 4, 3, 2, true)
	checkAverage(t, w, 5, 5, 0, false)
	checkAverage(t, w, 2, 9, 0, false)
	checkAverage(t, w, -5, 9, 0, false)
	data, err := w.MarshalBinary()
	require.NoError(t, err)
	r, err := RestoreAverageWindow(data, 4)
	require.NoError(t, err)
	checkAverage(t, r, 11, 7, 0, false)
	checkAverage(t, r, 12, 9, 6, true)
	require.Equal(t, uint64(1), r.Snapshot().Late)
	require.Equal(t, uint64(1), r.Snapshot().TooOld)
	require.Equal(t, uint64(2), r.Snapshot().OverLimit)
}

func TestAverageLowerLimit(t *testing.T) {
	w := NewAverageWindow(5 * time.Minute)
	for i := range 4 {
		checkAverage(t, w, i, float64(i), float64(i)/2, true)
	}
	data, err := w.MarshalBinary()
	require.NoError(t, err)
	for _, bad := range []int{0, MaxWindowSamples + 1} {
		_, err := RestoreAverageWindow(data, bad)
		require.Error(t, err)
	}
	r, err := RestoreAverageWindow(data, 2)
	require.NoError(t, err)
	require.Equal(t, uint64(2), r.Snapshot().OverLimit)
	require.Len(t, r.Snapshot().Samples, 2)
	data, err = r.MarshalBinary()
	require.NoError(t, err)
	// Leave room so another overflow cannot mask the original loss at :01.
	r, err = RestoreAverageWindow(data, 4)
	require.NoError(t, err)
	checkAverage(t, r, 5, 4, 0, false)
	checkAverage(t, r, 6, 7, 4, true)
}

func TestAverageStrictDecode(t *testing.T) {
	w := NewAverageWindow(time.Minute)
	require.Zero(t, cap(w.samples))
	for i := range 3 {
		w.Add(time.Unix(int64(i), 0), float64(i))
	}
	data, err := w.MarshalBinary()
	require.NoError(t, err)
	require.Len(t, data, 65+3*16)
	for i := range data {
		_, err := RestoreAverageWindow(data[:i], 3)
		require.Error(t, err)
	}
	for _, field := range [][2]int{{0, 1}, {3, 5}, {len(data) - 16, len(data) - 8}, {len(data) - 8, len(data)}} {
		b := slices.Clone(data)
		for i := field[0]; i < field[1]; i++ {
			b[i] = 0xff
		}
		_, err := RestoreAverageWindow(b, 3)
		require.Error(t, err)
	}
	_, err = RestoreAverageWindow(append(data, 0), 3)
	require.Error(t, err)
}

func FuzzRestoreAverageWindow(f *testing.F) {
	w := NewAverageWindow(time.Minute)
	for _, v := range []float64{1, 2} {
		w.Add(time.Date(1500, 1, 1, 0, 0, int(v), 0, time.UTC), v)
	}
	data, err := w.MarshalBinary()
	require.NoError(f, err)
	f.Add(data)
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, b []byte) {
		r, err := RestoreAverageWindow(b, MaxWindowSamples)
		if err == nil {
			back, err := r.MarshalBinary()
			require.NoError(t, err)
			again, err := RestoreAverageWindow(back, MaxWindowSamples)
			require.NoError(t, err)
			require.Equal(t, r.Snapshot(), again.Snapshot())
		}
	})
}

// A full window that has to wait for room loses its oldest reading and never grows. When there
// is room again a late reading may be older than the loss, and the window still restores.
func TestAverageAddWithin(t *testing.T) {
	w := NewAverageWindow(10 * time.Minute)
	checkAverage(t, w, 0, 1, 1, true)
	checkAverage(t, w, 4, 3, 2, true)
	_, emit := w.AddWithin(time.Unix(5*60, 0), 5, true)
	require.False(t, emit)
	require.Equal(t, 2, w.Len())
	_, emit = w.AddWithin(time.Unix(2*60, 0), 9, true)
	require.False(t, emit)
	require.Equal(t, 2, w.Len(), "a late reading older than all of them is the one lost")
	checkAverage(t, w, 1, 7, 0, false)
	require.Equal(t, 3, w.Len())
	data, err := w.MarshalBinary()
	require.NoError(t, err)
	w, err = RestoreAverageWindow(data, MaxWindowSamples)
	require.NoError(t, err)
	require.Equal(t, time.Unix(2*60, 0).UTC(), *w.Snapshot().LostThrough)
	checkAverage(t, w, 11, 8, 0, false)
	mean, emit := w.AddWithin(time.Unix(14*60, 0), 11, true)
	require.True(t, emit, "an expired reading made the room, and the loss has expired")
	require.Equal(t, 8.0, mean)
}
