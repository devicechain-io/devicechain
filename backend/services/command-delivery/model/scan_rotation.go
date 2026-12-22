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
	undo    rotationUndo
}

// rotationUndo is what the latest Next changed, so that a turn the tick cut short can be
// served again from the same question instead of spending a page occurrence.
type rotationUndo struct {
	valid    bool
	page     int
	appended bool
	prev     string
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
	pages.undo = rotationUndo{valid: true, page: page, appended: page == len(pages.last)}
	if page == len(pages.last) {
		pages.last = append(pages.last, sorted[0])
		return 0
	}
	pages.undo.prev = pages.last[page]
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

// Begin forgets what the tenant's previous Next changed, so that Undo after a turn that
// never called Next changes nothing.
func (r *scanRotation) Begin(group int, tenant string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if pages := r.tenants[scanTenant{group, tenant}]; pages != nil {
		pages.undo.valid = false
	}
}

// Undo takes back the latest Next of the tenant, once.
func (r *scanRotation) Undo(group int, tenant string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	pages := r.tenants[scanTenant{group, tenant}]
	if pages == nil || !pages.undo.valid {
		return
	}
	u := pages.undo
	pages.undo.valid = false
	pages.visited = u.page
	if u.appended {
		pages.last = pages.last[:u.page]
	} else {
		pages.last[u.page] = u.prev
	}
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
