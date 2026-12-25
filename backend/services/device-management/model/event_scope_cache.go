// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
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
		out, err, _ := joinCacheFlight(ctx, fills, "scope-read|"+eventScopeFlightKey(k, version), func() (any, error) {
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
	value, err := retryCacheFill(ctx, cache.Generation, func(gen uint64, retry bool) (*cacheLoadResult[*T], error) {
		storeCtx := ctx
		if retry && eventScopeVersion(ctx) != "" {
			// The graph may have moved past this event's version. Share the
			// ordinary unversioned load without writing to the versioned key.
			storeCtx = WithEventScopeVersion(ctx, "")
		}
		version := eventScopeVersion(storeCtx)
		flightKey := "scope-load|" + eventScopeFlightKey(k, version) + "|" + strconv.FormatUint(gen, 10)
		return joinCacheLoad(ctx, fills, flightKey, !retry, func() (*T, error) {
			// Bare entries may predate the event's graph version. Only a
			// matching version can answer a refill from memory.
			if version != "" {
				if entry, _ := readScopeEntry[T](ctx, cache, k.key, version, true); entry != nil {
					return &entry.Value, nil
				}
			}
			value, err := load()
			if err == nil && value != nil {
				storeScopeCache(storeCtx, cache, k.key, *value, gen)
			}
			return value, err
		})
	})
	if value != nil {
		// The flight and the cache can both share this value. Give every caller
		// its own copy, just as on a cache hit.
		return clone(value), nil
	}
	return nil, err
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
