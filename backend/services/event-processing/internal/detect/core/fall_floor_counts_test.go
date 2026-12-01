// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

// floorDetectors is every implementation of Detector the live loop can hold, with the restore
// that rebuilds each from a snapshot. The per-rule floor count has to be the same answer from all
// of them: the state-budget report reads whichever one the shard configuration picked.
var floorDetectors = []struct {
	name    string
	build   func(rules []Rule) Detector
	restore func(rules []Rule, data []byte) (Detector, error)
	shards  func(d Detector) []*Engine
}{
	{
		name:    "engine",
		build:   func(rules []Rule) Detector { return NewEngine(rules, 0) },
		restore: func(rules []Rule, data []byte) (Detector, error) { return Restore(rules, 0, data) },
		shards:  func(d Detector) []*Engine { return []*Engine{d.(*Engine)} },
	},
	{
		name:    "sharded",
		build:   func(rules []Rule) Detector { return NewSharded(4, rules, 0) },
		restore: func(rules []Rule, data []byte) (Detector, error) { return RestoreSharded(4, rules, 0, data) },
		shards:  func(d Detector) []*Engine { return d.(*Sharded).shards },
	},
	{
		name:  "concurrent",
		build: func(rules []Rule) Detector { return NewConcurrentSharded(4, rules, 0) },
		restore: func(rules []Rule, data []byte) (Detector, error) {
			return RestoreConcurrentSharded(4, rules, 0, data)
		},
		shards: func(d Detector) []*Engine { return d.(*ConcurrentSharded).s.shards },
	},
}

func closeDetector(d Detector) {
	if c, ok := d.(*ConcurrentSharded); ok {
		c.Close()
	}
}

var floorRules = []Rule{
	{ID: "acme/p@1/r1", Kind: Threshold},
	{ID: "acme/p@1/r2", Kind: Threshold},
	{ID: "globex/p@1/r1", Kind: Threshold},
}

// raiseAndClear raises and clears rule on each of devices d1..dn, and returns the next sequence.
func raiseAndClear(d Detector, seq uint64, rule string, n int) uint64 {
	for i := 1; i <= n; i++ {
		for _, match := range []bool{true, false} {
			seq++
			d.ProcessEvent(Event{Seq: seq, Key: SeriesKey{Rule: rule, Series: fmt.Sprintf("d%d", i)},
				Time: base.Add(time.Duration(seq) * time.Second), Match: match})
		}
	}
	return seq
}

// clearedFleet leaves three rules of two tenants holding 8, 3 and 5 floors, one series raised and
// never cleared (no floor), and every fall's memo expired: nothing but the floors is left for the
// cleared series.
func clearedFleet(d Detector) {
	seq := raiseAndClear(d, 0, "acme/p@1/r1", 8)
	seq = raiseAndClear(d, seq, "acme/p@1/r2", 3)
	seq = raiseAndClear(d, seq, "globex/p@1/r1", 5)
	seq++
	d.ProcessEvent(Event{Seq: seq, Key: SeriesKey{Rule: "globex/p@1/r1", Series: "still-raised"},
		Time: base.Add(time.Duration(seq) * time.Second), Match: true})
	d.Drain()
	d.Advance(base.Add(time.Hour))
	d.Drain()
}

var clearedFleetFloors = map[string]int{"acme/p@1/r1": 8, "acme/p@1/r2": 3, "globex/p@1/r1": 5}

func wantFloors(t *testing.T, d Detector, want map[string]int, when string) {
	t.Helper()
	if got := d.FallFloorCounts(); !reflect.DeepEqual(got, want) {
		t.Fatalf("%s: per-rule fall floors\n  got:  %v\n  want: %v", when, got, want)
	}
}

// TestFallFloorCountsArePerRuleInEveryDetector pins the count the tenant state-budget report is
// built from: one per (rule, series) that has cleared, under the rule that holds it, and the same
// from the plain engine, the K-way engine and the concurrent one.
//
// The cleared series hold no live key once their memos expire, so LiveKeyCounts cannot stand in
// for it: a count taken from the live keys reports nothing for a tenant whose alarms have all
// cleared.
func TestFallFloorCountsArePerRuleInEveryDetector(t *testing.T) {
	for _, impl := range floorDetectors {
		t.Run(impl.name, func(t *testing.T) {
			d := impl.build(floorRules)
			defer closeDetector(d)
			clearedFleet(d)
			wantFloors(t, d, clearedFleetFloors, "after the memos expired")

			live := d.LiveKeyCounts()
			if live["acme/p@1/r1"] != 0 || live["acme/p@1/r2"] != 0 {
				t.Fatalf("setup: a cleared rule must hold no live key once its memos expire, or the "+
					"floors are not the only thing this test counts: %v", live)
			}
			if live["globex/p@1/r1"] != 1 {
				t.Fatalf("setup: the series still raised is one live key and no floor: %v", live)
			}

			if shards := impl.shards(d); len(shards) > 1 {
				// The control for a count that reads one shard: the rule's floors must really be
				// spread, or summing every shard and reading the first would agree.
				holding := 0
				for _, e := range shards {
					if e.FallFloorCounts()["acme/p@1/r1"] > 0 {
						holding++
					}
				}
				if holding < 2 {
					t.Fatalf("setup: acme/p@1/r1's 8 floors landed on %d shard(s); the test needs them spread", holding)
				}
			}
		})
	}
}

// A checkpoint taken after the memos expired carries the floors only in its lastFall section. The
// restored engine must report the same per-rule counts, whatever shard count wrote or reads it.
func TestFallFloorCountsSurviveRestore(t *testing.T) {
	for _, from := range floorDetectors {
		for _, to := range floorDetectors {
			t.Run(from.name+"_to_"+to.name, func(t *testing.T) {
				d := from.build(floorRules)
				defer closeDetector(d)
				clearedFleet(d)
				data, err := d.Snapshot()
				if err != nil {
					t.Fatal(err)
				}
				r, err := to.restore(floorRules, data)
				if err != nil {
					t.Fatal(err)
				}
				defer closeDetector(r)
				wantFloors(t, r, clearedFleetFloors, "after restore")
			})
		}
	}
}

// A descope keeps the floor (the alarm fold still holds the resolve, and a re-scoped series must
// pass it), so the count does not move. Deleting the device, the rule or the tenant sweeps the
// floors with the series, and only those.
func TestFallFloorCountsFollowDescopeAndDeletion(t *testing.T) {
	for _, impl := range floorDetectors {
		t.Run(impl.name, func(t *testing.T) {
			d := impl.build(floorRules)
			defer closeDetector(d)
			clearedFleet(d)

			d.Descope("acme/p@1/r1", "d1", base.Add(2*time.Hour))
			d.Drain()
			wantFloors(t, d, clearedFleetFloors, "after a descope")

			// Device d2 is deleted from tenant acme only: globex's d2 is another tenant's device.
			d.DropSeries("d2", func(ruleID string, _ time.Time, _ bool) bool {
				return strings.HasPrefix(ruleID, "acme/")
			})
			wantFloors(t, d, map[string]int{"acme/p@1/r1": 7, "acme/p@1/r2": 2, "globex/p@1/r1": 5},
				"after a device of one tenant was deleted")

			d.RemoveRule("acme/p@1/r2")
			wantFloors(t, d, map[string]int{"acme/p@1/r1": 7, "globex/p@1/r1": 5}, "after a rule was removed")

			d.RemoveMatching(func(ruleID string) bool { return strings.HasPrefix(ruleID, "globex/") })
			wantFloors(t, d, map[string]int{"acme/p@1/r1": 7}, "after a tenant was purged")
		})
	}
}

// freshOldMatch delivers, as a message the platform has only just received, a match on key stamped
// at: Received and Stored are equal and nonzero, so the reading is known not to be a redelivery
// and an unraised Threshold series does not refuse it for sitting behind the frontier. A device
// that buffered a reading and sent it late produces exactly this. With the fall memo gone, the
// last-clear floor is then the only thing between such a match and the latch; a bare ProcessEvent
// carries no receipt, is treated as a possible redelivery, and never reaches the floor at all.
func freshOldMatch(d Detector, seq uint64, key SeriesKey, at time.Time) {
	now := d.Watermark()
	d.ProcessReceived(seq, at, Receipt{Received: now, Stored: now},
		[]Event{{Seq: seq, Key: key, Time: at, Match: true}})
}

// Reading the counts is only a read: the floors it reports are the ones the alarm fold's
// agreement rests on, and a report must never be the thing that removes one. After any number of
// reads, a freshly delivered match older than the clear is still refused and the next real breach
// still raises.
func TestFallFloorCountsReadDoesNotDropAFloor(t *testing.T) {
	for _, impl := range floorDetectors {
		t.Run(impl.name, func(t *testing.T) {
			d := impl.build(floorRules)
			defer closeDetector(d)
			clearedFleet(d)
			before, err := d.Snapshot()
			if err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 3; i++ {
				d.FallFloorCounts()
			}
			after, err := d.Snapshot()
			if err != nil {
				t.Fatal(err)
			}
			if string(before) != string(after) {
				t.Fatal("reading the floor counts changed the engine's state")
			}

			key := SeriesKey{Rule: "acme/p@1/r1", Series: "d1"}
			for _, e := range impl.shards(d) {
				if _, held := e.fell[key]; held {
					t.Fatal("setup: d1's fall memo must have expired, or the memo refuses the old match and the floor is not what this test reads")
				}
			}
			d.DrainLateSamples()
			// d1 raised at +1s and cleared at +2s. A match stamped between them is older than the clear.
			freshOldMatch(d, 1000, key, base.Add(1500*time.Millisecond))
			if got := d.Drain(); len(got) != 0 {
				t.Fatalf("a match older than the clear must still be refused after the counts were read, got %v", got)
			}
			if late := d.DrainLateSamples(); late != 1 {
				t.Fatalf("the refused match is counted late once, got %d", late)
			}
			breach := Event{Seq: 1001, Key: key, Time: base.Add(2 * time.Hour), Match: true}
			d.ProcessEvent(breach)
			if got := d.Drain(); len(got) != 1 || got[0].Edge != EdgeRaised {
				t.Fatalf("the next breach must raise, got %v", got)
			}
		})
	}
}

// The control for the refusal above: the same fleet and the same freshly delivered old match, on
// an engine with the floor turned off. It must latch the old match, at an instant the alarm fold
// ignores, and then absorb the breach that follows. If it did not, the old match would be stopped
// by something ahead of the floor, and the refusal above would say nothing about the floor.
func TestFreshOldMatchReachesTheFallFloor(t *testing.T) {
	e := floorlessEngine(NewEngine(floorRules, 0))
	clearedFleet(e)
	key := SeriesKey{Rule: "acme/p@1/r1", Series: "d1"}
	at := base.Add(1500 * time.Millisecond)
	freshOldMatch(e, 1000, key, at)
	got := e.Drain()
	if len(got) != 1 || got[0].Edge != EdgeRaised || !got[0].At.Equal(at) {
		t.Fatalf("without the floor the old match must latch at its own instant, got %v", got)
	}
	e.ProcessEvent(Event{Seq: 1001, Key: key, Time: base.Add(2 * time.Hour), Match: true})
	if got := e.Drain(); len(got) != 0 {
		t.Fatalf("without the floor the stale latch absorbs the next breach, got %v", got)
	}

	// And the receipt is what carries it there: the same match with no receipt is refused as a
	// possible redelivery before the floor is consulted, floor or no floor.
	bare := floorlessEngine(NewEngine(floorRules, 0))
	clearedFleet(bare)
	bare.ProcessEvent(Event{Seq: 1000, Key: key, Time: at, Match: true})
	if got := bare.Drain(); len(got) != 0 {
		t.Fatalf("a receipt-less old match is refused ahead of the floor, got %v", got)
	}
}

// throughV1100 is what a v1.10.0 pod does to a checkpoint it restores and then writes again, as
// far as the floors go: its snapshot type is this one without the lastFall section (the only
// section added since), so it reads every other section, ignores that one, and its next
// checkpoint does not carry it. The fall memos it does carry had already expired here.
func throughV1100(t *testing.T, data []byte) []byte {
	t.Helper()
	var sections map[string]json.RawMessage
	if err := json.Unmarshal(data, &sections); err != nil {
		t.Fatal(err)
	}
	if _, ok := sections["lastFall"]; !ok {
		t.Fatal("setup: the checkpoint carries no lastFall section to lose")
	}
	delete(sections, "lastFall")
	out, err := json.Marshal(sections)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// A KNOWN GAP, written down rather than fixed here. While an instance rolls off v1.10.0, the lead
// can pass from a pod of this release back to a v1.10.0 pod that has not been replaced yet. That
// pod restores this release's checkpoint without its floors and writes the next one without them,
// so the pod of this release that leads afterwards starts with none for any clear whose memo has
// expired: the count drops, and a freshly delivered match older than such a clear latches at an
// instant the alarm fold ignores (recoverLatches cannot tell that latch from a healthy one, the
// evidence being gone). Nothing in this engine can keep a section a released pod rewrites the
// checkpoint without; the floors have to be stored where a v1.10.0 pod does not write, and merged
// back at restore. The release notes say what an operator does until then.
//
// The first half runs, so the gap stays demonstrated against the real checkpoint format. The
// second half is what must hold once it is closed.
func TestFallFloorsAcrossAV1100LeadershipHandoff(t *testing.T) {
	d := NewEngine(floorRules, 0)
	clearedFleet(d)
	data, err := d.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	r, err := Restore(floorRules, 0, throughV1100(t, data))
	if err != nil {
		t.Fatal(err)
	}
	if got := r.FallFloorCounts(); len(got) != 0 {
		t.Fatalf("a checkpoint a v1.10.0 pod rewrote now restores floors (%v): the gap below is closed, "+
			"so drop the skip and let the rest of this test hold", got)
	}
	if got := r.LiveKeyCounts()["globex/p@1/r1"]; got != 1 {
		t.Fatalf("setup: everything but the floors survives the handoff; the raised series is %d live keys", got)
	}

	t.Skip("known gap: a v1.10.0 pod that takes the lead back during the roll writes a checkpoint without " +
		"the last-clear floors; closing it needs the floors stored outside the section that pod rewrites")

	wantFloors(t, r, clearedFleetFloors, "after a v1.10.0 pod held the lead")
	key := SeriesKey{Rule: "acme/p@1/r1", Series: "d1"}
	freshOldMatch(r, 1000, key, base.Add(1500*time.Millisecond))
	if got := r.Drain(); len(got) != 0 {
		t.Fatalf("a match older than the clear must be refused after the handoff, got %v", got)
	}
	r.ProcessEvent(Event{Seq: 1001, Key: key, Time: base.Add(2 * time.Hour), Match: true})
	if got := r.Drain(); len(got) != 1 || got[0].Edge != EdgeRaised {
		t.Fatalf("the next breach must raise after the handoff, got %v", got)
	}
}
