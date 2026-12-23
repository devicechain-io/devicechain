// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/test/msgtest"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/stretchr/testify/require"
	"golang.org/x/sync/singleflight"
	"gorm.io/gorm"
)

type heldScopeGet struct {
	*msgtest.MemoryKV
	release <-chan struct{}
	// honourCancel ends a held GET when its caller's context does, as a real bucket does.
	honourCancel bool
}

func (kv *heldScopeGet) Get(ctx context.Context, key string) (jetstream.KeyValueEntry, error) {
	if kv.honourCancel {
		select {
		case <-kv.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	} else {
		<-kv.release
	}
	return kv.MemoryKV.Get(context.WithoutCancel(ctx), key)
}

func TestColdEventScopeReadsShareTheBucketLookup(t *testing.T) {
	release := make(chan struct{})
	kv := &heldScopeGet{MemoryKV: msgtest.NewMemoryKV(), release: release}
	capi := NewCachedApi(nil, &Caches{ScopedGroupsExist: messaging.NewCacheOver(kv)})
	ctx := WithEventScopeVersion(t.Context(), "v1")
	const events = 16
	miss := make(chan bool, events)
	var ready sync.WaitGroup
	ready.Add(events)
	for range events {
		go func() {
			ready.Done()
			_, answered, settled := capi.cachedAnyScopedGroups(ctx, "acme", false)
			miss <- !answered && settled
		}()
	}
	ready.Wait()
	time.Sleep(250 * time.Millisecond) // Leave the cold lookup open for the other readers.
	close(release)
	for range events {
		require.True(t, <-miss)
	}
	require.Equal(t, 1, kv.Gets, "one KV GET for concurrent misses of the same graph key and version")
}

func TestAColdBucketReadIsSharedOnlyWithinItsVersion(t *testing.T) {
	release := make(chan struct{})
	kv := &heldScopeGet{MemoryKV: msgtest.NewMemoryKV(), release: release}
	// Another replica filled the bucket under the version before a revocation; this
	// replica holds nothing in memory.
	older := WithEventScopeVersion(t.Context(), "before-revocation")
	filler := messaging.NewCacheOver(kv.MemoryKV)
	storeScopeCache(older, filler, "acme", true, filler.Generation())
	capi := NewCachedApi(nil, &Caches{ScopedGroupsExist: messaging.NewCacheOver(kv)})

	type read struct{ value, answered bool }
	reader := func(ctx context.Context) <-chan read {
		done := make(chan read, 1)
		go func() {
			value, answered, _ := capi.cachedAnyScopedGroups(ctx, "acme", false)
			done <- read{value, answered}
		}()
		return done
	}
	before := reader(older)
	time.Sleep(100 * time.Millisecond) // Hold the older event's GET open.
	after := reader(WithEventScopeVersion(t.Context(), "after-revocation"))
	time.Sleep(100 * time.Millisecond) // Give the newer event the chance to join it.
	close(release)
	require.Equal(t, read{true, true}, <-before)
	require.False(t, (<-after).answered, "an event admitted after the revocation took the older version's entry")
}

func TestALiveReaderAsksTheBucketWhenTheReadLeaderEnded(t *testing.T) {
	release := make(chan struct{})
	kv := &heldScopeGet{MemoryKV: msgtest.NewMemoryKV(), release: release, honourCancel: true}
	version := WithEventScopeVersion(t.Context(), "v1")
	filler := messaging.NewCacheOver(kv.MemoryKV)
	storeScopeCache(version, filler, "acme", true, filler.Generation())
	capi := NewCachedApi(nil, &Caches{ScopedGroupsExist: messaging.NewCacheOver(kv)})

	leader, endLeader := context.WithCancel(version)
	leaderDone := make(chan bool, 1)
	go func() {
		_, answered, _ := capi.cachedAnyScopedGroups(leader, "acme", false)
		leaderDone <- answered
	}()
	time.Sleep(100 * time.Millisecond) // The leader's GET is open.
	type read struct{ value, answered bool }
	liveDone := make(chan read, 1)
	go func() {
		value, answered, _ := capi.cachedAnyScopedGroups(version, "acme", false)
		liveDone <- read{value, answered}
	}()
	time.Sleep(100 * time.Millisecond) // The live reader joined it.
	endLeader()
	require.False(t, <-leaderDone)
	close(release)
	require.Equal(t, read{true, true}, <-liveDone, "a live reader was sent to SQL past a valid bucket entry")
}

func TestEventScopeRefillsShareOnlyTheirVersion(t *testing.T) {
	capi := NewCachedApi(nil, &Caches{ScopedGroupsExist: msgtest.NewMemoryKV().NewCache()})
	key := heldKey{readScopedGroups, "acme"}
	old := WithEventScopeVersion(t.Context(), "before-revocation")
	current := WithEventScopeVersion(t.Context(), "after-revocation")
	started, release := make(chan struct{}), make(chan struct{})
	var oldLoads atomic.Int32
	load := func(ctx context.Context, loadFromDB func() (*bool, error), results chan<- bool) {
		value, err := loadScopeCache(ctx, &capi.fills, capi.caches.ScopedGroupsExist, key, cloneBool, loadFromDB)
		if err != nil || value == nil {
			t.Errorf("graph refill returned %v, %v", value, err)
			results <- false
			return
		}
		results <- *value
	}
	const events = 16
	previous := make(chan bool, events)
	var ready sync.WaitGroup
	ready.Add(events)
	for range events {
		go func() {
			ready.Done()
			load(old, func() (*bool, error) {
				if oldLoads.Add(1) == 1 {
					close(started)
				}
				<-release
				value := true
				return &value, nil
			}, previous)
		}()
	}
	ready.Wait()
	<-started
	time.Sleep(250 * time.Millisecond) // Leave the old refill open for the other old readers.
	fresh := make(chan bool, 1)
	go load(current, func() (*bool, error) {
		value := false
		return &value, nil
	}, fresh)
	var scoped bool
	select {
	case scoped = <-fresh:
		close(release)
	case <-time.After(2 * time.Second):
		close(release)
		scoped = <-fresh
	}
	for range events {
		require.True(t, <-previous)
	}
	require.False(t, scoped, "the new version must not receive the old scoped-group gate")
	require.EqualValues(t, 1, oldLoads.Load(), "all waits under the old version share one load")
}

func TestAGraphRefillWaiterKeepsItsOwnContext(t *testing.T) {
	capi := NewCachedApi(nil, &Caches{ScopedGroupsExist: msgtest.NewMemoryKV().NewCache()})
	key := heldKey{readScopedGroups, "acme"}
	version := WithEventScopeVersion(t.Context(), "v1")
	leaderCtx, cancelLeader := context.WithCancel(version)
	started, release := make(chan struct{}), make(chan struct{})
	leaderDone := make(chan error, 1)
	go func() {
		_, err := loadScopeCache(leaderCtx, &capi.fills, capi.caches.ScopedGroupsExist, key, cloneBool,
			func() (*bool, error) {
				close(started)
				<-release
				// A driver need not wrap the context's error: the flight must still name it.
				return nil, errors.New("conn closed")
			})
		leaderDone <- err
	}()
	<-started

	var waiterLoads atomic.Int32
	waiterLoad := func() (*bool, error) {
		waiterLoads.Add(1)
		value := true
		return &value, nil
	}
	// A waiter whose own event ends stops waiting while the flight is still held.
	gone, cancelGone := context.WithCancel(version)
	goneDone := make(chan error, 1)
	go func() {
		_, err := loadScopeCache(gone, &capi.fills, capi.caches.ScopedGroupsExist, key, cloneBool, waiterLoad)
		goneDone <- err
	}()
	// A waiter that stays live joins the same flight.
	type result struct {
		value *bool
		err   error
	}
	liveDone := make(chan result, 1)
	go func() {
		value, err := loadScopeCache(version, &capi.fills, capi.caches.ScopedGroupsExist, key, cloneBool, waiterLoad)
		liveDone <- result{value, err}
	}()
	time.Sleep(100 * time.Millisecond) // Let both waiters join the held flight.
	cancelGone()
	select {
	case err := <-goneDone:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(2 * time.Second):
		t.Fatal("a waiter whose context ended kept waiting on the leader's refill")
	}

	// The leader's event ends and its load fails: the live waiter must not inherit that.
	cancelLeader()
	close(release)
	require.Error(t, <-leaderDone)
	live := <-liveDone
	require.NoError(t, live.err, "a cancelled leader poisoned a live waiter")
	require.NotNil(t, live.value)
	require.True(t, *live.value)
	require.EqualValues(t, 1, waiterLoads.Load(), "the live waiter retried once, under its own context")
}

func TestGraphRefillSharesDatabaseFailureWithoutRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		kv := msgtest.NewMemoryKV()
		capi := NewCachedApi(nil, &Caches{ScopedGroupsExist: kv.NewCache()})
		key := heldKey{readScopedGroups, "acme"}
		ctx := WithEventScopeVersion(context.Background(), "v1")
		unavailable := errors.New("database unavailable")
		release := make(chan struct{})
		var loads atomic.Int32
		load := func() (*bool, error) {
			loads.Add(1)
			<-release
			return nil, unavailable
		}
		const callers = 3
		results := make(chan error, callers)
		for range callers {
			go func() {
				_, err := loadScopeCache(ctx, &capi.fills, capi.caches.ScopedGroupsExist, key, cloneBool, load)
				results <- err
			}()
		}
		synctest.Wait() // All callers have joined before the database answers.
		close(release)
		for range callers {
			require.ErrorIs(t, <-results, unavailable)
		}
		require.EqualValues(t, 1, loads.Load(), "live callers must share the database failure")
		require.Zero(t, kv.Puts)
	})
}

func TestConcurrentGraphRefillReturnsIndependentMemberships(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		capi := NewCachedApi(nil, &Caches{MembershipsByEntity: msgtest.NewMemoryKV().NewCache()})
		key := heldKey{readMemberships, "acme|device|1"}
		ctx := WithEventScopeVersion(context.Background(), "v1")
		release := make(chan struct{})
		var loads atomic.Int32
		load := func() (*[]GroupMembership, error) {
			loads.Add(1)
			<-release
			return &[]GroupMembership{{GroupToken: "original"}}, nil
		}
		type result struct {
			memberships *[]GroupMembership
			err         error
		}
		results := make(chan result, 2)
		for range 2 {
			go func() {
				memberships, err := loadScopeCache(ctx, &capi.fills, capi.caches.MembershipsByEntity, key, cloneMemberships, load)
				results <- result{memberships, err}
			}()
		}
		synctest.Wait()
		close(release)
		first, second := <-results, <-results
		for _, got := range []result{first, second} {
			require.NoError(t, got.err)
			require.NotNil(t, got.memberships)
			require.Len(t, *got.memberships, 1)
		}
		require.EqualValues(t, 1, loads.Load())
		(*first.memberships)[0].GroupToken = "edited"
		require.Equal(t, "original", (*second.memberships)[0].GroupToken)
		cached, found, _ := readScopeCache(ctx, &capi.fills, capi.caches.MembershipsByEntity, key, cloneMemberships, true)
		require.True(t, found)
		require.Equal(t, "original", (*cached)[0].GroupToken)
	})
}

func TestEventScopeCacheOnlyAnswersForCurrentVersion(t *testing.T) {
	for _, tier := range []struct {
		name string
		opts []messaging.CacheOption
	}{{"local", nil}, {"KV", []messaging.CacheOption{messaging.WithoutLocalCache()}}} {
		t.Run(tier.name, func(t *testing.T) {
			capi, stores, ctx, id := readAheadStoresWith(t, tier.opts...)
			ctx = WithEventScopeVersion(ctx, "")
			db := capi.RDB.DB(ctx)
			require.NoError(t, db.Exec("CREATE TABLE event_scope_versions (tenant_id text PRIMARY KEY, version text NOT NULL)").Error)
			require.NoError(t, db.Exec("INSERT INTO event_scope_versions VALUES ('other', 'unrelated')").Error)
			version := func() string {
				tokens, err := capi.CurrentDeviceTokens(ctx, "acme", []uint{id})
				require.NoError(t, err)
				require.Equal(t, "dev1", tokens[id].Token)
				return tokens[id].ScopeVersion
			}
			device := &Device{}
			device.ID = id
			oldVersion := version()
			require.Equal(t, "initial", oldVersion)
			old := WithEventScopeVersion(ctx, oldVersion)
			warm, err := ReadAheadForEvent(old, capi, device).TrackedRelationshipsForDevice(old, id)
			require.NoError(t, err)
			require.Len(t, warm.Results, 1)
			legacy, err := capi.TrackedRelationshipsForDevice(ctx, id)
			require.NoError(t, err)
			require.Len(t, legacy.Results, 1)

			require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
				if err := tx.Delete(&warm.Results[0]).Error; err != nil {
					return err
				}
				return tx.Exec("INSERT INTO event_scope_versions VALUES ('acme', 'revoked')").Error
			}))
			stillOld, err := ReadAheadForEvent(old, capi, device).TrackedRelationshipsForDevice(old, id)
			require.NoError(t, err)
			require.Len(t, stillOld.Results, 1, "the fixture must keep the cached edge")
			require.Equal(t, 2, stores["relationships"].Puts, "a matching version must not refill the cache")

			noVersion, err := ReadAheadForEvent(ctx, capi, device).TrackedRelationshipsForDevice(ctx, id)
			require.NoError(t, err)
			require.Empty(t, noVersion.Results, "the legacy entry cannot answer for an event")

			newVersion := version()
			require.Equal(t, "revoked", newVersion)
			current := WithEventScopeVersion(ctx, newVersion)
			fresh, err := ReadAheadForEvent(current, capi, device).TrackedRelationshipsForDevice(current, id)
			require.NoError(t, err)
			require.Empty(t, fresh.Results)
		})
	}
}

func TestEventScopeFillOvertakenByRelationshipRemoval(t *testing.T) {
	capi, kv, ctx, id := newCachedApiForTest(t)
	capi.Api.CacheEvictor = capi
	versioned := WithEventScopeVersion(ctx, "initial")
	editDuringFill(t, capi.RDB.Database, func(before *[]EntityRelationship) error {
		// Another fill can have published this version before the edit. The
		// relationship eviction and the version check protect different keys.
		cache := capi.caches.RelationshipsBySource
		storeScopeCache(versioned, cache, relationshipsBySourceKey("acme", id),
			EntityRelationshipSearchResults{Results: *before}, cache.Generation())
		_, err := capi.Api.RemoveEntityRelationship(ctx, "rel1")
		return err
	})

	result, err := capi.TrackedRelationshipsForDevice(versioned, id)
	require.NoError(t, err)
	require.Empty(t, result.Results, "the in-flight scope lookup must see the committed removal")
	require.Equal(t, 2, kv.Puts)
}

func TestScopeCacheFillStopsUnderContinuousInvalidation(t *testing.T) {
	kv := msgtest.NewMemoryKV()
	cache := kv.NewCache()
	key := heldKey{readScopedGroups, "acme"}
	var fills singleflight.Group
	reads := 0
	value, err := loadScopeCache(t.Context(), &fills, cache, key, func(v *int) *int { return v }, func() (*int, error) {
		reads++
		if reads > 2 {
			return nil, errors.New("read exceeded the retry limit")
		}
		latest := reads
		return &latest, cache.Delete(t.Context(), key.key)
	})
	require.NoError(t, err)
	require.Equal(t, 2, reads)
	require.NotNil(t, value)
	require.Equal(t, 2, *value, "the caller must receive the last read")
	require.Zero(t, kv.Puts, "an invalidated read must never be cached")
}

func TestVersionedScopeRereadPreservesCurrentEntry(t *testing.T) {
	kv := msgtest.NewMemoryKV()
	cache := kv.NewCache()
	var fills singleflight.Group
	key := heldKey{readScopedGroups, "acme"}
	old := WithEventScopeVersion(t.Context(), "old")
	current := WithEventScopeVersion(t.Context(), "current")
	require.NoError(t, cache.Set(t.Context(), key.key, false))
	reads := 0
	value, err := loadScopeCache(old, &fills, cache, key, cloneBool, func() (*bool, error) {
		reads++
		if reads == 1 {
			require.NoError(t, cache.Delete(old, "other"))
			storeScopeCache(current, cache, key.key, true, cache.Generation())
		}
		scoped := reads > 1
		return &scoped, nil
	})
	require.NoError(t, err)
	require.Equal(t, 2, reads)
	require.NotNil(t, value)
	require.True(t, *value)
	entry, _ := readScopeEntry[bool](current, kv.NewCache(), key.key, "current", false)
	require.NotNil(t, entry, "the reread overwrote the entry for the current graph version")
	require.True(t, entry.Value)
}

func TestFiftyScopeWaitersShareTheCurrentGenerationLoad(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cache := msgtest.NewMemoryKV().NewCache()
		var fills singleflight.Group
		key := heldKey{readScopedGroups, "acme"}
		ctx := t.Context()
		old := WithEventScopeVersion(ctx, "v1")
		first, second := make(chan struct{}), make(chan struct{})
		var reads atomic.Int32
		load := func() (*bool, error) {
			n := reads.Add(1)
			switch n {
			case 1:
				<-first
			case 2:
				<-second
			}
			scoped := n > 1
			return &scoped, nil
		}
		results := make(chan bool, 51)
		read := func(ctx context.Context) {
			value, err := loadScopeCache(ctx, &fills, cache, key, cloneBool, load)
			results <- err == nil && value != nil && *value
		}
		for range 50 {
			go read(old)
		}
		synctest.Wait()
		invalidateErr := cache.Delete(ctx, "other")
		// An ordinary miss owns the new-generation flight when the old flight retries.
		go read(ctx)
		synctest.Wait()
		close(first)
		synctest.Wait()
		close(second)
		for range 51 {
			require.True(t, <-results)
		}
		require.NoError(t, invalidateErr)
		require.EqualValues(t, 2, reads.Load(), "one unrelated invalidation costs one shared SQL load")
	})
}

func TestEventScopeKeysKeepTheTenantPurgePrefix(t *testing.T) {
	const tenant = "acme"
	for _, key := range []string{tenant, relationshipsBySourceKey(tenant, 17), membershipsByEntityKey(tenant, "device", 17)} {
		versioned := eventScopeCacheKey(key)
		require.NotEqual(t, key, versioned)
		require.True(t, strings.HasPrefix(versioned, tenant+"|"))
	}
}
