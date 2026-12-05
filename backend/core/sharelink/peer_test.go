// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package sharelink

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

func TestPeerRequiresExactServiceGrantAndTenantOptIn(t *testing.T) {
	key, err := auth.GenerateKeyPair()
	require.NoError(t, err)
	issuer := auth.NewIssuer(key, "test", RequestTimeout, PeerTimeout)
	validator := auth.NewValidator(&key.PublicKey)
	require.False(t, auth.ValidAuthority(string(auth.ShareLinkRead)))
	require.True(t, auth.ValidServiceAuthority(string(auth.ShareLinkRead)))
	executed := 0
	peer := Peer(validator.Parse, map[string]bool{"acme": true}, VerifyDocument, "eligible",
		Eligibility.Valid, func(ctx context.Context, input Eligibility) (bool, error) {
			executed++
			tenant, ok := core.TenantFromContext(ctx)
			require.True(t, ok)
			require.Equal(t, "acme", tenant)
			require.Equal(t, Identity{Token: "works", ID: 11}, input.Customer)
			_, bounded := ctx.Deadline()
			require.True(t, bounded)
			return true, nil
		})

	good, err := issuer.IssueService("dashboard-management", []string{string(auth.ShareLinkRead)}, "good")
	require.NoError(t, err)
	other, err := issuer.IssueService("event-management", []string{string(auth.ShareLinkRead)}, "other")
	require.NoError(t, err)
	broad, err := issuer.IssueService("dashboard-management", []string{"*"}, "broad")
	require.NoError(t, err)
	human, err := issuer.IssueAccess("acme", "dashboard-management", nil, []string{string(auth.ShareLinkRead)}, "test")
	require.NoError(t, err)
	body, err := json.Marshal(map[string]any{"query": VerifyDocument, "variables": map[string]any{
		"input": Eligibility{Customer: Identity{Token: "works", ID: 11}},
	}})
	require.NoError(t, err)

	for _, tc := range []struct {
		name, token, tenant, body string
		status                    int
	}{
		{"exact", good.Token, "acme", string(body), http.StatusOK},
		{"foreign area", other.Token, "acme", string(body), http.StatusForbidden},
		{"wildcard", broad.Token, "acme", string(body), http.StatusForbidden},
		{"human", human.Token, "acme", string(body), http.StatusForbidden},
		{"disabled tenant", good.Token, "other", string(body), http.StatusForbidden},
		{"missing tenant", good.Token, "", string(body), http.StatusForbidden},
		{"opaque public credential", strings.Repeat("A", 43), "acme", string(body), http.StatusUnauthorized},
		{"different document", good.Token, "acme", strings.ReplaceAll(string(body), "eligible", "__typename"), http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, EligibilityPath, strings.NewReader(tc.body))
			r.Header.Set("Authorization", "Bearer "+tc.token)
			r.Header.Set(auth.ServiceTenantHeader, tc.tenant)
			rec := httptest.NewRecorder()
			peer.ServeHTTP(rec, r)
			require.Equal(t, tc.status, rec.Code, rec.Body.String())
		})
	}
	require.Equal(t, 1, executed)
}
