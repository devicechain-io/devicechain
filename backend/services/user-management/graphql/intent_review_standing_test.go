// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-automation/model"
	"github.com/devicechain-io/dc-automation/seamclient"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	putest "github.com/devicechain-io/dc-microservice/rdb/partialupdatetest"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/identity"
	"github.com/prometheus/client_golang/prometheus"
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
	// The same person is also a member of tenant "other", without the reviewer authorities, so
	// asking in "other" reaches a real membership rather than failing for a missing tenant.
	require.NoError(t, store.CreateTenant(ctx, &iam.Tenant{Token: "other", Enabled: true}))
	viewer := iam.Role{Scope: iam.ScopeTenant, Token: "viewers", Authorities: []string{string(auth.IntentRead)}}
	require.NoError(t, store.CreateRole(ctx, &viewer))
	id := iam.Identity{Email: "person@example.invalid", Enabled: true, PasswordHash: "x",
		Memberships: []iam.Membership{{TenantId: "acme", Enabled: true, TenantRoles: []iam.Role{role}},
			{TenantId: "other", Enabled: true, TenantRoles: []iam.Role{viewer}}}}
	require.NoError(t, store.CreateIdentity(ctx, &id))
	const sid = "11111111-1111-4111-8111-111111111111"
	kv := recordKV{records: map[string][]byte{"sid." + sid: []byte(`{"epoch":"` + id.SessionEpoch +
		`","email":"person@example.invalid","method":"password","anchor":"` + time.Now().UTC().Format(time.RFC3339Nano) + `"}`)}}
	mgr := identity.NewManager(nil, rdbm, nil, nil, 0, 0, "", identity.BootstrapConfig{}, nil)
	mgr.SetSessionStore(kv)
	schema := gqlcore.MustParseSchema(SchemaContent, &SchemaResolver{})
	key, err := auth.GenerateKeyPair()
	require.NoError(t, err)
	issuer := auth.NewIssuer(key, "test", time.Minute, time.Hour)
	validator := auth.NewValidator(&key.PublicKey)
	const credential = "automation-credential-0123456789abcdefghijklmnopq"
	mint := identity.AreaServiceTokenHandler([]string{"automation"},
		func(string) (string, error) { return credential, nil },
		func(subject string, grants []string) (auth.IssuedToken, error) {
			return issuer.IssueService(subject, grants, "jti-review")
		}, auth.CheckServiceCeiling, identity.NewAreaMintMetrics(prometheus.NewRegistry(), "test"))
	req := httptest.NewRequest(http.MethodPost, auth.AreaServiceTokenPath, strings.NewReader(`{"authorities":["tenant:read"]}`))
	req.Header.Set(auth.AreaCredentialHeader, credential)
	rec := httptest.NewRecorder()
	mint.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	var token auth.ServiceTokenResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &token))
	claims, err := validator.Parse(token.Token)
	require.NoError(t, err)
	require.Empty(t, claims.Tenant, "the area mint issues instance-scoped tokens")

	gate := core.NewReadinessGate()
	gate.MarkReady(validator)
	providers := map[gqlcore.ContextKey]any{ContextIdentityKey: mgr}
	srv := httptest.NewServer(gqlcore.NewHttpHandler(schema, providers, gate))
	defer srv.Close()
	client := seamclient.NewPromotionStandingWith(reviewTransport{svcclient.NewExplicitToken("automation"), token.Token}, srv.URL)
	check := func(ctx context.Context, sessions []model.PromotionSession) error {
		_, err := client.CheckIntentReviewers(ctx, sessions)
		return err
	}
	sessions := []model.PromotionSession{{Principal: id.Email, Sid: sid}}
	acme := core.WithTenant(ctx, "acme")
	reviewers, err := client.CheckIntentReviewers(acme, sessions)
	require.NoError(t, err)
	require.Len(t, reviewers, 1)
	require.Equal(t, id.Email, reviewers[0].Principal)
	require.NotEmpty(t, reviewers[0].Incarnation, "the identity that voted, which device-management asks about later")
	require.ErrorIs(t, check(ctx, sessions), core.ErrNoTenant)
	// The token is instance-scoped, so the tenant is the one automation asks in (its reviewer's
	// signed tenant claim). The same token and sign-in asking in another tenant is answered from
	// that tenant's membership: not qualifying there, though the person qualifies in acme.
	require.Error(t, check(core.WithTenant(ctx, "other"), sessions))
	otherCaller := auth.WithClaims(core.WithTenant(context.WithValue(ctx, ContextIdentityKey, mgr), "other"), claims)
	res := schema.Exec(otherCaller, `query($s:[PrincipalSessionInput!]!){intentReviewStanding(sessions:$s){sid qualifies}}`, "",
		map[string]any{"s": sessionVars([2]string{id.Email, sid})})
	require.Empty(t, res.Errors)
	require.JSONEq(t, `{"intentReviewStanding":[{"sid":"`+sid+`","qualifies":false}]}`, string(res.Data))
	require.Error(t, check(acme, []model.PromotionSession{{Principal: "other@example.invalid", Sid: sid}}))
	delete(kv.records, "sid."+sid)
	require.Error(t, check(acme, sessions))

	for _, name := range []string{"wrong service", "agent", "missing grant", "access token", "missing tenant"} {
		t.Run(name, func(t *testing.T) {
			c := *claims
			base := acme
			switch name {
			case "wrong service":
				c.Subject = "device-management"
			case "agent":
				c.ClientId = "agent"
			case "missing grant":
				c.Authorities = nil
			case "access token":
				c.TokenType = auth.TokenTypeAccess
			case "missing tenant":
				base = ctx
			}
			_, err := (&SchemaResolver{}).IntentReviewStanding(auth.WithClaims(base, &c), struct{ Sessions []PrincipalSessionInput }{})
			if name == "missing tenant" {
				require.ErrorIs(t, err, core.ErrNoTenant)
			} else {
				require.ErrorIs(t, err, auth.ErrForbidden)
			}
		})
	}
}

// Present the token from the real area mint without mounting a credential under /etc.
type reviewTransport struct {
	client *svcclient.Client
	token  string
}

func (r reviewTransport) Query(ctx context.Context, url, tenant, query string, vars map[string]any, out any) error {
	return r.client.QueryWithServiceToken(ctx, url, tenant, query, vars, out, r.token)
}
