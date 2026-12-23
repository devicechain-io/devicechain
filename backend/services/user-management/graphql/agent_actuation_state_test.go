// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"math"
	"strconv"
	"strings"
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

func TestTenantAgentActuationStates(t *testing.T) {
	ctx := t.Context()
	db := putest.NewSQLiteDB(t, &iam.TenantTier{}, &iam.Tenant{}, &iam.AgentPolicy{}, &iam.AgentPolicyVersion{})
	rdbm := &rdb.RdbManager{Database: db}
	store := iam.NewStore(rdbm)
	tier := &iam.TenantTier{Token: "silver"}
	require.NoError(t, store.CreateTenantTier(ctx, tier))
	ids := map[string]string{}
	for _, token := range []string{"active", "disabled", "purging", "broken", "dangling"} {
		tenant := &iam.Tenant{Token: token, Enabled: token != "disabled", TierID: tier.ID, PurgeState: iam.PurgeActive}
		if token == "purging" {
			tenant.PurgeState = iam.PurgePurging
		}
		require.NoError(t, store.CreateTenant(ctx, tenant))
		ids[token] = strconv.FormatUint(uint64(tenant.ID), 10)
		_, err := store.PublishAgentPolicy(ctx, token, "operator", func(head *iam.AgentPolicy, _ *iam.AgentPolicyVersion) (string, string, bool, error) {
			head.ActuationGeneration = 7
			doc := `{"actuation":"enabled","clients":["agent"],"approvers":{"roles":["approvers"]}}`
			switch token {
			case "broken":
				doc = `{"actuation":"unreadable"}`
			case "dangling":
				head.PublishedVersion = 99
				doc = ""
			}
			return doc, iam.AgentPolicyOriginPublish, false, nil
		})
		require.NoError(t, err)
	}
	// Exercise the full bigint range through SQL and through the GraphQL response.
	require.NoError(t, db.WithContext(core.WithTenant(ctx, "active")).Model(&iam.AgentPolicy{}).
		Where("tenant_id = ?", "active").UpdateColumn("actuation_generation", int64(math.MaxInt64)).Error)
	for _, token := range []string{"disabled", "purging"} {
		t.Run("no document for "+token, func(t *testing.T) {
			rows, err := store.AgentActuationRows(t.Context(), []string{token})
			require.NoError(t, err)
			require.Len(t, rows, 1)
			require.Nil(t, rows[0].Document)
		})
	}
	mgr := identity.NewManager(nil, rdbm, nil, nil, 0, 0, "", identity.BootstrapConfig{}, nil)
	mgr.SetAgentActuation(true)
	schema := gql.MustParseSchema(SchemaContent, &SchemaResolver{})
	claims := auth.Claims{TokenType: auth.TokenTypeService, Authorities: []string{string(auth.TenantRead)}}
	query := func(c auth.Claims, args string) *gql.Response {
		ctx := auth.WithClaims(core.WithTenant(ctx, "active"), &c)
		return schema.Exec(context.WithValue(ctx, ContextIdentityKey, mgr),
			`{ tenantAgentActuationStates`+args+` { tenant tenantId lifecycle enabled actuationGeneration } }`, "", nil)
	}
	want := func(token, lifecycle, enabled, generation string) string {
		id := "null"
		if v := ids[token]; v != "" {
			id = strconv.Quote(v)
		}
		return `{"tenant":"` + token + `","tenantId":` + id + `,"lifecycle":"` + lifecycle +
			`","enabled":` + enabled + `,"actuationGeneration":` + strconv.Quote(generation) + `}`
	}
	active := want("active", "active", "true", "9223372036854775807")
	read := query(claims, "")
	require.Empty(t, read.Errors)
	require.JSONEq(t, `{"tenantAgentActuationStates":[`+active+`]}`, string(read.Data))
	read = query(claims, `(tenants:["missing","purging","active","disabled","broken","dangling"])`)
	require.Empty(t, read.Errors)
	require.JSONEq(t, `{"tenantAgentActuationStates":[`+strings.Join([]string{
		want("missing", "missing", "false", "0"), want("purging", "purging", "false", "7"),
		active, want("disabled", "disabled", "false", "7"), want("broken", "active", "false", "7"),
		want("dangling", "active", "false", "7"),
	}, ",")+`]}`, string(read.Data))
	bound := claims
	bound.Tenant = "active"
	require.NotEmpty(t, query(bound, `(tenants:["purging"])`).Errors)
	person := claims
	person.TokenType = auth.TokenTypeAccess
	require.NotEmpty(t, query(person, "").Errors)
	require.NotEmpty(t, query(claims, `(tenants:[`+strings.Repeat(`"active",`, rdb.MaxLookupKeys)+`"active"])`).Errors)
}
