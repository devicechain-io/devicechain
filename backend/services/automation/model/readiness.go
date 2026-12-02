// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"sync"
	"time"
)

const (
	// ReadinessTTL is how long a tenant's answered readiness (true or false) is reused: every
	// intent of the tenant shares one answer, and device-management is asked at most once per
	// tenant in this long, per pod.
	ReadinessTTL = 10 * time.Minute
	// ReadinessUnknownTTL is how long "no answer" is reused. It is short, so a tenant recovers
	// soon after device-management does, and long enough that fifty due intents of one tenant do
	// not each repeat a call that just failed.
	ReadinessUnknownTTL = 30 * time.Second
)

// ReadinessCache answers "could a bulk change start in this tenant now?" for evaluations, asking
// device-management at most once per tenant per TTL.
//
// 🔴 THREE VALUES, AND UNKNOWN IS NEVER FOLDED INTO EITHER. Get returns true or false only when
// device-management answered so. An answered null, a busy or timed-out seam, an older
// device-management that does not serve the query and a transport failure are all nil, with a
// sentinel saying which. No error path passes through a zero-value bool.
type ReadinessCache struct {
	// TTL and UnknownTTL override ReadinessTTL and ReadinessUnknownTTL when positive.
	TTL        time.Duration
	UnknownTTL time.Duration
	// Now is the cache's clock; nil is the process clock.
	Now func() time.Time

	mu      sync.Mutex
	entries map[string]readinessEntry
	// flights holds one channel per tenant being asked right now, closed when the answer is in,
	// so two workers evaluating one tenant share a single call.
	flights map[string]chan struct{}
}

type readinessEntry struct {
	ready *bool
	code  string
	until time.Time
}

// NewReadinessCache builds an empty cache with the default lifetimes.
func NewReadinessCache() *ReadinessCache { return &ReadinessCache{} }

func (c *ReadinessCache) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// Get returns the tenant's readiness: a non-nil answer when device-management said true or false,
// and nil with a failure sentinel when nothing is known. ctx must carry the tenant, as every seam
// call's does.
func (c *ReadinessCache) Get(ctx context.Context, tenant string, obs Observer) (ready *bool, code string) {
	for {
		c.mu.Lock()
		if c.entries == nil {
			c.entries, c.flights = map[string]readinessEntry{}, map[string]chan struct{}{}
		}
		now := c.now()
		if e, ok := c.entries[tenant]; ok {
			if now.Before(e.until) {
				c.mu.Unlock()
				return copyBool(e.ready), e.code
			}
			delete(c.entries, tenant)
		}
		if flight, ok := c.flights[tenant]; ok {
			c.mu.Unlock()
			select {
			case <-flight:
				continue
			case <-ctx.Done():
				return nil, FailDeadline
			}
		}
		flight := make(chan struct{})
		c.flights[tenant] = flight
		c.mu.Unlock()

		entry := c.ask(ctx, obs)

		c.mu.Lock()
		delete(c.flights, tenant)
		// A caller whose own context ended learned nothing about the tenant: its failure is not
		// kept, and whoever waited asks for itself.
		if ctx.Err() == nil {
			entry.until = c.now().Add(c.lifetime(entry.ready != nil))
			c.entries[tenant] = entry
		}
		c.mu.Unlock()
		close(flight)
		return copyBool(entry.ready), entry.code
	}
}

func (c *ReadinessCache) lifetime(answered bool) time.Duration {
	if answered {
		return orDefault(c.TTL, ReadinessTTL)
	}
	return orDefault(c.UnknownTTL, ReadinessUnknownTTL)
}

// ask makes the one call. Only an answered true or false leaves ready non-nil.
func (c *ReadinessCache) ask(ctx context.Context, obs Observer) readinessEntry {
	answer, err := callSeam(ctx, 0, func() (ReadinessAnswer, error) { return obs.Readiness(ctx) })
	switch {
	case err != nil:
		return readinessEntry{code: failureCode(err)}
	case answer.Ready == nil:
		return readinessEntry{code: FailReadinessUnknown}
	}
	return readinessEntry{ready: copyBool(answer.Ready)}
}

func copyBool(v *bool) *bool {
	if v == nil {
		return nil
	}
	b := *v
	return &b
}
