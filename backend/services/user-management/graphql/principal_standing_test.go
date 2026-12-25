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
	"github.com/devicechain-io/dc-microservice/integrity"
	"github.com/devicechain-io/dc-microservice/rdb"
	putest "github.com/devicechain-io/dc-microservice/rdb/partialupdatetest"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/identity"
	nats "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

const principalStandingQuery = `query($principals:[String!]!,$authorities:[String!]!){
	principalStanding(principals:$principals,authorities:$authorities){principal qualifies}
}`

func TestPrincipalStandingWire(t *testing.T) {
	db := putest.NewSQLiteDB(t, &iam.Role{}, &iam.Identity{}, &iam.Membership{})
	rdbm := &rdb.RdbManager{Database: db}
	store := iam.NewStore(rdbm)
	mgr := identity.NewManager(nil, rdbm, nil, nil, 0, 0, "", identity.BootstrapConfig{}, nil)
	role := iam.Role{Scope: iam.ScopeTenant, Token: "reviewers", Authorities: []string{string(auth.DeviceWrite), string(auth.AlarmWrite)}}
	require.NoError(t, store.CreateRole(context.Background(), &role))
	id := iam.Identity{Email: "person@example.invalid", Enabled: true, PasswordHash: "x", Memberships: []iam.Membership{{TenantId: "acme", Enabled: true, TenantRoles: []iam.Role{role}}}}
	require.NoError(t, store.CreateIdentity(context.Background(), &id))
	schema := gqlcore.MustParseSchema(SchemaContent, &SchemaResolver{})
	for _, name := range []string{"person", "other service", "device-management", "agent service", "missing authority", "scoped service", "no claims"} {
		t.Run(name, func(t *testing.T) {
			claims := principalStandingServiceClaims()
			switch name {
			case "person":
				claims.TokenType = auth.TokenTypeAccess
				claims.Username = id.Email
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
			ctx = context.WithValue(core.WithTenant(ctx, "acme"), ContextIdentityKey, mgr)
			res := schema.Exec(ctx, principalStandingQuery, "", map[string]any{
				"principals":  []any{id.Email, "unknown@example.invalid", id.Email},
				"authorities": []any{string(auth.DeviceWrite), string(auth.AlarmWrite)},
			})
			access := schema.Exec(ctx, `{controlHoldAccess(principal:"person@example.invalid",anchors:[])}`, "", nil)
			if name == "device-management" {
				require.Empty(t, access.Errors)
				require.JSONEq(t, `{"controlHoldAccess":false}`, string(access.Data))
			} else {
				require.Len(t, access.Errors, 1)
				require.Equal(t, "FORBIDDEN", access.Errors[0].Extensions["code"])
			}
			if name != "device-management" {
				require.Len(t, res.Errors, 1)
				require.Equal(t, "FORBIDDEN", res.Errors[0].Extensions["code"])
				return
			}
			require.Empty(t, res.Errors)
			require.JSONEq(t, `{"principalStanding":[{"principal":"person@example.invalid","qualifies":true},{"principal":"unknown@example.invalid","qualifies":false}]}`, string(res.Data))
		})
	}
	ctx := context.WithValue(core.WithTenant(auth.WithClaims(context.Background(), principalStandingServiceClaims()), "acme"), ContextIdentityKey, mgr)
	res := schema.Exec(ctx, principalStandingQuery, "", map[string]any{
		"principals": standingVars(repeatedStandingInput(10, id.Email)), "authorities": standingVars(repeatedStandingInput(8, string(auth.DeviceWrite))),
	})
	require.Empty(t, res.Errors, "the maximum list lengths must be accepted")
	require.JSONEq(t, `{"principalStanding":[{"principal":"person@example.invalid","qualifies":true}]}`, string(res.Data))

	// A failure loading a member's authorities must fail the query, not answer false.
	require.NoError(t, db.Migrator().DropTable(&iam.Role{}))
	res = schema.Exec(ctx, principalStandingQuery, "", map[string]any{
		"principals": []any{"unknown@example.invalid", id.Email}, "authorities": []any{string(auth.DeviceWrite)},
	})
	require.NotEmpty(t, res.Errors)
	require.Equal(t, "null", string(res.Data), "a store error must not expose a partial answer")
}

func TestPrincipalStandingInputLimitsWire(t *testing.T) {
	schema := gqlcore.MustParseSchema(SchemaContent, &SchemaResolver{})
	ctx := core.WithTenant(auth.WithClaims(context.Background(), principalStandingServiceClaims()), "acme")
	// No manager is injected: every invalid request must fail before accessing storage.
	for _, tc := range []struct {
		name        string
		principals  []string
		authorities []string
	}{
		{"no principals", []string{}, []string{"device:write"}},
		{"too many principals", repeatedStandingInput(11, "person@example.invalid"), []string{"device:write"}},
		{"empty principal", []string{""}, []string{"device:write"}},
		{"no authorities", []string{"person@example.invalid"}, []string{}},
		{"too many authorities", []string{"person@example.invalid"}, repeatedStandingInput(9, "device:write")},
		{"empty authority", []string{"person@example.invalid"}, []string{""}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := schema.Exec(ctx, principalStandingQuery, "", map[string]any{"principals": standingVars(tc.principals), "authorities": standingVars(tc.authorities)})
			require.Len(t, res.Errors, 1)
			require.Equal(t, integrity.CodeInvalid, res.Errors[0].Extensions["code"], res.Errors[0].Message)
		})
	}
}

func TestPrincipalStandingRequiresTenant(t *testing.T) {
	ctx := auth.WithClaims(context.Background(), principalStandingServiceClaims())
	_, err := (&SchemaResolver{}).PrincipalStanding(ctx, struct {
		Principals  []string
		Authorities []string
	}{[]string{"person@example.invalid"}, []string{"device:write"}})
	require.ErrorIs(t, err, core.ErrNoTenant)
}

func principalStandingServiceClaims() *auth.Claims {
	claims := &auth.Claims{TokenType: auth.TokenTypeService, Authorities: []string{string(auth.TenantRead)}}
	claims.Subject = "device-management"
	return claims
}

// standingVars renders a list the way a decoded JSON request carries it.
func standingVars(in []string) []any {
	out := make([]any, len(in))
	for i, v := range in {
		out[i] = v
	}
	return out
}

func repeatedStandingInput(n int, value string) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = value
	}
	return out
}

const principalSessionStandingQuery = `query($sessions:[PrincipalSessionInput!]!,$authorities:[String!]!){
	principalSessionStanding(sessions:$sessions,authorities:$authorities){principal sid qualifies}
}`

func sessionVars(pairs ...[2]string) []any {
	out := make([]any, len(pairs))
	for i, p := range pairs {
		out[i] = map[string]any{"principal": p[0], "sid": p[1]}
	}
	return out
}

// The sign-in-bound standing sits behind exactly principalStanding's gate. Its semantics are
// tested in the identity package against a real session store; this pins the wire: the gate,
// the bounds, and that a sid-less or malformed pair is answered as not qualifying (before any
// store is touched) rather than refused as invalid input.
func TestPrincipalSessionStandingWire(t *testing.T) {
	db := putest.NewSQLiteDB(t, &iam.Role{}, &iam.Identity{}, &iam.Membership{})
	rdbm := &rdb.RdbManager{Database: db}
	store := iam.NewStore(rdbm)
	mgr := identity.NewManager(nil, rdbm, nil, nil, 0, 0, "", identity.BootstrapConfig{}, nil)
	role := iam.Role{Scope: iam.ScopeTenant, Token: "reviewers", Authorities: []string{string(auth.DeviceWrite)}}
	require.NoError(t, store.CreateRole(context.Background(), &role))
	id := iam.Identity{Email: "person@example.invalid", Enabled: true, PasswordHash: "x", Memberships: []iam.Membership{{TenantId: "acme", Enabled: true, TenantRoles: []iam.Role{role}}}}
	require.NoError(t, store.CreateIdentity(context.Background(), &id))
	schema := gqlcore.MustParseSchema(SchemaContent, &SchemaResolver{})
	vars := map[string]any{
		"sessions":    sessionVars([2]string{id.Email, ""}, [2]string{id.Email, "not-a-session"}, [2]string{id.Email, ""}),
		"authorities": []any{string(auth.DeviceWrite)},
	}
	for _, name := range []string{"person", "other service", "device-management", "agent service", "missing authority", "scoped service", "no claims"} {
		t.Run(name, func(t *testing.T) {
			claims := principalStandingServiceClaims()
			switch name {
			case "person":
				claims.TokenType = auth.TokenTypeAccess
				claims.Username = id.Email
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
			ctx = context.WithValue(core.WithTenant(ctx, "acme"), ContextIdentityKey, mgr)
			res := schema.Exec(ctx, principalSessionStandingQuery, "", vars)
			if name != "device-management" {
				require.Len(t, res.Errors, 1)
				require.Equal(t, "FORBIDDEN", res.Errors[0].Extensions["code"])
				return
			}
			require.Empty(t, res.Errors)
			require.JSONEq(t, `{"principalSessionStanding":[
				{"principal":"person@example.invalid","sid":"","qualifies":false},
				{"principal":"person@example.invalid","sid":"not-a-session","qualifies":false}]}`, string(res.Data))
		})
	}
	_, err := (&SchemaResolver{}).PrincipalSessionStanding(auth.WithClaims(context.Background(), principalStandingServiceClaims()), struct {
		Sessions    []PrincipalSessionInput
		Authorities []string
	}{[]PrincipalSessionInput{{Principal: id.Email}}, []string{"device:write"}})
	require.ErrorIs(t, err, core.ErrNoTenant)
}

func TestPrincipalSessionStandingInputLimitsWire(t *testing.T) {
	schema := gqlcore.MustParseSchema(SchemaContent, &SchemaResolver{})
	ctx := core.WithTenant(auth.WithClaims(context.Background(), principalStandingServiceClaims()), "acme")
	pair := [2]string{"person@example.invalid", ""}
	eleven := make([][2]string, 11)
	for i := range eleven {
		eleven[i] = pair
	}
	for _, tc := range []struct {
		name        string
		sessions    []any
		authorities []string
	}{
		{"no sessions", sessionVars(), []string{"device:write"}},
		{"too many sessions", sessionVars(eleven...), []string{"device:write"}},
		{"empty principal", sessionVars([2]string{"", "00000000-0000-4000-8000-000000000000"}), []string{"device:write"}},
		{"no authorities", sessionVars(pair), []string{}},
		{"too many authorities", sessionVars(pair), repeatedStandingInput(9, "device:write")},
		{"empty authority", sessionVars(pair), []string{""}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// No manager is injected: every invalid request must fail before accessing storage.
			res := schema.Exec(ctx, principalSessionStandingQuery, "", map[string]any{"sessions": tc.sessions, "authorities": standingVars(tc.authorities)})
			require.Len(t, res.Errors, 1)
			require.Equal(t, integrity.CodeInvalid, res.Errors[0].Extensions["code"], res.Errors[0].Message)
		})
	}
	// The maximum lengths are accepted (every pair is sid-less, so no store is reached).
	ten := make([][2]string, 10)
	for i := range ten {
		ten[i] = pair
	}
	ctx = context.WithValue(ctx, ContextIdentityKey, identity.NewManager(nil, nil, nil, nil, 0, 0, "", identity.BootstrapConfig{}, nil))
	res := schema.Exec(ctx, principalSessionStandingQuery, "", map[string]any{"sessions": sessionVars(ten...), "authorities": standingVars(repeatedStandingInput(8, "device:write"))})
	require.Empty(t, res.Errors)
	require.JSONEq(t, `{"principalSessionStanding":[{"principal":"person@example.invalid","sid":"","qualifies":false}]}`, string(res.Data))
}

// recordKV is a session store holding fixed records, read from its leader; every other call
// (a plain Get included) panics through the nil embedded interface, so the test proves the
// query only reads, and only from the leader.
type recordKV struct {
	nats.KeyValue
	records map[string][]byte
}

func (kv recordKV) LeaderGet(key string) (nats.KeyValueEntry, error) {
	if v, ok := kv.records[key]; ok {
		return recordEntry{value: v}, nil
	}
	return nil, nats.ErrKeyNotFound
}

type recordEntry struct {
	nats.KeyValueEntry
	value []byte
}

func (e recordEntry) Value() []byte { return e.value }

// A QUALIFYING sign-in over the wire, beside one that is not: without it a resolver that
// always answered false would pass every other wire test here.
func TestPrincipalSessionStandingWireQualifies(t *testing.T) {
	db := putest.NewSQLiteDB(t, &iam.Role{}, &iam.Identity{}, &iam.Membership{}, &iam.Tenant{}, &iam.IdpConnection{}, &iam.IdentityLink{})
	rdbm := &rdb.RdbManager{Database: db}
	store := iam.NewStore(rdbm)
	ctx := context.Background()
	require.NoError(t, store.CreateTenant(ctx, &iam.Tenant{Token: "acme", Enabled: true}))
	role := iam.Role{Scope: iam.ScopeTenant, Token: "reviewers", Authorities: []string{string(auth.DeviceWrite)}}
	require.NoError(t, store.CreateRole(ctx, &role))
	// Every new identity row is given a fresh epoch at create; the live sign-in carries it.
	id := iam.Identity{Email: "person@example.invalid", Enabled: true, PasswordHash: "x",
		Memberships: []iam.Membership{{TenantId: "acme", Enabled: true, TenantRoles: []iam.Role{role}}}}
	require.NoError(t, store.CreateIdentity(ctx, &id))
	require.NotEmpty(t, id.SessionEpoch)
	live, stale := "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	record := func(epoch string) []byte {
		return []byte(`{"epoch":"` + epoch + `","email":"person@example.invalid","method":"password","anchor":"` +
			time.Now().UTC().Format(time.RFC3339Nano) + `"}`)
	}
	mgr := identity.NewManager(nil, rdbm, nil, nil, 0, 0, "", identity.BootstrapConfig{}, nil)
	mgr.SetSessionStore(recordKV{records: map[string][]byte{"sid." + live: record(id.SessionEpoch), "sid." + stale: record("epoch-before")}})
	schema := gqlcore.MustParseSchema(SchemaContent, &SchemaResolver{})
	reqCtx := context.WithValue(core.WithTenant(auth.WithClaims(ctx, principalStandingServiceClaims()), "acme"), ContextIdentityKey, mgr)
	res := schema.Exec(reqCtx, principalSessionStandingQuery, "", map[string]any{
		"sessions":    sessionVars([2]string{id.Email, live}, [2]string{id.Email, stale}),
		"authorities": []any{string(auth.DeviceWrite)},
	})
	require.Empty(t, res.Errors)
	require.JSONEq(t, `{"principalSessionStanding":[
		{"principal":"person@example.invalid","sid":"`+live+`","qualifies":true},
		{"principal":"person@example.invalid","sid":"`+stale+`","qualifies":false}]}`, string(res.Data))
}
