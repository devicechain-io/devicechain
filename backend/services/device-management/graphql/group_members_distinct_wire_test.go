// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"fmt"
	"testing"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/stretchr/testify/require"
)

// Exercise the served field, including its identities and pagination envelope.
func TestGroupMembersField_StaticDistinctPages(t *testing.T) {
	f := newGroupScopeFixture(t)
	ctx := f.operator()
	require.NoError(t, f.db.AutoMigrate(&model.StaticMembershipGeneration{}))
	g, err := f.api.CreateEntityGroup(ctx, &model.EntityGroupCreateRequest{Token: "fleet", MemberType: "device"})
	require.NoError(t, err)
	want := make([]any, 0, 3)
	for _, token := range []string{"z-device", "a-device", "m-device"} {
		d, err := f.api.CreateDevice(ctx, &model.DeviceCreateRequest{Token: token, DeviceTypeToken: "pump"})
		require.NoError(t, err)
		want = append(want, map[string]any{"id": fmt.Sprint(d.ID), "token": token})
		for n := range 2 {
			_, err := f.api.CreateEntityRelationships(ctx, []*model.EntityRelationshipCreateRequest{{
				Token: fmt.Sprintf("%s-edge-%d", token, n), RelationshipType: model.MembershipRelationshipType,
				SourceType: "group", Source: g.Token, TargetType: "device", Target: token,
			}})
			require.NoError(t, err)
		}
	}
	const query = `query($page: Int!, $size: Int!) {
		entityGroupsByToken(tokens: ["fleet"]) {
			members(pagination: {pageNumber: $page, pageSize: $size}) {
				results { id token }
				pagination { totalRecords }
			}
		}
	}`
	for _, size := range []int{1, 2, 10} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			got := make([]any, 0, 3)
			pages := (len(want) + size - 1) / size
			for page := 1; page <= pages+1; page++ {
				res := serve(t, ctx, query, map[string]any{"page": page, "size": size})
				requireServed(t, res, "static group members")
				groups := res.data["entityGroupsByToken"].([]any)
				require.Len(t, groups, 1)
				members := groups[0].(map[string]any)["members"].(map[string]any)
				require.Equal(t, float64(3), members["pagination"].(map[string]any)["totalRecords"], "page %d", page)
				rows := members["results"].([]any)
				start := min((page-1)*size, len(want))
				end := min(start+size, len(want))
				require.Equal(t, want[start:end], rows, "page %d must contain distinct members in id order", page)
				got = append(got, rows...)
			}
			require.Equal(t, want, got, "walking the served pages must have no repeats or gaps")
		})
	}
}
