// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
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

// assignFleetOwner makes a device owned by a customer through a tracked assignment edge.
func assignFleetOwner(t *testing.T, api *Api, ctx context.Context, device, customer string) {
	t.Helper()
	_, err := api.CreateEntityRelationship(ctx, &EntityRelationshipCreateRequest{
		Token: device + "-owner-" + customer, SourceType: "device", Source: device,
		TargetType: "customer", Target: customer, RelationshipType: AssignmentRelationshipType,
	})
	require.NoError(t, err)
}

func TestFleetMeasurementMembersOfAStaticGroupAreScopedAndTenantBound(t *testing.T) {
	api, ctx, _ := ownershipFixture(t)
	require.NoError(t, api.RDB.Database.WithContext(core.WithSystemContext(context.Background())).AutoMigrate(&IssuedGroupToken{}, &EntityGroupVersion{}, &StaticMembershipGeneration{}, &PendingOwnershipFact{}, &PendingEntityDeletion{}, &PendingAlarmEvent{}))
	typ := "dozer-01-type"
	_, err := api.CreateDevice(ctx, &DeviceCreateRequest{Token: "dozer-02", DeviceTypeToken: typ})
	require.NoError(t, err)
	assignFleetOwner(t, api, ctx, "dozer-01", "acme-mining")
	assignFleetOwner(t, api, ctx, "dozer-02", "globex-mining")
	_, err = api.CreateEntityGroup(ctx, &EntityGroupCreateRequest{Token: "fleet", MemberType: "device"})
	require.NoError(t, err)
	for _, device := range []string{"dozer-01", "dozer-02"} {
		_, err = api.CreateEntityRelationship(ctx, &EntityRelationshipCreateRequest{
			Token: "fleet-" + device, RelationshipType: MembershipRelationshipType,
			SourceType: "group", Source: "fleet", TargetType: "device", Target: device,
		})
		require.NoError(t, err)
	}
	// A device of another tenant, reached by a stray membership edge in this tenant's group.
	other := auth.WithClaims(core.WithTenant(context.Background(), "other"), &auth.Claims{
		TokenType: auth.TokenTypeAccess, Tenant: "other", Authorities: []string{"*"}})
	seedDeviceForHierarchy(t, api, other, "foreign")
	var foreign Device
	require.NoError(t, api.RDB.DB(other).Where("token = ?", "foreign").First(&foreign).Error)
	var group EntityGroup
	require.NoError(t, api.RDB.DB(ctx).Where("token = ?", "fleet").First(&group).Error)
	var membership EntityRelationshipType
	require.NoError(t, api.RDB.DB(ctx).Where("token = ?", MembershipRelationshipType).First(&membership).Error)
	stray := &EntityRelationship{SourceType: "group", SourceId: group.ID, TargetType: "device", TargetId: foreign.ID,
		TargetToken: "foreign", RelationshipTypeId: membership.ID}
	stray.Token = "fleet-stray"
	require.NoError(t, api.RDB.DB(ctx).Create(stray).Error)

	target := "fleet"
	// Cap 1 would be exceeded by an unscoped read (two in-tenant members): scope applies first.
	members, err := api.FleetMeasurementMembers(scopedMemberCtx("acme", "group:fleet", "customer:acme-mining"), FleetMeasurementTarget{GroupToken: &target}, 1)
	require.NoError(t, err)
	require.Len(t, members, 1)
	require.Equal(t, "dozer-01", members[0].Token)
	// A visible device that is not in the group stays out of the roster.
	_, err = api.CreateDevice(ctx, &DeviceCreateRequest{Token: "dozer-03", DeviceTypeToken: typ})
	require.NoError(t, err)
	assignFleetOwner(t, api, ctx, "dozer-03", "acme-mining")
	_, err = api.CreateEntityGroup(ctx, &EntityGroupCreateRequest{Token: "elsewhere", MemberType: "device"})
	require.NoError(t, err)
	_, err = api.CreateEntityRelationship(ctx, &EntityRelationshipCreateRequest{
		Token: "elsewhere-dozer-03", RelationshipType: MembershipRelationshipType,
		SourceType: "group", Source: "elsewhere", TargetType: "device", Target: "dozer-03",
	})
	require.NoError(t, err)
	members, err = api.FleetMeasurementMembers(scopedMemberCtx("acme", "group:fleet", "customer:acme-mining"), FleetMeasurementTarget{GroupToken: &target}, 5)
	require.NoError(t, err)
	require.Len(t, members, 1)
	require.Equal(t, "dozer-01", members[0].Token)
	// An operator sees both devices of its own tenant and never the other tenant's.
	members, err = api.FleetMeasurementMembers(ctx, FleetMeasurementTarget{GroupToken: &target}, 5)
	require.NoError(t, err)
	var tokens []string
	for _, member := range members {
		tokens = append(tokens, member.Token)
	}
	require.ElementsMatch(t, []string{"dozer-01", "dozer-02"}, tokens)
}

// A scoped caller holding two anchors can read both customers' devices, but only through the
// ownership it already reads: an untracked edge from a visible device to a customer must not
// put that device in the customer's roster.
func TestFleetMeasurementMembersOfACustomerFollowOwnershipEdgesOnlyForAScopedCaller(t *testing.T) {
	api, ctx, _ := ownershipFixture(t)
	typ := "dozer-01-type"
	_, err := api.CreateDevice(ctx, &DeviceCreateRequest{Token: "dozer-02", DeviceTypeToken: typ})
	require.NoError(t, err)
	assignFleetOwner(t, api, ctx, "dozer-01", "acme-mining")
	assignFleetOwner(t, api, ctx, "dozer-02", "globex-mining")
	_, err = api.CreateEntityRelationshipType(ctx, &EntityRelationshipTypeCreateRequest{Token: "monitors"})
	require.NoError(t, err)
	_, err = api.CreateEntityRelationship(ctx, &EntityRelationshipCreateRequest{
		Token: "dozer-02-monitors-acme", SourceType: "device", Source: "dozer-02",
		TargetType: "customer", Target: "acme-mining", RelationshipType: "monitors",
	})
	require.NoError(t, err)

	customer := "acme-mining"
	target := FleetMeasurementTarget{CustomerToken: &customer}
	both := scopedMemberCtx("acme", "customer:acme-mining", "customer:globex-mining")
	members, err := api.FleetMeasurementMembers(both, target, 5)
	require.NoError(t, err)
	require.Len(t, members, 1, "the untracked edge is not ownership, so it must not name dozer-02")
	require.Equal(t, "dozer-01", members[0].Token)
	// The operator is not limited to ownership edges.
	members, err = api.FleetMeasurementMembers(ctx, target, 5)
	require.NoError(t, err)
	require.Len(t, members, 2)
}
