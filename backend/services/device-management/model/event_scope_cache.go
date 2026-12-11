// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"

	"github.com/devicechain-io/dc-microservice/messaging"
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

func readScopeCache[T any](ctx context.Context, cache *messaging.Cache, key string,
	clone func(*T) *T, memoryOnly bool) (*T, bool, bool) {
	version := eventScopeVersion(ctx)
	if version == "" {
		return readCache(ctx, cache, key, clone, memoryOnly)
	}
	entry, answered, settled := readSharedCache(ctx, cache, eventScopeCacheKey(key),
		func(data []byte) (*eventScopeEntry[T], error) {
			entry := new(eventScopeEntry[T])
			err := json.Unmarshal(data, entry)
			return entry, err
		}, memoryOnly)
	if !answered || entry.Version != version {
		return nil, false, settled
	}
	return clone(&entry.Value), true, true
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
