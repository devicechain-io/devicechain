// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package comparison

import (
	"math"
	"slices"
	"testing"
	"time"
)

func reports(r Reading) []Sample {
	var rows []Sample
	for i := range 96 {
		at := r.Window.Start.Add(time.Duration(i) * IntervalLength)
		rows = append(rows,
			Sample{r.Identity, at, "outcome", metric.Name, metric.Unit, 100},
			Sample{r.Identity, at, "load", metric.LoadMetric, metric.LoadUnit, 100})
	}
	return rows
}

func TestEqualDeviceWeight(t *testing.T) {
	p, e, after := trial(t, 20, metric)
	for i, pair := range p.Pairs() {
		for _, d := range []Device{pair.Treated, pair.Control} {
			r := after[d.Token].Reading
			rows := reports(r)
			if d == pair.Treated && i == 0 {
				// One bad device sends 100 times as many reports. Its
				// earlier values cannot dilute the final one in each slot.
				for j := range 96 {
					for k := 1; k < 100; k++ {
						s := rows[2*j]
						s.At = s.At.Add(time.Duration(k) * time.Second)
						s.Value = 106
						if k < 99 {
							s.Value = 0
						}
						rows = append(rows, s, rows[2*j+1])
					}
				}
			}
			after[d.Token] = r.Reduce(metric, rows)
		}
	}
	got := p.Decide(e, after)
	fast := p.pairs[0].Treated.Token
	if got.Verdict != MayBeReviewed || got.Worse != 1 || !slices.Equal(got.WorseTokens, []string{fast}) ||
		after[fast].Value != 106 || after[fast].Load != 100 {
		t.Fatalf("one worse pair, got %+v, fast device %+v", got, after[fast])
	}
}

func TestLastFiniteInAnyOrder(t *testing.T) {
	r := roster(1)[0].Before
	rows := reports(r)
	// The first interval contributes 196. The other 95 contribute 100 each.
	last := rows[0]
	last.At = r.Window.Start.Add(IntervalLength - time.Nanosecond)
	last.PayloadID, last.Value = "z", 196
	other := last
	other.PayloadID, other.Value = "a", 9000
	rows = append(rows, last, other, last)
	for _, value := range []float64{math.Inf(1), math.Inf(-1), math.NaN()} {
		s := rows[2]
		s.At, s.Value = s.At.Add(time.Second), value
		rows = append(rows, s)
	}
	end := rows[0]
	end.At, end.Value = r.Window.End(), 9000
	rows = append(rows, end)
	for range 2 {
		o := r.Reduce(metric, rows)
		if !o.Verified || o.Value != 101 || o.Load != 100 {
			t.Fatalf("expected 101 and 100, got %+v", o)
		}
		slices.Reverse(rows)
	}
	last.Value++
	if r.Reduce(metric, append(rows, last)).Verified {
		t.Fatal("conflicting values for the winning row")
	}
}

func TestNoStaleCarry(t *testing.T) {
	r := roster(1)[0].Before
	rows := reports(r)
	rows[0].At = r.Window.Start.Add(-time.Nanosecond)
	rows[0].Value = 9500
	if o := r.Reduce(metric, rows); !o.Verified || o.Value != 100 {
		t.Fatalf("pre-window report influenced mean: %+v", o)
	}
	rows[2].At = rows[0].At
	if o := r.Reduce(metric, rows); o.Verified || !o.Incomplete {
		t.Fatalf("pre-window report hid consecutive gaps: %+v", o)
	}
}

func TestIntervalCoverage(t *testing.T) {
	r := roster(1)[0].Before
	for _, tc := range []struct {
		gaps []int
		ok   bool
	}{
		{[]int{0, 2, 4, 94}, true},
		{[]int{1, 3, 5}, true},
		{[]int{0, 2, 4, 6, 94}, false},
		{[]int{21, 22}, false},
		{[]int{95}, false},
	} {
		for stream := range 2 {
			rows := reports(r)
			for _, gap := range tc.gaps {
				rows[2*gap+stream].Value = math.NaN()
			}
			o := r.Reduce(metric, rows)
			if o.Verified != tc.ok || o.Incomplete == tc.ok || o.Silent ||
				(tc.ok && (o.Value != 100 || o.Load != 100)) {
				t.Errorf("series %d gaps %v: %+v", stream, tc.gaps, o)
			}
		}
	}
}

func TestWindowEvidence(t *testing.T) {
	r := roster(1)[0].Before
	early := r
	early.SealedAt = r.Window.SealAfter().Add(-time.Nanosecond)
	if early.Reduce(metric, reports(r)).Verified || early.Reduce(metric, nil).Silent {
		t.Fatal("premature seal")
	}
	for _, edit := range []func(*Sample){
		func(s *Sample) { s.Identity.UnitGeneration++ },
		func(s *Sample) { s.Identity.Tenant.ID = "other fixture" },
		func(s *Sample) { s.Unit = "other unit" },
		func(s *Sample) { s.Name = "other metric" },
		func(s *Sample) { s.PayloadID = "" },
	} {
		rows := reports(r)
		edit(&rows[0])
		if o := r.Reduce(metric, rows); o.Verified || o.Silent {
			t.Fatalf("accepted %+v", rows[0])
		}
	}
	for _, v := range []float64{1.5, -1.5, math.MaxFloat64} {
		rows := reports(r)
		for i := range rows {
			if rows[i].Name == metric.Name {
				rows[i].Value = v
			}
		}
		o := r.Reduce(metric, rows)
		if v == math.MaxFloat64 {
			if o.Verified {
				t.Fatal("overflow accepted")
			}
		} else if !o.Verified || o.Value != int64(math.Round(v)) {
			t.Fatalf("rounding %v: %+v", v, o)
		}
	}
}

func TestSealedSilenceAndGaps(t *testing.T) {
	p, e, after := trial(t, 20, metric)
	a, b := p.pairs[0].Treated.Token, p.pairs[0].Control.Token
	r := after[a].Reading
	unproven := r
	unproven.Verified = false
	if o := unproven.Reduce(metric, nil); o.Silent || o.Verified {
		t.Fatalf("unproven absence: %+v", o)
	}
	stale := reports(r)[0]
	stale.At = r.Window.Start.Add(-time.Second)
	after[a] = r.Reduce(metric, []Sample{stale})
	after[b] = after[b].Reading.Reduce(metric, nil)
	got := p.Decide(e, after)
	if got.Verdict != CannotTell || got.Worse != 1 || got.Pairs != 20 || got.Interval95 != nil ||
		got.MissingTreated != 1 || got.MissingControl != 1 || len(got.Reasons) != 2 ||
		!slices.Equal(got.WorseTokens, []string{a}) {
		t.Fatalf("both silent: %+v", got)
	}
	after[a] = r.Reduce(metric, reports(r)[:2])
	delete(after, b)
	got = p.Decide(e, after)
	if got.Verdict != CannotTell || got.Worse != 0 || got.MissingTreated != 1 || got.MissingControl != 1 ||
		len(got.Reasons) != 2 || got.Interval95 != nil {
		t.Fatalf("partial treated and missing control: %+v", got)
	}
}
