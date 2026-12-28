// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"errors"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ledger"
	gql "github.com/graph-gophers/graphql-go"
	"github.com/stretchr/testify/require"
)

const readinessQuery = `{ fleetOperationReadiness { protocolVersion enforcement executableKinds orphanedAttributeRows } }`

func TestFleetOperationReadinessAuthorizationAndCatalogFailure(t *testing.T) {
	base := profileLocationCtx(t)
	api := (&SchemaResolver{}).GetApi(base)
	require.NoError(t, api.RDB.Database.WithContext(core.WithSystemContext(base)).AutoMigrate(&model.Device{}, &model.DeviceESIM{}, &model.EntityAttribute{}, &model.AttributeGeneration{}))
	schema := gql.MustParseSchema(SchemaContent, &SchemaResolver{})
	for _, tc := range []struct {
		name   string
		claims *auth.Claims
		want   string
	}{
		{"no authority", &auth.Claims{TokenType: auth.TokenTypeAccess, Authorities: []string{"device:read"}}, auth.ErrForbidden.Error()},
		{"scoped", &auth.Claims{TokenType: auth.TokenTypeAccess, Authorities: []string{"fleet:operate"}, ScopeAnchors: []string{"customer:acme"}}, auth.ErrScopeUnsupported.Error()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := schema.Exec(auth.WithClaims(base, tc.claims), readinessQuery, "", nil)
			require.Len(t, res.Errors, 1)
			require.Equal(t, tc.want, res.Errors[0].Message)
		})
	}
	ctx := auth.WithClaims(base, &auth.Claims{TokenType: auth.TokenTypeAccess, Authorities: []string{"fleet:operate"}})
	res := schema.Exec(ctx, readinessQuery, "", nil)
	require.Empty(t, res.Errors)
	// SQLite has no pg_catalog: a catalog error must preserve the other facts.
	require.JSONEq(t, `{"fleetOperationReadiness":{"protocolVersion":1,"enforcement":"UNREADABLE","executableKinds":[],"orphanedAttributeRows":0}}`, string(res.Data))
}

func TestBulkChangeReadinessCompatibility(t *testing.T) {
	base := profileLocationCtx(t)
	api := (&SchemaResolver{}).GetApi(base)
	require.NoError(t, api.RDB.Database.WithContext(core.WithSystemContext(base)).AutoMigrate(&model.Device{}, &model.DeviceESIM{}, &model.EntityAttribute{}, &model.AttributeGeneration{}))
	schema := gql.MustParseSchema(SchemaContent, &SchemaResolver{})
	for _, field := range []string{"bulkChangeReadiness", "fleetOperationReadiness"} {
		query := strings.ReplaceAll(readinessQuery, "fleetOperationReadiness", field)
		for _, claims := range []*auth.Claims{
			{TokenType: auth.TokenTypeAccess, Authorities: []string{"device:read"}},
			{TokenType: auth.TokenTypeAccess, Authorities: []string{"fleet:operate"}, ScopeAnchors: []string{"customer:acme"}},
		} {
			res := schema.Exec(auth.WithClaims(base, claims), query, "", nil)
			require.Len(t, res.Errors, 1)
			want := auth.ErrForbidden.Error()
			if len(claims.ScopeAnchors) != 0 {
				want = auth.ErrScopeUnsupported.Error()
			}
			require.Equal(t, want, res.Errors[0].Message)
		}
		ctx := auth.WithClaims(base, &auth.Claims{TokenType: auth.TokenTypeAccess, Authorities: []string{"fleet:operate"}})
		res := schema.Exec(ctx, query, "", nil)
		require.Empty(t, res.Errors)
		require.JSONEq(t, `{"`+field+`":{"protocolVersion":1,"enforcement":"UNREADABLE","executableKinds":[],"orphanedAttributeRows":0}}`, string(res.Data))
	}
	res := schema.Exec(base, `{ __type(name: "Query") { fields(includeDeprecated: true) { name isDeprecated deprecationReason type { kind ofType { name } } } } }`, "", nil)
	require.Empty(t, res.Errors)
	require.Contains(t, string(res.Data), `"name":"fleetOperationReadiness","isDeprecated":true,"deprecationReason":"Use bulkChangeReadiness."`)
	require.Contains(t, string(res.Data), `"name":"bulkChangeReadiness","isDeprecated":false,"deprecationReason":null,"type":{"kind":"NON_NULL","ofType":{"name":"BulkChangeReadiness"}}`)
}

// GraphQL aliases may select orphanedAttributeRows many times in one request; the count must run
// once per resolver, its value and its error both reused.
func TestFleetOperationReadinessCountsOrphansOnce(t *testing.T) {
	calls := 0
	r := &FleetOperationReadinessResolver{orphans: func() (int64, error) { calls++; return 3, nil }}
	for range 200 {
		n, err := r.OrphanedAttributeRows()
		if err != nil || n == nil || *n != 3 {
			t.Fatalf("got %v, %v", n, err)
		}
	}
	if calls != 1 {
		t.Fatalf("the orphan count ran %d times for one resolver, want 1", calls)
	}
}

// executableKinds answers what the caller can run now: the build's kinds only while the guard is
// ENFORCED and the tenant's orphan count reads zero.
func TestReadinessExecutableKindsFollowActivation(t *testing.T) {
	preview := membershipPreviewProcess(t)
	kinds := []string{model.FleetKindConfigSet, model.FleetKindDevicesSetEnabled, model.FleetKindFacetsSet}
	if preview {
		kinds = append(kinds, model.FleetKindGroupsMembership)
	}
	for _, tc := range []struct {
		name        string
		enforcement string
		orphans     int64
		err         error
		want        []string
	}{
		{"activated", "ENFORCED", 0, nil, kinds},
		{"orphans remain", "ENFORCED", 2, nil, []string{}},
		{"orphans unreadable", "ENFORCED", 0, errors.New("scan failed"), []string{}},
		{"membership missing", "ENFORCED", 0, nil, []string{model.FleetKindConfigSet}},
		{"not installed", "NOT_INSTALLED", 0, nil, []string{}},
		{"disabled", "DISABLED", 0, nil, []string{}},
		{"unreadable", "UNREADABLE", 0, nil, []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			registered := ledger.ExecutableKinds()
			if tc.name == "membership missing" {
				registered = []string{model.FleetKindConfigSet}
			}
			r := &FleetOperationReadinessResolver{enforcement: tc.enforcement, executableKinds: registered,
				orphans: func() (int64, error) { return tc.orphans, tc.err }}
			require.Equal(t, tc.want, r.ExecutableKinds())
			for _, kind := range r.KindAvailability() {
				if kind.Kind() == model.FleetKindGroupsMembership {
					require.EqualValues(t, 2, kind.RequiredDriverProtocol())
					require.Equal(t, preview && tc.name == "activated", kind.Available())
				}
			}
		})
	}
}

func TestBulkChangeKindAvailability(t *testing.T) {
	ctx, _ := fleetWireCtx(t, person(auth.FleetOperate))
	const query = `{ bulkChangeReadiness {
  protocolVersion driverProtocol enforcement executableKinds orphanedAttributeRows
  kindAvailability { kind requiredDriverProtocol available }
} }`
	data, errs := execFleet(t, ctx, query, nil)
	require.Empty(t, errs)
	require.JSONEq(t, `{"bulkChangeReadiness":{
		"protocolVersion":1,"driverProtocol":2,"enforcement":"UNREADABLE","executableKinds":[],"orphanedAttributeRows":0,
		"kindAvailability":[
			{"kind":"config.set","requiredDriverProtocol":1,"available":false},
			{"kind":"devices.setEnabled","requiredDriverProtocol":2,"available":false},
			{"kind":"facets.set","requiredDriverProtocol":2,"available":false},
			{"kind":"groups.membership","requiredDriverProtocol":2,"available":false},
			{"kind":"ota.assign","requiredDriverProtocol":4,"available":false},
			{"kind":"commands.send","requiredDriverProtocol":5,"available":false}
		]
	}}`, string(data))

	r := &FleetOperationReadinessResolver{
		protocolVersion: 42,
		enforcement:     "ENFORCED",
		executableKinds: []string{model.FleetKindConfigSet, model.FleetKindDevicesSetEnabled, model.FleetKindFacetsSet},
		orphans:         func() (int64, error) { return 0, nil },
	}
	require.EqualValues(t, 42, r.ProtocolVersion())
	require.EqualValues(t, 2, r.DriverProtocol())
	require.Equal(t, []string{model.FleetKindConfigSet, model.FleetKindDevicesSetEnabled, model.FleetKindFacetsSet}, r.ExecutableKinds())
	for _, kind := range r.KindAvailability() {
		require.Equal(t, kind.Kind() == model.FleetKindConfigSet || kind.Kind() == model.FleetKindDevicesSetEnabled || kind.Kind() == model.FleetKindFacetsSet, kind.Available(), kind.Kind())
	}
}

func TestBulkChangeOTAReadiness(t *testing.T) {
	ctx, api := fleetWireCtx(t, person(auth.FleetOperate))
	withEngine(t)
	query := `{bulkChangeReadiness{driverProtocol enforcement executableKinds}}`
	data, errs := execFleet(t, ctx, query, nil)
	require.Empty(t, errs)
	require.JSONEq(t, `{"bulkChangeReadiness":{"driverProtocol":2,"enforcement":"UNREADABLE","executableKinds":[]}}`, string(data))
	api.OTAHandoff = model.FleetOTAPeer{}
	data, errs = execFleet(t, ctx, query, nil)
	require.Empty(t, errs)
	require.JSONEq(t, `{"bulkChangeReadiness":{"driverProtocol":4,"enforcement":"UNREADABLE","executableKinds":["ota.assign"]}}`, string(data))
}

// An acting intent's bulk change needs protocol 6, which counts only where the operator lets intents act.
func TestReadinessCountsTheIntentProtocolOnlyWhenIntentsMayAct(t *testing.T) {
	ctx, _ := fleetWireCtx(t, person(auth.FleetOperate))
	api := (&SchemaResolver{}).GetApi(ctx)
	for acting, want := range map[bool]string{false: "2", true: "6"} {
		api.IntentActing = acting
		data, errs := execFleet(t, ctx, `{ bulkChangeReadiness { driverProtocol } }`, nil)
		require.Empty(t, errs)
		require.JSONEq(t, `{"bulkChangeReadiness":{"driverProtocol":`+want+`}}`, string(data))
	}
}
