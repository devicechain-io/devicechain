// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"sort"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

// evictionLog records what OnEviction reported, in order.
type evictionLog struct {
	mu   sync.Mutex
	seen []CacheEviction
}

func (l *evictionLog) record(e CacheEviction) {
	l.mu.Lock()
	defer l.mu.Unlock()
	keys := append([]string(nil), e.Keys...)
	sort.Strings(keys)
	l.seen = append(l.seen, CacheEviction{Tenant: e.Tenant, Keys: keys, All: e.All})
}

func (l *evictionLog) all() []CacheEviction {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]CacheEviction(nil), l.seen...)
}

// Every way an entry leaves memory because something changed is reported: this replica's
// Delete and DeleteMany (one notice per tenant), another replica's broadcast, a tenant's
// erasure, and a reconnect flush (All with no tenant). Each is told after the entry is gone.
func TestOnEvictionHearsEveryChangeThatDropsAnEntry(t *testing.T) {
	c, _ := localCacheOver(newCountingStore())
	c.followUpDelay = 0
	log := &evictionLog{}
	mustSet(t, c, "acme|dev", "v")
	c.OnEviction(func(e CacheEviction) {
		var v string
		found, err := c.GetFromMemory("acme|dev", &v)
		require.NoError(t, err)
		require.False(t, found, "the notice came before the entry left memory")
		log.record(e)
	})

	require.NoError(t, c.Delete(context.Background(), "acme|dev"))
	require.NoError(t, c.DeleteMany(context.Background(), []string{"acme|dev", "acme|b", "other|c"}))
	c.applyEviction(CacheEviction{Tenant: "acme", Keys: []string{"acme|dev"}})
	c.applyEviction(CacheEviction{Tenant: "acme", All: true})
	c.flushLocal()

	got := log.all()
	require.Len(t, got, 6)
	require.Equal(t, CacheEviction{Tenant: "acme", Keys: []string{"acme|dev"}}, got[0])
	require.ElementsMatch(t, []CacheEviction{
		{Tenant: "acme", Keys: []string{"acme|b", "acme|dev"}},
		{Tenant: "other", Keys: []string{"other|c"}},
	}, got[1:3])
	require.Equal(t, CacheEviction{Tenant: "acme", Keys: []string{"acme|dev"}}, got[3])
	require.Equal(t, CacheEviction{Tenant: "acme", All: true}, got[4])
	require.Equal(t, CacheEviction{All: true}, got[5], "a reconnect flush names every tenant")

	c.OnEviction(nil)
	require.NoError(t, c.Delete(context.Background(), "acme|dev"))
	require.Len(t, log.all(), 6, "nil stops the notices")
}

// Over a real broker: a Delete on one replica reaches the other replica's OnEviction, which is
// what lets an answer derived from the entry be dropped on every replica.
func TestOnEvictionHearsAnotherReplicasDelete(t *testing.T) {
	url := evictRig(t)
	store := newCountingStore()
	a := replicaOver(t, url, store)
	b := replicaOver(t, url, store)
	log := &evictionLog{}
	b.OnEviction(log.record)

	require.NoError(t, a.Delete(context.Background(), "acme|dev"))
	eventually(t, "replica B was never told of replica A's delete", func() bool {
		for _, e := range log.all() {
			if e.Tenant == "acme" && len(e.Keys) == 1 && e.Keys[0] == "acme|dev" {
				return true
			}
		}
		return false
	})
}
