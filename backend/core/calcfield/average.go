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
	Limit       int
	Samples     []WindowSample
	LostThrough *time.Time
	Late        uint64 // behind the frontier but inside the window
	TooOld      uint64 // at or before the open left edge
	Duplicates  uint64 // retained pairs seen again
	OverLimit   uint64 // samples lost to capacity, including late arrivals
}

// AverageWindow belongs to one series. The caller owns it and serializes Add
// and Snapshot. Do not copy a running window.
type AverageWindow struct {
	state   AverageState
	base    time.Time
	samples []reading
	sum     big.Rat
}

// NewAverageWindow starts an empty window with the compiled WindowAverage.Length.
func NewAverageWindow(length time.Duration) *AverageWindow {
	return &AverageWindow{state: AverageState{Length: length, Limit: MaxWindowSamples}}
}

// NewAverageWindowWithLimit bounds one live window's retained readings.
func NewAverageWindowWithLimit(length time.Duration, limit int) (*AverageWindow, error) {
	if length <= 0 || !validWindowLimit(limit) {
		return nil, errInvalidWindow
	}
	w := NewAverageWindow(length)
	w.state.Limit = limit
	return w, nil
}

func validWindowLimit(limit int) bool { return limit > 0 && limit <= MaxWindowSamples }

var errInvalidWindow = errors.New("calcfield: invalid average window state")

// Offsets from the oldest reading fit in a duration even for event times
// outside the UnixNano range. The binary format uses the same pair.
type reading struct {
	Offset time.Duration
	Value  float64
}

// Add consumes one live reading. A retained (instant, value) pair is a no-op.
// Only a finite value at or beyond the frontier can emit. An in-window late
// reading affects only subsequent results.
func (w *AverageWindow) Add(at time.Time, value float64) (float64, bool) {
	return w.add(at, value, true)
}

// AddWithin is Add with no room for another reading when full is true: a reading that needs a
// slot no expiring reading frees costs the oldest one, as at the window's own limit.
func (w *AverageWindow) AddWithin(at time.Time, value float64, full bool) (float64, bool) {
	limit := w.state.Limit
	if full {
		w.state.Limit = min(limit, max(len(w.samples), 1))
	}
	mean, emit := w.add(at, value, true)
	w.state.Limit = limit
	return mean, emit
}

// Len is the number of retained readings, and Newest the time of the last of them.
func (w *AverageWindow) Len() int { return len(w.samples) }

func (w *AverageWindow) Newest() time.Time {
	if len(w.samples) == 0 {
		return time.Time{}
	}
	return w.base.Add(w.samples[len(w.samples)-1].Offset)
}

// Counters is the window's state without its readings.
func (w *AverageWindow) Counters() AverageState { return w.state }

func (w *AverageWindow) add(at time.Time, value float64, deduplicate bool) (float64, bool) {
	s := &w.state
	var term big.Rat
	if s.Length <= 0 || term.SetFloat64(value) == nil {
		return 0, false
	}
	at = at.UTC() // discard any process-local monotonic clock reading
	n := len(w.samples)
	late := n > 0 && at.Before(w.base.Add(w.samples[n-1].Offset))
	if late {
		if w.base.Add(w.samples[n-1].Offset).Sub(at) >= s.Length {
			s.TooOld++
			return 0, false
		}
	} else {
		w.evict(at.Add(-s.Length))
	}

	i := len(w.samples)
	offset := at.Sub(w.base)
	if late {
		i = sort.Search(i, func(j int) bool { return w.samples[j].Offset > offset })
	}
	if deduplicate {
		for j := i - 1; j >= 0 && w.samples[j].Offset == offset; j-- {
			if w.samples[j].Value == value {
				s.Duplicates++
				return 0, false
			}
		}
	}
	if late {
		s.Late++
	}
	if len(w.samples) == s.Limit {
		if i == 0 {
			w.lose(at, 1)
			return 0, false
		}
		w.lose(w.base, 1)
		w.removeFirst(1)
		i--
	}
	if i == 0 && !at.Equal(w.base) {
		w.rebase(at)
	}
	if len(w.samples) == cap(w.samples) {
		next := make([]reading, len(w.samples), min(s.Limit, 2*len(w.samples)+1))
		copy(next, w.samples)
		w.samples = next
	}
	w.samples = slices.Insert(w.samples, i, reading{at.Sub(w.base), value})
	// Every finite float64 is an exact binary fraction. Add and subtract
	// those fractions exactly, rounding only the final quotient to float64.
	w.sum.Add(&w.sum, &term)
	if late || s.LostThrough != nil {
		return 0, false
	}
	var mean big.Rat
	mean.Quo(&w.sum, big.NewRat(int64(len(w.samples)), 1))
	result, _ := mean.Float64()
	return result, true
}

// The newest loss covers all earlier gaps, even across repeated loss.
func (w *AverageWindow) lose(at time.Time, count int) {
	w.state.OverLimit += uint64(count)
	if lost := w.state.LostThrough; lost == nil || at.After(*lost) {
		w.state.LostThrough = &at
	}
}

func (w *AverageWindow) rebase(at time.Time) {
	shift := at.Sub(w.base)
	for i := range w.samples {
		w.samples[i].Offset -= shift
	}
	w.base = at
}

func (w *AverageWindow) evict(cutoff time.Time) {
	s := &w.state
	if s.LostThrough != nil && !s.LostThrough.After(cutoff) {
		s.LostThrough = nil
	}
	n := 0
	for n < len(w.samples) && !w.base.Add(w.samples[n].Offset).After(cutoff) {
		n++
	}
	if n > 0 {
		w.removeFirst(n)
	}
}

func (w *AverageWindow) removeFirst(n int) {
	var term big.Rat
	for _, x := range w.samples[:n] {
		w.sum.Sub(&w.sum, term.SetFloat64(x.Value))
	}
	w.samples = slices.Delete(w.samples, 0, n)
	if len(w.samples) > 0 && w.samples[0].Offset != 0 {
		w.rebase(w.base.Add(w.samples[0].Offset))
	}
}

// Snapshot returns all state needed to continue at the next stream position.
func (w *AverageWindow) Snapshot() AverageState {
	s := w.state
	s.Samples = make([]WindowSample, len(w.samples))
	for i, x := range w.samples {
		s.Samples[i] = WindowSample{w.base.Add(x.Offset), x.Value}
	}
	if s.LostThrough != nil {
		lost := *s.LostThrough
		s.LostThrough = &lost
	}
	return s
}

// Restore rebuilds the exact sum from the retained samples.
func (s AverageState) Restore() (*AverageWindow, error) {
	if s.Limit == 0 {
		s.Limit = MaxWindowSamples
	}
	return s.RestoreWithLimit(s.Limit)
}

// RestoreWithLimit applies a new sample budget after checking the saved state.
func (s AverageState) RestoreWithLimit(limit int) (*AverageWindow, error) {
	w, err := NewAverageWindowWithLimit(s.Length, s.Limit)
	if err != nil || len(s.Samples) > s.Limit {
		return nil, errInvalidWindow
	}
	if len(s.Samples) > 0 {
		w.base = s.Samples[0].Time.UTC()
	}
	w.samples = make([]reading, len(s.Samples))
	for i, x := range s.Samples {
		w.samples[i] = reading{x.Time.UTC().Sub(w.base), x.Value}
	}
	s.Samples = nil
	w.state = s
	return w.restore(limit)
}

func (w *AverageWindow) restore(limit int) (*AverageWindow, error) {
	if !validWindowLimit(limit) {
		return nil, errInvalidWindow
	}
	s := &w.state
	var term big.Rat
	for i, x := range w.samples {
		if term.SetFloat64(x.Value) == nil || x.Offset >= s.Length ||
			(i == 0 && x.Offset != 0) || (i > 0 && x.Offset < w.samples[i-1].Offset) {
			return nil, errInvalidWindow
		}
		w.sum.Add(&w.sum, &term)
	}
	if s.LostThrough != nil {
		// A late reading can be older than the loss: AddWithin takes readings again once there is
		// room.
		lost, newest := s.LostThrough.UTC(), w.Newest()
		if len(w.samples) == 0 || s.OverLimit == 0 ||
			lost.After(newest) || newest.Sub(lost) >= s.Length {
			return nil, errInvalidWindow
		}
		s.LostThrough = &lost
	}
	s.Limit = limit
	if excess := len(w.samples) - limit; excess > 0 {
		w.lose(w.base.Add(w.samples[excess-1].Offset), excess)
		w.removeFirst(excess)
		w.samples = slices.Clone(w.samples)
	}
	return w, nil
}
