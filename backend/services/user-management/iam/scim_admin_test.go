// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Deleting a directory takes what it gave and what it held. The connection keeps its links and
// what it trusts, and nobody else is touched.
func TestScimDeletingADirectoryTakesWhatItGave(t *testing.T) {
	for name, decides := range map[string]bool{"the groups decide": true, "the sign-ins decide": false} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			s, keys, raw, d, in := scimWriter(t)
			db := s.sys(ctx)
			r := Role{Token: "crew", Scope: ScopeTenant}
			require.NoError(t, s.CreateRole(ctx, &r))
			require.NoError(t, s.ReplaceIdpRoleMappings(ctx, d.ConnectionID, "acme", []IdpRoleMapping{{GroupValue: "ops", RoleID: r.ID}}))
			u, _, err := s.CreateScimUser(ctx, keys, raw, in)
			require.NoError(t, err)
			_, _, err = s.CreateScimGroup(ctx, keys, raw, ScimGroupInput{ExternalID: "ops", DisplayName: "ops"}, []string{u.ID})
			require.NoError(t, err)
			member := func(identity uint, tenant string, by *uint) *Membership {
				m := &Membership{IdentityID: identity, TenantId: tenant, Enabled: true, ManagedBy: by}
				require.NoError(t, db.Create(m).Error)
				return m
			}
			enabled := func(m *Membership) bool {
				got, err := s.MembershipByIdentityTenant(ctx, m.IdentityID, m.TenantId)
				require.NoError(t, err)
				return got.Enabled
			}
			ssoTenant(t, s, "other")
			// The two rows nobody may touch: an administrator's, and another connection's.
			manual := member(ssoIdentity(t, s, "manual@example.com").ID, "acme", nil)
			c := ssoConnection(t, s, "other-idp", IdpKindTenant)
			require.NoError(t, s.ReplaceConnectionTenants(ctx, c, []string{"other"}))
			approveScimOidc(t, s, c)
			neighbour, err := s.CreateScimDirectory(ctx, c.ID)
			require.NoError(t, err)
			theirs := member(u.IdentityID, "other", &c.ID)
			given := &Membership{IdentityID: u.IdentityID, TenantId: "acme"}
			if decides {
				require.NoError(t, s.SetScimGrants(ctx, d.ID, true))
			} else {
				given = member(u.IdentityID, "acme", &d.ConnectionID)
			}
			require.True(t, enabled(given))

			// Neither a connection nobody can sign in through nor a disabled tenant stands in the way.
			require.NoError(t, db.Model(&SamlConnection{}).Where("connection_id = ?", d.ConnectionID).Update("enabled", false).Error)
			require.NoError(t, db.Model(&Tenant{}).Where("token = ?", "acme").Update("enabled", false).Error)
			_, err = s.DeleteScimDirectory(ctx, d.ConnectionID, neighbour.ID)
			require.ErrorIs(t, err, ErrScimStale)
			require.Equal(t, true, enabled(given), "a refused deletion took access")
			gone, err := s.DeleteScimDirectory(ctx, d.ConnectionID, d.ID)
			require.NoError(t, err)
			require.Equal(t, d.ID, gone.ID)
			require.Equal(t, "acme", gone.TenantId)

			require.Equal(t, !decides, enabled(given))
			require.True(t, enabled(manual))
			require.True(t, enabled(theirs))
			for _, model := range []any{&ScimToken{}, &ScimUser{}, &ScimGroup{}, &scimGroupMember{}} {
				require.Zero(t, count(t, s, model), "%T", model)
			}
			left, err := s.ScimDirectoryOf(ctx, c.ID)
			require.NoError(t, err)
			require.Equal(t, neighbour.ID, left.Directory.ID)
			_, err = s.AuthenticateScim(ctx, keys, raw)
			require.ErrorIs(t, err, ErrScimDenied)
			_, err = s.LinkBySubject(ctx, d.ConnectionID, in.ExternalID)
			require.NoError(t, err, "the link stays")
			require.EqualValues(t, 1, count(t, s, &SamlCertificate{}))

			_, err = s.DeleteScimDirectory(ctx, d.ConnectionID, d.ID)
			require.ErrorIs(t, err, ErrScimNoDirectory)
		})
	}
}

// What an operator is shown: counts of this directory's own, live tokens first, and no digest.
func TestScimTheDirectoryAnOperatorSees(t *testing.T) {
	ctx := t.Context()
	s, keys, raw, d, in := scimWriter(t)
	u, _, err := s.CreateScimUser(ctx, keys, raw, in)
	require.NoError(t, err)
	_, _, err = s.CreateScimGroup(ctx, keys, raw, ScimGroupInput{DisplayName: "ops"}, []string{u.ID})
	require.NoError(t, err)
	ssoTenant(t, s, "other")
	c := ssoConnection(t, s, "other-idp", IdpKindTenant)
	require.NoError(t, s.ReplaceConnectionTenants(ctx, c, []string{"other"}))
	_, err = s.ScimDirectoryOf(ctx, c.ID)
	require.ErrorIs(t, err, ErrScimNoDirectory)
	approveScimOidc(t, s, c)
	_, err = s.CreateScimDirectory(ctx, c.ID)
	require.NoError(t, err)

	// More revoked tokens than are shown, all of them newer than the one that works.
	now := time.Now()
	old := make([]ScimToken, maxScimTokensShown+1)
	for i := range old {
		old[i] = ScimToken{DirectoryID: d.ID, TenantId: "acme", Digest: string(rune('a' + i)), KeyID: "k",
			CreatedAt: now, ExpiresAt: now.Add(48 * time.Hour), RevokedAt: &now, CreatedBy: "op"}
	}
	require.NoError(t, s.sys(ctx).Create(&old).Error)
	v, err := s.ScimDirectoryOf(ctx, d.ConnectionID)
	require.NoError(t, err)
	require.EqualValues(t, 1, v.Users)
	require.EqualValues(t, 1, v.Groups)
	require.Len(t, v.Tokens, maxScimTokensShown)
	require.Nil(t, v.Tokens[0].RevokedAt)
	require.Equal(t, "admin", v.Tokens[0].CreatedBy)
	require.NotNil(t, v.Tokens[1].RevokedAt)
	for _, token := range v.Tokens {
		require.Empty(t, token.Digest+token.KeyID)
	}
	empty, err := s.ScimDirectoryOf(ctx, c.ID)
	require.NoError(t, err)
	require.Zero(t, empty.Users+empty.Groups)
	require.Empty(t, empty.Tokens)
}
