// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/integrity"
	"github.com/devicechain-io/dc-microservice/rdb"
	putest "github.com/devicechain-io/dc-microservice/rdb/partialupdatetest"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/identity"
	"github.com/stretchr/testify/require"
)

const principalIncarnationStandingQuery = `query($incarnations:[PrincipalIncarnationInput!]!,$authorities:[String!]!){
	principalIncarnationStanding(incarnations:$incarnations,authorities:$authorities){principal incarnation qualifies}
}`

func incarnationVars(pairs ...[2]string) []any {
	out := make([]any, len(pairs))
	for i, p := range pairs {
		out[i] = map[string]any{"principal": p[0], "incarnation": p[1]}
	}
	return out
}

// The incarnation round trip over the wire: a qualifying sign-in names its identity's
// incarnation, and that incarnation then qualifies on its own, after the sign-in has ended.
// A stale sign-in names none, and an incarnation the identity no longer holds does not qualify.
func TestPrincipalIncarnationStandingWire(t *testing.T) {
	db := putest.NewSQLiteDB(t, &iam.Role{}, &iam.Identity{}, &iam.Membership{}, &iam.Tenant{}, &iam.IdpConnection{}, &iam.IdentityLink{})
	rdbm := &rdb.RdbManager{Database: db}
	store := iam.NewStore(rdbm)
	ctx := context.Background()
	require.NoError(t, store.CreateTenant(ctx, &iam.Tenant{Token: "acme", Enabled: true}))
	role := iam.Role{Scope: iam.ScopeTenant, Token: "reviewers", Authorities: []string{string(auth.DeviceWrite)}}
	require.NoError(t, store.CreateRole(ctx, &role))
	id := iam.Identity{Email: "person@example.invalid", Enabled: true, PasswordHash: "x",
		Memberships: []iam.Membership{{TenantId: "acme", Enabled: true, TenantRoles: []iam.Role{role}}}}
	require.NoError(t, store.CreateIdentity(ctx, &id))
	live, stale := "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	record := func(epoch string) []byte {
		return []byte(`{"epoch":"` + epoch + `","email":"person@example.invalid","method":"password","anchor":"` +
			time.Now().UTC().Format(time.RFC3339Nano) + `"}`)
	}
	kv := recordKV{records: map[string][]byte{"sid." + live: record(id.SessionEpoch), "sid." + stale: record("epoch-before")}}
	mgr := identity.NewManager(nil, rdbm, nil, nil, 0, 0, "", identity.BootstrapConfig{}, nil)
	mgr.SetSessionStore(kv)
	schema := gqlcore.MustParseSchema(SchemaContent, &SchemaResolver{})
	reqCtx := context.WithValue(core.WithTenant(auth.WithClaims(ctx, principalStandingServiceClaims()), "acme"), ContextIdentityKey, mgr)

	res := schema.Exec(reqCtx, `query($sessions:[PrincipalSessionInput!]!,$authorities:[String!]!){
		principalSessionStanding(sessions:$sessions,authorities:$authorities){sid qualifies incarnation}
	}`, "", map[string]any{"sessions": sessionVars([2]string{id.Email, live}, [2]string{id.Email, stale}), "authorities": []any{string(auth.DeviceWrite)}})
	require.Empty(t, res.Errors)
	var answer struct {
		PrincipalSessionStanding []struct {
			Sid         string
			Qualifies   bool
			Incarnation *string
		}
	}
	require.NoError(t, json.Unmarshal(res.Data, &answer))
	require.Len(t, answer.PrincipalSessionStanding, 2)
	require.True(t, answer.PrincipalSessionStanding[0].Qualifies)
	require.NotNil(t, answer.PrincipalSessionStanding[0].Incarnation)
	inc := *answer.PrincipalSessionStanding[0].Incarnation
	require.NotEmpty(t, inc)
	require.False(t, answer.PrincipalSessionStanding[1].Qualifies)
	require.Nil(t, answer.PrincipalSessionStanding[1].Incarnation, "a sign-in that does not qualify names no incarnation")

	// The person signs out: the incarnation still qualifies.
	delete(kv.records, "sid."+live)
	ask := func(pairs ...[2]string) string {
		res := schema.Exec(reqCtx, principalIncarnationStandingQuery, "", map[string]any{
			"incarnations": incarnationVars(pairs...), "authorities": []any{string(auth.DeviceWrite)}})
		require.Empty(t, res.Errors)
		return string(res.Data)
	}
	require.JSONEq(t, `{"principalIncarnationStanding":[
		{"principal":"person@example.invalid","incarnation":"`+inc+`","qualifies":true},
		{"principal":"person@example.invalid","incarnation":"","qualifies":false}]}`,
		ask([2]string{id.Email, inc}, [2]string{id.Email, ""}))

	// Its sessions are all ended: the same incarnation no longer qualifies.
	require.NoError(t, store.RotateSessionEpoch(ctx, &id))
	require.JSONEq(t, `{"principalIncarnationStanding":[
		{"principal":"person@example.invalid","incarnation":"`+inc+`","qualifies":false}]}`, ask([2]string{id.Email, inc}))
}

// principalIncarnationStanding sits behind exactly principalStanding's gate and bounds.
func TestPrincipalIncarnationStandingGateAndLimitsWire(t *testing.T) {
	schema := gqlcore.MustParseSchema(SchemaContent, &SchemaResolver{})
	pair := [2]string{"person@example.invalid", ""}
	vars := map[string]any{"incarnations": incarnationVars(pair), "authorities": []any{string(auth.DeviceWrite)}}
	for _, name := range []string{"person", "other service", "agent service", "missing authority", "scoped service", "no claims"} {
		t.Run(name, func(t *testing.T) {
			claims := principalStandingServiceClaims()
			switch name {
			case "person":
				claims.TokenType = auth.TokenTypeAccess
				claims.Username = "person@example.invalid"
			case "other service":
				claims.Subject = "event-processing"
			case "agent service":
				claims.ClientId = "agent"
			case "missing authority":
				claims.Authorities = nil
			case "scoped service":
				claims.ScopeAnchors = []string{"customer:one"}
			}
			ctx := context.Background()
			if name != "no claims" {
				ctx = auth.WithClaims(ctx, claims)
			}
			res := schema.Exec(core.WithTenant(ctx, "acme"), principalIncarnationStandingQuery, "", vars)
			require.Len(t, res.Errors, 1)
			require.Equal(t, "FORBIDDEN", res.Errors[0].Extensions["code"])
		})
	}
	eleven := make([][2]string, 11)
	for i := range eleven {
		eleven[i] = pair
	}
	ctx := core.WithTenant(auth.WithClaims(context.Background(), principalStandingServiceClaims()), "acme")
	for _, tc := range []struct {
		name         string
		incarnations []any
		authorities  []string
	}{
		{"no incarnations", incarnationVars(), []string{"device:write"}},
		{"too many incarnations", incarnationVars(eleven...), []string{"device:write"}},
		{"empty principal", incarnationVars([2]string{"", "inc1.x"}), []string{"device:write"}},
		{"no authorities", incarnationVars(pair), []string{}},
		{"too many authorities", incarnationVars(pair), repeatedStandingInput(9, "device:write")},
		{"empty authority", incarnationVars(pair), []string{""}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// No manager is injected: every invalid request must fail before accessing storage.
			res := schema.Exec(ctx, principalIncarnationStandingQuery, "", map[string]any{"incarnations": tc.incarnations, "authorities": standingVars(tc.authorities)})
			require.Len(t, res.Errors, 1)
			require.Equal(t, integrity.CodeInvalid, res.Errors[0].Extensions["code"], res.Errors[0].Message)
		})
	}
	_, err := (&SchemaResolver{}).PrincipalIncarnationStanding(auth.WithClaims(context.Background(), principalStandingServiceClaims()), struct {
		Incarnations []PrincipalIncarnationInput
		Authorities  []string
	}{[]PrincipalIncarnationInput{{Principal: "person@example.invalid"}}, []string{"device:write"}})
	require.ErrorIs(t, err, core.ErrNoTenant)
}
