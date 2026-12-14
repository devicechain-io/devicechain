// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"database/sql"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/devicechain-io/dc-microservice/test/msgtest"
	"github.com/stretchr/testify/require"
	"golang.org/x/sync/errgroup"
	"gorm.io/gorm"
)

func TestResolveRejectsStaleScopeInBothCacheTiers(t *testing.T) {
	for _, tier := range []struct {
		name string
		wrap func(string, *msgtest.MemoryKV) *messaging.Cache
	}{{"local", nil}, {"KV", kvTierOnly}} {
		t.Run(tier.name, func(t *testing.T) {
			for _, change := range []string{"edge", "relationship type", "membership", "target membership", "published version", "first facet ref"} {
				t.Run(change, func(t *testing.T) {
					rig := newCountingResolveRig(t, false, tier.wrap)
					db := rig.api.RDB.DB(rig.ctx)
					require.NoError(t, rig.db.AutoMigrate(&model.EntityGroup{}))
					var edge model.EntityRelationship
					require.NoError(t, db.Where("token = ?", "rel1").First(&edge).Error)
					group := model.EntityGroup{
						MemberType: "device", MembershipMode: "dynamic",
						ActiveVersion: sql.NullInt32{Int32: 1, Valid: true},
						AccessScopeAt: sql.NullTime{Time: time.Now(), Valid: true},
					}
					group.Token = "north"
					mustCreate(t, db, &group, "group")
					member := model.EntityGroupMembership{EntityType: "device", EntityId: edge.SourceId,
						GroupId: group.ID, GroupToken: group.Token, SelectorVersion: 1}
					if change == "target membership" {
						member.EntityType, member.EntityId = edge.TargetType, edge.TargetId
					}
					mustCreate(t, db, &member, "membership")
					facet := model.EntityGroupFacetRef{FacetKey: "zone", MemberType: "device",
						GroupId: group.ID, GroupToken: group.Token, SelectorVersion: 1}
					if change != "first facet ref" {
						mustCreate(t, db, &facet, "facet ref")
					}

					area := resolvedevent.ResolvedAnchor{AnchorType: edge.TargetType, AnchorToken: edge.TargetToken,
						EntityId: edge.TargetId, RelationshipId: edge.ID}
					access := resolvedevent.ResolvedAnchor{AnchorType: "group", AnchorToken: group.Token, EntityId: group.ID}
					ref := resolvedevent.GroupRef{GroupToken: group.Token, Version: 1}
					wantAnchors := []resolvedevent.ResolvedAnchor{area, access}
					wantRefs := []resolvedevent.GroupRef{ref}
					switch change {
					case "first facet ref":
						wantAnchors, wantRefs = []resolvedevent.ResolvedAnchor{area}, nil
					case "target membership":
						wantAnchors = []resolvedevent.ResolvedAnchor{area}
					}
					before := rig.resolve(tempEvent("21"))
					require.ElementsMatch(t, wantAnchors, before.Anchors)
					require.ElementsMatch(t, wantRefs, before.ScopeMemberships)

					// The test models the PostgreSQL migration's atomic bump in SQLite.
					// SQL writes bypass the Api and leave both cache tiers in place.
					require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
						var err error
						switch change {
						case "edge":
							err = tx.Delete(&edge).Error
							wantAnchors = []resolvedevent.ResolvedAnchor{access}
						case "relationship type":
							err = tx.Model(&model.EntityRelationshipType{}).Where("id = ?", edge.RelationshipTypeId).Update("tracked", false).Error
							wantAnchors = []resolvedevent.ResolvedAnchor{access}
						case "membership", "target membership":
							err = tx.Delete(&member).Error
							wantAnchors, wantRefs = []resolvedevent.ResolvedAnchor{area}, nil
						case "published version":
							err = tx.Model(&group).Update("active_version", 2).Error
							wantAnchors = []resolvedevent.ResolvedAnchor{area}
						case "first facet ref":
							err = tx.Create(&facet).Error
							wantAnchors, wantRefs = []resolvedevent.ResolvedAnchor{area, access}, []resolvedevent.GroupRef{ref}
						}
						if err != nil {
							return err
						}
						return tx.Exec("INSERT INTO event_scope_versions (tenant_id, version) VALUES (?, ?)", "acme", "changed").Error
					}))
					after := rig.resolve(tempEvent("22"))
					require.ElementsMatch(t, wantAnchors, after.Anchors)
					require.ElementsMatch(t, wantRefs, after.ScopeMemberships)
					rig.resetCounters()
					rig.resolve(tempEvent("23"))
					rig.requireOnlyCurrentDeviceRead()
				})
			}
		})
	}
}

func TestConcurrentResolvesRefillEachGraphKeyOnceAfterBump(t *testing.T) {
	rig := newCountingResolveRig(t, true, nil)
	require.Len(t, rig.resolve(tempEvent("21")).Anchors, 1)
	// Change the graph and its version atomically, leaving the old L1 entries in place.
	require.NoError(t, rig.api.RDB.DB(rig.ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&model.EntityRelationship{}).Where("token = ?", "rel1").Update("target_token", "area-current").Error; err != nil {
			return err
		}
		return tx.Exec("INSERT INTO event_scope_versions VALUES (?, ?)", "acme", "changed").Error
	}))
	rig.resetCounters()
	holdStatements(t, rig.db, 15*time.Millisecond)

	const events = 16
	var workers errgroup.Group
	var resolutions [events][]EventResolutionResults
	start := make(chan struct{})
	for i := range events {
		workers.Go(func() error {
			<-start
			resolved, _, err := rig.rez.ResolveEvent(rig.ctx, tempEvent("22"))
			resolutions[i] = resolved
			return err
		})
	}
	close(start)
	require.NoError(t, workers.Wait())
	for _, resolved := range resolutions {
		require.Len(t, resolved, 1)
		require.Len(t, resolved[0].Resolved.Anchors, 1)
		require.Equal(t, "area-current", resolved[0].Resolved.Anchors[0].AnchorToken)
	}

	// The tracked set uses COUNT, SELECT and a type preload. The gate uses one
	// statement and each of the two targets uses one membership statement.
	statements := rig.statements()
	for _, want := range []struct {
		table string
		count int
	}{
		{"entity_relationships", 2},
		{"entity_relationship_types", 1},
		{"entity_group_facet_refs", 1},
		{"entity_group_memberships", 2},
	} {
		var count int
		for _, statement := range statements {
			_, from, _ := strings.Cut(statement, " FROM ")
			if strings.HasPrefix(from, "`"+want.table+"`") {
				count++
			}
		}
		require.Equal(t, want.count, count, "%s queries across %d concurrent events", want.table, events)
	}
	require.Equal(t, 1, rig.stores["RelationshipsBySource"].Puts)
	require.Equal(t, 1, rig.stores["ScopedGroupsExist"].Puts)
	require.Equal(t, 2, rig.stores["MembershipsByEntity"].Puts)
	require.Zero(t, rig.totalGets(), "stale L1 entries already decided the cache misses")

	rig.resetCounters()
	rig.resolve(tempEvent("23"))
	rig.requireOnlyCurrentDeviceRead()
	require.Zero(t, rig.totalGets())
}

type scopeFillKV struct {
	*msgtest.MemoryKV
	beforePut func()
}

func (kv *scopeFillKV) Put(ctx context.Context, key string, value []byte) (uint64, error) {
	kv.beforePut()
	// The bucket can apply a delayed write after the client deadline.
	return kv.MemoryKV.Put(context.WithoutCancel(ctx), key, value)
}

func TestResolveRejectsCacheFillThatFinishedAfterRevocation(t *testing.T) {
	var firstPut atomic.Bool
	putStarted, releasePut := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(releasePut) })
	rig := newCountingResolveRig(t, false, func(field string, kv *msgtest.MemoryKV) *messaging.Cache {
		if field != "RelationshipsBySource" {
			return nil
		}
		return messaging.NewCacheOver(&scopeFillKV{MemoryKV: kv, beforePut: func() {
			if firstPut.CompareAndSwap(false, true) {
				close(putStarted)
				<-releasePut
			}
		}})
	})
	ctx, cancel := context.WithTimeout(rig.ctx, 10*time.Second)
	defer cancel()
	var workers sync.WaitGroup
	defer workers.Wait()
	defer release()
	type resolution struct {
		results []EventResolutionResults
		err     error
	}
	resolve := func(value string) <-chan resolution {
		done := make(chan resolution, 1)
		workers.Go(func() {
			results, _, err := rig.rez.ResolveEvent(ctx, tempEvent(value))
			done <- resolution{results, err}
		})
		return done
	}
	old := resolve("21")
	select {
	case <-putStarted: // The old flight already read the edge and is still in progress.
	case <-ctx.Done():
		t.Fatal("the old refill did not reach the cache write")
	}
	require.NoError(t, rig.api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("token = ?", "rel1").Delete(&model.EntityRelationship{}).Error; err != nil {
			return err
		}
		return tx.Exec("INSERT INTO event_scope_versions (tenant_id, version) VALUES (?, ?)", "acme", "revoked").Error
	}))

	current := resolve("22")
	var fresh resolution
	select {
	case fresh = <-current:
	case <-time.After(2 * time.Second):
		// Let a broken implementation that joined the old flight return its data.
		release()
		fresh = <-current
	}
	require.NoError(t, fresh.err)
	require.Len(t, fresh.results, 1)
	require.Empty(t, fresh.results[0].Resolved.Anchors, "an event admitted after revocation must not join the old refill")
	require.Empty(t, old, "the new version can resolve while the old refill is still blocked")
	release()
	previous := <-old
	require.NoError(t, previous.err)
	require.Len(t, previous.results, 1)
	require.Len(t, previous.results[0].Resolved.Anchors, 1, "the old refill really held the revoked edge")
	require.Equal(t, 2, rig.stores["RelationshipsBySource"].Puts, "both versions reached the cache")
	require.Empty(t, rig.resolve(tempEvent("23")).Anchors, "a late old cache write must also be rejected")
	require.Equal(t, 3, rig.stores["RelationshipsBySource"].Puts)
}

func TestResolveWithoutScopeVersionBypassesLegacyGraphCache(t *testing.T) {
	rig := newCountingResolveRig(t, false, nil)
	ctx := rig.ctx
	devices, err := rig.capi.DevicesByToken(ctx, []string{"dev"})
	require.NoError(t, err)
	require.Len(t, devices, 1)
	edges, err := rig.capi.TrackedRelationshipsForDevice(ctx, devices[0].ID)
	require.NoError(t, err)
	require.Len(t, edges.Results, 1)

	require.NoError(t, rig.api.RDB.DB(ctx).Delete(&edges.Results[0]).Error)
	rig.rez.deviceGeneration = nil
	require.Empty(t, rig.resolve(tempEvent("21")).Anchors)
}
