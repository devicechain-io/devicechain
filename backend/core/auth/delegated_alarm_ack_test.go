// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package auth

import (
	"testing"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
)

func TestDelegatedAlarmAckGrantsRequireExplicitConsoleAuthority(t *testing.T) {
	for _, grant := range []Authority{AlarmDelegatedAckPropose, AlarmDelegatedAckReview} {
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
			console := Claims{TokenType: TokenTypeAccess, Username: "customer@example.invalid", Authorities: []string{string(grant)}}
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
