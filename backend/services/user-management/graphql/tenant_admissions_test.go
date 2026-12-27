// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	putest "github.com/devicechain-io/dc-microservice/rdb/partialupdatetest"
	"github.com/devicechain-io/dc-microservice/svcclient"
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
		ctx := context.WithValue(auth.WithClaims(core.WithTenant(t.Context(), "acme"), &claims), ContextIdentityKey, manager)
		return schema.Exec(ctx, "{ tenantAdmissions { entries { token createdAt } nextCursor } }", "", nil)
	}
	got := query(auth.Claims{TokenType: auth.TokenTypeService, Authorities: []string{string(auth.TenantRead)}})
	require.Empty(t, got.Errors)
	require.JSONEq(t, `{"tenantAdmissions":{"nextCursor":null,"entries":[{"token":"north","createdAt":"2026-06-01T08:00:00Z"},
		{"token":"south","createdAt":"2026-06-15T08:00:00Z"}]}}`, string(got.Data))
	for _, claims := range []auth.Claims{
		{TokenType: auth.TokenTypeAccess, Authorities: []string{string(auth.AuthorityAll)}},
		{TokenType: auth.TokenTypeIdentity, Authorities: []string{string(auth.TenantRead)}},
		{TokenType: auth.TokenTypeService},
	} {
		require.NotEmpty(t, query(claims).Errors, claims.TokenType)
	}
}

func TestTenantAdmissionsPagesFitTheClientAndMissNoTenantWhenTheListChanges(t *testing.T) {
	db := putest.NewSQLiteDB(t, &iam.TenantTier{}, &iam.Tenant{})
	rdbm := &rdb.RdbManager{Database: db}
	sys := rdbm.DB(core.WithSystemContext(t.Context()))
	tier := &iam.TenantTier{Token: "silver"}
	require.NoError(t, sys.Create(tier).Error)
	token := func(i int) string { return fmt.Sprintf("t%05d-%s", i, strings.Repeat("x", 121)) }
	tenants := make([]iam.Tenant, 2500)
	for i := range tenants {
		tenants[i] = iam.Tenant{Token: token(2 * i), Enabled: true, TierID: tier.ID, PurgeState: iam.PurgeActive}
	}
	require.NoError(t, sys.CreateInBatches(&tenants, 200).Error)
	schema := gql.MustParseSchema(SchemaContent, &SchemaResolver{})
	manager := identity.NewManager(nil, rdbm, nil, nil, 0, 0, "", identity.BootstrapConfig{}, nil)
	claims := &auth.Claims{TokenType: auth.TokenTypeService, Authorities: []string{string(auth.TenantRead)}}
	ctx := context.WithValue(auth.WithClaims(core.WithTenant(t.Context(), "acme"), claims), ContextIdentityKey, manager)

	seen := map[string]int{}
	variables := map[string]any{}
	for pages := 1; ; pages++ {
		got := schema.Exec(ctx, "query($after: String) { tenantAdmissions(after: $after) { entries { token createdAt } nextCursor } }",
			"", variables)
		require.Empty(t, got.Errors)
		require.Less(t, len(got.Data), svcclient.MaxResponseBytes/2)
		var out struct {
			TenantAdmissions struct {
				Entries    []struct{ Token string }
				NextCursor *string
			}
		}
		require.NoError(t, json.Unmarshal(got.Data, &out))
		for _, entry := range out.TenantAdmissions.Entries {
			seen[entry.Token]++
		}
		if out.TenantAdmissions.NextCursor == nil {
			require.Equal(t, 3, pages)
			break
		}
		variables["after"] = *out.TenantAdmissions.NextCursor
		// Before the next page the list loses a tenant that was already listed, the first time
		// the very last one, and gains one in the part that was already read.
		gone := out.TenantAdmissions.Entries[0].Token
		if pages == 1 {
			gone = out.TenantAdmissions.Entries[len(out.TenantAdmissions.Entries)-1].Token
		}
		require.NoError(t, sys.Unscoped().Where("token = ?", gone).Delete(&iam.Tenant{}).Error)
		require.NoError(t, sys.Create(&iam.Tenant{Token: token(2*pages - 1), Enabled: true, TierID: tier.ID, PurgeState: iam.PurgeActive}).Error)
	}
	for _, tenant := range tenants {
		require.Equal(t, 1, seen[tenant.Token], tenant.Token)
	}
}
