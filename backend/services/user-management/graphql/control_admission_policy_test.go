// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	putest "github.com/devicechain-io/dc-microservice/rdb/partialupdatetest"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/identity"
	"github.com/stretchr/testify/require"
)

func TestControlAdmissionPolicyWire(t *testing.T) {
	db := putest.NewSQLiteDB(t, &iam.Tenant{}, &iam.ControlAdmissionPolicyRevision{})
	mgrDB := &rdb.RdbManager{Database: db}
	store := iam.NewStore(mgrDB)
	mgr := identity.NewManager(nil, mgrDB, nil, nil, 0, 0, "", identity.BootstrapConfig{}, nil)
	require.NoError(t, store.CreateTenant(context.Background(), &iam.Tenant{Token: "acme", Enabled: true}))
	adminSchema := gqlcore.MustParseSchema(AdminSchemaContent, &AdminResolver{})
	caller := &auth.Claims{TokenType: auth.TokenTypeIdentity, Username: "operator", Authorities: []string{string(auth.TenantWrite)}}
	operator := context.WithValue(auth.WithClaims(context.Background(), caller), ContextAdminSsoKey, mgr)
	const mutation = `mutation($mode: String!) {
		setTenantControlAdmissionPolicy(tenant: "acme", requestedMode: $mode, expectedRevision: "0", reason: "test policy") {
			requestedMode effectiveMode activationRevision
		}
	}`
	refused := adminSchema.Exec(operator, mutation, "", map[string]any{"mode": "ENFORCE"})
	require.NotEmpty(t, refused.Errors)
	changed := adminSchema.Exec(operator, mutation, "", map[string]any{"mode": "SHADOW"})
	require.Empty(t, changed.Errors)
	require.JSONEq(t, `{"setTenantControlAdmissionPolicy":{"requestedMode":"SHADOW","effectiveMode":"SHADOW","activationRevision":"1"}}`, string(changed.Data))

	serviceSchema := gqlcore.MustParseSchema(SchemaContent, &SchemaResolver{})
	const query = `{ tenantControlAdmissionPolicy { tenant requestedMode effectiveMode activationRevision } }`
	for _, subject := range []string{"event-processing", "device-management", "command-delivery"} {
		claims := principalStandingServiceClaims()
		claims.Subject = subject
		ctx := context.WithValue(core.WithTenant(auth.WithClaims(context.Background(), claims), "acme"), ContextIdentityKey, mgr)
		got := serviceSchema.Exec(ctx, query, "", nil)
		if subject == "event-processing" {
			require.NotEmpty(t, got.Errors)
			continue
		}
		require.Empty(t, got.Errors)
		require.JSONEq(t, `{"tenantControlAdmissionPolicy":{"tenant":"acme","requestedMode":"SHADOW","effectiveMode":"SHADOW","activationRevision":"1"}}`, string(got.Data))
	}
}
