// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"database/sql"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/devicechain-io/dc-microservice/test/msgtest"
	"github.com/stretchr/testify/require"
)

func enrollResolveScope(t *testing.T, rig *resolveRig, deviceID uint) *model.EntityGroupMembership {
	t.Helper()
	db := rig.api.RDB.DB(rig.ctx)
	group := &model.EntityGroup{MemberType: "device", MembershipMode: "dynamic",
		ActiveVersion: sql.NullInt32{Int32: 1, Valid: true}, AccessScopeAt: sql.NullTime{Time: time.Now(), Valid: true}}
	group.Token = "north"
	require.NoError(t, db.Create(group).Error)
	ref := &model.EntityGroupFacetRef{FacetKey: "zone", MemberType: "device", GroupId: group.ID,
		SelectorVersion: 1, GroupToken: group.Token}
	require.NoError(t, db.Create(ref).Error)
	membership := &model.EntityGroupMembership{EntityType: "device", EntityId: deviceID,
		GroupId: group.ID, SelectorVersion: 1, GroupToken: group.Token}
	require.NoError(t, db.Create(membership).Error)
	return membership
}

func TestResolveAccessScopeAfterSQLChange(t *testing.T) {
	for _, tier := range []struct {
		name string
		wrap func(string, *msgtest.MemoryKV) *messaging.Cache
	}{{"local", nil}, {"KV", kvTierOnly}} {
		t.Run(tier.name, func(t *testing.T) {
			for _, change := range []string{"customer revoked", "membership revoked", "first scoped group", "tracked target revoked", "published access version changed"} {
				t.Run(change, func(t *testing.T) {
					rig := newCountingResolveRig(t, false, tier.wrap)
					db := rig.api.RDB.DB(rig.ctx)
					var edge model.EntityRelationship
					require.NoError(t, db.Where("token = ?", "rel1").First(&edge).Error)
					edge.TargetType, edge.TargetToken = "customer", "west"
					require.NoError(t, db.Model(&edge).Updates(map[string]any{"target_type": edge.TargetType, "target_token": edge.TargetToken}).Error)
					var member *model.EntityGroupMembership
					if change != "first scoped group" {
						member = enrollResolveScope(t, rig, edge.SourceId)
						if change == "tracked target revoked" {
							require.NoError(t, db.Model(member).Updates(map[string]any{"entity_type": "customer", "entity_id": edge.TargetId}).Error)
						}
					}
					edges, err := rig.capi.TrackedRelationshipsForDevice(rig.ctx, edge.SourceId)
					require.NoError(t, err)
					require.Len(t, edges.Results, 1)
					for _, target := range []struct {
						kind string
						id   uint
					}{{"device", edge.SourceId}, {edge.TargetType, edge.TargetId}} {
						_, err := rig.capi.MembershipsForEntity(rig.ctx, target.kind, target.id)
						require.NoError(t, err)
					}
					exists, err := rig.capi.AnyScopedGroups(rig.ctx)
					require.NoError(t, err)
					require.Equal(t, change != "first scoped group", exists)
					before := rig.resolve(tempEvent("21"))
					customer := resolvedevent.ResolvedAnchor{AnchorType: "customer", AnchorToken: "west", EntityId: edge.TargetId, RelationshipId: edge.ID}
					group := resolvedevent.ResolvedAnchor{AnchorType: "group", AnchorToken: "north"}
					if member != nil {
						group.EntityId = member.GroupId
					}
					ref := resolvedevent.GroupRef{GroupToken: "north", Version: 1}
					require.Contains(t, before.Anchors, customer)
					if change != "first scoped group" {
						require.Contains(t, before.ScopeMemberships, ref)
					}
					if change != "first scoped group" && change != "tracked target revoked" {
						require.Contains(t, before.Anchors, group)
					}

					// Direct SQL writes deliberately leave the old local and KV replies in place.
					switch change {
					case "customer revoked", "tracked target revoked":
						require.NoError(t, db.Delete(&edge).Error)
					case "membership revoked":
						require.NoError(t, db.Delete(member).Error)
					case "first scoped group":
						member = enrollResolveScope(t, rig, edge.SourceId)
						group.EntityId = member.GroupId
					case "published access version changed":
						require.NoError(t, db.Model(&model.EntityGroup{}).Where("id = ?", member.GroupId).Update("active_version", 2).Error)
					}
					after := rig.resolve(tempEvent("22"))
					wantAnchors := []resolvedevent.ResolvedAnchor{customer, group}
					wantRefs := []resolvedevent.GroupRef{ref}
					switch change {
					case "customer revoked":
						wantAnchors = []resolvedevent.ResolvedAnchor{group}
					case "membership revoked":
						wantAnchors, wantRefs = []resolvedevent.ResolvedAnchor{customer}, nil
					case "tracked target revoked":
						wantAnchors, wantRefs = nil, nil
					case "published access version changed":
						wantAnchors = []resolvedevent.ResolvedAnchor{customer}
					}
					require.ElementsMatch(t, wantAnchors, after.Anchors)
					require.ElementsMatch(t, wantRefs, after.ScopeMemberships)
				})
			}
		})
	}
}
