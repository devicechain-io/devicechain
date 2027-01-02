// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package comparison

import (
	"fmt"
	"time"
)

// Window contains 96 complete five-minute UTC intervals, end exclusive.
// The owner seals the evidence after allowing for late ingestion.
type Window struct{ Start time.Time }

const (
	IntervalLength = 5 * time.Minute
	intervals      = 96
)

func (w Window) End() time.Time       { return w.Start.Add(intervals * IntervalLength) }
func (w Window) SealAfter() time.Time { return w.End().Add(15 * time.Minute) }

// Valid requires an aligned UTC start.
func (w Window) Valid() bool {
	return !w.Start.IsZero() && w.Start == w.Start.UTC().Truncate(IntervalLength)
}

func (r Reading) sealed() bool {
	return r.SealedAt == r.SealedAt.UTC() && !r.SealedAt.Before(r.Window.SealAfter())
}

// Exposure contains the owner's verified application times for the treated arm.
type Exposure struct {
	Dispatch  time.Time
	Confirmed map[Pin]time.Time
}

// AfterWindow starts at the first full interval after the last confirmation
// has settled for 30 minutes. All confirmations must belong to the same draw.
func (p Plan) AfterWindow(e Exposure) (Window, error) {
	if len(p.pairs) == 0 || len(e.Confirmed) != len(p.pairs) {
		return Window{}, fmt.Errorf("missing plan or mismatched confirmations")
	}
	last := e.Dispatch
	for _, pair := range p.pairs {
		if e.Dispatch.Before(pair.Treated.Before.SealedAt) || e.Dispatch.Before(pair.Control.Before.SealedAt) {
			return Window{}, fmt.Errorf("baseline still open at dispatch")
		}
		at, ok := e.Confirmed[pair.Treated.Before.Pin]
		if !ok || at.Before(e.Dispatch) || at.After(e.Dispatch.Add(2*time.Hour)) {
			return Window{}, fmt.Errorf("missing or out-of-window confirmation")
		}
		if at.After(last) {
			last = at
		}
	}
	ready := last.UTC().Add(30 * time.Minute)
	start := ready.Truncate(IntervalLength)
	if start.Before(ready) {
		start = start.Add(IntervalLength)
	}
	return Window{start}, nil
}
