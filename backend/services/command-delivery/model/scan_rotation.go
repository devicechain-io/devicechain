// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"slices"
	"strings"
	"sync"
)

// scanRotation remembers which question went first on each page a tenant visited.
// The same questions can occur on several pages, and a page's questions can change
// between cycles. Count visits separately for each tenant on each shard so neither
// a repeated set nor ticks spent elsewhere advance another page's turn.
type scanRotation struct {
	mu      sync.Mutex
	tenants map[scanTenant]*scanPages
}

type scanTenant struct {
	group  int
	tenant string
}

type scanPages struct {
	visited int
	last    []string // Last starting question by page occurrence, starting at zero.
}

// questionName spells one question: its point and every part of the effect.
func questionName(point string, effect ControlEffect) string {
	return strings.Join([]string{point, string(effect.Class), string(effect.Kind), effect.Writer}, "\x1f")
}

// Next starts after the last starting name, even if that question has gone away.
// A single question still occupies a page and gets a turn.
func (r *scanRotation) Next(group int, tenant string, sorted []string) int {
	if len(sorted) == 0 {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.tenants == nil {
		r.tenants = make(map[scanTenant]*scanPages)
	}
	key := scanTenant{group, tenant}
	pages := r.tenants[key]
	if pages == nil {
		pages = &scanPages{}
		r.tenants[key] = pages
	}
	page := pages.visited
	pages.visited++
	if page == len(pages.last) {
		pages.last = append(pages.last, sorted[0])
		return 0
	}
	start := 0
	for i, name := range sorted {
		if name > pages.last[page] {
			start = i
			break
		}
	}
	pages.last[page] = sorted[start]
	return start
}

// EndCycle forgets absent tenants and any trailing pages the shard no longer visits.
func (r *scanRotation) EndCycle(group int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for key, pages := range r.tenants {
		if key.group != group {
			continue
		}
		if pages.visited == 0 {
			delete(r.tenants, key)
			continue
		}
		if pages.visited < len(pages.last) {
			pages.last = slices.Clone(pages.last[:pages.visited])
		}
		pages.visited = 0
	}
}
