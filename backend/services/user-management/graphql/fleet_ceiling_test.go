// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	putest "github.com/devicechain-io/dc-microservice/rdb/partialupdatetest"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/identity"
	gql "github.com/graph-gophers/graphql-go"
	"github.com/stretchr/testify/require"
)

func TestTenantGovernanceFleetCeilings(t *testing.T) {
	db := putest.NewSQLiteDB(t, &iam.Role{}, &iam.TenantTier{}, &iam.Tenant{},
		&iam.OAuthClient{}, &iam.Identity{}, &iam.Membership{})
	rdbm := &rdb.RdbManager{Database: db}
	store := iam.NewStore(rdbm)
	mgr := identity.NewManager(nil, rdbm, nil, nil, 0, 0, "", identity.BootstrapConfig{}, nil)
	schema := gql.MustParseSchema(SchemaContent, &SchemaResolver{})
	const query = `{ tenantGovernance { fleetTargetsPerOperation fleetUnpostedLines
		fleetEvidenceOpenLines fleetRetainedLines fleetAttemptsPerSecond } }`
	cfg := map[string]any{
		"fleetTargetsPerOperation": 90000, "fleetUnpostedLines": 95000, "fleetEvidenceOpenLines": 97000,
		"fleetRetainedLines": 400000, "fleetAttemptsPerSecond": 340,
	}
	for _, tc := range []struct {
		token string
		cfg   map[string]any
		want  string
	}{
		{"scaled", cfg, `{"tenantGovernance":{"fleetTargetsPerOperation":90000,"fleetUnpostedLines":95000,
			"fleetEvidenceOpenLines":97000,"fleetRetainedLines":400000,"fleetAttemptsPerSecond":340}}`},
		{"legacy", nil, `{"tenantGovernance":{"fleetTargetsPerOperation":null,"fleetUnpostedLines":null,
			"fleetEvidenceOpenLines":null,"fleetRetainedLines":null,"fleetAttemptsPerSecond":null}}`},
	} {
		tier := &iam.TenantTier{Token: tc.token, Config: tc.cfg}
		require.NoError(t, store.CreateTenantTier(t.Context(), tier))
		require.NoError(t, store.CreateTenant(t.Context(), &iam.Tenant{
			Token: tc.token, Enabled: true, TierID: tier.ID, PurgeState: iam.PurgeActive,
		}))
		ctx := context.WithValue(core.WithTenant(t.Context(), tc.token), ContextIdentityKey, mgr)
		require.NotEmpty(t, schema.Exec(ctx, query, "", nil).Errors)
		ctx = auth.WithClaims(ctx, &auth.Claims{TokenType: auth.TokenTypeService, Authorities: []string{string(auth.TenantRead)}})
		res := schema.Exec(ctx, query, "", nil)
		require.Empty(t, res.Errors)
		require.JSONEq(t, tc.want, string(res.Data))
	}

	tenant := iam.Tenant{Tier: &iam.TenantTier{Config: cfg}}
	rows := (&AdminTenantResolver{M: tenant}).EffectiveScalarSettings()
	for key, want := range cfg {
		row := scalarFor(t, rows, key)
		require.Equal(t, string(iam.SourceTier), row.Source())
		require.EqualValues(t, want, *i32(row.Value()))
		require.EqualValues(t, want, *i32(row.Tier()))
		require.Nil(t, i32(row.Override()))
	}

	cfg["fleetAttemptsPerSecond"] = 401
	v, err := (&TenantGovernanceResolver{t: &tenant}).FleetAttemptsPerSecond()
	require.Error(t, err)
	require.Nil(t, v)
	rows = (&AdminTenantResolver{M: tenant}).EffectiveScalarSettings()
	_, err = scalarFor(t, rows, "fleetAttemptsPerSecond").Value()
	require.Error(t, err)
}
