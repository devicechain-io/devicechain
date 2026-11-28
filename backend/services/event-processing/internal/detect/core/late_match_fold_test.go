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

// Negative control for the refusal: once the fall's memo has expired (the frontier more than
// the horizon past the frontier at which it fell) the engine no longer knows the fall, and a
// match stamped before it is applied as before. This pins that the refusal reads the memo and
// nothing wider.
func TestThresholdLateMatchAfterMemoExpiry(t *testing.T) {
	key := SeriesKey{Rule: "r", Series: "d"}
	e := NewEngine([]Rule{thresholdRule}, 0)
	evs := []Event{thrEv("d", 1, true, 1), thrEv("d", 3, false, 0)}
	feedArrivals(e, evs, []int{0, 1}, 0)
	other := Event{Key: SeriesKey{Rule: "r", Series: "o"}, Time: at(3).Add(thresholdCursorHorizon + time.Second)}
	e.ProcessResolved(3, other.Time, []Event{other})
	e.Drain()
	if _, ok := e.fell[key]; !ok {
		t.Fatal("setup: pruning is lazy, so the memo must still be held until the key is touched")
	}
	ev := thrEv("d", 2, true, 2)
	e.ProcessReceived(4, ev.Time, promptReceipt(ev.Time), []Event{ev})
	if got := edges(e.Drain()); got != "Raised@2=2" {
		t.Fatalf("with the memo expired a prompt match is applied as before, got %q", got)
	}
}
