// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package integration

import (
	"errors"
	"strings"
	"sync"

	"golang.org/x/sync/singleflight"
)

// A concurrent refusal detached this lookup before its answer could be used.
var errLookupInvalidated = errors.New("integration lookup invalidated; retry")

// flightIsCurrent must be called under the lock that protects the flight map.
// Checking identity keeps a detached flight from publishing over its replacement.
func flightIsCurrent[F any](flights map[string]*F, key string, flight *F) bool {
	return flights[key] == flight
}

// Keep pending lookups and their cached answers under the same credential.
// Reuse the pre-check's digest so neither map retains the bearer itself.
func lookupPrefix(tenant, integration, bearer string) string {
	return cacheKey(tenant, integration, bearer) + "\x00"
}

// Devices and Decoders share the lifecycle of flights. Only credentials with
// callers still waiting need a group. Each group deduplicates by lookup.
type lookupCache[E any] struct {
	mu      sync.Mutex
	entries map[string]E
	flights map[string]*lookupFlight
}

type lookupFlight struct {
	sf      singleflight.Group
	callers int
}

func newLookupCache[E any]() lookupCache[E] {
	return lookupCache[E]{entries: make(map[string]E), flights: make(map[string]*lookupFlight)}
}

func (c *lookupCache[E]) joinLocked(prefix string) *lookupFlight {
	f := c.flights[prefix]
	if f == nil {
		f = &lookupFlight{}
		c.flights[prefix] = f
	}
	f.callers++
	return f
}

// leaveLocked checks validity for each waiter, including those woken by a
// completion that raced with Forget.
func (c *lookupCache[E]) leaveLocked(prefix string, f *lookupFlight) bool {
	f.callers--
	current := flightIsCurrent(c.flights, prefix, f)
	if current && f.callers == 0 {
		delete(c.flights, prefix)
	}
	return current
}

func (c *lookupCache[E]) forget(tenant, integration, bearer string) {
	prefix := lookupPrefix(tenant, integration, bearer)
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.flights, prefix)
	for key := range c.entries {
		if strings.HasPrefix(key, prefix) {
			delete(c.entries, key)
		}
	}
}
