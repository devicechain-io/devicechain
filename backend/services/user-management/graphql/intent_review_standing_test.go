// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	putest "github.com/devicechain-io/dc-microservice/rdb/partialupdatetest"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/identity"
	"github.com/stretchr/testify/require"
)

func TestIntentReviewStandingBindsServiceTenantAndSignIn(t *testing.T) {
	db := putest.NewSQLiteDB(t, &iam.Role{}, &iam.Identity{}, &iam.Membership{}, &iam.Tenant{}, &iam.IdpConnection{}, &iam.IdentityLink{})
	rdbm := &rdb.RdbManager{Database: db}
	store := iam.NewStore(rdbm)
	ctx := context.Background()
	require.NoError(t, store.CreateTenant(ctx, &iam.Tenant{Token: "acme", Enabled: true}))
	role := iam.Role{Scope: iam.ScopeTenant, Token: "reviewers",
		Authorities: []string{string(auth.IntentRead), string(auth.DeviceRead), string(auth.DeviceWrite), string(auth.FleetOperate)}}
	require.NoError(t, store.CreateRole(ctx, &role))
	id := iam.Identity{Email: "person@example.invalid", Enabled: true, PasswordHash: "x",
		Memberships: []iam.Membership{{TenantId: "acme", Enabled: true, TenantRoles: []iam.Role{role}}}}
	require.NoError(t, store.CreateIdentity(ctx, &id))
	const sid = "11111111-1111-4111-8111-111111111111"
	kv := recordKV{records: map[string][]byte{"sid." + sid: []byte(`{"epoch":"` + id.SessionEpoch +
		`","email":"person@example.invalid","method":"password","anchor":"` + time.Now().UTC().Format(time.RFC3339Nano) + `"}`)}}
	mgr := identity.NewManager(nil, rdbm, nil, nil, 0, 0, "", identity.BootstrapConfig{}, nil)
	mgr.SetSessionStore(kv)
	schema := gqlcore.MustParseSchema(SchemaContent, &SchemaResolver{})
	doc := `query($sessions:[PrincipalSessionInput!]!){intentReviewStanding(sessions:$sessions){sid qualifies}}`
	vars := map[string]any{"sessions": sessionVars([2]string{id.Email, sid})}
	base := context.WithValue(core.WithTenant(ctx, "acme"), ContextIdentityKey, mgr)
	claims := principalStandingServiceClaims()
	claims.Tenant = "acme"
	res := schema.Exec(auth.WithClaims(base, claims), doc, "", vars)
	require.Len(t, res.Errors, 1)
	require.Equal(t, "FORBIDDEN", res.Errors[0].Extensions["code"])
	claims.Subject = "automation"
	caller := auth.WithClaims(base, claims)
	res = schema.Exec(caller, doc, "", vars)
	require.Empty(t, res.Errors)
	require.JSONEq(t, `{"intentReviewStanding":[{"sid":"`+sid+`","qualifies":true}]}`, string(res.Data))
	res = schema.Exec(core.WithTenant(caller, "other"), doc, "", vars)
	require.Len(t, res.Errors, 1)
	require.Equal(t, "FORBIDDEN", res.Errors[0].Extensions["code"])
	delete(kv.records, "sid."+sid)
	res = schema.Exec(caller, doc, "", vars)
	require.Empty(t, res.Errors)
	require.JSONEq(t, `{"intentReviewStanding":[{"sid":"`+sid+`","qualifies":false}]}`, string(res.Data))
}
