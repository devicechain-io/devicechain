// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import "gorm.io/gorm"

// fleetPostingInventory supplies one immutable observation of participating pod
// UIDs. The census owns convergence and expiry. Rank never grants authority to
// post, and no membership check replaces the final conditional line update.
type fleetPostingInventory interface {
	ConvergedPods() (self string, uids []string, ok bool)
}

// Count the UIDs before self in lexical order without sorting shared input.
func fleetReplicaRank(self string, uids []string) (int, bool) {
	seen := make(map[string]bool, len(uids))
	rank := 0
	for _, uid := range uids {
		if uid == "" || seen[uid] {
			return 0, false
		}
		seen[uid] = true
		if uid < self {
			rank++
		}
	}
	return rank, seen[self]
}

// Snapshot ordinals are one-based across the frozen target set, even when
// members of the active wave are interleaved with other waves.
type fleetOrdinalBounds struct{ lo, hi int32 }

func fleetOrdinalRange(targets int32, rank, replicas int) fleetOrdinalBounds {
	boundary := func(i int) int32 { return int32(int64(targets) * int64(i) / int64(replicas)) }
	return fleetOrdinalBounds{boundary(rank), boundary(rank + 1)}
}

// A steal cursor belongs to one operation. It restarts when the wave or the
// replica view it was counted under changes, so it never carries an offset
// across membership changes.
type fleetStealKey struct {
	tenant    string
	operation uint
}

type fleetStealCursor struct {
	wave           int32
	rank, replicas int
	next           int
}

// fleetStealCursors bounds the cursor map. A pass only ever updates its own
// operation's entry, and updating an entry never evicts. A full map makes room
// for a new operation by dropping an arbitrary other one, which then restarts
// its rotation at offset zero. That costs only stealing, never liveness: every
// range keeps its live owner, and a lost owner changes the census membership
// and so the ranges themselves. With three replicas or fewer, both foreign
// ranges fit in one pass and the cursor is not needed at all.
const fleetStealCursors = 1024

// Remember the next foreign offset across empty passes, independently for
// each operation. Never hold the mutex over SQL.
func (s *fleetDriverState) stealOffset(key fleetStealKey, view fleetStealCursor, visited int) int {
	s.Lock()
	defer s.Unlock()
	if s.steals == nil {
		s.steals = make(map[fleetStealKey]fleetStealCursor)
	}
	cur, present := s.steals[key]
	if !present || cur.wave != view.wave || cur.rank != view.rank || cur.replicas != view.replicas {
		cur = view
	}
	start := cur.next
	if visited > 0 {
		if !present && len(s.steals) >= fleetStealCursors {
			for old := range s.steals {
				delete(s.steals, old)
				break
			}
		}
		cur.next = (start + visited) % (view.replicas - 1)
		s.steals[key] = cur
	}
	return start
}

// selectFleetDueLines reads one pass's due lines. The pass's pacing mode carries
// the census membership it was decided under, so selection never consults a
// fresher (or withdrawn) view than the one the pass's permits are pinned to.
// Membership is only a scheduling hint: without a usable view the pass reads
// the whole active wave exactly as before, and the final line compare-and-set
// still decides every post.
func (api *Api) selectFleetDueLines(db *gorm.DB, op *FleetOperation, limit int, mode fleetScaleMode) ([]FleetOperationLine, error) {
	if !mode.on || mode.pods == nil || op.TargetKind != fleetTargetKindSnapshot || !op.ActiveWave.Valid || op.TargetCount <= 0 {
		return fleetDueLines(db, op, limit)
	}
	self, uids, ok := mode.pods.ConvergedPods()
	if !ok {
		return fleetDueLines(db, op, limit)
	}
	rank, valid := fleetReplicaRank(self, uids)
	n := len(uids)
	if !valid || n == 1 {
		return fleetDueLines(db, op, limit)
	}
	probe := func(owner int) ([]FleetOperationLine, error) {
		bounds := fleetOrdinalRange(op.TargetCount, owner, n)
		if bounds.lo == bounds.hi {
			return nil, nil
		}
		return fleetDueLinesInRange(db, op, limit, &bounds)
	}
	if due, err := probe(rank); err != nil || len(due) > 0 {
		return due, err
	}

	// At most two distinct foreign ranges. Stop even on a partial batch.
	state := &api.fleetDriver
	key := fleetStealKey{op.TenantId, op.ID}
	view := fleetStealCursor{wave: op.ActiveWave.Int32, rank: rank, replicas: n}
	start := state.stealOffset(key, view, 0)
	visited := 0
	defer func() { state.stealOffset(key, view, visited) }()
	for visited < min(2, n-1) {
		offset := 1 + (start+visited)%(n-1)
		visited++
		if due, err := probe((rank + offset) % n); err != nil || len(due) > 0 {
			return due, err
		}
	}
	return nil, nil
}
