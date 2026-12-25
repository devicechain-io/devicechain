// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"encoding/json"
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/calcfield"
)

// The Derive kind keeps the windows that calculated metrics with a time function read. It raises
// nothing: for every reading it emits one Detection carrying the reading and what its windows held
// at that instant (DeriveResult), and the publisher evaluates the formulas from that alone.
//
// A sample is held like those of the sample-pairing kinds (reorder.go) until the frontier is past
// it, so a reading that arrives out of order within the lateness budget lands in its place and the
// result depends on the readings and not on their arrival. Readings of one series at one instant
// are ONE sample: the first value of a metric wins, so a redelivery changes nothing. A reading at
// or before the series' last finished instant is late: it is counted and changes nothing, because
// the values around it are already stored.
//
// COST. A series holds at most calcfield.MaxProfileWindows windows of calcfield.WindowSteps
// buckets, whatever its rate, plus its held samples; a series silent for deriveRetention is
// dropped. Both are in RetainedSampleCounts and LiveKeyCounts, so the tenant's state budget sees
// them.

// deriveRetention is how far behind the frontier a series' state is kept, and how old a reading
// may be to be taken at all. The two are one number so that dropping a series, which happens at
// whatever moment a snapshot is taken, never decides whether a reading is late.
const deriveRetention = calcfield.MaxWindow

// DeriveReading is one metric's value as the event carried it.
type DeriveReading struct {
	Key   string `json:"k"`
	Value string `json:"v"`
}

// DeriveSample is one instant's readings of the metrics a Derive rule reads.
type DeriveSample struct {
	Readings []DeriveReading `json:"r"`
	// Origin is the event the readings came from without its payload, serialized by the caller
	// and handed back in the result: the engine never reads it.
	Origin []byte `json:"o,omitempty"`
}

// DeriveResult is what a Derive detection carries: the sample, and the value of each of the rule's
// reads in Rule.Reads order, nil where the window had none to give.
type DeriveResult struct {
	DeriveSample
	Windows []*float64 `json:"w"`
}

// EncodeReads is the time functions of a Derive rule as Rule.Reads holds them: text, because a
// Rule is compared as a value.
func EncodeReads(reads []calcfield.WindowRead) string {
	b, _ := json.Marshal(reads) // strings and an integer: cannot fail
	return string(b)
}

// deriveSpec is Rule.Reads decoded.
type deriveSpec struct {
	source  string
	windows *calcfield.Windows
}

func (e *Engine) deriveSpec(r Rule) *deriveSpec {
	if s := e.deriveSpecs[r.ID]; s != nil && s.source == r.Reads {
		return s
	}
	var reads []calcfield.WindowRead
	if json.Unmarshal([]byte(r.Reads), &reads) != nil {
		reads = nil // not EncodeReads' text: no window, so every read is a missing input
	}
	s := &deriveSpec{source: r.Reads, windows: calcfield.NewWindows(reads)}
	e.deriveSpecs[r.ID] = s
	return s
}

// deriveState is one series' windows.
type deriveState struct {
	reads   string // the Rule.Reads the windows were built for
	final   time.Time
	windows []calcfield.WindowState
}

// applyDerive holds one sample until its instant is final, or refuses it as late.
func (e *Engine) applyDerive(ev Event) {
	if ev.Derive == nil {
		return
	}
	st := e.derive[ev.Key]
	if (st != nil && !ev.Time.After(st.final)) || ev.Time.Before(e.wm.now.Add(-deriveRetention)) {
		e.lateSamples++
		return
	}
	if run := e.pending[ev.Key]; run != nil {
		for i := len(run.samples) - 1; i >= 0 && !run.samples[i].t.Before(ev.Time); i-- {
			if run.samples[i].t.Equal(ev.Time) {
				run.samples[i].derive = run.samples[i].derive.merged(ev.Derive)
				return
			}
		}
	}
	e.insertPending(ev.Key, pendingSample{t: ev.Time, derive: ev.Derive})
}

// merged is s with the readings of another message at the same instant. Both are left as they are.
func (s *DeriveSample) merged(o *DeriveSample) *DeriveSample {
	out := &DeriveSample{Readings: slices.Clone(s.Readings), Origin: s.Origin}
	for _, r := range o.Readings {
		if _, dup := s.Reading(r.Key); !dup {
			out.Readings = append(out.Readings, r)
		}
	}
	return out
}

// Reading is the value the sample carries for a metric.
func (s *DeriveSample) Reading(key string) (string, bool) {
	for _, r := range s.Readings {
		if r.Key == key {
			return r.Value, true
		}
	}
	return "", false
}

// finalizeDerive adds a final sample to the series' windows and emits it with what they now hold.
func (e *Engine) finalizeDerive(key SeriesKey, r Rule, s pendingSample) {
	if s.derive == nil {
		return
	}
	windows := e.deriveSpec(r).windows
	st := e.derive[key]
	if st == nil || st.reads != r.Reads {
		st = &deriveState{reads: r.Reads, windows: windows.New()}
		e.derive[key] = st
	}
	st.final = s.t
	windows.Add(st.windows, s.t, s.derive.Reading)
	res := &DeriveResult{DeriveSample: *s.derive, Windows: windows.Values(st.windows, s.t)}
	e.out = append(e.out, e.stamp(Detection{RuleID: r.ID, Series: key.Series, Kind: Derive, At: s.t, Derive: res}))
}

// pruneDerive drops the series no reading can reach any more.
func (e *Engine) pruneDerive() {
	oldest := e.wm.now.Add(-deriveRetention)
	for k, st := range e.derive {
		if st.final.Before(oldest) {
			delete(e.derive, k)
		}
	}
}

// snapDerive persists one series' windows.
type snapDerive struct {
	Rule    string                  `json:"rule"`
	Series  string                  `json:"series"`
	Reads   string                  `json:"reads"`
	Final   time.Time               `json:"final"`
	Windows []calcfield.WindowState `json:"windows"`
}

func (e *Engine) snapshotDerive() []snapDerive {
	e.pruneDerive()
	var out []snapDerive
	for k, st := range e.derive {
		out = append(out, snapDerive{Rule: k.Rule, Series: k.Series, Reads: st.reads, Final: st.final, Windows: st.windows})
	}
	sortByRuleSeries(out, func(i int) (string, string) { return out[i].Rule, out[i].Series })
	return out
}

func (e *Engine) restoreDerive(in []snapDerive) {
	for _, s := range in {
		e.derive[SeriesKey{Rule: s.Rule, Series: s.Series}] = &deriveState{reads: s.Reads, final: s.Final, windows: s.Windows}
	}
}
