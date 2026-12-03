// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
)

// The never-held short-circuit uses a real generation-zero answer to stamp enqueue evidence for
// devices the validator has confirmed exist. The synthesized ADMITTED evidence cannot authorize
// dispatch. A first hold can be hidden by this cache for at most two seconds by default: every
// proof expires two seconds after its question was sent, regardless of response time or cache hits.
//
// During the final quarter of the proof's lifetime, a hit starts one background refresh per
// tenant. Enqueues can use the proof until its hard ceiling. If the refresh is still running at
// expiry, eligible enqueues record evidence as unavailable. A cache miss with no refresh running
// uses the ordinary bounded foreground read. A failed refresh or an answer without a clean
// never-held proof invalidates the entry. Held tenants' verdicts are read per enqueue.
const (
	DefaultControlEvidenceNeverHeldTTL = 2 * time.Second
	neverHeldMaxTenants                = 4096
)

// neverHeldTenants is the set of tenants a recent real answer showed to have no claim head. The
// zero value is ready to use, and a nil one remembers nothing.
type neverHeldTenants struct {
	mu      sync.Mutex
	entries map[string]neverHeldEntry
}

type neverHeldEntry struct {
	until      time.Time
	refreshing bool
}

type neverHeldState uint8

const (
	neverHeldMiss neverHeldState = iota
	neverHeldHit
	neverHeldRefreshPending
)

// lookup checks the proof and reserves a refresh under the same lock. When it reserves a
// refresh, it returns the deadline of the proof being refreshed.
func (c *neverHeldTenants) lookup(tenant string, now time.Time, window time.Duration) (neverHeldState, time.Time) {
	if c == nil {
		return neverHeldMiss, time.Time{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[tenant]
	if !ok {
		return neverHeldMiss, time.Time{}
	}
	if !now.Before(entry.until) {
		if entry.refreshing {
			return neverHeldRefreshPending, time.Time{}
		}
		delete(c.entries, tenant)
		return neverHeldMiss, time.Time{}
	}
	if entry.refreshing || now.Before(entry.until.Add(-window/4)) {
		return neverHeldHit, time.Time{}
	}
	entry.refreshing = true
	c.entries[tenant] = entry
	return neverHeldHit, entry.until
}

// learn remembers tenant until the given time. A full table drops what has expired and, when
// nothing can be dropped, leaves the new tenant uncached. In-flight refreshes keep their slots.
func (c *neverHeldTenants) learn(tenant string, until, now time.Time) {
	if c == nil || !now.Before(until) {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[string]neverHeldEntry)
	}
	entry, known := c.entries[tenant]
	if !known && len(c.entries) >= neverHeldMaxTenants {
		for t, cached := range c.entries {
			if !cached.refreshing && !now.Before(cached.until) {
				delete(c.entries, t)
			}
		}
		if len(c.entries) >= neverHeldMaxTenants {
			return
		}
	}
	if until.After(entry.until) {
		entry.until = until
		c.entries[tenant] = entry
	}
}

func (c *neverHeldTenants) forget(tenant string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	entry := c.entries[tenant]
	if entry.refreshing {
		entry.until = time.Time{}
		c.entries[tenant] = entry
	} else {
		delete(c.entries, tenant)
	}
}

func (c *neverHeldTenants) finishRefresh(tenant string, previous, until, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry := c.entries[tenant]
	entry.refreshing = false
	// A foreground read can already have replaced or invalidated the proof.
	if entry.until.Equal(previous) {
		entry.until = until
	}
	if entry.until.After(now) {
		c.entries[tenant] = entry
	} else {
		delete(c.entries, tenant)
	}
}

func (c *neverHeldTenants) size() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}

func (api *Api) cachedNeverHeld(tenant string, window time.Duration, chunk []string, pointKey string,
	effect ControlEffect) neverHeldState {
	state, previous := api.neverHeld.lookup(tenant, api.evidenceNow(), window)
	if !previous.IsZero() {
		read := api.ControlEvidence.ReadControlEvidence
		timeout := api.evidenceCallTimeout()
		go func() {
			// This read is tenant-scoped and has its own deadline. The enqueue may finish first.
			ctx, cancel := context.WithTimeout(core.WithTenant(context.Background(), tenant), timeout)
			defer cancel()
			sent := api.evidenceNow()
			answer, err := read(ctx, chunk, pointKey, effect)
			var until time.Time
			if err == nil && ctx.Err() == nil && neverHeldProof(chunk, answer) {
				until = sent.Add(window)
			}
			api.neverHeld.finishRefresh(tenant, previous, until, api.evidenceNow())
		}()
	}
	return state
}

// neverHeldEvidence is what the short-circuit stamps: what device-management answers for an
// existing device of a tenant with no claim head.
var neverHeldEvidence = ControlEvidence{WouldRefuse: string(control.OutcomeAdmitted), Generation: 0}

// neverHeldProof reports whether a real answer about chunk proves the tenant has no claim head:
// at least one device was judged, every device judged was ADMITTED at generation 0, and none was
// unavailable. Anything else proves nothing and the caller forgets the tenant.
func neverHeldProof(chunk []string, answer ControlEvidenceAnswer) bool {
	if answer.Unavailable != 0 {
		return false
	}
	judged := 0
	for _, device := range chunk {
		found, ok := answer.Evidence[device]
		if !ok {
			continue
		}
		if found != neverHeldEvidence {
			return false
		}
		judged++
	}
	return judged > 0
}

// neverHeldWindow is the hard age limit for never-held proof. It returns false when the short-circuit is
// off.
func (api *Api) neverHeldWindow() (time.Duration, bool) {
	switch {
	case api.ControlEvidenceNeverHeldTTL < 0:
		return 0, false
	case api.ControlEvidenceNeverHeldTTL > 0:
		return api.ControlEvidenceNeverHeldTTL, true
	}
	return DefaultControlEvidenceNeverHeldTTL, true
}

func (api *Api) evidenceNow() time.Time {
	if api.controlEvidenceNow != nil {
		return api.controlEvidenceNow()
	}
	return time.Now()
}
