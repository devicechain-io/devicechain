// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"

	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/test/msgtest"
	"github.com/stretchr/testify/require"
)

// 🔴 THE DEVICE-BY-TOKEN CACHE'S EVICTIONS REACH THE RESOLVER'S GENERATION HOOKS, through
// NewCachedApi and nothing else. That is what lets the resolver keep a device's hold on its
// token between events: a delete (here, or broadcast from another replica) drops it with the
// device's entry. A tenant-wide eviction and a reconnect flush name no token, so they drop
// everything.
func TestDeviceByTokenEvictionsReachTheGenerationHooks(t *testing.T) {
	api := NewApi(nil)
	var evicted []string
	flushes := 0
	api.SetDeviceGenerationInvalidator(func(tenant, token string) {
		evicted = append(evicted, tenant+"/"+token)
	}, func() { flushes++ })
	cache := msgtest.NewMemoryKV().NewCache()
	NewCachedApi(api, &Caches{DeviceByToken: cache})
	ctx := context.Background()

	require.NoError(t, cache.Delete(ctx, deviceByTokenKey("acme", "dev|with|bars")))
	require.Equal(t, []string{"acme/dev|with|bars"}, evicted)

	evicted = nil
	require.NoError(t, cache.DeleteMany(ctx, []string{deviceByTokenKey("acme", "a"), deviceByTokenKey("other", "b")}))
	require.ElementsMatch(t, []string{"acme/a", "other/b"}, evicted)
	require.Zero(t, flushes)

	api.deviceByTokenEvicted(messaging.CacheEviction{Tenant: "acme", All: true})
	api.deviceByTokenEvicted(messaging.CacheEviction{All: true})
	require.Equal(t, 2, flushes)

	evicted = nil
	api.deviceByTokenEvicted(messaging.CacheEviction{Tenant: "acme", Keys: []string{deviceByTokenKey("other", "x")}})
	require.Empty(t, evicted, "a key filed under another tenant is not this tenant's token")
}
