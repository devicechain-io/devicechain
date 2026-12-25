// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	gql "github.com/graph-gophers/graphql-go"
	"github.com/stretchr/testify/require"
)

const stateWireSummary = `query ($target: FleetStateTargetInput!, $groupBy: FleetStateDimension!, $first: Int) {
  fleetStateSummary(target: $target, groupBy: $groupBy, first: $first) {
    groupBy asOf groupVersion deviceCount buckets { value count } otherCount truncatedBuckets
  }
}`

type stateWireResult struct {
	S struct {
		GroupBy, AsOf    string
		GroupVersion     *int
		DeviceCount      int
		Buckets          []struct{ Value, Count any }
		OtherCount       int
		TruncatedBuckets bool
	} `json:"fleetStateSummary"`
}

// stateWireCtx is the snapshot wire fixture (devices d1..d3, static group "fleet" of d1 and d3)
// with configuration rows written beside it: d1 has revisions 1 and 2 and last reported APPLIED
// for revision 1; d3 has revision 1 and has never reported. So the group is one PENDING device
// and one NEVER_REPORTED device, and a summary read from the state row alone would call d1
// IN_SYNC.
func stateWireCtx(t *testing.T, claims *auth.Claims) context.Context {
	t.Helper()
	ctx, ids := snapshotWireCtx(t, claims)
	api := ctx.Value(gqlcore.ContextApiKey).(*model.Api)
	require.NoError(t, api.RDB.Database.AutoMigrate(&model.DeviceConfigurationRevision{}, &model.DeviceConfigurationState{}))
	// Written as the tenant, without the caller's claims: the rows are the fixture, not a request.
	seed := auth.WithClaims(ctx, nil)
	tenant := rdb.TenantScoped{TenantId: "acme"}
	require.NoError(t, api.RDB.DB(seed).Create(&[]model.DeviceConfigurationRevision{
		{TenantScoped: tenant, DeviceId: ids["d1"], Revision: 1, Document: "{}", Digest: "sha256:d1r1"},
		{TenantScoped: tenant, DeviceId: ids["d1"], Revision: 2, Document: "{}", Digest: "sha256:d1r2"},
		{TenantScoped: tenant, DeviceId: ids["d3"], Revision: 1, Document: "{}", Digest: "sha256:d3r1"},
	}).Error)
	require.NoError(t, api.RDB.DB(seed).Create(&model.DeviceConfigurationState{TenantScoped: tenant, DeviceId: ids["d1"],
		ReportedRevision: sql.NullInt64{Int64: 1, Valid: true},
		ReportedDigest:   sql.NullString{String: "sha256:d1r1", Valid: true},
		ReportedStatus:   sql.NullString{String: "APPLIED", Valid: true}}).Error)
	return ctx
}

// TestAFleetStateSummaryOverTheWire: device:read alone reads a summary of a group and of a
// snapshot; the buckets, the cap and the default cap arrive as served.
func TestAFleetStateSummaryOverTheWire(t *testing.T) {
	ctx := stateWireCtx(t, person(auth.DeviceRead))
	_, errs := execFleet(t, ctx, snapshotWireCreate, map[string]any{"request": map[string]any{"token": "snap", "groupToken": "fleet"}})
	require.Empty(t, errs)

	for name, target := range map[string]map[string]any{
		"group": {"groupToken": "fleet"}, "snapshot": {"snapshotToken": "snap"}} {
		data, errs := execFleet(t, ctx, stateWireSummary, map[string]any{"target": target, "groupBy": "CONFIG_SYNC"})
		require.Empty(t, errs, name)
		var out stateWireResult
		require.NoError(t, json.Unmarshal(data, &out))
		require.Equal(t, "CONFIG_SYNC", out.S.GroupBy, name)
		require.Nil(t, out.S.GroupVersion, name)
		require.Equal(t, 2, out.S.DeviceCount, name)
		require.JSONEq(t, `{"fleetStateSummary": {"buckets": [{"value": "NEVER_REPORTED", "count": 1}, {"value": "PENDING", "count": 1}]}}`,
			bucketsOnly(t, data), name)
		require.Zero(t, out.S.OtherCount, name)
		require.False(t, out.S.TruncatedBuckets, name)
		_, err := time.Parse(time.RFC3339Nano, out.S.AsOf)
		require.NoError(t, err, name)

		// One bucket: the other value's device is counted in otherCount.
		data, errs = execFleet(t, ctx, stateWireSummary, map[string]any{"target": target, "groupBy": "CONFIG_SYNC", "first": 1})
		require.Empty(t, errs, name)
		require.NoError(t, json.Unmarshal(data, &out))
		require.Len(t, out.S.Buckets, 1, name)
		require.Equal(t, 1, out.S.OtherCount, name)
		require.True(t, out.S.TruncatedBuckets, name)
		require.Equal(t, 2, out.S.DeviceCount, name)

		data, errs = execFleet(t, ctx, stateWireSummary, map[string]any{"target": target, "groupBy": "DEVICE_TYPE"})
		require.Empty(t, errs, name)
		require.JSONEq(t, `{"fleetStateSummary": {"buckets": [{"value": "sensor", "count": 2}]}}`, bucketsOnly(t, data), name)
	}

	for name, c := range map[string]struct {
		vars map[string]any
		code string
	}{
		"no source":        {map[string]any{"target": map[string]any{}, "groupBy": "CONFIG_SYNC"}, "INVALID_REQUEST"},
		"two sources":      {map[string]any{"target": map[string]any{"groupToken": "fleet", "snapshotToken": "snap"}, "groupBy": "CONFIG_SYNC"}, "INVALID_REQUEST"},
		"first zero":       {map[string]any{"target": map[string]any{"groupToken": "fleet"}, "groupBy": "CONFIG_SYNC", "first": 0}, "INVALID_REQUEST"},
		"first too large":  {map[string]any{"target": map[string]any{"groupToken": "fleet"}, "groupBy": "CONFIG_SYNC", "first": 201}, "INVALID_REQUEST"},
		"unknown group":    {map[string]any{"target": map[string]any{"groupToken": "nope"}, "groupBy": "CONFIG_SYNC"}, "GROUP_NOT_FOUND"},
		"unknown snapshot": {map[string]any{"target": map[string]any{"snapshotToken": "nope"}, "groupBy": "CONFIG_SYNC"}, "SNAPSHOT_NOT_FOUND"},
		"static version":   {map[string]any{"target": map[string]any{"groupToken": "fleet", "groupVersion": 1}, "groupBy": "CONFIG_SYNC"}, "GROUP_NOT_VERSIONED"},
	} {
		_, errs := execFleet(t, ctx, stateWireSummary, c.vars)
		require.Len(t, errs, 1, name)
		require.True(t, strings.HasPrefix(errs[0], c.code+"|"), name+": "+errs[0])
	}
	// A dimension the schema does not declare never reaches the resolver.
	_, errs = execFleet(t, ctx, stateWireSummary, map[string]any{"target": map[string]any{"groupToken": "fleet"}, "groupBy": "FIRMWARE"})
	require.NotEmpty(t, errs)
}

func bucketsOnly(t *testing.T, data json.RawMessage) string {
	t.Helper()
	var out struct {
		S struct {
			Buckets json.RawMessage `json:"buckets"`
		} `json:"fleetStateSummary"`
	}
	require.NoError(t, json.Unmarshal(data, &out))
	return `{"fleetStateSummary": {"buckets": ` + string(out.S.Buckets) + `}}`
}

// TestFleetStateSummaryAuthorization: the door needs device:read; it writes nothing, so an agent
// and a platform service may read it; a member limited to a customer cannot name a group.
func TestFleetStateSummaryAuthorization(t *testing.T) {
	vars := map[string]any{"target": map[string]any{"groupToken": "fleet"}, "groupBy": "CONFIG_SYNC"}

	t.Run("without device:read", func(t *testing.T) {
		ctx := stateWireCtx(t, person(auth.DeviceWrite, auth.FleetOperate))
		_, errs := execFleet(t, ctx, stateWireSummary, vars)
		require.Len(t, errs, 1)
		require.True(t, strings.HasPrefix(errs[0], "FORBIDDEN|"), errs[0])
	})
	t.Run("unauthenticated", func(t *testing.T) {
		ctx := stateWireCtx(t, nil)
		_, errs := execFleet(t, ctx, stateWireSummary, vars)
		require.NotEmpty(t, errs)
	})
	t.Run("an agent and a platform service read", func(t *testing.T) {
		operator := stateWireCtx(t, person(auth.DeviceRead))
		agent := person(auth.DeviceRead)
		agent.ClientId = "mcp-client"
		service := &auth.Claims{Username: "automation", TokenType: auth.TokenTypeService, Authorities: []string{string(auth.DeviceRead)}}
		for name, claims := range map[string]*auth.Claims{"agent": agent, "service": service} {
			data, errs := execFleet(t, auth.WithClaims(operator, claims), stateWireSummary, vars)
			require.Empty(t, errs, name)
			var out stateWireResult
			require.NoError(t, json.Unmarshal(data, &out))
			require.Equal(t, 2, out.S.DeviceCount, name)
		}
	})
	t.Run("a member limited to a customer cannot name a group", func(t *testing.T) {
		scoped := person(auth.DeviceRead)
		scoped.ScopeAnchors = []string{"customer:acme"}
		ctx := stateWireCtx(t, scoped)
		_, errs := execFleet(t, ctx, stateWireSummary, vars)
		require.Len(t, errs, 1)
		require.True(t, strings.HasPrefix(errs[0], "GROUP_NOT_FOUND|"), errs[0])
	})
}

// TestTheFleetStateSummarySurfaceIsCovered: every element this surface adds is described, and
// described, and no longer as Preview: the surface has been promoted into the compatibility promise.
func TestTheFleetStateSummarySurfaceIsCovered(t *testing.T) {
	// graphql-go itself, not the served wrapper: the service disables introspection.
	schema := gql.MustParseSchema(SchemaContent, &SchemaResolver{}, gql.UseStringDescriptions())
	const typeFields = `description fields { name description args { name description } } inputFields { name description } enumValues { name description }`
	res := schema.Exec(context.Background(), `{
	  q: __type(name: "Query") { `+typeFields+` }
	  a: __type(name: "FleetStateSummary") { `+typeFields+` } b: __type(name: "FleetStateBucket") { `+typeFields+` }
	  c: __type(name: "FleetStateTargetInput") { `+typeFields+` } d: __type(name: "FleetStateDimension") { `+typeFields+` } }`, "", nil)
	require.Empty(t, res.Errors)
	type described struct{ Name, Description string }
	type field struct {
		described
		Args []described
	}
	var out map[string]struct {
		Description string
		Fields      []field
		InputFields []described
		EnumValues  []described
	}
	require.NoError(t, json.Unmarshal(res.Data, &out))
	checked := 0
	preview := func(where, description string) {
		t.Helper()
		checked++
		require.NotEmpty(t, strings.TrimSpace(description), "%s is not described", where)
		require.False(t, strings.HasPrefix(strings.TrimSpace(description), "Preview."), "%s is still described as Preview: %q", where, description)
	}
	for _, f := range out["q"].Fields {
		if f.Name != "fleetStateSummary" {
			continue
		}
		preview(f.Name, f.Description)
		for _, a := range f.Args {
			preview(f.Name+"."+a.Name, a.Description)
		}
	}
	for _, key := range []string{"a", "b", "c", "d"} {
		preview(key, out[key].Description)
		for _, f := range out[key].Fields {
			preview(key+"."+f.Name, f.Description)
		}
		for _, f := range out[key].InputFields {
			preview(key+"."+f.Name, f.Description)
		}
		for _, v := range out[key].EnumValues {
			preview(key+"."+v.Name, v.Description)
		}
	}
	// 1 root field + 3 arguments, 4 types, 7 + 2 fields, 3 input fields, 2 enum values.
	require.Equal(t, 22, checked, "an element of the surface is missing from this check")
}
