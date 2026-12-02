// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"fmt"
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
)

// Duplicate edges must not inflate the member set or its paginated total.
func TestResolveGroupMembers_StaticDistinctPages(t *testing.T) {
	api, ctx := newGroupMemberTestApi(t)
	g, err := api.CreateEntityGroup(ctx, &EntityGroupCreateRequest{Token: "fleet", MemberType: "device"})
	require.NoError(t, err)
	want := make([]EntityMember, 0, 3)
	// Insertion order deliberately differs from token order and newest-first order.
	for _, token := range []string{"z-device", "a-device", "m-device"} {
		id := seedDeviceWithClimate(t, api, ctx, token, "")
		want = append(want, EntityMember{Id: id, Token: token})
		for n := range 2 {
			_, err := api.CreateEntityRelationships(ctx, []*EntityRelationshipCreateRequest{{
				Token: fmt.Sprintf("%s-edge-%d", token, n), RelationshipType: MembershipRelationshipType,
				SourceType: "group", Source: g.Token, TargetType: "device", Target: token,
			}})
			require.NoError(t, err)
		}
	}
	for _, size := range []int32{1, 2, 10} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			got := make([]EntityMember, 0, 3)
			pages := (int32(len(want)) + size - 1) / size
			for page := int32(1); page <= pages+1; page++ {
				res, err := api.ResolveGroupMembers(ctx, g, rdb.Pagination{PageNumber: page, PageSize: size})
				require.NoError(t, err)
				require.Equal(t, int32(3), res.Pagination.TotalRecords, "page %d", page)
				start := min(int((page-1)*size), len(want))
				end := min(start+int(size), len(want))
				require.Equal(t, want[start:end], res.Results, "page %d must contain distinct members in id order", page)
				got = append(got, res.Results...)
			}
			require.Equal(t, want, got, "walking all pages must have no repeats or gaps")
		})
	}
}

// Direct row fixtures intentionally retain dangling and out-of-tenant references:
// resolution must scope both the member table and its membership-edge subquery.
func TestResolveGroupMembers_StaticLiveScopedEntities(t *testing.T) {
	api, ctx := newGroupMemberTestApi(t)
	g, err := api.CreateEntityGroup(ctx, &EntityGroupCreateRequest{Token: "fleet", MemberType: "device"})
	require.NoError(t, err)
	rt, err := api.EnsureMembershipType(ctx)
	require.NoError(t, err)
	liveID := seedDeviceWithClimate(t, api, ctx, "live", "")
	deletedID := seedDeviceWithClimate(t, api, ctx, "deleted", "")
	removedID := seedDeviceWithClimate(t, api, ctx, "removed-edge", "")
	foreignEdgeID := seedDeviceWithClimate(t, api, ctx, "foreign-edge", "")
	require.NoError(t, api.RDB.DB(ctx).Where("id = ?", deletedID).Delete(&Device{}).Error)
	other := attributeTestTenant("other")
	_, err = api.CreateDeviceType(other, &DeviceTypeCreateRequest{Token: "sensor"})
	require.NoError(t, err)
	foreignID := seedDeviceWithClimate(t, api, other, "foreign-member", "")
	for _, target := range []struct {
		id    uint
		token string
	}{
		{liveID, "live"}, {deletedID, "deleted"}, {removedID, "removed-edge"},
		{foreignID, "foreign-member"}, {foreignID + 1000, "dangling"},
	} {
		edge := &EntityRelationship{
			TokenReference:     rdb.TokenReference{Token: "edge-" + target.token},
			SourceType:         "group",
			SourceId:           g.ID,
			TargetType:         "device",
			TargetId:           target.id,
			TargetToken:        target.token,
			RelationshipTypeId: rt.ID,
		}
		require.NoError(t, api.RDB.DB(ctx).Create(edge).Error)
		if target.id == removedID {
			require.NoError(t, api.RDB.DB(ctx).Delete(edge).Error)
		}
	}
	// A foreign edge pointing at this tenant's device must not admit that device.
	require.NoError(t, api.RDB.DB(other).Create(&EntityRelationship{
		TokenReference:     rdb.TokenReference{Token: "foreign-edge"},
		SourceType:         "group",
		SourceId:           g.ID,
		TargetType:         "device",
		TargetId:           foreignEdgeID,
		TargetToken:        "foreign-edge",
		RelationshipTypeId: rt.ID,
	}).Error)
	res, err := api.ResolveGroupMembers(ctx, g, rdb.Pagination{PageNumber: 1, PageSize: 10})
	require.NoError(t, err)
	require.Equal(t, []EntityMember{{Id: liveID, Token: "live"}}, res.Results)
	require.Equal(t, int32(1), res.Pagination.TotalRecords)
}
