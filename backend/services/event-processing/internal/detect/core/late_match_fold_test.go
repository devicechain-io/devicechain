// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"fmt"
	"testing"
	"time"
)

// foldEdges folds a rule's edges the way the alarm contributor fold does (device-management
// model/alarm_contributor.go apply): an edge strictly older than the stored decision is
// ignored, a resolve wins an equal-time raise, and otherwise the edge sets the level. It
// returns whether the alarm ends active.
func foldEdges(ds []Detection) bool {
	var ts time.Time
	active, seen := false, false
	for _, d := range ds {
		if seen && ts.After(d.At) {
			continue
		}
		raised := d.Edge == EdgeRaised
		if raised && seen && ts.Equal(d.At) && !active {
			continue
		}
		ts, active, seen = d.At, raised, true
	}
	return active
}

// An in-budget match strictly older than the fall it follows (non-match@3 cleared, then
// match@2 arrives inside the lateness budget) used to latch the rule raised while the alarm
// fold, which ignores an edge older than the stored resolve, kept the alarm CLEARED. Every
// later breach was then absorbed by the latch, so the device was out of range with no alarm
// until a non-match came. The late match is now refused and counted late, so the rule state
// and the fold agree and the next breach raises.
func TestThresholdLateMatchOlderThanFallDoesNotLatch(t *testing.T) {
	key := SeriesKey{Rule: "r", Series: "d"}
	for _, restart := range []bool{false, true} {
		t.Run(fmt.Sprintf("restart=%v", restart), func(t *testing.T) {
			e := NewEngine([]Rule{thresholdRule}, 5*time.Second)
			evs := []Event{thrEv("d", 1, true, 1), thrEv("d", 3, false, 0), thrEv("d", 2, true, 2), thrEv("d", 5, true, 5)}
			all := feedArrivals(e, evs, []int{0, 1}, 0)
			if restart {
				data, err := e.Snapshot()
				if err != nil {
					t.Fatal(err)
				}
				if e, err = Restore([]Rule{thresholdRule}, 5*time.Second, data); err != nil {
					t.Fatal(err)
				}
			}
			late := feedArrivals(e, evs, []int{2}, 2)
			if len(late) != 0 {
				t.Fatalf("a match older than the fall must emit nothing, got %s", edges(late))
			}
			if _, ok := e.raised[key]; ok {
				t.Fatal("a match older than the fall must not latch the rule raised")
			}
			if n := e.DrainLateSamples(); n != 1 {
				t.Fatalf("the refused match must be counted late, counted %d", n)
			}
			all = append(all, late...)
			if foldEdges(all) {
				t.Fatalf("setup: the fold must hold the alarm cleared after the fall: %s", edges(all))
			}
			next := feedArrivals(e, evs, []int{3}, 3)
			if got := edges(next); got != "Raised@5=5" {
				t.Fatalf("the next breach must raise, got %q", got)
			}
			all = append(all, next...)
			if !foldEdges(all) {
				t.Fatalf("the fold must end active after the next breach: %s", edges(all))
			}
		})
	}
}

// A clamped fall (decided at 2, emitted at the raise at 3) refuses a match strictly older than
// its DECISION, and still bumps one at the decision instant: the bound is the instant the fold
// orders against once the bump is applied, not the emitted stamp.
func TestThresholdLateMatchClampedFallBound(t *testing.T) {
	r := thresholdRule
	key := SeriesKey{Rule: "r", Series: "d"}
	for _, c := range []struct {
		name  string
		at    time.Time
		raise bool
	}{
		{"before-decision", at(2).Add(-time.Nanosecond), false},
		{"at-decision", at(2), true},
		{"after-emitted", at(3).Add(time.Nanosecond), true},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := NewEngine([]Rule{r}, 0)
			// Set the watermark first, so the fall's memo is recorded at a real frontier.
			e.ProcessResolved(1, at(0), []Event{{Seq: 1, Key: SeriesKey{Rule: "r", Series: "o"}, Time: at(0)}})
			e.emit(r, key, at(3))
			e.resolveLatched(r, key, at(2))
			fell := e.Drain()
			e.ProcessResolved(2, c.at, []Event{{Seq: 2, Key: key, Time: c.at, Match: true, Value: 1, HasValue: true}})
			got := e.Drain()
			if raised := len(got) == 1 && got[0].Edge == EdgeRaised; raised != c.raise {
				t.Fatalf("match at %v: want raise=%v, got %s", c.at, c.raise, edges(got))
			}
			if _, latched := e.raised[key]; latched != c.raise {
				t.Fatalf("match at %v: latch=%v disagrees with the emitted edges", c.at, latched)
			}
			if foldEdges(append(fell, got...)) != c.raise {
				t.Fatalf("match at %v: fold disagrees with the rule: %s", c.at, edges(append(fell, got...)))
			}
		})
	}
}

// Once the fall's memo has expired (the frontier more than the horizon past the frontier at which
// it fell) the fall's DECISION is no longer known, but the fold still holds the resolve, at any
// age. A match stamped before the fall used to be applied then: it latched Raised@2, which the
// fold ignores, and every later breach was absorbed for as long as the device stayed in breach.
// The last emitted fall (Engine.lastFall, kept with no horizon) now refuses it, and the next
// breach raises. The floorless engine is the negative control: it reproduces the silence.
func TestThresholdLateMatchAfterMemoExpiry(t *testing.T) {
	key := SeriesKey{Rule: "r", Series: "d"}
	for _, c := range []struct{ floorless, restart bool }{{false, false}, {false, true}, {true, false}} {
		floorless := c.floorless
		t.Run(fmt.Sprintf("floorless=%v/restart=%v", c.floorless, c.restart), func(t *testing.T) {
			e := NewEngine([]Rule{thresholdRule}, 0)
			if floorless {
				e = floorlessEngine(e)
			}
			evs := []Event{thrEv("d", 1, true, 1), thrEv("d", 3, false, 0)}
			all := feedArrivals(e, evs, []int{0, 1}, 0)
			late := at(3).Add(thresholdCursorHorizon + time.Second)
			other := Event{Key: SeriesKey{Rule: "r", Series: "o"}, Time: late}
			e.ProcessResolved(3, other.Time, []Event{other})
			all = append(all, e.Drain()...)
			if c.restart {
				// The checkpoint is taken after the memo expired, so only the lastFall section
				// carries the fall across the restart.
				e.pruneFell()
				data, err := e.Snapshot()
				if err != nil {
					t.Fatal(err)
				}
				if e, err = Restore([]Rule{thresholdRule}, 0, data); err != nil {
					t.Fatal(err)
				}
			} else if _, ok := e.fell[key]; !ok {
				t.Fatal("setup: pruning is lazy, so the memo must still be held until the key is touched")
			}
			ev := thrEv("d", 2, true, 2)
			e.ProcessReceived(4, ev.Time, promptReceipt(ev.Time), []Event{ev})
			old := e.Drain()
			if _, ok := e.fell[key]; ok {
				t.Fatal("setup: the memo must have expired by the time the old match is applied")
			}
			all = append(all, old...)
			breach := Event{Key: key, Time: late.Add(time.Minute), Match: true, Value: 9, HasValue: true}
			e.ProcessReceived(5, breach.Time, promptReceipt(breach.Time), []Event{breach})
			next := e.Drain()
			all = append(all, next...)
			if floorless {
				if edges(old) != "Raised@2=2" || len(next) != 0 || foldEdges(all) {
					t.Fatalf("control: the floorless engine must latch the old match and absorb the breach, leaving the alarm cleared: %s", edges(all))
				}
				return
			}
			if len(old) != 0 {
				t.Fatalf("a match older than the fall must be refused at any age, got %s", edges(old))
			}
			if len(next) != 1 || next[0].Edge != EdgeRaised || !next[0].At.Equal(breach.Time) {
				t.Fatalf("the next breach must raise, got %s", edges(next))
			}
			if !foldEdges(all) {
				t.Fatalf("the alarm must be active after the breach: %s", edges(all))
			}
		})
	}
}

// DeltaRate, in one version, with no upgrade: a non-match at 10 resolves; a matching sample at 8
// then arrives inside the lateness budget, after a match at 16 that is still held. The pair
// (2, 8) is final and qualifies, so it raised at 8: a raise the fold ignores, older than the
// resolve it holds, and the latch absorbed the qualifying pair (8, 16). It is now refused, so the
// pair at 16 raises and the alarm is active. Floorless, the engine reproduces the silence.
func TestDeltaRateLateMatchOlderThanFallDoesNotLatch(t *testing.T) {
	r := Rule{ID: "r", Kind: DeltaRate, Op: GT, Thresh: 30}
	key := SeriesKey{Rule: "r", Series: "d"}
	for _, floorless := range []bool{false, true} {
		t.Run(fmt.Sprintf("floorless=%v", floorless), func(t *testing.T) {
			e := NewEngine([]Rule{r}, 5*time.Second)
			if floorless {
				e = floorlessEngine(e)
			}
			var all []Detection
			for i, x := range []struct {
				sec   int
				match bool
				v     float64
			}{{1, true, 0}, {2, true, 100}, {10, false, 0}, {16, true, 300}, {8, true, 200}} {
				e.ProcessEvent(Event{Seq: uint64(i + 1), Key: key, Time: at(x.sec), Match: x.match, Value: x.v, HasValue: true})
				all = append(all, e.Drain()...)
			}
			e.Advance(at(30))
			all = append(all, e.Drain()...)
			_, raised := e.raised[key]
			if floorless {
				if got := edges(all); got != "Raised@2=100 Resolved@10 Raised@8=100" || !raised || foldEdges(all) {
					t.Fatalf("control: the floorless engine must latch Raised@8 over the cleared alarm, got %q raised=%v", got, raised)
				}
				return
			}
			if got := edges(all); got != "Raised@2=100 Resolved@10 Raised@16=100" {
				t.Fatalf("want the late pair refused and the pair at 16 raised, got %q", got)
			}
			if !raised || !foldEdges(all) {
				t.Fatalf("the rule and the fold must both be active: raised=%v %s", raised, edges(all))
			}
		})
	}
}
