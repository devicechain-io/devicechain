// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// A scoped caller's static-group roster is driven from its visible devices, on the real engine.
func TestFleetMeasurementMembersOfAStaticGroupOnPostgres(t *testing.T) {
	r := newScopeAlarmRig(t)
	ctx := r.operator
	_, err := r.api.CreateEntityGroup(ctx, &EntityGroupCreateRequest{Token: "fleet", MemberType: "device"})
	require.NoError(t, err)
	for _, device := range []string{"acme-pump", "globex-pump"} {
		_, err = r.api.CreateEntityRelationship(ctx, &EntityRelationshipCreateRequest{
			Token: "fleet-" + device, RelationshipType: MembershipRelationshipType,
			SourceType: "group", Source: "fleet", TargetType: "device", Target: device,
		})
		require.NoError(t, err)
	}
	target := "fleet"
	members, err := r.api.FleetMeasurementMembers(r.member("group:fleet", "customer:acme"), FleetMeasurementTarget{GroupToken: &target}, 1)
	require.NoError(t, err)
	require.Len(t, members, 1)
	require.Equal(t, "acme-pump", members[0].Token)
	members, err = r.api.FleetMeasurementMembers(ctx, FleetMeasurementTarget{GroupToken: &target}, 5)
	require.NoError(t, err)
	require.Len(t, members, 2)
}
