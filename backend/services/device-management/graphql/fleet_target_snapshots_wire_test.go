// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/entity"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	gql "github.com/graph-gophers/graphql-go"
	"github.com/stretchr/testify/require"
)

const snapshotWireCreate = `mutation ($request: FleetTargetSnapshotRequest!) {
  createFleetTargetSnapshot(request: $request) { token groupToken groupVersion deviceCount complete createdAt expiresAt }
}`

const snapshotWireMembers = `query ($token: String!, $after: String, $first: Int!) {
  fleetTargetSnapshotMembers(token: $token, after: $after, first: $first) {
    members { ordinal deviceId deviceIncarnation deviceToken } nextCursor
  }
}`

// snapshotWireCtx is a database with devices d1..d3 in tenant acme and a static device group
// "fleet" holding d1 and d3, and returns the device ids by token.
func snapshotWireCtx(t *testing.T, claims *auth.Claims) (context.Context, map[string]uint) {
	t.Helper()
	db := sqlitetest.OpenDSN(t, sqlitetest.MemoryDSN(t), nil)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, db.AutoMigrate(&model.Device{}, &model.DeviceESIM{}, &model.DeviceAlias{}, &model.DeviceType{}, &model.DeviceProfile{},
		&model.DeviceProfileVersion{}, &model.DeviceProfileActivation{}, &model.AutomationReviewPolicy{}, &model.AutomationReviewPolicyChange{},
		&model.AutomationReviewBreakGlass{}, &model.AutomationReview{}, &model.MetricDefinition{}, &model.CommandDefinition{},
		&model.DetectionRule{}, &model.EntityAttribute{}, &model.AttributeGeneration{},
		&model.EntityGroup{}, &model.IssuedGroupToken{}, &model.EntityGroupVersion{}, &model.EntityGroupMembership{}, &model.EntityGroupFacetRef{},
		&model.DetectionRuleScopeRef{}, &model.EntityRelationship{}, &model.StaticMembershipGeneration{}, &model.PendingOwnershipFact{},
		&model.PendingEntityDeletion{}, &model.PendingAlarmEvent{}, &model.EntityRelationshipType{},
		&model.FleetTargetSnapshot{}, &model.FleetTargetSnapshotMember{}))
	api := keyedApi(db)
	ctx := core.WithTenant(context.Background(), "acme")
	_, err := api.CreateDeviceType(ctx, &model.DeviceTypeCreateRequest{Token: "sensor"})
	require.NoError(t, err)
	ids := map[string]uint{}
	for _, tok := range []string{"d1", "d2", "d3"} {
		d, err := api.CreateDevice(ctx, &model.DeviceCreateRequest{Token: tok, DeviceTypeToken: "sensor"})
		require.NoError(t, err)
		ids[tok] = d.ID
	}
	_, err = api.CreateEntityGroup(ctx, &model.EntityGroupCreateRequest{Token: "fleet", MemberType: "device"})
	require.NoError(t, err)
	for _, tok := range []string{"d1", "d3"} {
		_, err = api.CreateEntityRelationships(ctx, []*model.EntityRelationshipCreateRequest{{
			Token: "e-" + tok, RelationshipType: model.MembershipRelationshipType,
			SourceType: string(entity.TypeGroup), Source: "fleet", TargetType: entity.TypeDevice.String(), Target: tok}})
		require.NoError(t, err)
	}
	ctx = context.WithValue(ctx, gqlcore.ContextApiKey, api)
	return auth.WithClaims(ctx, claims), ids
}

type snapshotWireMember struct {
	Ordinal                                  int
	DeviceId, DeviceIncarnation, DeviceToken string
}

// TestAFleetTargetSnapshotOverTheWire: device:read alone creates, reads and pages a snapshot;
// the member's identity is the device's id and incarnation, and the cursor walks every member.
func TestAFleetTargetSnapshotOverTheWire(t *testing.T) {
	ctx, ids := snapshotWireCtx(t, person(auth.DeviceRead))
	request := map[string]any{"request": map[string]any{"token": "snap", "groupToken": "fleet"}}

	data, errs := execFleet(t, ctx, snapshotWireCreate, request)
	require.Empty(t, errs)
	var created struct {
		S struct {
			Token, CreatedAt, ExpiresAt string
			GroupToken                  *string
			GroupVersion                *int
			DeviceCount                 int
			Complete                    bool
		} `json:"createFleetTargetSnapshot"`
	}
	require.NoError(t, json.Unmarshal(data, &created))
	require.Equal(t, "snap", created.S.Token)
	require.Equal(t, "fleet", *created.S.GroupToken)
	require.Nil(t, created.S.GroupVersion, "a static group has no version")
	require.Equal(t, 2, created.S.DeviceCount)
	require.True(t, created.S.Complete)
	require.NotEmpty(t, created.S.CreatedAt)
	require.Greater(t, created.S.ExpiresAt, created.S.CreatedAt)

	data, errs = execFleet(t, ctx, `{ found: fleetTargetSnapshot(token: "snap") { token deviceCount complete } missing: fleetTargetSnapshot(token: "nope") { token } }`, nil)
	require.Empty(t, errs)
	require.JSONEq(t, `{"found": {"token": "snap", "deviceCount": 2, "complete": true}, "missing": null}`, string(data))

	// One member a page: two pages, the second without a cursor.
	var all []snapshotWireMember
	vars := map[string]any{"token": "snap", "first": 1}
	for i := 0; i < 5; i++ {
		data, errs = execFleet(t, ctx, snapshotWireMembers, vars)
		require.Empty(t, errs)
		var page struct {
			P struct {
				Members    []snapshotWireMember
				NextCursor *string
			} `json:"fleetTargetSnapshotMembers"`
		}
		require.NoError(t, json.Unmarshal(data, &page))
		all = append(all, page.P.Members...)
		if page.P.NextCursor == nil {
			break
		}
		vars["after"] = *page.P.NextCursor
	}
	require.Len(t, all, 2)
	for i, tok := range []string{"d1", "d3"} {
		id := strconv.FormatUint(uint64(ids[tok]), 10)
		require.Equal(t, snapshotWireMember{Ordinal: i + 1, DeviceId: id, DeviceIncarnation: id, DeviceToken: tok}, all[i])
	}

	// A replay returns the same snapshot; another group under the token is a CONFLICT.
	_, errs = execFleet(t, ctx, snapshotWireCreate, request)
	require.Empty(t, errs)
	for name, c := range map[string]struct {
		query string
		vars  map[string]any
		code  string
	}{
		"no source":         {snapshotWireCreate, map[string]any{"request": map[string]any{"token": "other"}}, "INVALID_REQUEST"},
		"unknown group":     {snapshotWireCreate, map[string]any{"request": map[string]any{"groupToken": "nope"}}, "GROUP_NOT_FOUND"},
		"version on static": {snapshotWireCreate, map[string]any{"request": map[string]any{"groupToken": "fleet", "groupVersion": 1}}, "GROUP_NOT_VERSIONED"},
		"malformed cursor":  {snapshotWireMembers, map[string]any{"token": "snap", "first": 10, "after": "x"}, "INVALID_REQUEST"},
		"page too large":    {snapshotWireMembers, map[string]any{"token": "snap", "first": 5001}, "INVALID_REQUEST"},
		"unknown snapshot":  {snapshotWireMembers, map[string]any{"token": "nope", "first": 10}, "SNAPSHOT_NOT_FOUND"},
	} {
		_, errs := execFleet(t, ctx, c.query, c.vars)
		require.Len(t, errs, 1, name)
		require.True(t, strings.HasPrefix(errs[0], c.code+"|"), name+": "+errs[0])
	}
}

// TestFleetTargetSnapshotAuthorization: every door needs device:read; an agent and a platform
// service may read and may not create.
//
// A member limited to part of the tenant is not judged here: every door first reads the snapshot
// header under the caller's scope, and that predicate is a PostgreSQL array overlap this SQLite
// fixture cannot evaluate. TestAScopedMemberAndFleetTargetSnapshots, on the real engine, covers
// what such a member can create and read.
func TestFleetTargetSnapshotAuthorization(t *testing.T) {
	request := map[string]any{"request": map[string]any{"token": "snap", "groupToken": "fleet"}}
	doors := map[string]struct {
		query string
		vars  map[string]any
	}{
		"create":  {snapshotWireCreate, request},
		"read":    {`{ fleetTargetSnapshot(token: "snap") { token } }`, nil},
		"members": {snapshotWireMembers, map[string]any{"token": "snap", "first": 10}},
	}

	t.Run("without device:read", func(t *testing.T) {
		ctx, _ := snapshotWireCtx(t, person(auth.DeviceWrite, auth.FleetOperate))
		for name, door := range doors {
			_, errs := execFleet(t, ctx, door.query, door.vars)
			require.Len(t, errs, 1, name)
			require.True(t, strings.HasPrefix(errs[0], "FORBIDDEN|"), name+": "+errs[0])
		}
	})
	t.Run("unauthenticated", func(t *testing.T) {
		ctx, _ := snapshotWireCtx(t, nil)
		for name, door := range doors {
			_, errs := execFleet(t, ctx, door.query, door.vars)
			require.NotEmpty(t, errs, name)
		}
	})
	t.Run("an agent reads and does not create", func(t *testing.T) {
		operator, _ := snapshotWireCtx(t, person(auth.DeviceRead))
		_, errs := execFleet(t, operator, snapshotWireCreate, request)
		require.Empty(t, errs)
		agent := person(auth.DeviceRead)
		agent.ClientId = "mcp-client"
		ctx := auth.WithClaims(operator, agent)
		_, errs = execFleet(t, ctx, snapshotWireCreate, map[string]any{"request": map[string]any{"token": "agent", "groupToken": "fleet"}})
		require.Len(t, errs, 1)
		require.True(t, strings.HasPrefix(errs[0], "AGENT_NOT_PERMITTED|"), errs[0])
		for _, name := range []string{"read", "members"} {
			_, errs := execFleet(t, ctx, doors[name].query, doors[name].vars)
			require.Empty(t, errs, name)
		}
		missing, errs := execFleet(t, ctx, `{ fleetTargetSnapshot(token: "agent") { token } }`, nil)
		require.Empty(t, errs)
		require.JSONEq(t, `{"fleetTargetSnapshot": null}`, string(missing), "the refused create stored nothing")
	})
	t.Run("a platform service reads and does not create", func(t *testing.T) {
		operator, _ := snapshotWireCtx(t, person(auth.DeviceRead))
		_, errs := execFleet(t, operator, snapshotWireCreate, request)
		require.Empty(t, errs)
		service := &auth.Claims{Username: "automation", TokenType: auth.TokenTypeService, Authorities: []string{string(auth.DeviceRead)}}
		ctx := auth.WithClaims(operator, service)
		_, errs = execFleet(t, ctx, snapshotWireCreate, map[string]any{"request": map[string]any{"token": "service", "groupToken": "fleet"}})
		require.Len(t, errs, 1)
		require.True(t, strings.HasPrefix(errs[0], "AGENT_NOT_PERMITTED|"), errs[0])
		for _, name := range []string{"read", "members"} {
			_, errs := execFleet(t, ctx, doors[name].query, doors[name].vars)
			require.Empty(t, errs, name)
		}
	})
}

// TestTheFleetTargetSnapshotSurfaceIsCovered: every element this surface adds is described, and
// described, and no longer as Preview: the surface has been promoted into the compatibility promise.
func TestTheFleetTargetSnapshotSurfaceIsCovered(t *testing.T) {
	// graphql-go itself, not the served wrapper: the service disables introspection.
	schema := gql.MustParseSchema(SchemaContent, &SchemaResolver{}, gql.UseStringDescriptions())
	const typeFields = `description fields { name description args { name description } } inputFields { name description }`
	res := schema.Exec(context.Background(), `{
	  q: __type(name: "Query") { `+typeFields+` } m: __type(name: "Mutation") { `+typeFields+` }
	  a: __type(name: "FleetTargetSnapshot") { `+typeFields+` } b: __type(name: "FleetTargetMember") { `+typeFields+` }
	  c: __type(name: "FleetTargetMemberPage") { `+typeFields+` } d: __type(name: "FleetTargetSnapshotRequest") { `+typeFields+` } }`, "", nil)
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
	}
	require.NoError(t, json.Unmarshal(res.Data, &out))
	checked := 0
	preview := func(where, description string) {
		t.Helper()
		checked++
		require.NotEmpty(t, strings.TrimSpace(description), "%s is not described", where)
		require.False(t, strings.HasPrefix(strings.TrimSpace(description), "Preview."), "%s is still described as Preview: %q", where, description)
	}
	for _, root := range []string{"q", "m"} {
		for _, f := range out[root].Fields {
			if !strings.Contains(strings.ToLower(f.Name), "fleettargetsnapshot") {
				continue
			}
			preview(f.Name, f.Description)
			for _, a := range f.Args {
				preview(f.Name+"."+a.Name, a.Description)
			}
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
	}
	// 3 root fields + 5 arguments, 4 types, 7 + 4 + 2 fields, 3 input fields.
	require.Equal(t, 28, checked, "an element of the surface is missing from this check")
}
