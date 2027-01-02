// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/limit"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
)

const fleetMeasurementMembersQuery = `query ($target: FleetMeasurementMembersTargetInput!, $cap: Int!) {
	fleetMeasurementMembers(target: $target, cap: $cap) { token id }
}`

func TestFleetMeasurementRosterBudgetAndCap(t *testing.T) {
	claims := person(auth.DeviceRead, auth.EventRead)
	claims.Tenant, claims.SessionID = "acme", "sample-session"
	ctx, _ := snapshotWireCtx(t, claims)
	require.NoError(t, (&SchemaResolver{}).GetApi(ctx).RDB.Database.AutoMigrate(&rdb.PurgedTenant{}))

	const field = `fleetMeasurementRoster(groupToken: "fleet", cap: 1000) { groupId }`
	data, errs := execFleet(t, ctx, "{ "+field+" }", nil)
	require.Empty(t, errs)
	require.Contains(t, string(data), "groupId")

	_, errs = execFleet(t, ctx, "{ first: "+field+" second: "+field+" }", nil)
	require.Len(t, errs, 1)
	require.Contains(t, errs[0], limit.Code+"|")

	_, errs = execFleet(t, ctx, `{ fleetMeasurementRoster(groupToken: "fleet", cap: 1001) { groupId } }`, nil)
	require.Len(t, errs, 1)
	require.Contains(t, errs[0], model.FleetCodeInvalidRequest+"|")

	_, errs = execFleet(t, ctx, fleetMeasurementMembersQuery,
		map[string]any{"target": map[string]any{"groupToken": "fleet"}, "cap": 20000})
	require.Empty(t, errs)
}

func TestFleetMeasurementRosterAppliesDeviceScopeBeforeCap(t *testing.T) {
	f := newScopeFixture(t)
	vars := map[string]any{"target": map[string]any{"deviceTypeToken": "pump"}, "cap": 1}
	for _, customer := range []string{"acme", "globex"} {
		data, errs := execFleet(t, f.member("customer:"+customer), fleetMeasurementMembersQuery, vars)
		require.Empty(t, errs)
		var got struct {
			FleetMeasurementMembers []struct{ Token, ID string }
		}
		require.NoError(t, json.Unmarshal(data, &got))
		require.Len(t, got.FleetMeasurementMembers, 1)
		require.Equal(t, customer+"-pump", got.FleetMeasurementMembers[0].Token)
		require.NotEmpty(t, got.FleetMeasurementMembers[0].ID)
	}
	_, errs := execFleet(t, f.operator(), fleetMeasurementMembersQuery, vars)
	require.Len(t, errs, 1)
	require.Contains(t, errs[0], "FLEET_LIMIT_1|")

	vars["target"] = map[string]any{"customerToken": "acme"}
	data, errs := execFleet(t, f.member("customer:acme"), fleetMeasurementMembersQuery, vars)
	require.Empty(t, errs)
	require.Contains(t, string(data), "acme-pump")
	_, errs = execFleet(t, f.member("customer:globex"), fleetMeasurementMembersQuery, vars)
	require.NotEmpty(t, errs)
}

func TestFleetMeasurementRosterHidesMissingAndHiddenTargets(t *testing.T) {
	f := newScopeFixture(t)
	require.NoError(t, f.db.AutoMigrate(&model.EntityGroup{}))
	group := &model.EntityGroup{MemberType: "device", MembershipMode: "static"}
	group.Token = "hidden"
	require.NoError(t, f.db.WithContext(f.operator()).Create(group).Error)
	for _, tc := range []struct{ field, token string }{
		{"groupToken", "absent"},
		{"groupToken", "hidden"},
		{"customerToken", "absent"},
		{"customerToken", "globex"},
		{"deviceTypeToken", "absent"},
	} {
		t.Run(tc.field+"/"+tc.token, func(t *testing.T) {
			_, errs := execFleet(t, f.member("customer:acme"), fleetMeasurementMembersQuery,
				map[string]any{"target": map[string]any{tc.field: tc.token}, "cap": 2})
			require.Len(t, errs, 1)
			require.True(t, strings.HasPrefix(errs[0], "FORBIDDEN|"), errs[0])
		})
	}
}

func TestFleetMeasurementRosterReadsCommittedReassignment(t *testing.T) {
	f := newScopeFixture(t)
	op := f.operator()
	ok, err := f.api.RemoveEntityRelationship(op, "acme-pump-to-acme")
	require.NoError(t, err)
	require.True(t, ok)
	assigned, err := f.api.EnsureAssignmentType(op)
	require.NoError(t, err)
	_, err = f.api.CreateEntityRelationship(op, &model.EntityRelationshipCreateRequest{
		Token: "acme-pump-to-globex", SourceType: "device", Source: "acme-pump",
		TargetType: "customer", Target: "globex", RelationshipType: assigned.Token,
	})
	require.NoError(t, err)

	vars := map[string]any{"target": map[string]any{"deviceTypeToken": "pump"}, "cap": 2}
	data, errs := execFleet(t, f.member("customer:acme"), fleetMeasurementMembersQuery, vars)
	require.Empty(t, errs)
	require.JSONEq(t, `{"fleetMeasurementMembers":[]}`, string(data))
	data, errs = execFleet(t, f.member("customer:globex"), fleetMeasurementMembersQuery, vars)
	require.Empty(t, errs)
	require.Contains(t, string(data), "acme-pump")
	require.Contains(t, string(data), "globex-pump")
}

func TestFleetMeasurementRosterResolvesStaticGroupIncarnations(t *testing.T) {
	ctx, ids := snapshotWireCtx(t, person(auth.DeviceRead))
	data, errs := execFleet(t, ctx, fleetMeasurementMembersQuery,
		map[string]any{"target": map[string]any{"groupToken": "fleet"}, "cap": 2})
	require.Empty(t, errs)
	require.JSONEq(t, `{"fleetMeasurementMembers":[{"token":"d1","id":"`+
		strconv.FormatUint(uint64(ids["d1"]), 10)+`"},{"token":"d3","id":"`+
		strconv.FormatUint(uint64(ids["d3"]), 10)+`"}]}`, string(data))
}
