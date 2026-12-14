// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"

	"github.com/devicechain-io/dc-microservice/messaging"
	"golang.org/x/sync/singleflight"
)

// EventScopeVersion is a tenant's graph version (event_scope_versions). The graph tables'
// deferred trigger moves it whenever a write could change an event's tracked relationships,
// memberships or the scoped-groups gate; CurrentDeviceTokens reads it in the same statement
// as the device tokens. Nothing in Go writes it.
type EventScopeVersion struct {
	TenantId string `gorm:"primaryKey;size:128"`
	Version  string `gorm:"not null"`
}

type eventScopeVersionKey struct{}

// WithEventScopeVersion binds the graph reads of one event to the version read with
// its current device token. The empty version never authorizes a cache hit.
func WithEventScopeVersion(ctx context.Context, version string) context.Context {
	return context.WithValue(ctx, eventScopeVersionKey{}, version)
}

func eventScopeVersion(ctx context.Context) string {
	version, _ := ctx.Value(eventScopeVersionKey{}).(string)
	return version
}

type eventScopeEntry[T any] struct {
	Version string
	Value   T
}

// Separate the wire shapes during rolling upgrades and keep the tenant first
// so the v1.15 KV purge still finds both forms.
func eventScopeCacheKey(key string) string { return key + "|event" }

// A cache key carries its tenant. The read kind distinguishes keys in different buckets,
// and the live version keeps events admitted after a graph change out of older flights.
func eventScopeFlightKey(k heldKey, version string) string {
	return strconv.Itoa(int(k.kind)) + "|" + k.key + "|" + version
}

func readScopeCache[T any](ctx context.Context, fills *singleflight.Group, cache *messaging.Cache, k heldKey,
	clone func(*T) *T, memoryOnly bool) (*T, bool, bool) {
	version := eventScopeVersion(ctx)
	if version == "" {
		return readCache(ctx, cache, k.key, clone, memoryOnly)
	}
	entry, settled := readScopeEntry[T](ctx, cache, k.key, version, true)
	if !settled && !memoryOnly {
		// Read-ahead shares the KV read on a cold key. SQL is deferred until the
		// resolver uses the lookup, so speculative reads never start a refill.
		out, err, _ := joinScopeFlight(ctx, fills, "scope-read|"+eventScopeFlightKey(k, version), func() (any, error) {
			entry, _ := readScopeEntry[T](ctx, cache, k.key, version, false)
			if entry == nil && ctx.Err() != nil {
				// The leader's event ended: its miss says nothing about the bucket.
				return nil, ctx.Err()
			}
			return entry, nil
		})
		entry, settled = nil, true
		switch {
		case err == nil:
			entry = out.(*eventScopeEntry[T])
		case ctx.Err() == nil:
			// The leader's event ended before its GET answered. This caller's has not,
			// so it asks the bucket itself rather than sending a valid entry to SQL.
			entry, _ = readScopeEntry[T](ctx, cache, k.key, version, false)
		}
		// A caller that stopped waiting holds no read: a settled miss, so its lookup goes
		// to the load path, which returns its context's error.
	}
	if entry == nil {
		return nil, false, settled
	}
	return clone(&entry.Value), true, true
}

func readScopeEntry[T any](ctx context.Context, cache *messaging.Cache, key, version string,
	memoryOnly bool) (*eventScopeEntry[T], bool) {
	entry, answered, settled := readSharedCache(ctx, cache, eventScopeCacheKey(key),
		func(data []byte) (*eventScopeEntry[T], error) {
			entry := new(eventScopeEntry[T])
			err := json.Unmarshal(data, entry)
			return entry, err
		}, memoryOnly)
	if !answered || entry.Version != version {
		return nil, settled
	}
	return entry, true
}

func loadScopeCache[T any](ctx context.Context, fills *singleflight.Group, cache *messaging.Cache, k heldKey,
	clone func(*T) *T, load func() (*T, error)) (*T, error) {
	refill := func() (*T, error) {
		gen := cache.Generation()
		value, err := load()
		if err == nil && value != nil {
			storeScopeCache(ctx, cache, k.key, *value, gen)
		}
		if err != nil && ctx.Err() != nil {
			// Name the leader's ended context whatever the driver wrapped it in, so a
			// joiner whose own context is live retries rather than inheriting the failure.
			err = errors.Join(err, ctx.Err())
		}
		return value, err
	}
	version := eventScopeVersion(ctx)
	if version == "" {
		return refill()
	}
	flightKey := "scope-load|" + eventScopeFlightKey(k, version)
	loadOnce := func() (any, error) {
		// A caller whose read-ahead missed may arrive after the flight completed.
		// Check memory again for its version without a second KV round trip.
		if entry, _ := readScopeEntry[T](ctx, cache, k.key, version, true); entry != nil {
			return &entry.Value, nil
		}
		return refill()
	}
	// Only an ended leader is retried. Any other failure is the database's answer for this
	// key now, and every joiner takes it: retrying each joiner would turn one database error
	// into the per-event stampede this flight exists to prevent, at the moment the database
	// is least able to take it.
	out, err, shared := joinScopeFlight(ctx, fills, flightKey, loadOnce)
	// As with profile fills, a live waiter can retry under its own context if
	// the leader's context ended. Keep retries bounded.
	for attempt := 0; attempt < 3 && shared && ctx.Err() == nil &&
		(errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)); attempt++ {
		out, err, shared = joinScopeFlight(ctx, fills, flightKey, loadOnce)
	}
	if err != nil {
		return nil, err
	}
	value := out.(*T)
	if value != nil {
		// The flight and the cache can both share this value. Give every caller
		// its own copy, just as on a cache hit.
		return clone(value), nil
	}
	return nil, nil
}

// joinScopeFlight leads or joins the flight for key and waits for it under the caller's
// OWN context: an event that ends stops waiting at once, and the flight carries on for the
// callers still waiting. singleflight forgets a key when its flight returns, so the group
// holds only flights in progress, never one entry per tenant or key served. A caller that
// stopped waiting leaves its one-slot result channel registered until that flight returns,
// which the database's statement timeout bounds.
func joinScopeFlight(ctx context.Context, fills *singleflight.Group, key string,
	fn func() (any, error)) (any, error, bool) {
	select {
	case r := <-fills.DoChan(key, fn):
		return r.Val, r.Err, r.Shared
	case <-ctx.Done():
		return nil, ctx.Err(), false
	}
}

func storeScopeCache[T any](ctx context.Context, cache *messaging.Cache, key string, value T, generation uint64) {
	if version := eventScopeVersion(ctx); version != "" {
		key = eventScopeCacheKey(key)
		// A miss reads SQL after the token/version statement. If a write commits in
		// between, a late fill still carries only the earlier version. An event whose
		// token read saw the commit will reject the fill, regardless of eviction.
		_ = cache.SetIfUnchanged(ctx, key, eventScopeEntry[T]{Version: version, Value: value}, generation)
		return
	}
	_ = cache.SetIfUnchanged(ctx, key, value, generation)
}
