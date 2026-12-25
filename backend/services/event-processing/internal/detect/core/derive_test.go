// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/calcfield"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var deriveKey = SeriesKey{Rule: "acme/p@1/w", Series: "dev"}

func deriveRule() Rule {
	return Rule{ID: deriveKey.Rule, Kind: Derive, Reads: EncodeReads([]calcfield.WindowRead{
		{Func: calcfield.WindowAvg, Window: calcfield.Window{Metric: "temp", Length: 10 * time.Minute}},
		{Func: calcfield.WindowLast, Window: calcfield.Window{Metric: "hum", Length: 10 * time.Minute}},
	})}
}

type deriveFeed struct {
	e   *Engine
	seq uint64
}

func (f *deriveFeed) send(at int, readings ...string) {
	f.seq++
	s := &DeriveSample{Origin: []byte(fmt.Sprint(f.seq))}
	for i := 0; i < len(readings); i += 2 {
		s.Readings = append(s.Readings, DeriveReading{Key: readings[i], Value: readings[i+1]})
	}
	f.e.ProcessResolved(f.seq, base.Add(time.Duration(at)*time.Second), []Event{{Key: deriveKey, Time: base.Add(time.Duration(at) * time.Second), Derive: s}})
}

// lines renders detections as "second: avg(temp) last(hum)".
func deriveLines(ds []Detection) []string {
	var out []string
	for _, d := range ds {
		l := fmt.Sprintf("%d:", int(d.At.Sub(base).Seconds()))
		for _, w := range d.Derive.Windows {
			if w == nil {
				l += " -"
			} else {
				l += fmt.Sprintf(" %g", *w)
			}
		}
		out = append(out, l)
	}
	return out
}

func TestDeriveDoesNotDependOnArrivalOrderWithinTheLatenessBudget(t *testing.T) {
	run := func(order []int) []string {
		f := &deriveFeed{e: NewEngine([]Rule{deriveRule()}, 5*time.Second)}
		for _, at := range order {
			if at == 3 {
				f.send(at, "hum", "50")
			} else {
				f.send(at, "temp", fmt.Sprint(at*10))
			}
		}
		f.e.Advance(base.Add(time.Minute))
		assert.Zero(t, f.e.DrainLateSamples())
		return deriveLines(f.e.Drain())
	}
	want := []string{"1: 10 -", "2: 15 -", "3: 15 50", "4: 23.333333333333332 50"}
	assert.Equal(t, want, run([]int{1, 2, 3, 4}))
	assert.Equal(t, want, run([]int{3, 1, 4, 2}))
}

func TestDeriveMergesOneInstantAndRefusesWhatIsAlreadyDecided(t *testing.T) {
	f := &deriveFeed{e: NewEngine([]Rule{deriveRule()}, 0)}
	f.send(1, "temp", "10")
	f.send(1, "hum", "50")
	f.send(1, "temp", "99") // a second value for the same metric and instant: the first stands
	f.send(2, "temp", "20")
	assert.Equal(t, []string{"1: 10 50"}, deriveLines(f.e.Drain()))
	f.send(1, "temp", "1000") // decided
	assert.EqualValues(t, 1, f.e.DrainLateSamples())
	f.send(3, "temp", "junk")
	f.send(100000, "temp", "1")
	assert.Equal(t, []string{"2: 15 50", "3: 15 50"}, deriveLines(f.e.Drain()))
	f.send(100000-90000, "temp", "1") // more than a day behind
	assert.EqualValues(t, 1, f.e.DrainLateSamples())
}

func TestDeriveResumesFromASnapshotAndForgetsASilentSeries(t *testing.T) {
	a := &deriveFeed{e: NewEngine([]Rule{deriveRule()}, 5*time.Second)}
	for at := 0; at < 40; at += 2 {
		a.send(at, "temp", fmt.Sprint(at))
	}
	a.e.Drain()
	raw, err := a.e.Snapshot()
	require.NoError(t, err)
	restored, err := Restore([]Rule{deriveRule()}, 5*time.Second, raw)
	require.NoError(t, err)
	b := &deriveFeed{e: restored, seq: a.seq}
	for at := 41; at < 80; at += 3 {
		a.send(at, "temp", "7", "hum", "1")
		b.send(at, "temp", "7", "hum", "1")
	}
	got := a.e.Drain()
	require.NotEmpty(t, got)
	assert.Equal(t, got, b.e.Drain())

	assert.Positive(t, a.e.RetainedSampleCounts()[deriveKey.Rule])
	a.e.Advance(base.Add(26 * time.Hour))
	a.e.Drain()
	assert.Zero(t, a.e.LiveKeyCounts()[deriveKey.Rule])
	assert.Empty(t, a.e.SeriesKeys())
	b.e.RemoveRule(deriveKey.Rule)
	assert.Empty(t, b.e.SeriesKeys())
}
