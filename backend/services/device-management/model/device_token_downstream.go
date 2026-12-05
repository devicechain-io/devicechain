// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"sync"
	"time"
)

// tokenWindowTTL is how long a replica trusts its copy of the retention window. The prune pass
// reads it every pass while any tombstone exists, so a change to stream retention reaches every
// replica's refusals within this long.
const tokenWindowTTL = 2 * time.Minute

// tokenWindowCache holds the broker's retention window for token reuse. The window is the
// instance's: it is read from the streams' live retention, the same for every tenant. Its age is
// measured on the wall clock, never on the deletion clock tests move.
type tokenWindowCache struct {
	mu         sync.Mutex
	window     time.Duration
	readAt     time.Time
	refreshing bool
	now        func() time.Time
}

// get reads only the replica's copy unless fill permits refreshing it. A refresh in
// progress makes the window unknown to other callers, including registrations.
func (c *tokenWindowCache) get(ctx context.Context, broker TokenQuarantineBroker, tenant string, fill bool) (time.Duration, bool) {
	if fill {
		return c.refresh(ctx, broker, tenant, false)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cachedLocked()
}

func (c *tokenWindowCache) clock() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

func (c *tokenWindowCache) cachedLocked() (time.Duration, bool) {
	if c.refreshing || c.readAt.IsZero() || c.clock().Sub(c.readAt) >= tokenWindowTTL {
		return 0, false
	}
	return c.window, true
}

// refresh allows one broker read at a time and leaves the cache lock free during I/O.
// Expiry requests a live read. A concurrent refresh leaves that decision for a later pass.
func (c *tokenWindowCache) refresh(ctx context.Context, broker TokenQuarantineBroker, tenant string, live bool) (time.Duration, bool) {
	c.mu.Lock()
	if c.refreshing || broker == nil {
		c.mu.Unlock()
		return 0, false
	}
	if window, ok := c.cachedLocked(); !live && ok {
		c.mu.Unlock()
		return window, true
	}
	c.refreshing = true
	c.mu.Unlock()

	window, err := broker.DownstreamWindow(ctx, tenant)

	c.mu.Lock()
	defer c.mu.Unlock()
	c.refreshing = false
	if err != nil || window <= 0 {
		c.window, c.readAt = 0, time.Time{}
		return 0, false
	}
	c.window, c.readAt = window, c.clock()
	return window, true
}
