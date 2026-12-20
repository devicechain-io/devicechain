// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/semantic/capability"
	gql "github.com/graph-gophers/graphql-go"
	"github.com/stretchr/testify/require"
)

const replaceProfileBindings = `mutation ($revision: Int!, $bindings: [ProfileCapabilityBindingInput!]!) {
  setDeviceProfileCapabilityBindings(token: "luminaire", expectedRevision: $revision, bindings: $bindings) {
    capabilityBindingRevision
    capabilityBindings { capabilityIri role endpointKey endpointKind valueType unit packId packVersion }
  }
}`

const discoverLight = `{ deviceCapabilityDiscovery(deviceToken: "light") {
  profileToken profileVersion capabilityBindings { endpointKey }
} }`

func capabilityProfileFixture(t *testing.T) (context.Context, *model.Api) {
	t.Helper()
	ctx := profileLocationCtx(t)
	api := ctx.Value(gqlcore.ContextApiKey).(*model.Api)
	api.ProfileCapabilitiesEnabled = true
	require.NoError(t, api.RDB.Database.WithContext(core.WithSystemContext(context.Background())).AutoMigrate(
		&model.SemanticContext{}, &model.Device{}, &model.DeviceESIM{}, &model.AssetType{},
		&model.AreaType{}, &model.CustomerType{}, &model.EntityRelationshipType{}))
	execProfileGql(t, ctx, createProfileMutation, map[string]any{"request": map[string]any{"token": "luminaire"}})
	execProfileGql(t, ctx, setConfigDeclMutation, map[string]any{
		"token": "luminaire",
		"keys": []any{
			map[string]any{"key": "dim", "valueType": "DOUBLE"},
			map[string]any{"key": "output", "valueType": "DOUBLE"},
			map[string]any{"key": "mode", "valueType": "STRING"},
		},
	})
	// Enable authoring after the deployment has drained old publishers.
	execProfileGql(t, ctx, `mutation { setSemanticContext(request: {
	  enabledPacks: [DEVICECHAIN_LIGHTING], customPrefixes: []
	}) { enabledPacks } }`, nil)
	return context.WithValue(ctx, ContextCachedApiKey, model.NewCachedApi(api, &model.Caches{})), api
}

func profileSetpoint(term, key string) map[string]any {
	return map[string]any{"capability": term, "role": "SETPOINT", "endpointKey": key}
}

func bindingVariables(revision int32, bindings ...any) map[string]any {
	if bindings == nil {
		bindings = []any{}
	}
	return map[string]any{"revision": revision, "bindings": bindings}
}

func needCapabilityError(t *testing.T, ctx context.Context, query string, vars map[string]any, code string) {
	t.Helper()
	resp := gql.MustParseSchema(SchemaContent, &SchemaResolver{}).Exec(ctx, query, "", vars)
	require.Len(t, resp.Errors, 1)
	require.Equal(t, code, resp.Errors[0].Extensions["code"], "%v", resp.Errors)
}

func TestGraphQLProfileCapabilityVocabularyAndEndpoints(t *testing.T) {
	ctx, api := capabilityProfileFixture(t)
	_, err := api.SetSemanticContext(ctx, &model.SemanticContextRequest{})
	require.NoError(t, err)
	needCapabilityError(t, ctx, replaceProfileBindings, bindingVariables(0, profileSetpoint(capability.DimLevel, "dim")),
		"VOCABULARY_UNAVAILABLE")
	_, err = api.SetSemanticContext(ctx, &model.SemanticContextRequest{EnabledPacks: []string{capability.LightingPackID}})
	require.NoError(t, err)

	for _, key := range []string{"missing", "mode"} {
		needCapabilityError(t, ctx, replaceProfileBindings, bindingVariables(0, profileSetpoint("lighting:dimLevel", key)),
			"PROFILE_BINDING_INVALID")
	}
	needCapabilityError(t, ctx, replaceProfileBindings, bindingVariables(0,
		profileSetpoint("lighting:dimLevel", "dim"), profileSetpoint(capability.DimLevel, "output")), "PROFILE_BINDING_INVALID")

	data := execProfileGql(t, ctx, replaceProfileBindings, bindingVariables(0, profileSetpoint("lighting:dimLevel", "dim")))
	require.JSONEq(t, `{"setDeviceProfileCapabilityBindings":{"capabilityBindingRevision":1,"capabilityBindings":[{
	  "capabilityIri":"`+capability.DimLevel+`","role":"SETPOINT","endpointKey":"dim","endpointKind":"CONFIGURATION_KEY",
	  "valueType":"DOUBLE","unit":"%","packId":"devicechain-lighting","packVersion":"1"
	}]}}`, string(data))
	needCapabilityError(t, ctx, replaceProfileBindings, bindingVariables(0), "CONFLICT")
	_, err = api.SetSemanticContext(ctx, &model.SemanticContextRequest{})
	require.ErrorContains(t, err, "would not be explained")
}

func TestGraphQLCapabilityMeasureAndAuthoringGate(t *testing.T) {
	ctx, api := capabilityProfileFixture(t)
	execProfileGql(t, ctx, `mutation {
	  createMetricDefinition(request: {token: "light-sensor", deviceProfileToken: "luminaire",
	    metricKey: "lux", dataType: "DOUBLE", unit: "lx"}) { token }
	}`, nil)
	measure := map[string]any{"capability": "lighting:illuminance", "role": "MEASURE", "endpointKey": "lux", "unit": "%"}
	needCapabilityError(t, ctx, replaceProfileBindings, bindingVariables(0, measure), "PROFILE_BINDING_INVALID")
	measure["unit"] = "lx"
	api.ProfileCapabilitiesEnabled = false
	needCapabilityError(t, ctx, replaceProfileBindings, bindingVariables(0, measure), "DEPENDENCY_UNAVAILABLE")
	api.ProfileCapabilitiesEnabled = true
	reader := withAuthorities(ctx, auth.DeviceRead)
	resp := gql.MustParseSchema(SchemaContent, &SchemaResolver{}).Exec(reader, replaceProfileBindings, "", bindingVariables(0, measure))
	require.Len(t, resp.Errors, 1)
	require.Equal(t, auth.ErrForbidden.Error(), resp.Errors[0].Message)

	got := execProfileGql(t, ctx, replaceProfileBindings, bindingVariables(0, measure))
	require.JSONEq(t, `{"setDeviceProfileCapabilityBindings":{"capabilityBindingRevision":1,"capabilityBindings":[{
	  "capabilityIri":"`+capability.Illuminance+`","role":"MEASURE","endpointKey":"lux","endpointKind":"METRIC",
	  "valueType":"DOUBLE","unit":"lx","packId":"devicechain-lighting","packVersion":"1"
	}]}}`, string(got))
}

func addCapabilityDevice(t *testing.T, ctx context.Context, api *model.Api, profileID uint) {
	t.Helper()
	db := api.RDB.DB(ctx)
	typ := model.DeviceType{TokenReference: rdb.TokenReference{Token: "lamp"}, ProfileId: &profileID}
	require.NoError(t, db.Create(&typ).Error)
	dev := model.Device{TokenReference: rdb.TokenReference{Token: "light"}, DeviceTypeId: typ.ID}
	require.NoError(t, db.Create(&dev).Error)
}

func TestGraphQLCapabilityDiscoveryExactVersionAndAuthority(t *testing.T) {
	ctx, api := capabilityProfileFixture(t)
	var profile model.DeviceProfile
	require.NoError(t, api.RDB.DB(ctx).Where("token = ?", "luminaire").First(&profile).Error)
	addCapabilityDevice(t, ctx, api, profile.ID)
	check := func(ctx context.Context, want string) {
		t.Helper()
		require.JSONEq(t, want, string(execProfileGql(t, ctx, discoverLight, nil)))
	}
	const noVersion = `{"deviceCapabilityDiscovery":null}`
	const first = `{"deviceCapabilityDiscovery":{"profileToken":"luminaire","profileVersion":1,"capabilityBindings":[{"endpointKey":"dim"}]}}`
	const second = `{"deviceCapabilityDiscovery":{"profileToken":"luminaire","profileVersion":2,"capabilityBindings":[{"endpointKey":"output"}]}}`
	execProfileGql(t, ctx, replaceProfileBindings, bindingVariables(0, profileSetpoint("lighting:dimLevel", "dim")))
	check(ctx, noVersion)
	execProfileGql(t, ctx, `mutation { publishDeviceProfile(token: "luminaire") { version capabilityBindings { endpointKey } } }`, nil)
	execProfileGql(t, ctx, replaceProfileBindings, bindingVariables(1, profileSetpoint("lighting:dimLevel", "output")))
	check(ctx, first)
	execProfileGql(t, ctx, `mutation { publishDeviceProfile(token: "luminaire") { version } }`, nil)
	check(ctx, second)
	execProfileGql(t, ctx, `mutation { rollbackDeviceProfile(token: "luminaire", version: 1) { token } }`, nil)
	check(ctx, first)
	check(withAuthorities(ctx, auth.DeviceRead), first)

	scoped := auth.WithClaims(ctx, &auth.Claims{
		Tenant: "acme", TokenType: auth.TokenTypeAccess, Authorities: []string{string(auth.DeviceRead)},
		ScopeAnchors: []string{"customer:customer-a"},
	})
	resp := gql.MustParseSchema(SchemaContent, &SchemaResolver{}).Exec(scoped, discoverLight, "", nil)
	require.Len(t, resp.Errors, 1, "scoped caller was allowed to discover a device")
	require.Equal(t, auth.ErrScopeUnsupported.Error(), resp.Errors[0].Message)

	foreign := withAuthorities(core.WithTenant(ctx, "other"), auth.DeviceRead)
	// A second tenant reuses the device and type tokens. Its deliberately corrupt
	// profile reference must never join to the first tenant's live profile.
	addCapabilityDevice(t, foreign, api, profile.ID)
	check(foreign, noVersion)

	require.NoError(t, api.RDB.DB(ctx).Model(&model.DeviceProfile{}).Where("id = ?", profile.ID).
		Update("active_version", 99).Error)
	needCapabilityError(t, ctx, discoverLight, nil, "PROFILE_BINDING_INVALID")
}

func TestGraphQLCapabilityPublishRechecksEndpointAndContext(t *testing.T) {
	ctx, api := capabilityProfileFixture(t)
	execProfileGql(t, ctx, replaceProfileBindings, bindingVariables(0, profileSetpoint("lighting:dimLevel", "dim")))
	execProfileGql(t, ctx, `mutation { publishDeviceProfile(token: "luminaire") { version } }`, nil)
	execProfileGql(t, ctx, setConfigDeclMutation, map[string]any{"token": "luminaire", "keys": []any{}})
	needCapabilityError(t, ctx, `mutation { publishDeviceProfile(token: "luminaire") { version } }`, nil, "PROFILE_BINDING_INVALID")
	execProfileGql(t, ctx, replaceProfileBindings, bindingVariables(1))
	_, err := api.SetSemanticContext(ctx, &model.SemanticContextRequest{})
	require.ErrorContains(t, err, "would not be explained")
	execProfileGql(t, ctx, `mutation { publishDeviceProfile(token: "luminaire") { version } }`, nil)
	_, err = api.SetSemanticContext(ctx, &model.SemanticContextRequest{})
	require.NoError(t, err)
	needCapabilityError(t, ctx, `mutation { rollbackDeviceProfile(token: "luminaire", version: 1) { token } }`, nil, "VOCABULARY_UNAVAILABLE")
	got := execProfileGql(t, ctx, `{ deviceProfileVersions(token: "luminaire") {
	  version capabilityBindings { endpointKey }
	} }`, nil)
	require.True(t, strings.Contains(string(got), `{"version":1,"capabilityBindings":[{"endpointKey":"dim"}]}`), "%s", got)
}
