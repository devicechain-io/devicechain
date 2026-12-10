// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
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

func fleetStandingClaims() *auth.Claims {
	claims := &auth.Claims{TokenType: auth.TokenTypeService, Authorities: []string{string(auth.IdentitySessionStanding)}}
	claims.Subject = auth.FleetManagerCaller
	return claims
}

// standingEnv holds one enabled identity with a live sign-in beside a stale one.
type standingEnv struct {
	mgr         *identity.Manager
	email       string
	live, stale string
	epoch       string
}

func newStandingEnv(t *testing.T) standingEnv {
	t.Helper()
	db := putest.NewSQLiteDB(t, &iam.Role{}, &iam.Identity{}, &iam.Membership{}, &iam.Tenant{}, &iam.IdpConnection{}, &iam.IdentityLink{})
	rdbm := &rdb.RdbManager{Database: db}
	store := iam.NewStore(rdbm)
	id := iam.Identity{Email: "person@example.invalid", Enabled: true, PasswordHash: "x"}
	require.NoError(t, store.CreateIdentity(context.Background(), &id))
	require.NotEmpty(t, id.SessionEpoch)
	e := standingEnv{email: id.Email, epoch: id.SessionEpoch, live: "11111111-1111-4111-8111-111111111111", stale: "22222222-2222-4222-8222-222222222222"}
	record := func(epoch string) []byte {
		return []byte(`{"epoch":"` + epoch + `","email":"person@example.invalid","method":"password","anchor":"` +
			time.Now().UTC().Format(time.RFC3339Nano) + `"}`)
	}
	e.mgr = identity.NewManager(nil, rdbm, nil, nil, 0, 0, "", identity.BootstrapConfig{}, nil)
	e.mgr.SetSessionStore(recordKV{records: map[string][]byte{"sid." + e.live: record(id.SessionEpoch), "sid." + e.stale: record("epoch-before")}})
	return e
}

// The gate: only the fleet manager's own, non-agent service token carrying the standing
// authority is answered; a superuser's identity token is not.
func TestIdentitySessionStandingGate(t *testing.T) {
	e := newStandingEnv(t)
	schema := gqlcore.MustParseSchema(AdminSchemaContent, &AdminResolver{})
	vars := map[string]any{"sessions": sessionVars([2]string{e.email, e.live}, [2]string{e.email, e.stale}, [2]string{e.email, ""})}
	for _, name := range []string{"fleet manager", "superuser identity", "identity named fleet-manager", "other service", "other service, same grant", "agent service", "missing authority", "super-authority only", "scoped service", "no claims"} {
		t.Run(name, func(t *testing.T) {
			claims := fleetStandingClaims()
			switch name {
			case "superuser identity":
				claims.TokenType = auth.TokenTypeIdentity
				claims.Subject = "root@example.invalid"
				claims.Authorities = []string{string(auth.AuthorityAll)}
			case "identity named fleet-manager":
				// A person's token whose subject and authorities match: only the token type differs.
				claims.TokenType = auth.TokenTypeIdentity
			case "other service":
				claims.Subject = "device-management"
				claims.Authorities = []string{string(auth.TenantRead)}
			case "other service, same grant":
				claims.Subject = "device-management"
			case "agent service":
				claims.ClientId = "agent"
			case "missing authority":
				claims.Authorities = []string{string(auth.TenantRead)}
			case "super-authority only":
				// The resolver's own gate admits "*" (AuthorizeService does); the handler's
				// ceiling check is what refuses it, tested in core/graphql. Here it is pinned
				// as answered, so a change to either side is seen.
				claims.Authorities = []string{string(auth.AuthorityAll)}
			case "scoped service":
				claims.ScopeAnchors = []string{"customer:one"}
			}
			ctx := context.Background()
			if name != "no claims" {
				ctx = auth.WithClaims(ctx, claims)
			}
			ctx = context.WithValue(ctx, ContextAdminSsoKey, e.mgr)
			res := schema.Exec(ctx, auth.IdentitySessionStandingDocument, "", vars)
			if name != "fleet manager" && name != "super-authority only" {
				require.Len(t, res.Errors, 1)
				require.Equal(t, "FORBIDDEN", res.Errors[0].Extensions["code"])
				return
			}
			require.Empty(t, res.Errors)
			require.JSONEq(t, `{"identitySessionStanding":[
				{"principal":"person@example.invalid","sid":"`+e.live+`","qualifies":true,"incarnation":"`+
				auth.IdentityIncarnation(auth.SessionEpoch(e.epoch))+`"},
				{"principal":"person@example.invalid","sid":"`+e.stale+`","qualifies":false,"incarnation":null},
				{"principal":"person@example.invalid","sid":"","qualifies":false,"incarnation":null}]}`, string(res.Data))
		})
	}
}

func TestIdentitySessionStandingInputLimitsWire(t *testing.T) {
	schema := gqlcore.MustParseSchema(AdminSchemaContent, &AdminResolver{})
	ctx := auth.WithClaims(context.Background(), fleetStandingClaims())
	pair := [2]string{"person@example.invalid", ""}
	eleven := make([][2]string, 11)
	for i := range eleven {
		eleven[i] = pair
	}
	for name, sessions := range map[string][]any{
		"no sessions":       sessionVars(),
		"too many sessions": sessionVars(eleven...),
		"empty principal":   sessionVars([2]string{"", "00000000-0000-4000-8000-000000000000"}),
	} {
		t.Run(name, func(t *testing.T) {
			// No manager is injected: every invalid request must fail before any store.
			res := schema.Exec(ctx, auth.IdentitySessionStandingDocument, "", map[string]any{"sessions": sessions})
			require.Len(t, res.Errors, 1)
			require.Equal(t, integrity.CodeInvalid, res.Errors[0].Extensions["code"], res.Errors[0].Message)
		})
	}
	ten := make([][2]string, 10)
	for i := range ten {
		ten[i] = pair
	}
	ctx = context.WithValue(ctx, ContextAdminSsoKey, identity.NewManager(nil, nil, nil, nil, 0, 0, "", identity.BootstrapConfig{}, nil))
	res := schema.Exec(ctx, auth.IdentitySessionStandingDocument, "", map[string]any{"sessions": sessionVars(ten...)})
	require.Empty(t, res.Errors)
	require.JSONEq(t, `{"identitySessionStanding":[{"principal":"person@example.invalid","sid":"","qualifies":false,"incarnation":null}]}`, string(res.Data))
}

// End to end through the admin handler as main.go builds it: the fleet manager's real service
// token gets its answer for the shared document and is refused any other admin operation,
// including ones that need only a valid token.
func TestIdentitySessionStandingThroughTheAdminHandler(t *testing.T) {
	e := newStandingEnv(t)
	key, err := auth.GenerateKeyPair()
	require.NoError(t, err)
	iss := auth.NewIssuer(key, "test", time.Minute, time.Hour)
	gate := core.NewReadinessGate()
	gate.MarkReady(auth.NewValidator(&key.PublicKey))
	providers := map[gqlcore.ContextKey]interface{}{ContextAdminSsoKey: e.mgr}
	srv := httptest.NewServer(gqlcore.NewAdminHttpHandler(gqlcore.MustParseSchema(AdminSchemaContent, &AdminResolver{}), providers, gate,
		gqlcore.WithServiceDocument(auth.FleetManagerCaller, auth.IdentitySessionStandingDocument)))
	defer srv.Close()
	tok, err := iss.IssueService(auth.FleetManagerCaller, []string{string(auth.IdentitySessionStanding)}, "jti-fleet")
	require.NoError(t, err)

	post := func(query string, vars map[string]any) (int, string) {
		body, _ := json.Marshal(map[string]any{"query": query, "variables": vars})
		req, err := http.NewRequest(http.MethodPost, srv.URL, bytes.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+tok.Token)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(raw)
	}
	status, body := post(auth.IdentitySessionStandingDocument, map[string]any{"sessions": sessionVars([2]string{e.email, e.live})})
	require.Equal(t, http.StatusOK, status, body)
	require.Contains(t, body, `"qualifies":true`)
	for _, q := range []string{`{ ping }`, `{ functionalAreas }`, `{ identitySessionStanding(sessions: [{principal: "person@example.invalid", sid: ""}]) { qualifies } }`} {
		status, body := post(q, nil)
		require.Equal(t, http.StatusForbidden, status, "%s: %s", q, body)
	}
}
