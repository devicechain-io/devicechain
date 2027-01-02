// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package comparison

import (
	"math"
	"math/big"
	"time"
)

// Sample is one numeric report in the owner's predeclared scale. PayloadID
// holds the raw row ID bytes as a string for bytewise ordering on ties.
type Sample struct {
	Identity
	At                    time.Time
	PayloadID, Name, Unit string
	Value                 float64
}

type series [intervals]struct {
	last     *Sample
	conflict bool
}

// Reduce takes a single device's outcome and load reports in any order.
// The owner supplies the window, identity, seal, product and shift in r and
// sets Verified only for a complete scan with proven provenance and regime.
// Use the returned Reading for Draw or the full Observation for Decide.
func (r Reading) Reduce(m Metric, samples []Sample) Observation {
	r.Value, r.Load = 0, 0
	o := Observation{Reading: r}
	o.Verified = false
	if !r.Verified || !r.Identity.valid() || !r.Window.valid() || !r.sealed() ||
		r.Product == "" || r.Shift == "" || m.Name == "" || m.LoadMetric == "" || m.Unit == "" || m.LoadUnit == "" ||
		(r.Unit != "" && r.Unit != m.Unit) || (r.LoadUnit != "" && r.LoadUnit != m.LoadUnit) {
		return o
	}
	o.Unit, o.LoadUnit = m.Unit, m.LoadUnit

	var outcome, load series
	seen := false
	for i := range samples {
		s := &samples[i]
		at := s.At.UTC()
		if at.Before(r.Window.Start) || !at.Before(r.Window.End()) {
			continue
		}
		seen = true
		if s.Identity != r.Identity || s.PayloadID == "" || (s.Name != m.Name && s.Name != m.LoadMetric) {
			return o
		}
		if (s.Name == m.Name && s.Unit != m.Unit) || (s.Name == m.LoadMetric && s.Unit != m.LoadUnit) {
			return o
		}
		if math.IsNaN(s.Value) || math.IsInf(s.Value, 0) {
			continue
		}
		slot := int(at.Sub(r.Window.Start) / IntervalLength)
		if s.Name == m.Name {
			outcome.take(slot, s)
		}
		if s.Name == m.LoadMetric {
			if s.Value < 0 {
				return o
			}
			load.take(slot, s)
		}
	}
	o.Silent = !seen
	value, okValue := outcome.mean()
	throughput, okLoad := load.mean()
	if !okValue || !okLoad {
		o.Incomplete = seen
		return o
	}
	o.Value, o.Load, o.Verified = value, throughput, true
	return o
}

func (s *series) take(slot int, report *Sample) {
	old := s[slot].last
	if old == nil || report.At.After(old.At) || (report.At.Equal(old.At) && report.PayloadID > old.PayloadID) {
		s[slot].last = report
		s[slot].conflict = false
	} else if report.At.Equal(old.At) && report.PayloadID == old.PayloadID && report.Value != old.Value {
		s[slot].conflict = true
	}
}

// Accumulate exactly and round once to the frozen fixed-point scale, ties
// away from zero. Missing intervals contribute neither a value nor a weight.
func (s *series) mean() (int64, bool) {
	var sum, term big.Rat
	var count int64
	for i, interval := range s {
		if interval.conflict {
			return 0, false
		}
		if interval.last == nil {
			if i == len(s)-1 || (i > 0 && s[i-1].last == nil) {
				return 0, false
			}
			continue
		}
		sum.Add(&sum, term.SetFloat64(interval.last.Value))
		count++
	}
	if count < 92 {
		return 0, false
	}
	mean := sum.Quo(&sum, big.NewRat(count, 1))
	var whole, rem big.Int
	whole.QuoRem(mean.Num(), mean.Denom(), &rem)
	rem.Abs(&rem)
	if rem.Lsh(&rem, 1).Cmp(mean.Denom()) >= 0 {
		whole.Add(&whole, big.NewInt(int64(mean.Sign())))
	}
	return whole.Int64(), whole.IsInt64()
}
