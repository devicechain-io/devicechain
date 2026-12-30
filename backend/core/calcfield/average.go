// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package calcfield

import (
	"errors"
	"math/big"
	"slices"
	"sort"
	"time"
)

// MaxWindowSamples bounds retained readings per series and window length.
const MaxWindowSamples = 1024

// WindowSample is one accepted reading in event time.
type WindowSample struct {
	Time  time.Time
	Value float64
}

// AverageState is a detached snapshot. Samples are oldest first, in arrival
// order on ties. The last time is the frontier. LostThrough is the newest
// unexpired sample discarded for space, or nil when the window is complete.
type AverageState struct {
	Length      time.Duration
	Samples     []WindowSample
	LostThrough *time.Time
	Late        uint64 // behind the frontier but inside the window
	TooOld      uint64 // at or before the open left edge
	OverLimit   uint64 // samples lost to capacity, including late arrivals
}

// AverageWindow belongs to one series. The caller owns it and serializes Add
// and Snapshot. Do not copy a running window.
type AverageWindow struct {
	state AverageState
	sum   big.Rat
}

// NewAverageWindow starts an empty window with the compiled WindowAverage.Length.
func NewAverageWindow(length time.Duration) *AverageWindow {
	return &AverageWindow{state: AverageState{
		Length:  length,
		Samples: make([]WindowSample, 0, MaxWindowSamples),
	}}
}

// Add consumes a reading in stream order. Only a finite value at or beyond
// the frontier can emit. Each call represents a distinct accepted sample,
// including ties. An in-window late reading affects only subsequent results.
func (w *AverageWindow) Add(at time.Time, value float64) (float64, bool) {
	s := &w.state
	var term big.Rat
	if s.Length <= 0 || term.SetFloat64(value) == nil {
		return 0, false
	}
	at = at.UTC() // discard any process-local monotonic clock reading
	n := len(s.Samples)
	late := n > 0 && at.Before(s.Samples[n-1].Time)
	if late {
		if s.Samples[n-1].Time.Sub(at) >= s.Length {
			s.TooOld++
			return 0, false
		}
		s.Late++
	} else {
		w.evict(at.Add(-s.Length))
	}

	// Keep the newest 1024. All missing readings expire by the time
	// the newest loss reaches the open left edge, even across repeated loss.
	if len(s.Samples) == MaxWindowSamples {
		s.OverLimit++
		lost := s.Samples[0].Time
		dropIncoming := at.Before(lost)
		if dropIncoming {
			lost = at
		}
		if s.LostThrough == nil || lost.After(*s.LostThrough) {
			s.LostThrough = &lost
		}
		if dropIncoming {
			return 0, false
		}
		w.removeFirst(1)
	}

	i := len(s.Samples)
	if late {
		i = sort.Search(i, func(j int) bool { return s.Samples[j].Time.After(at) })
	}
	s.Samples = slices.Insert(s.Samples, i, WindowSample{at, value})
	// Every finite float64 is an exact binary fraction. Add and subtract
	// those fractions exactly, rounding only the final quotient to float64.
	w.sum.Add(&w.sum, &term)
	if late || s.LostThrough != nil {
		return 0, false
	}
	var mean big.Rat
	mean.Quo(&w.sum, big.NewRat(int64(len(s.Samples)), 1))
	result, _ := mean.Float64()
	return result, true
}

func (w *AverageWindow) evict(cutoff time.Time) {
	s := &w.state
	if s.LostThrough != nil && !s.LostThrough.After(cutoff) {
		s.LostThrough = nil
	}
	n := 0
	for n < len(s.Samples) && !s.Samples[n].Time.After(cutoff) {
		n++
	}
	if n > 0 {
		w.removeFirst(n)
	}
}

func (w *AverageWindow) removeFirst(n int) {
	s := &w.state
	var term big.Rat
	for _, x := range s.Samples[:n] {
		w.sum.Sub(&w.sum, term.SetFloat64(x.Value))
	}
	s.Samples = slices.Delete(s.Samples, 0, n)
}

// Snapshot returns all state needed to continue at the next stream position.
func (w *AverageWindow) Snapshot() AverageState {
	s := w.state
	s.Samples = slices.Clone(s.Samples)
	if s.LostThrough != nil {
		lost := *s.LostThrough
		s.LostThrough = &lost
	}
	return s
}

// Restore rebuilds the exact sum from the retained samples.
func (s AverageState) Restore() (*AverageWindow, error) {
	n := len(s.Samples)
	invalid := errors.New("calcfield: invalid average window state")
	if s.Length <= 0 || n > MaxWindowSamples {
		return nil, invalid
	}
	w := NewAverageWindow(s.Length)
	var term big.Rat
	for i, x := range s.Samples {
		x.Time = x.Time.UTC()
		if term.SetFloat64(x.Value) == nil || (i > 0 && x.Time.Before(w.state.Samples[i-1].Time)) {
			return nil, invalid
		}
		w.state.Samples = append(w.state.Samples, x)
		w.sum.Add(&w.sum, &term)
	}
	samples := w.state.Samples
	if n > 0 && samples[n-1].Time.Sub(samples[0].Time) >= s.Length {
		return nil, invalid
	}
	if s.LostThrough != nil {
		lost := s.LostThrough.UTC()
		if n != MaxWindowSamples || s.OverLimit == 0 ||
			lost.After(samples[0].Time) || samples[n-1].Time.Sub(lost) >= s.Length {
			return nil, invalid
		}
		w.state.LostThrough = &lost
	}
	w.state.Late, w.state.TooOld, w.state.OverLimit = s.Late, s.TooOld, s.OverLimit
	return w, nil
}
