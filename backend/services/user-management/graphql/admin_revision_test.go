// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-user-management/admin"
	gql "github.com/graph-gophers/graphql-go"
	"github.com/stretchr/testify/require"
)

func TestCatalogEditors(t *testing.T) {
	svc := newWireTestService(t)
	ctx := context.WithValue(adminCtx(string(auth.TenantWrite)), ContextAdminKey, svc)
	schema := gql.MustParseSchema(AdminSchemaContent, &AdminResolver{})
	run := func(query string, request map[string]any) string {
		t.Helper()
		res := schema.Exec(ctx, query, "", map[string]any{"request": request})
		require.Empty(t, res.Errors)
		var data map[string]map[string]string
		require.NoError(t, json.Unmarshal(res.Data, &data))
		require.NotEmpty(t, data["row"]["revision"])
		return data["row"]["revision"]
	}
	conflict := func(query string, request map[string]any) {
		t.Helper()
		res := schema.Exec(ctx, query, "", map[string]any{"request": request})
		require.Len(t, res.Errors, 1)
		require.Equal(t, "CONFLICT", res.Errors[0].Extensions["code"])
	}
	// A record that is gone is the service's own miss (NOT_FOUND at the HTTP boundary),
	// never a CONFLICT: there is nothing to reload and retry against.
	missing := func(want error, query string, request map[string]any) {
		t.Helper()
		res := schema.Exec(ctx, query, "", map[string]any{"request": request})
		require.Len(t, res.Errors, 1)
		require.NotEqual(t, "CONFLICT", res.Errors[0].Extensions["code"])
		require.ErrorIs(t, res.Errors[0].Unwrap(), want)
	}

	const create = `mutation { row: createTenantTier(request:{token:"gold"}) { revision } }`
	const edit = `mutation($request: AdminTenantTierUpdateRequest!) {
		row: updateTenantTier(token:"gold", request:$request) { revision }
	}`
	original := run(create, nil)
	settings := func(config string) map[string]any {
		return map[string]any{"expectedRevision": original, "config": config}
	}
	// Both editors built a complete settings document from the same snapshot.
	updated := run(edit, settings(`{"mfaRequired":true}`))
	require.NotEqual(t, original, updated)
	stale := schema.Exec(ctx, edit, "", map[string]any{"request": settings(`{"ingestReadingsPerSecond":100}`)})
	tiers, err := svc.ListTenantTiers(ctx)
	require.NoError(t, err)
	require.Len(t, tiers, 1)
	require.True(t, tiers[0].MfaRequired())
	require.Len(t, stale.Errors, 1)
	require.Equal(t, "CONFLICT", stale.Errors[0].Extensions["code"])
	require.NotContains(t, tiers[0].Config, "ingestReadingsPerSecond")

	deleted, err := svc.DeleteTenantTier(ctx, "gold")
	require.NoError(t, err)
	require.True(t, deleted)
	// Gone is a miss; recreated under the same token is a different record, so a conflict.
	missing(admin.ErrTierNotFound, edit, settings(`{}`))
	require.NotEqual(t, original, run(create, nil))
	conflict(edit, settings(`{"ingestReadingsPerSecond":100}`))

	tenant := run(`mutation { row: createTenant(request:{token:"acme",tierToken:"gold"}) { revision } }`, nil)
	const rename = `mutation($request: AdminTenantUpdateRequest!) {
		row: updateTenant(token:"acme", request:$request) { revision }
	}`
	request := map[string]any{"expectedRevision": tenant, "name": "First"}
	missing(admin.ErrTenantNotFound, `mutation { updateTenant(token:"gone", request:{expectedRevision:"old"}) { revision } }`, nil)
	first := run(rename, request)
	require.NotEqual(t, tenant, first)
	conflict(rename, request)
	conflict(rename, map[string]any{"expectedRevision": ""})
	require.NotEqual(t, first, run(rename, map[string]any{"name": "Legacy"}))

	run(`mutation { row: createTenantTier(request:{token:"silver"}) { revision } }`, nil)
	const reorder = `mutation { reorderTenantTiers(orderedTokens:["silver","gold"], expectedOrder:["gold","silver"]) { token } }`
	require.Empty(t, schema.Exec(ctx, reorder, "", nil).Errors)
	conflict(`mutation { reorderTenantTiers(orderedTokens:["gold","silver"], expectedOrder:["gold","silver"]) { token } }`, nil)
	tiers, err = svc.ListTenantTiers(ctx)
	require.NoError(t, err)
	require.Equal(t, "silver", tiers[0].Token)
}
