// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"strings"
	"sync"
)

// scanRotation decides which of a tenant's dispatch questions the general evidence scan asks
// first. The questions of one tenant share a tick's deadline, so a question that keeps using it
// up would leave the questions after it unasked on every visit if the order never moved.
//
// 🔴 THE ROTATION ADVANCES PER VISIT, NOT PER TICK. A global tick counter also advances on
// ticks that visit nothing (the empty page that ends a scan cycle) and on ticks spent on another
// shard, so with a full final page the visits that ask anything can land on ticks of the same
// parity forever, and the same question goes first every time. Here each (shard, tenant,
// question set) keeps its own position, and only a visit to exactly that set moves it: every
// question of the set goes first once in every len(set) visits, however the ticks fall.
//
// The state is bounded by what the scan visits: when a shard finishes a scan cycle, the
// positions of that shard that were not visited during it are forgotten.
type scanRotation struct {
	mu     sync.Mutex
	cycles map[int]uint64
	next   map[scanRotationKey]scanRotationPosition
}

type scanRotationKey struct {
	group     int
	tenant    string
	questions string
}

type scanRotationPosition struct {
	next  int
	cycle uint64
}

// questionSetKey names a set of questions, each already spelled by questionName, given in
// sorted order.
func questionSetKey(sorted []string) string {
	return strings.Join(sorted, "\x1e")
}

// questionName spells one question: its point and every part of the effect.
func questionName(point string, effect ControlEffect) string {
	return strings.Join([]string{point, string(effect.Class), string(effect.Kind), effect.Writer}, "\x1f")
}

// Next returns the position, in [0, count), the visit should start at, and moves the key on.
func (r *scanRotation) Next(key scanRotationKey, count int) int {
	if count <= 1 {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.next == nil {
		r.next = make(map[scanRotationKey]scanRotationPosition)
	}
	pos := r.next[key]
	start := pos.next % count
	r.next[key] = scanRotationPosition{next: (start + 1) % count, cycle: r.cycles[key.group]}
	return start
}

// EndCycle forgets the shard's positions that no visit used during the cycle that just ended.
func (r *scanRotation) EndCycle(group int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	current := r.cycles[group]
	for key, pos := range r.next {
		if key.group == group && pos.cycle != current {
			delete(r.next, key)
		}
	}
	if r.cycles == nil {
		r.cycles = make(map[int]uint64)
	}
	r.cycles[group] = current + 1
}

// len reports how many positions are remembered.
func (r *scanRotation) len() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.next)
}
