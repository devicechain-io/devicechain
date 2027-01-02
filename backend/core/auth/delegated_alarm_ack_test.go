// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package auth

import (
	"testing"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
)

func TestStagedGrantsRequireExplicitConsoleAuthority(t *testing.T) {
	for _, grant := range stagedAuthorities {
		t.Run(string(grant), func(t *testing.T) {
			tiers, known := TiersOf(grant)
			require.True(t, known)
			require.Equal(t, Tiers{TierTenant}, tiers)
			// The catalogue, including its tenant-scope roles, stays unchanged.
			require.False(t, ValidAuthority(string(grant)))
			require.Contains(t, StagedAuthorities(), string(grant))
			require.NotContains(t, Authorities(), string(grant))
			require.NotContains(t, AuthoritiesForScope(TierTenant), string(grant))
			require.NotContains(t, AuthoritiesForScope(TierSystem), string(grant))
			require.False(t, ValidServiceAuthority(string(grant)))
			require.False(t, IsProposalAuthority(string(grant)))
			console := Claims{TokenType: TokenTypeAccess, Username: "customer@example.invalid", SessionID: "sample", Authorities: []string{string(grant)}}
			require.True(t, console.HasAuthority(grant))
			require.False(t, console.HasAuthority(AlarmWrite))
			for _, tc := range []struct {
				name   string
				change func(*Claims)
			}{
				{"wildcard", func(c *Claims) { c.Authorities = []string{string(AuthorityAll)} }},
				{"service token", func(c *Claims) { c.TokenType = TokenTypeService }},
				{"service account", func(c *Claims) { c.RegisteredClaims = jwt.RegisteredClaims{Subject: ServiceAccountSubject("ci")} }},
				{"oauth", func(c *Claims) { c.ClientId = "client" }},
				{"operator", func(c *Claims) { c.ActingAsSuperuser = true }},
			} {
				t.Run(tc.name, func(t *testing.T) {
					claims := console
					tc.change(&claims)
					require.False(t, claims.HasAuthority(grant))
				})
			}
		})
	}
}

func TestDiagnosticLiteralPersonalGrants(t *testing.T) {
	require.Equal(t, Authority("diagnostic:read"), DiagnosticRead)
	require.Equal(t, Authority("diagnostic:request"), DiagnosticRequest)
	for _, grant := range []Authority{DiagnosticRead, DiagnosticRequest} {
		console := tenantAccessClaims(string(grant))
		console.Username, console.SessionID = "person@example.invalid", "sample"
		require.NoError(t, Authorize(ctxWith(console), grant))
		require.False(t, console.HasAuthority(DeviceRead))
		require.False(t, console.HasAuthority(CommandWrite))
		require.Equal(t, grant == DiagnosticRead, console.HasAuthority(DiagnosticRead))
		require.Equal(t, grant == DiagnosticRequest, console.HasAuthority(DiagnosticRequest))
		require.Empty(t, IntersectAuthorities([]string{"*", string(grant)}, []string{string(grant)}))
		for _, change := range []func(*Claims){
			func(c *Claims) { c.SessionID = "" },
			func(c *Claims) { c.ActingAsSuperuser = true },
			func(c *Claims) { c.ScopeAnchors = []string{"customer:sample"} },
			func(c *Claims) { c.TokenType = TokenTypeService },
			func(c *Claims) { c.Username = ServiceAccountSubject("sample") },
			func(c *Claims) { c.ClientId = "sample" },
			func(c *Claims) { c.Authorities = []string{"*"} },
		} {
			claims := *console
			change(&claims)
			require.False(t, claims.HasAuthority(grant))
			require.ErrorIs(t, Authorize(ctxWith(&claims), grant), ErrForbidden)
		}
	}
}
