// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-update-management/model"
	"github.com/stretchr/testify/require"
)

// The tenant-bearing claims below exercise the staged policy in isolation.
// IssueService does not mint such claims. See TestOTAEligibilityServiceHTTP.
func TestOTAEligibilityPeer(t *testing.T) {
	p, out := updatePlane(t, false)
	p.available("fw", []byte("image"))
	const query = `{ otaAssignmentEligibility(artifactToken:"fw"){ artifactId artifactToken digest component minimumTrust compatibleProfiles } }`
	ctx := p.ctx("acme", auth.OTAEligibilityRead)
	require.Equal(t, auth.ErrForbidden.Error(), code(p.exec(ctx, query, nil)))
	c := &auth.Claims{Tenant: "acme", TokenType: auth.TokenTypeService, Authorities: []string{string(auth.OTAEligibilityRead)}}
	c.Subject = "other"
	ctx = auth.WithClaims(ctx, c)
	require.Equal(t, auth.ErrForbidden.Error(), code(p.exec(ctx, query, nil)))
	c.Subject = "device-management"
	for _, grant := range []auth.Authority{auth.ArtifactRead, auth.AuthorityAll} {
		c.Authorities = []string{string(grant)}
		require.Equal(t, auth.ErrForbidden.Error(), code(p.exec(ctx, query, nil)))
	}
	c.Authorities = []string{string(auth.OTAEligibilityRead)}
	require.Equal(t, model.CodeUnverifiedRefused, code(p.exec(ctx, query, nil)))
	p.api.AllowUnverified = true
	resp := p.exec(ctx, query, nil)
	require.Empty(t, resp.Errors)
	require.Contains(t, string(resp.Data), `"compatibleProfiles":["gateway"]`)
	require.Contains(t, string(resp.Data), `"minimumTrust":"UNVERIFIED"`)
	writer := p.ctx("acme", auth.ArtifactWrite)
	_, err := p.api.RetireArtifact(writer, "fw")
	require.NoError(t, err)
	require.Equal(t, model.CodeArtifactNotAvailable, code(p.exec(ctx, query, nil)))
	c.Tenant = "globex"
	require.Equal(t, model.CodeArtifactNotAvailable, code(p.exec(auth.WithClaims(p.ctx("globex"), c), query, nil)))
	require.Zero(t, out.n)
}

// Observe what reached the real resolver, including the two distinct tenant sources.
type eligibilityHTTPProbe struct {
	*SchemaResolver
	tenant string
	claims *auth.Claims
}

func (p *eligibilityHTTPProbe) OTAAssignmentEligibility(ctx context.Context, args struct{ ArtifactToken string }) (*otaEligibilityResolver, error) {
	p.tenant, _ = core.TenantFromContext(ctx)
	p.claims, _ = auth.ClaimsFromContext(ctx)
	return p.SchemaResolver.OTAAssignmentEligibility(ctx, args)
}

func TestOTAEligibilityServiceHTTP(t *testing.T) {
	p, _ := updatePlane(t, true)
	p.available("fw", []byte("image"))
	key, err := auth.GenerateKeyPair()
	require.NoError(t, err)
	iss := auth.NewIssuer(key, "test", time.Minute, time.Hour)
	// Bypass only the mint endpoint's refusal of this reserved grant.
	token, err := iss.IssueService("device-management", []string{string(auth.OTAEligibilityRead)}, "eligibility")
	require.NoError(t, err)
	gate := core.NewReadinessGate()
	gate.MarkReady(auth.NewValidator(&key.PublicKey))
	probe := &eligibilityHTTPProbe{SchemaResolver: &SchemaResolver{Area: "update-management"}}
	h := gqlcore.NewHttpHandler(gqlcore.MustParseSchema(SchemaContent, probe),
		map[gqlcore.ContextKey]any{gqlcore.ContextApiKey: p.api}, gate)
	body, err := json.Marshal(map[string]string{"query": `{otaAssignmentEligibility(artifactToken:"fw"){digest}}`})
	require.NoError(t, err)
	send := func(tenant string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/graphql", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token.Token)
		req.Header.Set(auth.ServiceTenantHeader, tenant)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	require.Equal(t, http.StatusUnauthorized, send("").Code)
	require.Nil(t, probe.claims)
	rec := send("acme")
	require.Equal(t, http.StatusOK, rec.Code)
	require.NotNil(t, probe.claims)
	require.Equal(t, "device-management", probe.claims.Subject)
	require.Empty(t, probe.claims.Tenant)
	require.Equal(t, "acme", probe.tenant)
	require.NoError(t, auth.AuthorizeService(auth.WithClaims(context.Background(), probe.claims), auth.OTAEligibilityRead))
	var resp struct {
		Errors []struct{ Extensions map[string]any }
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Len(t, resp.Errors, 1)
	require.Equal(t, gqlcore.CodeForbidden, resp.Errors[0].Extensions["code"])
	require.NotContains(t, rec.Body.String(), "sha256:")
}
