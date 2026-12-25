// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/rdb"
	putest "github.com/devicechain-io/dc-microservice/rdb/partialupdatetest"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/identity"
	gql "github.com/graph-gophers/graphql-go"
	"github.com/stretchr/testify/require"
)

func TestTenantAdmissionsAnswerOnlyAServiceWithTenantRead(t *testing.T) {
	db := putest.NewSQLiteDB(t, &iam.TenantTier{}, &iam.Tenant{})
	rdbm := &rdb.RdbManager{Database: db}
	store := iam.NewStore(rdbm)
	tier := &iam.TenantTier{Token: "silver"}
	require.NoError(t, store.CreateTenantTier(t.Context(), tier))
	for token, day := range map[string]int{"south": 15, "north": 1} {
		tenant := &iam.Tenant{Token: token, Enabled: true, TierID: tier.ID, PurgeState: iam.PurgeActive}
		tenant.CreatedAt = time.Date(2026, 6, day, 8, 0, 0, 0, time.UTC)
		require.NoError(t, store.CreateTenant(t.Context(), tenant))
	}
	schema := gql.MustParseSchema(SchemaContent, &SchemaResolver{})
	manager := identity.NewManager(nil, rdbm, nil, nil, 0, 0, "", identity.BootstrapConfig{}, nil)
	query := func(claims auth.Claims) *gql.Response {
		ctx := context.WithValue(auth.WithClaims(t.Context(), &claims), ContextIdentityKey, manager)
		return schema.Exec(ctx, "{ tenantAdmissions { token createdAt } }", "", nil)
	}
	got := query(auth.Claims{TokenType: auth.TokenTypeService, Authorities: []string{string(auth.TenantRead)}})
	require.Empty(t, got.Errors)
	require.JSONEq(t, `{"tenantAdmissions":[{"token":"north","createdAt":"2026-06-01T08:00:00Z"},
		{"token":"south","createdAt":"2026-06-15T08:00:00Z"}]}`, string(got.Data))
	for _, claims := range []auth.Claims{
		{TokenType: auth.TokenTypeAccess, Authorities: []string{string(auth.AuthorityAll)}},
		{TokenType: auth.TokenTypeIdentity, Authorities: []string{string(auth.TenantRead)}},
		{TokenType: auth.TokenTypeService},
	} {
		require.NotEmpty(t, query(claims).Errors, claims.TokenType)
	}
}
