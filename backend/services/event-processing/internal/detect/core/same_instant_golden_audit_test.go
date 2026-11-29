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

// The same-instant audit: the differential that justified re-recording the timers/windows
// golden when a fresh raise at the instant of a fall began to be stamped one microsecond past
// it. It runs the engine as it stood before that fix (noSameInstantBump) beside the current one
// over the golden's own generated streams, and requires every difference between the two
// detection streams to be one of exactly two kinds:
//
//   - MOVED: a Raised the old engine stamped at T, now stamped at F+1µs, where the series' last
//     detection is a Resolved at F and T is not after F. (A raise older than the fall's decision
//     is stale and keeps its own time in both engines, so it shows up as no difference.)
//   - CLAMPED: a Resolved now stamped later than before, at exactly the stamp of the series'
//     last detection, which is a MOVED raise. The fall was decided before the bumped stamp and
//     clamped up to it, as every fall is clamped up to its raise.
//
// Everything else (count, order, rule, series, kind, edge, value) must be identical. It also
// requires the defect to be visible in the old stream (a Raised at the very instant of the
// series' preceding Resolved) and absent from the current one: without the first, the audit
// would pass over streams that never exercise the fix.
//
// The default size is a few seeds so it stays cheap in CI. SAME_INSTANT_AUDIT_SEEDS=64 runs
// every golden seed: the 284,452 detections the golden records, plus the historical
// continuations. At any size each seed's detection count must equal the golden's.

const (
	sameInstantAuditEnv          = "SAME_INSTANT_AUDIT_SEEDS"
	sameInstantAuditDefaultSeeds = 6
)

func sameInstantAuditSeeds(t *testing.T) int {
	t.Helper()
	v := os.Getenv(sameInstantAuditEnv)
	if v == "" {
		return sameInstantAuditDefaultSeeds
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > goldenSeeds {
		t.Fatalf("%s=%q: want a seed count in 1..%d", sameInstantAuditEnv, v, goldenSeeds)
	}
	return n
}

// auditRun feeds msgs[from:] into e, exactly as diffRun does, and returns every drained
// detection in order.
func auditRun(e *Engine, msgs []diffMsg, from int) []Detection {
	var out []Detection
	for i := from; i < len(msgs); i++ {
		m := msgs[i]
		if !m.adv.IsZero() {
			e.Advance(m.adv)
		} else {
			e.ProcessReceived(m.seq, m.t, Receipt{}, m.evs)
		}
		out = append(out, e.Drain()...)
	}
	e.Advance(base.Add(24 * time.Hour))
	return append(out, e.Drain()...)
}

func legacyEngine(e *Engine) *Engine {
	e.noSameInstantBump = true
	return e
}

type sameInstantTally struct {
	dets, moved, clamped int
	movedByKind          map[RuleKind]int
	oldPairs             int // Raised@F right after Resolved@F in the old stream: the defect
}

func (a *sameInstantTally) add(b sameInstantTally) {
	a.dets += b.dets
	a.moved += b.moved
	a.clamped += b.clamped
	a.oldPairs += b.oldPairs
	if a.movedByKind == nil {
		a.movedByKind = map[RuleKind]int{}
	}
	for k, n := range b.movedByKind {
		a.movedByKind[k] += n
	}
}

// equalInstantPairs counts, per series, a Raised stamped at the very instant of the
// Resolved immediately before it: the shape the alarm fold orders wrongly.
func equalInstantPairs(ds []Detection) int {
	last := map[SeriesKey]Detection{}
	n := 0
	for _, d := range ds {
		key := SeriesKey{Rule: d.RuleID, Series: d.Series}
		if prev, ok := last[key]; ok && prev.Edge == EdgeResolved && d.Edge == EdgeRaised && d.At.Equal(prev.At) {
			n++
		}
		last[key] = d
	}
	return n
}

// classifySameInstant compares the old and current detection streams and returns the tally,
// or an error naming the first difference that is neither MOVED nor CLAMPED.
func classifySameInstant(old, cur []Detection) (sameInstantTally, error) {
	tally := sameInstantTally{dets: len(cur), movedByKind: map[RuleKind]int{}, oldPairs: equalInstantPairs(old)}
	if len(old) != len(cur) {
		return tally, fmt.Errorf("old engine emitted %d detections, current %d", len(old), len(cur))
	}
	type lastDet struct {
		d     Detection
		moved bool
	}
	last := map[SeriesKey]lastDet{} // the current stream's previous detection per series
	for i := range cur {
		o, c := old[i], cur[i]
		key := SeriesKey{Rule: c.RuleID, Series: c.Series}
		if o.RuleID != c.RuleID || o.Series != c.Series || o.Kind != c.Kind || o.Edge != c.Edge ||
			mathFloat(o.Value) != mathFloat(c.Value) || o.HasValue != c.HasValue {
			return tally, fmt.Errorf("detection %d differs beyond its stamp:\n old %+v\n cur %+v", i, o, c)
		}
		prev, hasPrev := last[key]
		moved := false
		if !o.At.Equal(c.At) {
			switch c.Edge {
			case EdgeRaised:
				if !hasPrev || prev.d.Edge != EdgeResolved {
					return tally, fmt.Errorf("detection %d: raise moved %v -> %v without a preceding resolve:\n cur %+v", i, o.At, c.At, c)
				}
				f := prev.d.At
				if !c.At.Equal(f.Add(time.Microsecond)) || o.At.After(f) {
					return tally, fmt.Errorf("detection %d: raise moved %v -> %v, want an old stamp not after the fall %v and a new one at the fall + 1µs:\n cur %+v", i, o.At, c.At, f, c)
				}
				moved = true
				tally.moved++
				tally.movedByKind[c.Kind]++
			case EdgeResolved:
				if !hasPrev || !prev.moved || !c.At.Equal(prev.d.At) || !c.At.After(o.At) {
					return tally, fmt.Errorf("detection %d: resolve moved %v -> %v, want a clamp up to a moved raise (previous %+v):\n cur %+v", i, o.At, c.At, prev.d, c)
				}
				tally.clamped++
			default:
				return tally, fmt.Errorf("detection %d: unknown edge %v", i, c.Edge)
			}
		}
		last[key] = lastDet{d: c, moved: moved}
	}
	if n := equalInstantPairs(cur); n != 0 {
		return tally, fmt.Errorf("current engine still emits %d raises at the instant of the preceding resolve", n)
	}
	return tally, nil
}

func auditStream(t *testing.T, label string, run func(legacy bool) []Detection) sameInstantTally {
	t.Helper()
	tally, err := classifySameInstant(run(true), run(false))
	if err != nil {
		t.Fatalf("%s: %v", label, err)
	}
	return tally
}

func TestSameInstantGoldenAudit(t *testing.T) {
	seeds := sameInstantAuditSeeds(t)
	d := loadGolden(t)
	var total sameInstantTally
	for s := 0; s < seeds; s++ {
		rng := rand.New(rand.NewSource(int64(s)))
		rules := diffRules(rng)
		msgs := diffMessages(rng, rules)
		// The current side runs without the fall floor (floorlessEngine), so this audit isolates the
		// same-instant stamp; fold_floor_audit_test.go audits the floor against the golden itself.
		tally := auditStream(t, fmt.Sprintf("seed %d", s), func(legacy bool) []Detection {
			e := floorlessEngine(NewEngine(rules, goldenLateness))
			if legacy {
				e = legacyEngine(e)
			}
			return auditRun(e, msgs, 0)
		})
		total.add(tally)

		// The historical continuations: an older engine's literal mid-run snapshot, restored
		// into both engines and run to the end.
		if g := d.Seeds[s]; g.MidSnap != "" {
			snap := ungz(t, g.MidSnap)
			total.add(auditStream(t, fmt.Sprintf("seed %d historical continuation", s), func(legacy bool) []Detection {
				e, err := Restore(rules, goldenLateness, snap)
				if err != nil {
					t.Fatalf("seed %d: restore historical snapshot: %v", s, err)
				}
				e = floorlessEngine(e)
				if legacy {
					e = legacyEngine(e)
				}
				return auditRun(e, msgs, g.Mid)
			}))
		}
	}
	// Negative control: the old engine's streams must show the defect and the audit must see it
	// corrected, or a passing audit proves nothing.
	if total.oldPairs == 0 || total.moved == 0 || total.clamped == 0 {
		t.Fatalf("the streams no longer exercise the fix: %d old equal-instant pairs, %d moved raises, %d clamped resolves",
			total.oldPairs, total.moved, total.clamped)
	}
	if total.moved < total.oldPairs {
		t.Fatalf("%d old equal-instant pairs but only %d raises moved", total.oldPairs, total.moved)
	}
	t.Logf("%d seeds: %d detections, %d raises moved (%d DeltaRate, %d SlidingAgg), %d resolves clamped, %d old equal-instant pairs",
		seeds, total.dets, total.moved, total.movedByKind[DeltaRate], total.movedByKind[SlidingAgg], total.clamped, total.oldPairs)
}

// The classifier itself: each kind of difference it must allow, and each it must refuse.
func TestClassifySameInstant(t *testing.T) {
	st := func(sec, us int) time.Time { return at(sec).Add(time.Duration(us) * time.Microsecond) }
	raise := func(t time.Time) Detection {
		return Detection{RuleID: "r", Series: "d", Kind: DeltaRate, Edge: EdgeRaised, At: t, Value: 1, HasValue: true}
	}
	fall := func(t time.Time) Detection {
		return Detection{RuleID: "r", Series: "d", Kind: DeltaRate, Edge: EdgeResolved, At: t}
	}
	old := []Detection{raise(st(1, 0)), fall(st(2, 0)), raise(st(2, 0)), fall(st(2, 0))}
	cur := []Detection{raise(st(1, 0)), fall(st(2, 0)), raise(st(2, 1)), fall(st(2, 1))}
	tally, err := classifySameInstant(old, cur)
	if err != nil || tally.moved != 1 || tally.clamped != 1 || tally.oldPairs != 1 {
		t.Fatalf("moved + clamped must classify: %+v %v", tally, err)
	}
	if _, err := classifySameInstant(old, old); err == nil {
		t.Fatal("a current stream that still carries an equal-instant pair must fail")
	}
	for name, bad := range map[string][]Detection{
		"raise moved by 2µs":         {raise(st(1, 0)), fall(st(2, 0)), raise(st(2, 2)), fall(st(2, 2))},
		"first raise moved":          {raise(st(1, 1)), fall(st(2, 0)), raise(st(2, 1)), fall(st(2, 1))},
		"resolve moved without bump": {raise(st(1, 0)), fall(st(2, 1)), raise(st(2, 2)), fall(st(2, 2))},
		"resolve past the raise":     {raise(st(1, 0)), fall(st(2, 0)), raise(st(2, 1)), fall(st(2, 3))},
		"value changed":              {raise(st(1, 0)), fall(st(2, 0)), {RuleID: "r", Series: "d", Kind: DeltaRate, Edge: EdgeRaised, At: st(2, 1), Value: 2, HasValue: true}, fall(st(2, 1))},
		"detection dropped":          {raise(st(1, 0)), fall(st(2, 0)), raise(st(2, 1))},
	} {
		if _, err := classifySameInstant(old, bad); err == nil {
			t.Errorf("%s: must not classify", name)
		}
	}
	// A raise older than the fall moved past it is a MOVE only while the old stamp is not after
	// the fall.
	late := []Detection{raise(st(1, 0)), fall(st(2, 0)), raise(st(3, 0)), fall(st(3, 0))}
	if _, err := classifySameInstant(late, cur); err == nil {
		t.Error("a raise the old engine stamped after the fall cannot have been moved by the bump")
	}
	// The same, with the resolve left alone so that only the raise's own bound can refuse it.
	lateAlone := []Detection{raise(st(1, 0)), fall(st(2, 0)), raise(st(2, 1)), fall(st(3, 0))}
	if _, err := classifySameInstant(late, lateAlone); err == nil {
		t.Error("a raise moved back from after the fall must be refused on its own bound")
	}
}
