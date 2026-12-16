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

type fleetStealKey struct {
	tenant         string
	operation      uint
	wave           int32
	rank, replicas int
}

// Remember the next foreign offset across empty passes, independently for
// each operation. Eviction only resets a hint. Never hold the mutex over SQL.
func (s *fleetDriverState) stealOffset(key fleetStealKey, visited int) int {
	s.Lock()
	defer s.Unlock()
	if s.steals == nil {
		s.steals = make(map[fleetStealKey]int)
	}
	start := s.steals[key]
	if visited > 0 {
		if len(s.steals) >= 1024 {
			for old := range s.steals {
				delete(s.steals, old)
				break
			}
		}
		s.steals[key] = (start + visited) % (key.replicas - 1)
	}
	return start
}

func (api *Api) selectFleetDueLines(db *gorm.DB, op *FleetOperation, limit int) ([]FleetOperationLine, error) {
	state := &api.fleetDriver
	if !api.FleetScalePacing() || state.inventory == nil || op.TargetKind != fleetTargetKindSnapshot {
		return fleetDueLines(db, op, limit)
	}
	self, uids, ok := state.inventory.ConvergedPods()
	if !ok || !op.ActiveWave.Valid || op.TargetCount <= 0 {
		return nil, errSnapshotInactive
	}
	rank, valid := fleetReplicaRank(self, uids)
	if !valid {
		return nil, errSnapshotInactive
	}
	n := len(uids)
	if n == 1 {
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
	key := fleetStealKey{op.TenantId, op.ID, op.ActiveWave.Int32, rank, n}
	start := state.stealOffset(key, 0)
	visited := 0
	defer func() { state.stealOffset(key, visited) }()
	for visited < min(2, n-1) {
		offset := 1 + (start+visited)%(n-1)
		visited++
		if due, err := probe((rank + offset) % n); err != nil || len(due) > 0 {
			return due, err
		}
	}
	return nil, nil
}
