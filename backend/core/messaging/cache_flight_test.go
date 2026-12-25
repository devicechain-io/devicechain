// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"errors"
	"testing"

	"github.com/nats-io/nats.go/jetstream"
)

// A write to ANOTHER key while a read is in flight (every cache-aside fill is one) does not
// repeat the read: the bucket is asked once.
func TestAWriteToAnotherKeyDoesNotRepeatARead(t *testing.T) {
	ctx := context.Background()
	store := newCountingStore()
	store.seed("acme|dev", `"v"`)
	c, _ := localCacheOver(store)
	store.beforeGet = func() {
		if err := c.Set(ctx, "acme|other", "x"); err != nil {
			t.Error(err)
		}
		c.local.invalidate("acme|third")
	}
	if v, found := mustGet(t, c, "acme|dev"); !found || v != "v" {
		t.Fatalf("read = (%q, %v), want (v, true)", v, found)
	}
	if n := store.gets.Load(); n != 1 {
		t.Fatalf("bucket gets = %d, want 1: a write to another key repeated the read", n)
	}
}

// An eviction of the key's tenant, or of everything, while a read is in flight repeats it.
func TestATenantEvictionOrClearDuringAReadRepeatsIt(t *testing.T) {
	for name, evict := range map[string]func(c *Cache){
		"tenant": func(c *Cache) { c.local.invalidateTenant("acme") },
		"clear":  func(c *Cache) { c.local.clear() },
	} {
		t.Run(name, func(t *testing.T) {
			store := newCountingStore()
			store.seed("acme|dev", `"old"`)
			c, _ := localCacheOver(store)
			first := true
			store.beforeGet = func() {
				if first {
					first = false
					evict(c)
				}
			}
			store.afterGet = func() { store.seed("acme|dev", `"new"`) }
			if v, found := mustGet(t, c, "acme|dev"); !found || v != "new" {
				t.Fatalf("read = (%q, %v), want (new, true)", v, found)
			}
			if n := store.gets.Load(); n != 2 {
				t.Fatalf("bucket gets = %d, want 2", n)
			}
		})
	}
}

// Nothing is left registered once a read has finished, however it ended.
func TestNoReadIsLeftInFlight(t *testing.T) {
	ctx := context.Background()
	store := newCountingStore()
	store.seed("acme|dev", `"v"`)
	c, _ := localCacheOver(store)
	empty := func(what string) {
		t.Helper()
		c.local.mu.Lock()
		defer c.local.mu.Unlock()
		if n := len(c.local.flights); n != 0 {
			t.Fatalf("%d reads still registered after %s", n, what)
		}
	}
	mustGet(t, c, "acme|dev")
	empty("a hit")
	if _, found := mustGet(t, c, "acme|absent"); found {
		t.Fatal("found an absent key")
	}
	empty("a miss")
	if _, found, err := GetCloned(ctx, c, "acme|absent", func(v *string) *string { return v }); found || err != nil {
		t.Fatal(found, err)
	}
	empty("a typed miss")

	failing := &scriptedStore{get: func(context.Context, string) (jetstream.KeyValueEntry, error) {
		return nil, errors.New("boom")
	}}
	c2, _ := localCacheOver(failing)
	var v string
	if _, err := c2.Get(ctx, "acme|dev", &v); err == nil {
		t.Fatal("want an error")
	}
	c = c2
	empty("an error")
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	_, _ = c2.Get(cancelled, "acme|dev", &v)
	empty("a cancelled context")
}
