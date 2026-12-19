// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/stretchr/testify/require"
)

func TestFleetMeasurementMembersApplyScopeBeforeCap(t *testing.T) {
	api, ctx, _ := ownershipFixture(t)
	typ := "dozer-01-type"
	_, err := api.CreateDevice(ctx, &DeviceCreateRequest{Token: "dozer-02", DeviceTypeToken: typ})
	require.NoError(t, err)
	for _, pair := range []struct{ device, customer string }{
		{"dozer-01", "acme-mining"},
		{"dozer-02", "globex-mining"},
	} {
		_, err := api.CreateEntityRelationship(ctx, &EntityRelationshipCreateRequest{
			Token: pair.device + "-owner", SourceType: "device", Source: pair.device,
			TargetType: "customer", Target: pair.customer, RelationshipType: AssignmentRelationshipType,
		})
		require.NoError(t, err)
	}
	for _, pair := range []struct{ device, customer string }{
		{"dozer-01", "acme-mining"},
		{"dozer-02", "globex-mining"},
	} {
		members, err := api.FleetMeasurementMembers(scopedMemberCtx("acme", "customer:"+pair.customer), FleetMeasurementTarget{DeviceTypeToken: &typ}, 1)
		require.NoError(t, err)
		require.Len(t, members, 1)
		require.Equal(t, pair.device, members[0].Token)
	}
}

func TestFleetMeasurementMembersUsePublishedDynamicSelector(t *testing.T) {
	api, ctx := newGroupMemberTestApi(t)
	ids := seedAridGroup(t, api, ctx, 1)
	seedDeviceWithClimate(t, api, ctx, "humid", "humid")
	redraftAsHumid(t, api, ctx, "arid")

	ctx = auth.WithClaims(ctx, &auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: "acme", Authorities: []string{string(auth.DeviceRead)}})
	group := "arid"
	members, err := api.FleetMeasurementMembers(ctx, FleetMeasurementTarget{GroupToken: &group}, 1)
	require.NoError(t, err)
	require.Equal(t, []EntityMember{{Token: "d001", Id: ids["d001"]}}, members)
}
