// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/devicechain-io/dc-microservice/test/msgtest"
	"github.com/stretchr/testify/require"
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

type scopeFillKV struct {
	*msgtest.MemoryKV
	beforePut func()
}

func (kv *scopeFillKV) Put(ctx context.Context, key string, value []byte) (uint64, error) {
	kv.beforePut()
	return kv.MemoryKV.Put(ctx, key, value)
}

func TestResolveRejectsCacheFillThatFinishedAfterRevocation(t *testing.T) {
	var revoke func()
	rig := newCountingResolveRig(t, false, func(field string, kv *msgtest.MemoryKV) *messaging.Cache {
		if field != "RelationshipsBySource" {
			return nil
		}
		return messaging.NewCacheOver(&scopeFillKV{MemoryKV: kv, beforePut: func() {
			if revoke != nil {
				revoke()
				revoke = nil
			}
		}})
	})
	revoke = func() {
		require.NoError(t, rig.api.RDB.DB(rig.ctx).Transaction(func(tx *gorm.DB) error {
			if err := tx.Where("token = ?", "rel1").Delete(&model.EntityRelationship{}).Error; err != nil {
				return err
			}
			return tx.Exec("INSERT INTO event_scope_versions (tenant_id, version) VALUES (?, ?)", "acme", "revoked").Error
		}))
	}
	require.Len(t, rig.resolve(tempEvent("21")).Anchors, 1, "the in-flight read already held the edge")
	require.Nil(t, revoke, "the revocation committed before the old fill reached the cache")
	require.Empty(t, rig.resolve(tempEvent("22")).Anchors)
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
