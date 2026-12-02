// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"
)

// storedFloors is the record the runtime keeps beside a checkpoint, as it writes it.
func storedFloors(t *testing.T, d Detector) []byte {
	t.Helper()
	data, err := EncodeFallFloors(d.FallFloors())
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// adopt is the runtime's restore, as far as the floors go: the stored record is decoded and folded
// into the checkpoint before anything is restored from it.
func adopt(t *testing.T, snapshotData, stored []byte) []byte {
	t.Helper()
	floors, err := DecodeFallFloors(stored)
	if err != nil {
		t.Fatal(err)
	}
	out, _, _, err := AdoptFallFloors(snapshotData, floors, nil)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func snapshotOf(t *testing.T, d Detector) []byte {
	t.Helper()
	data, err := d.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// floorOf is the floor a restored plain engine holds for one series.
func floorOf(t *testing.T, data []byte, key SeriesKey) (time.Time, bool) {
	t.Helper()
	e, err := Restore(floorRules, 0, data)
	if err != nil {
		t.Fatal(err)
	}
	at, ok := e.lastFall[key]
	return at, ok
}

// While an instance rolls off v1.10.0, the lead can pass from a pod of this release back to a
// v1.10.0 pod that has not been replaced yet. That pod restores this release's checkpoint without
// its floors and writes the next one without them. The floors are therefore also kept in a record
// of their own, which that pod does not write, and folded back in before the next restore.
//
// The first half is the control: the checkpoint alone, after a v1.10.0 pod rewrote it, restores no
// floor at all, so everything the second half finds came from the record.
func TestFallFloorsAcrossAV1100LeadershipHandoff(t *testing.T) {
	for _, impl := range floorDetectors {
		t.Run(impl.name, func(t *testing.T) {
			d := impl.build(floorRules)
			defer closeDetector(d)
			clearedFleet(d)
			stored := storedFloors(t, d)
			rewritten := throughV1100(t, snapshotOf(t, d))

			bare, err := impl.restore(floorRules, rewritten)
			if err != nil {
				t.Fatal(err)
			}
			defer closeDetector(bare)
			if got := bare.FallFloorCounts(); len(got) != 0 {
				t.Fatalf("control: a checkpoint a v1.10.0 pod rewrote must restore no floor by itself, got %v", got)
			}
			if got := bare.LiveKeyCounts()["globex/p@1/r1"]; got != 1 {
				t.Fatalf("setup: everything but the floors survives the handoff; the raised series is %d live keys", got)
			}

			r, err := impl.restore(floorRules, adopt(t, rewritten, stored))
			if err != nil {
				t.Fatal(err)
			}
			defer closeDetector(r)
			wantFloors(t, r, clearedFleetFloors, "after a v1.10.0 pod held the lead")
			if got := r.LiveKeyCounts()["globex/p@1/r1"]; got != 1 {
				t.Fatalf("adopting the floors must leave the rest of the checkpoint as it was; the raised series is %d live keys", got)
			}
			key := SeriesKey{Rule: "acme/p@1/r1", Series: "d1"}
			r.DrainLateSamples()
			freshOldMatch(r, 1000, key, base.Add(1500*time.Millisecond))
			if got := r.Drain(); len(got) != 0 {
				t.Fatalf("a match older than the clear must be refused after the handoff, got %v", got)
			}
			if late := r.DrainLateSamples(); late != 1 {
				t.Fatalf("the refused match is counted late once, got %d", late)
			}
			r.ProcessEvent(Event{Seq: 1001, Key: key, Time: base.Add(2 * time.Hour), Match: true})
			if got := r.Drain(); len(got) != 1 || got[0].Edge != EdgeRaised {
				t.Fatalf("the next breach must raise after the handoff, got %v", got)
			}
		})
	}
}

// The record has to hold every floor, including the ones the snapshot leaves to the fall memo. A
// v1.10.0 pod keeps the memo only for its horizon, so a clear that was recent when this release
// last checkpointed is in no section it writes once that horizon has passed under its lead.
func TestStoredFallFloorsCoverSeriesWhoseMemoIsStillHeld(t *testing.T) {
	d := NewEngine(floorRules, 0)
	raiseAndClear(d, 0, "acme/p@1/r1", 2)
	d.Drain()
	data := snapshotOf(t, d)
	var sections map[string]json.RawMessage
	if err := json.Unmarshal(data, &sections); err != nil {
		t.Fatal(err)
	}
	if _, ok := sections["lastFall"]; ok {
		t.Fatal("setup: with both memos held the snapshot writes no lastFall section, or this is the handoff test again")
	}
	stored := storedFloors(t, d)

	// The v1.10.0 pod leads for an hour: it restores the memos, they expire, and it checkpoints.
	old, err := Restore(floorRules, 0, throughV1100(t, data))
	if err != nil {
		t.Fatal(err)
	}
	old.Advance(base.Add(time.Hour))
	old.Drain()
	rewritten := throughV1100(t, snapshotOf(t, old))

	if bare, err := Restore(floorRules, 0, rewritten); err != nil {
		t.Fatal(err)
	} else if got := bare.FallFloorCounts(); len(got) != 0 {
		t.Fatalf("control: the rewritten checkpoint carries neither memo nor section, got %v", got)
	}
	r, err := Restore(floorRules, 0, adopt(t, rewritten, stored))
	if err != nil {
		t.Fatal(err)
	}
	wantFloors(t, r, map[string]int{"acme/p@1/r1": 2}, "from a record written while the memos were held")
}

// Per series the later instant wins, whichever side holds it. The record is only ever behind or
// level (a pod that does not write it led in between), and a floor moved backward to match it
// would let through exactly the raise the later clear refuses.
func TestAdoptFallFloorsTakesTheLaterPerSeries(t *testing.T) {
	key := SeriesKey{Rule: "acme/p@1/r1", Series: "d1"}
	d := NewEngine(floorRules, 0)
	seq := raiseAndClear(d, 0, "acme/p@1/r1", 1) // d1 clears at +2s
	d.Drain()
	d.Advance(base.Add(time.Hour))
	d.Drain()
	early := base.Add(2 * time.Second)
	snapEarly, storedEarly := snapshotOf(t, d), storedFloors(t, d)

	late := base.Add(2 * time.Hour)
	d.ProcessEvent(Event{Seq: seq + 1, Key: key, Time: late.Add(-time.Minute), Match: true})
	d.ProcessEvent(Event{Seq: seq + 2, Key: key, Time: late, Match: false})
	d.Drain()
	snapMemo, storedLate := snapshotOf(t, d), storedFloors(t, d) // d1's clear at `late` is in its memo
	d.Advance(base.Add(4 * time.Hour))
	d.Drain()
	snapLate := snapshotOf(t, d) // and here in the lastFall section

	for _, tc := range []struct {
		name          string
		snap, stored  []byte
		want          time.Time
		wantUntouched bool
	}{
		{name: "the record is later than the section", snap: snapEarly, stored: storedLate, want: late},
		{name: "the section is later than the record", snap: snapLate, stored: storedEarly, want: late, wantUntouched: true},
		{name: "the memo is later than the record", snap: throughV1100(t, snapMemo), stored: storedEarly, want: late, wantUntouched: true},
		{name: "the record is later than the memo", snap: throughV1100(t, snapshotOfEarlyMemo(t)), stored: storedLate, want: late},
		{name: "level", snap: snapLate, stored: storedLate, want: late, wantUntouched: true},
		{name: "no record", snap: snapEarly, stored: nil, want: early, wantUntouched: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			floors, err := DecodeFallFloors(tc.stored)
			if err != nil {
				t.Fatal(err)
			}
			out, adopted, refused, err := AdoptFallFloors(tc.snap, floors, nil)
			if err != nil {
				t.Fatal(err)
			}
			if got, ok := floorOf(t, out, key); !ok || !got.Equal(tc.want) {
				t.Fatalf("restored floor = %v (held %v), want %v", got, ok, tc.want)
			}
			if refused != 0 {
				t.Fatalf("nothing is refused without a predicate, got %d", refused)
			}
			if untouched := bytes.Equal(out, tc.snap); untouched != tc.wantUntouched || (adopted == 0) != tc.wantUntouched {
				t.Fatalf("snapshot untouched = %v, adopted = %d; want untouched = %v", untouched, adopted, tc.wantUntouched)
			}
		})
	}
}

// snapshotOfEarlyMemo is a checkpoint holding d1's clear at +2s in its fall memo only.
func snapshotOfEarlyMemo(t *testing.T) []byte {
	t.Helper()
	d := NewEngine(floorRules, 0)
	raiseAndClear(d, 0, "acme/p@1/r1", 1)
	d.Drain()
	return snapshotOf(t, d)
}

// A checkpoint that no floor-aware pod has written has no record. It restores from the snapshot
// alone, floors included, and the bytes restored are the bytes stored.
func TestAdoptFallFloorsWithNoRecordRestoresTheCheckpoint(t *testing.T) {
	d := NewEngine(floorRules, 0)
	clearedFleet(d)
	data := snapshotOf(t, d)
	for name, stored := range map[string][]byte{"absent": nil, "empty": {}, "an engine that held none": storedFloors(t, NewEngine(floorRules, 0))} {
		out := adopt(t, data, stored)
		if !bytes.Equal(out, data) {
			t.Fatalf("%s: with nothing to adopt the snapshot must come back as it was given", name)
		}
		r, err := Restore(floorRules, 0, out)
		if err != nil {
			t.Fatal(err)
		}
		wantFloors(t, r, clearedFleetFloors, name)
	}
}

// The predicate is where a floor of a rule that no longer exists is turned away: a pod that does
// not write the record cannot clear it, so what such a pod deleted is still in it.
func TestAdoptFallFloorsAsksAboutEachRuleItWouldAdopt(t *testing.T) {
	d := NewEngine(floorRules, 0)
	clearedFleet(d)
	floors := d.FallFloors()
	rewritten := throughV1100(t, snapshotOf(t, d))

	out, adopted, refused, err := AdoptFallFloors(rewritten, floors, func(rule string) (bool, error) {
		return rule != "globex/p@1/r1", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if adopted != 11 || refused != 5 {
		t.Fatalf("adopted %d and refused %d, want 11 and 5", adopted, refused)
	}
	r, err := Restore(floorRules, 0, out)
	if err != nil {
		t.Fatal(err)
	}
	wantFloors(t, r, map[string]int{"acme/p@1/r1": 8, "acme/p@1/r2": 3}, "with one tenant's rule gone")
	if bytes.Count(out, []byte("globex/p@1/r1")) != bytes.Count(rewritten, []byte("globex/p@1/r1")) {
		t.Fatal("a refused floor must not be written into the snapshot")
	}

	// Every floor refused: the snapshot is not rewritten, and the refusals are still reported so
	// the caller knows the record holds something to clear.
	out, adopted, refused, err = AdoptFallFloors(rewritten, floors, func(string) (bool, error) { return false, nil })
	if err != nil || adopted != 0 || refused != 16 || !bytes.Equal(out, rewritten) {
		t.Fatalf("all refused: adopted %d, refused %d, untouched %v, err %v", adopted, refused, bytes.Equal(out, rewritten), err)
	}

	// Nothing ahead of the snapshot: the predicate is not consulted at all.
	if _, _, _, err := AdoptFallFloors(snapshotOf(t, d), floors, func(string) (bool, error) {
		t.Fatal("the predicate was asked about a floor the snapshot already holds")
		return false, nil
	}); err != nil {
		t.Fatal(err)
	}

	boom := errors.New("projection unavailable")
	if _, _, _, err := AdoptFallFloors(rewritten, floors, func(string) (bool, error) { return false, boom }); !errors.Is(err, boom) {
		t.Fatalf("a predicate that cannot answer must fail the adoption, got %v", err)
	}
}

// Only the lastFall section is rewritten. Every other section, one this build has never heard of
// included, comes out as it went in.
func TestAdoptFallFloorsRewritesOnlyTheLastFallSection(t *testing.T) {
	d := NewEngine(floorRules, 0)
	clearedFleet(d)
	var in map[string]json.RawMessage
	if err := json.Unmarshal(throughV1100(t, snapshotOf(t, d)), &in); err != nil {
		t.Fatal(err)
	}
	in["aLaterReleasesSection"] = json.RawMessage(`[{"n":12345678901234567890}]`)
	data, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]json.RawMessage
	if err := json.Unmarshal(adopt(t, data, storedFloors(t, d)), &out); err != nil {
		t.Fatal(err)
	}
	if _, ok := out["lastFall"]; !ok {
		t.Fatal("setup: the adoption wrote no lastFall section")
	}
	delete(out, "lastFall")
	if !reflect.DeepEqual(in, out) {
		t.Fatal("adopting the floors changed a section other than lastFall")
	}
}

// A v1.10.0 pod that led without the floors may have latched a late match older than a clear: the
// alarm fold ignored that raise, and the latch absorbs every breach after it. The floors are
// adopted before restore's latch recovery runs, so the record is the evidence that recovery was
// missing and the latch is cleared like any other the fold never applied.
func TestAdoptedFallFloorsRecoverALatchSetWhileTheyWereMissing(t *testing.T) {
	d := NewEngine(floorRules, 0)
	clearedFleet(d)
	stored := storedFloors(t, d)

	old, err := Restore(floorRules, 0, throughV1100(t, snapshotOf(t, d)))
	if err != nil {
		t.Fatal(err)
	}
	key := SeriesKey{Rule: "acme/p@1/r1", Series: "d1"}
	freshOldMatch(old, 1000, key, base.Add(1500*time.Millisecond))
	if got := old.Drain(); len(got) != 1 || got[0].Edge != EdgeRaised {
		t.Fatalf("setup: holding no floor, the pod latches the old match, got %v", got)
	}
	rewritten := throughV1100(t, snapshotOf(t, old))
	breach := Event{Seq: 1001, Key: key, Time: base.Add(2 * time.Hour), Match: true}

	bare, err := Restore(floorRules, 0, rewritten)
	if err != nil {
		t.Fatal(err)
	}
	bare.Drain()
	bare.ProcessEvent(breach)
	if got := bare.Drain(); len(got) != 0 {
		t.Fatalf("control: without the record the latch stands and absorbs the next breach, got %v", got)
	}

	r, err := Restore(floorRules, 0, adopt(t, rewritten, stored))
	if err != nil {
		t.Fatal(err)
	}
	r.Drain()
	r.ProcessEvent(breach)
	if got := r.Drain(); len(got) != 1 || got[0].Edge != EdgeRaised {
		t.Fatalf("with the record the stale latch is cleared at restore and the next breach raises, got %v", got)
	}
}

// The record round-trips, and says what it is: absent, empty, and a later format are three
// different answers.
func TestFallFloorsRecordFormat(t *testing.T) {
	d := NewEngine(floorRules, 0)
	clearedFleet(d)
	want := d.FallFloors()
	if len(want) != 16 {
		t.Fatalf("setup: the fleet holds 16 floors, got %d", len(want))
	}
	got, err := DecodeFallFloors(storedFloors(t, d))
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip: err %v\n  got:  %v\n  want: %v", err, got, want)
	}

	if got, err := DecodeFallFloors(nil); err != nil || got != nil {
		t.Fatalf("an absent record is no floors and no error, got %v, %v", got, err)
	}
	empty, err := EncodeFallFloors(nil)
	if err != nil || len(empty) == 0 {
		t.Fatalf("no floors must still encode as a record (absent means never written), got %q, %v", empty, err)
	}
	if got, err := DecodeFallFloors(empty); err != nil || len(got) != 0 {
		t.Fatalf("an empty record is no floors and no error, got %v, %v", got, err)
	}

	if _, err := DecodeFallFloors([]byte(`{"v":2,"floors":[]}`)); !errors.Is(err, ErrFallFloorsVersion) {
		t.Fatalf("a later format must be named as one, got %v", err)
	}
	if _, err := DecodeFallFloors([]byte(`{"v":1,"floors":`)); err == nil || errors.Is(err, ErrFallFloorsVersion) {
		t.Fatalf("a damaged record is an error, and not the later-format one, got %v", err)
	}
}

// Every detector returns the same floors in the same order: the record is written from whichever
// one the shard configuration picked.
func TestFallFloorsAreTheSameFromEveryDetector(t *testing.T) {
	plain := NewEngine(floorRules, 0)
	clearedFleet(plain)
	want := plain.FallFloors()
	for _, impl := range floorDetectors {
		d := impl.build(floorRules)
		clearedFleet(d)
		if got := d.FallFloors(); !reflect.DeepEqual(got, want) {
			t.Fatalf("%s:\n  got:  %v\n  want: %v", impl.name, got, want)
		}
		closeDetector(d)
	}
}
