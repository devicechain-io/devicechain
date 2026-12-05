// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import "sync"

const mqtt5AdmittedRemembered = 1 << 16

// admittedSet remembers a bounded history of Preview records that passed the ingest ceilings.
type admittedSet struct {
	mu    sync.Mutex
	seen  map[string]struct{}
	order []string
	next  int
}

func newAdmittedSet(limit int) *admittedSet {
	return &admittedSet{seen: make(map[string]struct{}), order: make([]string, 0, limit)}
}

func (a *admittedSet) has(id string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	_, ok := a.seen[id]
	return ok
}

func (a *admittedSet) add(id string) {
	if id == "" {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, ok := a.seen[id]; ok {
		return
	}
	if len(a.order) < cap(a.order) {
		a.order = append(a.order, id)
	} else {
		delete(a.seen, a.order[a.next])
		a.order[a.next] = id
		a.next = (a.next + 1) % len(a.order)
	}
	a.seen[id] = struct{}{}
}
