// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"
)

// The fall floors (Engine.lastFall) are checkpointed twice: in the snapshot's lastFall section,
// and, by the runtime, in a record of their own beside the snapshot. The second copy exists
// because the section is not safe on its own while an instance rolls off v1.10.0. That release's
// snapshot type has no such section, so a v1.10.0 pod that takes the lead back restores a later
// pod's checkpoint without the floors and writes its next one without them. The record beside the
// snapshot is somewhere that pod does not write, so it still holds what the last floor-aware
// leader knew, and the next floor-aware leader folds it back in before it restores
// (AdoptFallFloors).
//
// Per series the LATER of the two instants wins, and that is what makes a record that has fallen
// behind safe to read. A stored floor is a clear this engine emitted and the alarm fold applied,
// however old the record is, so adopting one can only refuse a raise the fold would ignore
// anyway. Where the checkpoint holds a later clear (a v1.10.0 leader emitted one and its memo is
// still held, or a pod that writes the section but not the record led in between), the stored
// one is behind and the checkpoint's stands. Letting the record win outright would move such a
// floor backward and re-open exactly the window the floor closes.
//
// What the record cannot know is a deletion made by a pod that does not write it: that pod sweeps
// the snapshot and leaves the record as it was. The caller's keep predicate is where a floor of a
// rule that no longer exists is refused; see the runtime's restore for what stands behind it.

// FallFloor is one series' last emitted falling-edge instant (Engine.lastFall).
type FallFloor struct {
	Rule   string    `json:"rule"`
	Series string    `json:"series"`
	At     time.Time `json:"at"`
}

// fallFloorsVersion is the format EncodeFallFloors writes.
const fallFloorsVersion = 1

// ErrFallFloorsVersion reports a stored record written in a format this binary does not read: a
// later release's. It is its own error so the caller can go on without the record (losing only
// the floors it alone held, as a binary that predates the lastFall section does) rather than
// refuse to start beside a newer pod.
var ErrFallFloorsVersion = errors.New("detect: the stored fall floors are in a format this build does not read")

type storedFallFloors struct {
	V      int         `json:"v"`
	Floors []FallFloor `json:"floors"`
}

// EncodeFallFloors serializes floors for the record kept beside the snapshot. No floors encode
// as an empty record, not as nothing: an absent record means no floor-aware engine has written
// one, and an empty one means the engine that wrote it held none.
func EncodeFallFloors(floors []FallFloor) ([]byte, error) {
	if floors == nil {
		floors = []FallFloor{}
	}
	return json.Marshal(storedFallFloors{V: fallFloorsVersion, Floors: floors})
}

// DecodeFallFloors reads a record EncodeFallFloors wrote. An absent record (no bytes: a
// checkpoint no floor-aware engine has written) decodes as no floors.
func DecodeFallFloors(data []byte) ([]FallFloor, error) {
	if len(data) == 0 {
		return nil, nil
	}
	var s storedFallFloors
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("decode stored fall floors: %w", err)
	}
	if s.V != fallFloorsVersion {
		return nil, fmt.Errorf("%w (version %d, this build reads %d)", ErrFallFloorsVersion, s.V, fallFloorsVersion)
	}
	return s.Floors, nil
}

// FallFloors returns every retained last-fall instant, sorted by rule then series. Unlike the
// snapshot's lastFall section it includes the series whose fall memo still carries the instant:
// the record this feeds has to stand on its own after a binary that keeps the memo only for its
// horizon has rewritten the snapshot. This method only reads.
func (e *Engine) FallFloors() []FallFloor {
	out := make([]FallFloor, 0, len(e.lastFall))
	for k, at := range e.lastFall {
		out = append(out, FallFloor{Rule: k.Rule, Series: k.Series, At: at})
	}
	sortFallFloors(out)
	return out
}

func sortFallFloors(floors []FallFloor) {
	sort.Slice(floors, func(i, j int) bool {
		return ruleSeriesLess(floors[i].Rule, floors[i].Series, floors[j].Rule, floors[j].Series)
	})
}

// AdoptFallFloors folds stored floors into a snapshot before it is restored, and returns the
// snapshot to restore from. A stored floor is adopted when the snapshot holds no clear for its
// series (neither in the lastFall section nor in a fall memo) or holds an earlier one, and keep
// accepts its rule. keep is asked only about floors that would otherwise be adopted, so a caller
// may make it expensive; nil keeps everything. adopted counts the floors written into the
// snapshot and refused the ones keep turned away.
//
// With nothing to adopt the snapshot is returned as it was given, the same bytes. Otherwise only
// the lastFall section is rewritten: every other section passes through undecoded, so a section a
// later release added survives a trip through this one.
//
// It works on the bytes rather than on a restored engine so that the floors are in place before
// the latch recovery that runs at restore reads them (recoverLatches): a latch a v1.10.0 leader
// set over a clear it had no floor for is then recovered like any other, on every kind of engine,
// by the one code path that already does it.
func AdoptFallFloors(snapshotData []byte, floors []FallFloor, keep func(rule string) (bool, error)) (out []byte, adopted, refused int, err error) {
	if len(floors) == 0 {
		return snapshotData, 0, 0, nil
	}
	var held struct {
		Fell     []snapFell     `json:"fell"`
		LastFall []snapLastFall `json:"lastFall"`
	}
	if err := json.Unmarshal(snapshotData, &held); err != nil {
		return nil, 0, 0, err
	}
	section := make(map[SeriesKey]time.Time, len(held.LastFall))
	for _, x := range held.LastFall {
		section[SeriesKey{Rule: x.Rule, Series: x.Series}] = x.At
	}
	// What restore will take as each series' floor: the section, raised by a later memo.
	have := make(map[SeriesKey]time.Time, len(section)+len(held.Fell))
	for k, at := range section {
		have[k] = at
	}
	for _, x := range held.Fell {
		k := SeriesKey{Rule: x.Rule, Series: x.Series}
		if at, ok := have[k]; !ok || x.At.After(at) {
			have[k] = x.At
		}
	}
	for _, f := range floors {
		k := SeriesKey{Rule: f.Rule, Series: f.Series}
		if at, ok := have[k]; ok && !f.At.After(at) {
			continue // the snapshot's own clear is as late or later: it stands
		}
		if keep != nil {
			ok, err := keep(f.Rule)
			if err != nil {
				return nil, 0, 0, err
			}
			if !ok {
				refused++
				continue
			}
		}
		section[k], have[k] = f.At, f.At
		adopted++
	}
	if adopted == 0 {
		return snapshotData, 0, refused, nil
	}
	var sections map[string]json.RawMessage
	if err := json.Unmarshal(snapshotData, &sections); err != nil {
		return nil, 0, 0, err
	}
	merged := make([]snapLastFall, 0, len(section))
	for k, at := range section {
		merged = append(merged, snapLastFall{Rule: k.Rule, Series: k.Series, At: at})
	}
	sort.Slice(merged, func(i, j int) bool {
		return ruleSeriesLess(merged[i].Rule, merged[i].Series, merged[j].Rule, merged[j].Series)
	})
	raw, err := json.Marshal(merged)
	if err != nil {
		return nil, 0, 0, err
	}
	sections["lastFall"] = raw
	out, err = json.Marshal(sections)
	if err != nil {
		return nil, 0, 0, err
	}
	return out, adopted, refused, nil
}
