// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-user-management/admin"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/google/uuid"
	gql "github.com/graph-gophers/graphql-go"
	"github.com/stretchr/testify/require"
)

func TestAdminCreateTenantToken(t *testing.T) {
	schema := gql.MustParseSchema(AdminSchemaContent, &AdminResolver{})
	const create = "mutation($request: AdminTenantCreateRequest!) { createTenant(request: $request) { token } }"

	for _, tc := range []struct {
		name      string
		request   map[string]any
		wantError string
	}{
		{name: "omitted", request: map[string]any{}},
		{name: "null", request: map[string]any{"token": nil}},
		{name: "empty", request: map[string]any{"token": ""}, wantError: "token is required"},
		{name: "invalid", request: map[string]any{"token": "acme.invalid"}, wantError: "is invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := newWireTestService(t)
			ctx := context.WithValue(adminCtx(string(auth.TenantWrite)), ContextAdminKey, svc)
			tier, err := svc.CreateTenantTier(ctx, admin.TierInput{Token: iam.TierGoldToken, Name: "Gold"})
			require.NoError(t, err)
			tc.request["tierToken"] = tier.Token
			vars := map[string]any{"request": tc.request}

			var tokens []string
			for range 2 {
				res := schema.Exec(ctx, create, "", vars)
				if tc.wantError != "" {
					require.Len(t, res.Errors, 1)
					require.Contains(t, res.Errors[0].Message, tc.wantError)
					continue
				}
				require.Empty(t, res.Errors)
				token := tenantTokenFromResponse(t, res)
				id, err := uuid.Parse(token)
				require.NoError(t, err)
				require.Equal(t, id.String(), token)
				require.Equal(t, uuid.Version(4), id.Version())
				require.Equal(t, uuid.RFC4122, id.Variant())
				tokens = append(tokens, token)
			}
			count, err := svc.CountTenantsAtTier(ctx, tier.ID)
			require.NoError(t, err)
			require.EqualValues(t, len(tokens), count)
			if tc.wantError == "" {
				require.NotEqual(t, tokens[0], tokens[1])
			}
		})
	}
}

func TestPreviousReleaseCreateTenantDocument(t *testing.T) {
	// The v1.18.0 dcctl sim create document, including its non-null token variable.
	const document = "mutation($token:String!,$name:String,$tier:String!,$shedPriority:Int){" +
		"createTenant(request:{token:$token,name:$name,tierToken:$tier,shedPriority:$shedPriority}){token}}"
	schema := gql.MustParseSchema(AdminSchemaContent, &AdminResolver{})

	svc := newWireTestService(t)
	ctx := context.WithValue(adminCtx(string(auth.TenantWrite)), ContextAdminKey, svc)
	_, err := svc.CreateTenantTier(ctx, admin.TierInput{Token: iam.TierSilverToken, Name: "Silver"})
	require.NoError(t, err)
	const token = "Acme_Legacy-1"
	res := schema.Exec(ctx, document, "", map[string]any{"tier": iam.TierSilverToken, "token": token})
	require.Empty(t, res.Errors)
	require.Equal(t, token, tenantTokenFromResponse(t, res))
}

func tenantTokenFromResponse(t *testing.T, res *gql.Response) string {
	t.Helper()
	var data struct {
		CreateTenant struct{ Token string }
	}
	require.NoError(t, json.Unmarshal(res.Data, &data))
	return data.CreateTenant.Token
}
