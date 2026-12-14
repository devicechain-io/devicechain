// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const serviceDocSDL = `schema { query: Query } type Query { standing: String! other: String! }`

const serviceDoc = `query Standing { standing }`

// serviceDocRoot answers with the caller's subject, so a test sees who reached it.
type serviceDocRoot struct{ standingCalls atomic.Int32 }

func (r *serviceDocRoot) Standing(ctx context.Context) string {
	r.standingCalls.Add(1)
	c, _ := auth.ClaimsFromContext(ctx)
	return c.Subject
}

func (*serviceDocRoot) Other(ctx context.Context) string {
	c, _ := auth.ClaimsFromContext(ctx)
	return c.Subject
}

func serviceDocServer(t *testing.T, opts ...HandlerOption) (*auth.Issuer, *httptest.Server) {
	t.Helper()
	iss, v := testIssuerValidator(t)
	gate := core.NewReadinessGate()
	gate.MarkReady(v)
	srv := httptest.NewServer(NewAdminHttpHandler(MustParseSchema(serviceDocSDL, &serviceDocRoot{}), map[ContextKey]interface{}{}, gate, opts...))
	t.Cleanup(srv.Close)
	return iss, srv
}

func serviceToken(t *testing.T, iss *auth.Issuer, subject string, authorities ...auth.Authority) string {
	t.Helper()
	held := make([]string, len(authorities))
	for i, a := range authorities {
		held[i] = string(a)
	}
	tok, err := iss.IssueService(subject, held, "jti-"+subject)
	require.NoError(t, err)
	return tok.Token
}

// The admitted caller's token reaches its one document and nothing else.
func TestAServiceDocumentCallerReachesOnlyItsDocument(t *testing.T) {
	iss, srv := serviceDocServer(t, WithServiceDocument(auth.FleetManagerCaller, serviceDoc))
	fleet := serviceToken(t, iss, auth.FleetManagerCaller, auth.IdentitySessionStanding)

	status, out := postQuery(t, srv.URL, fleet, serviceDoc)
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, out.Errors)
	assert.Equal(t, auth.FleetManagerCaller, out.Data["standing"])

	for name, query := range map[string]string{
		"another field":         `query Standing { other }`,
		"both fields":           `query Standing { standing other }`,
		"the field, respelled":  `query Standing {standing}`,
		"anonymous":             `{ standing }`,
		"introspection":         `{ __schema { types { name } } }`,
		"document plus another": serviceDoc + ` query Other { other }`,
	} {
		status, _ := postQuery(t, srv.URL, fleet, query)
		assert.Equal(t, http.StatusForbidden, status, name)
	}

	// Schema discovery is a request with no document; it is refused too.
	req, err := http.NewRequest(http.MethodOptions, srv.URL, nil)
	require.NoError(t, err)
	req.Header.Set("Accept", schemaCapabilityMediaType)
	req.Header.Set("Authorization", "Bearer "+fleet)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	resp.Body.Close()
	assert.Equal(t, http.StatusForbidden, resp.StatusCode, "schema discovery")
}

// A token of the caller carrying anything beyond its ceiling, or carrying nothing, and any
// other service's token, is refused at authentication.
func TestAServiceDocumentRefusesTokensOutsideTheAdmission(t *testing.T) {
	iss, srv := serviceDocServer(t, WithServiceDocument(auth.FleetManagerCaller, serviceDoc))
	for name, tok := range map[string]string{
		"beyond the ceiling":  serviceToken(t, iss, auth.FleetManagerCaller, auth.IdentitySessionStanding, auth.TenantRead),
		"super-authority":     serviceToken(t, iss, auth.FleetManagerCaller, auth.AuthorityAll),
		"no authority":        serviceToken(t, iss, auth.FleetManagerCaller),
		"another service":     serviceToken(t, iss, "device-management", auth.TenantRead),
		"another, same grant": serviceToken(t, iss, "device-management", auth.IdentitySessionStanding),
	} {
		status, _ := postQuery(t, srv.URL, tok, serviceDoc)
		assert.Equal(t, http.StatusUnauthorized, status, name)
	}
}

func TestAServiceDocumentRefusesAgentOriginAtHTTPAdmission(t *testing.T) {
	h := newAudHarness(t, "observe")
	root := &serviceDocRoot{}
	srv := httptest.NewServer(NewAdminHttpHandler(MustParseSchema(serviceDocSDL, root),
		nil, h.gate, WithServiceDocument(auth.FleetManagerCaller, serviceDoc)))
	defer srv.Close()

	claims := &auth.Claims{
		TokenType:   auth.TokenTypeService,
		Authorities: []string{string(auth.IdentitySessionStanding)},
		RegisteredClaims: jwt.RegisteredClaims{
			Subject: auth.FleetManagerCaller, ID: "j-fleet",
			IssuedAt: jwt.NewNumericDate(time.Now()), ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Minute)),
		},
	}
	for _, tc := range []struct {
		clientID string
		status   int
	}{{"", http.StatusOK}, {"agent-client", http.StatusUnauthorized}} {
		claims.ClientId = tc.clientID
		token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
		token.Header["kid"] = h.iss.Kid()
		signed, err := token.SignedString(h.key)
		require.NoError(t, err)
		status, out := postQuery(t, srv.URL, signed, serviceDoc)
		require.Equal(t, tc.status, status, "client_id %q", tc.clientID)
		if tc.status == http.StatusOK {
			require.Equal(t, auth.FleetManagerCaller, out.Data["standing"])
		}
	}
	require.EqualValues(t, 1, root.standingCalls.Load(), "only the request without client_id may reach the resolver")
}

// Without the option the admin plane refuses every service token, the caller's included; an
// identity token is admitted with or without it, and is not restricted to the document.
func TestTheAdminPlaneAdmitsNoServiceTokenUnlessNamed(t *testing.T) {
	iss, plain := serviceDocServer(t)
	fleet := serviceToken(t, iss, auth.FleetManagerCaller, auth.IdentitySessionStanding)
	status, _ := postQuery(t, plain.URL, fleet, serviceDoc)
	assert.Equal(t, http.StatusUnauthorized, status, "control: the plane without the option")

	iss, named := serviceDocServer(t, WithServiceDocument(auth.FleetManagerCaller, serviceDoc))
	id, err := iss.IssueIdentity("op@instance.example", "epoch", "sid", nil, nil, "j-i")
	require.NoError(t, err)
	status, out := postQuery(t, named.URL, id.Token, `{ other }`)
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, "op@instance.example", out.Data["other"])
}

// The option is wiring checked at start-up: the admin plane only, a known caller, a document.
func TestWithServiceDocumentRefusesBadWiring(t *testing.T) {
	gate := core.NewReadinessGate()
	assert.Panics(t, func() {
		newHandler(nil, nil, gate, tenantPolicy, auth.PlaneGraphQL, WithServiceDocument(auth.FleetManagerCaller, serviceDoc))
	}, "data plane")
	assert.Panics(t, func() { NewAdminHttpHandler(nil, nil, gate, WithServiceDocument("nobody", serviceDoc)) }, "unknown caller")
	assert.Panics(t, func() { NewAdminHttpHandler(nil, nil, gate, WithServiceDocument(auth.FleetManagerCaller, "")) }, "no document")
	assert.Panics(t, func() {
		NewAdminHttpHandler(nil, nil, gate, WithPlane(auth.PlaneSettings), WithServiceDocument(auth.FleetManagerCaller, serviceDoc))
	}, "settings plane")
	// Whatever the option order: the plane named last still decides.
	assert.Panics(t, func() {
		NewAdminHttpHandler(nil, nil, gate, WithServiceDocument(auth.FleetManagerCaller, serviceDoc), WithPlane(auth.PlaneSettings))
	}, "settings plane, named after the document")
	assert.NotPanics(t, func() {
		NewAdminHttpHandler(nil, nil, gate, WithServiceDocument(auth.FleetManagerCaller, serviceDoc))
	}, "the admin plane")
}
