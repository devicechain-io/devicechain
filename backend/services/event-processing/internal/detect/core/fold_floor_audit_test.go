// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"fmt"
	"math/rand"
	"os"
	"strconv"
	"testing"
	"time"
)

// The fold-floor audit: the differential that justified re-recording the timers/windows golden
// when latch began to refuse a raise strictly older than the series' last fall (and to stamp one
// at its instant past it) at any age, instead of only while the fall's memo is held.
//
// The property is the one the floor exists for: after every step, a series' latch and the alarm
// fold of the edges it emitted (foldEdges, which mirrors device-management's contributor fold)
// agree. Raised means the fold is active; not raised means it is not. A latch raised over a
// cleared alarm absorbs every later breach, which is a missed alarm.
//
// It requires, over the golden's own streams and its historical continuations:
//
//   - the current engine never disagrees, and emits the golden's detection count;
//   - the engine without the floor (floorlessEngine) DOES disagree somewhere: without that the
//     streams do not exercise the floor and a pass proves nothing;
//   - the two streams differ only on series where the floorless engine disagreed: every other
//     series' edges are identical, so the floor changed nothing it was not there to change.
//
// The default size is a few seeds; FOLD_FLOOR_AUDIT_SEEDS=64 runs every golden seed.

const foldFloorAuditEnv = "FOLD_FLOOR_AUDIT_SEEDS"

func floorlessEngine(e *Engine) *Engine {
	e.noFallFloor = true
	return e
}

// foldAgreementRun feeds msgs[from:] into e as auditRun does and returns every detection, per
// series, and the series on which the latch and the fold disagreed after some step, or that
// emitted a raise the fold ignores (a disagreement that the same step's later edges can hide).
func foldAgreementRun(e *Engine, msgs []diffMsg, from int) (all []Detection, disagreed map[SeriesKey]bool) {
	per := map[SeriesKey][]Detection{}
	disagreed = map[SeriesKey]bool{}
	// A restored engine starts with what its checkpoint says the fold already holds: its last
	// falls, and its latches raised after them. (A latch at or before its fall is recovered by
	// the restore, which emits what the fold needs; the first check sees it.)
	for k, at := range e.lastFall {
		per[k] = []Detection{{RuleID: k.Rule, Series: k.Series, Edge: EdgeResolved, At: at}}
	}
	for k, at := range e.raised {
		per[k] = append(per[k], Detection{RuleID: k.Rule, Series: k.Series, At: at})
	}
	check := func(ds []Detection) {
		all = append(all, ds...)
		for _, d := range ds {
			k := SeriesKey{Rule: d.RuleID, Series: d.Series}
			if d.Edge == EdgeRaised && !foldApplies(per[k], d) {
				disagreed[k] = true // a raise the fold ignores: the latch was raised over a cleared alarm
			}
			per[k] = append(per[k], d)
		}
		for k, edges := range per {
			_, raised := e.raised[k]
			if raised != foldEdges(edges) {
				disagreed[k] = true
			}
		}
		for k := range e.raised {
			if _, seen := per[k]; !seen {
				disagreed[k] = true // latched with no edge emitted at all
			}
		}
	}
	for i := from; i < len(msgs); i++ {
		m := msgs[i]
		if !m.adv.IsZero() {
			e.Advance(m.adv)
		} else {
			e.ProcessReceived(m.seq, m.t, Receipt{}, m.evs)
		}
		check(e.Drain())
	}
	e.Advance(base.Add(24 * time.Hour))
	check(e.Drain())
	return all, disagreed
}

// foldApplies reports whether the fold, holding edges, would apply the raise d (foldEdges' rules:
// an edge strictly older than the stored decision is ignored, and a resolve wins an equal one).
func foldApplies(edges []Detection, d Detection) bool {
	var ts time.Time
	active, seen := false, false
	for _, x := range edges {
		if seen && ts.After(x.At) {
			continue
		}
		if x.Edge == EdgeRaised && seen && ts.Equal(x.At) && !active {
			continue
		}
		ts, active, seen = x.At, x.Edge == EdgeRaised, true
	}
	return !seen || !(ts.After(d.At) || (ts.Equal(d.At) && !active))
}

func bySeries(ds []Detection) map[SeriesKey][]Detection {
	out := map[SeriesKey][]Detection{}
	for _, d := range ds {
		k := SeriesKey{Rule: d.RuleID, Series: d.Series}
		out[k] = append(out[k], d)
	}
	return out
}

func sameEdges(a, b []Detection) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		x, y := a[i], b[i]
		if x.Edge != y.Edge || !x.At.Equal(y.At) || x.Kind != y.Kind || x.Value != y.Value || x.HasValue != y.HasValue {
			return false
		}
	}
	return true
}

// auditFloor runs one stream through both engines and returns how many series the floorless
// engine left raised over a cleared alarm.
func auditFloor(t *testing.T, label string, run func(floorless bool) ([]Detection, map[SeriesKey]bool)) (dets, defects int) {
	t.Helper()
	cur, curBad := run(false)
	old, oldBad := run(true)
	for k := range curBad {
		t.Fatalf("%s: the current engine's latch and the alarm fold disagree on %s/%s", label, k.Rule, k.Series)
	}
	curBy, oldBy := bySeries(cur), bySeries(old)
	for k := range curBy {
		if _, ok := oldBy[k]; !ok {
			oldBy[k] = nil
		}
	}
	for k, o := range oldBy {
		if !oldBad[k] && !sameEdges(o, curBy[k]) {
			t.Fatalf("%s: %s/%s changed although the floorless engine never disagreed on it", label, k.Rule, k.Series)
		}
	}
	return len(cur), len(oldBad)
}

func TestFoldFloorGoldenAudit(t *testing.T) {
	seeds := sameInstantAuditDefaultSeeds
	if v := os.Getenv(foldFloorAuditEnv); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > goldenSeeds {
			t.Fatalf("%s=%q: want a seed count in 1..%d", foldFloorAuditEnv, v, goldenSeeds)
		}
		seeds = n
	}
	d := loadGolden(t)
	defects := 0
	for s := 0; s < seeds; s++ {
		rng := rand.New(rand.NewSource(int64(s)))
		rules := diffRules(rng)
		msgs := diffMessages(rng, rules)
		dets, n := auditFloor(t, fmt.Sprintf("seed %d", s), func(floorless bool) ([]Detection, map[SeriesKey]bool) {
			e := NewEngine(rules, goldenLateness)
			if floorless {
				e = floorlessEngine(e)
			}
			return foldAgreementRun(e, msgs, 0)
		})
		if want := d.Seeds[s].Dets; dets != want {
			t.Fatalf("seed %d: %d detections, the golden records %d", s, dets, want)
		}
		defects += n
		if g := d.Seeds[s]; g.MidSnap != "" {
			snap := ungz(t, g.MidSnap)
			_, n := auditFloor(t, fmt.Sprintf("seed %d historical continuation", s), func(floorless bool) ([]Detection, map[SeriesKey]bool) {
				e, err := Restore(rules, goldenLateness, snap)
				if err != nil {
					t.Fatalf("seed %d: restore historical snapshot: %v", s, err)
				}
				if floorless {
					e = floorlessEngine(e)
				}
				return foldAgreementRun(e, msgs, g.Mid)
			})
			defects += n
		}
	}
	if defects == 0 {
		t.Fatalf("over %d seeds the floorless engine never latched over a cleared alarm: the streams no longer exercise the floor", seeds)
	}
	t.Logf("%d seeds: %d series the floorless engine left raised over a cleared alarm; none in the current engine", seeds, defects)
}

// The audit's own negative control: a stream in which one series is latched raised over a
// cleared alarm must be reported as a disagreement.
func TestFoldAgreementRunSeesALatchOverAClearedAlarm(t *testing.T) {
	r := Rule{ID: "r", Kind: DeltaRate, Op: GT, Thresh: 1}
	e := NewEngine([]Rule{r}, 0)
	key := SeriesKey{Rule: "r", Series: "d"}
	e.raised[key] = at(1)
	e.out = append(e.out, Detection{RuleID: "r", Series: "d", Kind: DeltaRate, Edge: EdgeResolved, At: at(2)}, Detection{RuleID: "r", Series: "d", Kind: DeltaRate, At: at(1)})
	_, bad := foldAgreementRun(e, nil, 0)
	if !bad[key] {
		t.Fatal("a latch raised over a cleared alarm must be reported")
	}
}
