// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/stretchr/testify/require"
)

func scimWriter(t *testing.T) (*Store, secrets.SecretStore, string, *ScimDirectory, ScimUserInput) {
	t.Helper()
	s, keys, d := scimFixture(t)
	_, err := s.AddIdpDomain(t.Context(), d.ConnectionID, "example.com", "admin")
	require.NoError(t, err)
	_, raw, err := s.IssueScimToken(t.Context(), keys, d.ID, time.Hour, "admin")
	require.NoError(t, err)
	return s, keys, raw, d, ScimUserInput{ExternalID: "Sub", UserName: "A@Example.com", DisplayName: "A", Active: true}
}

func TestScimCreateRetry(t *testing.T) {
	ctx := t.Context()
	s, keys, raw, d, in := scimWriter(t)
	u, created, err := s.CreateScimUser(ctx, keys, raw, in)
	require.NoError(t, err)
	require.NotEmpty(t, u.ID)
	require.NotEqual(t, u.UserName, u.ID)
	require.True(t, created)
	in.UserName = "a@example.com"
	again, created, err := s.CreateScimUser(ctx, keys, raw, in)
	require.NoError(t, err)
	require.False(t, created)
	require.Equal(t, u.ID, again.ID)
	require.EqualValues(t, 1, count(t, s, &ScimUser{}))
	require.EqualValues(t, 1, count(t, s, &Identity{}))
	id, err := s.IdentityByEmail(ctx, in.UserName)
	require.NoError(t, err)
	require.Empty(t, id.PasswordHash)
	link, err := s.LinkBySubject(ctx, d.ConnectionID, in.ExternalID)
	require.NoError(t, err)
	require.Equal(t, id.ID, link.IdentityID)
	require.Equal(t, id.ID, u.IdentityID)
	in.UserName = "other@example.com"
	_, _, err = s.CreateScimUser(ctx, keys, raw, in)
	require.ErrorIs(t, err, ErrScimConflict)
	require.NoError(t, s.sys(ctx).Where("connection_id = ?", d.ConnectionID).Delete(&IdpConnectionTenant{}).Error)
	require.Zero(t, count(t, s, &ScimUser{}))
}

func TestScimAddressCollision(t *testing.T) {
	ctx := t.Context()
	s, keys, raw, _, in := scimWriter(t)
	ssoIdentity(t, s, "a@example.com")
	before, err := s.IdentityByEmail(ctx, "a@example.com")
	require.NoError(t, err)
	_, _, err = s.CreateScimUser(ctx, keys, raw, in)
	require.ErrorIs(t, err, ErrScimCollision)
	after, err := s.IdentityByEmail(ctx, before.Email)
	require.NoError(t, err)
	require.Equal(t, before, after)
	require.Zero(t, count(t, s, &IdentityLink{}))
	require.Zero(t, count(t, s, &Membership{}))
	require.Zero(t, count(t, s, &ScimUser{}))
}

func TestScimRefusesDomain(t *testing.T) {
	s, keys, raw, _, in := scimWriter(t)
	in.UserName = "a@sub.example.com"
	_, _, err := s.CreateScimUser(t.Context(), keys, raw, in)
	require.ErrorIs(t, err, ErrScimDomain)
	require.Zero(t, count(t, s, &Identity{}))
}

func TestScimImmutableSubject(t *testing.T) {
	ctx := t.Context()
	s, keys, raw, d, in := scimWriter(t)
	u, _, err := s.CreateScimUser(ctx, keys, raw, in)
	require.NoError(t, err)
	in.ExternalID = "sub"
	_, err = s.UpdateScimUser(ctx, keys, raw, u.ID, u.Version, in)
	require.ErrorIs(t, err, ErrScimInvalid)
	got, err := s.ScimUserByID(ctx, d, u.ID)
	require.NoError(t, err)
	require.Equal(t, "Sub", got.ExternalID)
}

func TestScimStaleVersion(t *testing.T) {
	ctx := t.Context()
	s, keys, raw, d, in := scimWriter(t)
	u, _, err := s.CreateScimUser(ctx, keys, raw, in)
	require.NoError(t, err)
	in.DisplayName = "New"
	v, err := s.UpdateScimUser(ctx, keys, raw, u.ID, u.Version, in)
	require.NoError(t, err)
	require.Greater(t, v.Version, u.Version)
	in.DisplayName = "Stale"
	_, err = s.UpdateScimUser(ctx, keys, raw, u.ID, u.Version, in)
	require.ErrorIs(t, err, ErrScimVersion)
	got, err := s.ScimUserByID(ctx, d, u.ID)
	require.NoError(t, err)
	require.Equal(t, "New", got.DisplayName)
}

func TestScimDirectoryIsolation(t *testing.T) {
	ctx := t.Context()
	s, keys, raw, d, in := scimWriter(t)
	u, _, err := s.CreateScimUser(ctx, keys, raw, in)
	require.NoError(t, err)
	c, _ := samlConnectionFor(t, s, "second", d.TenantId)
	allowScimSaml(t, s, c.ID, d.TenantId)
	b, err := s.CreateScimDirectory(ctx, c.ID)
	require.NoError(t, err)
	_, bearer, err := s.IssueScimToken(ctx, keys, b.ID, time.Hour, "admin")
	require.NoError(t, err)
	_, err = s.ScimUserByID(ctx, b, u.ID)
	require.ErrorIs(t, err, ErrScimNotFound)
	_, err = s.ScimUserByExternalID(ctx, b, in.ExternalID)
	require.ErrorIs(t, err, ErrScimNotFound)
	_, err = s.ScimUserByUserName(ctx, b, in.UserName)
	require.ErrorIs(t, err, ErrScimNotFound)
	in.DisplayName = "crossed"
	_, err = s.UpdateScimUser(ctx, keys, bearer, u.ID, u.Version, in)
	require.ErrorIs(t, err, ErrScimNotFound)
	_, total, err := s.PageScimUsers(ctx, b, 1, 100)
	require.NoError(t, err)
	require.Zero(t, total)
}

func TestScimRefusedChanges(t *testing.T) {
	ctx := t.Context()
	s, keys, raw, d, in := scimWriter(t)
	u, _, err := s.CreateScimUser(ctx, keys, raw, in)
	require.NoError(t, err)
	got, err := s.ScimUserByUserName(ctx, d, in.UserName)
	require.NoError(t, err)
	require.Equal(t, u.ID, got.ID)
	in.UserName = "new@example.com"
	_, err = s.UpdateScimUser(ctx, keys, raw, u.ID, u.Version, in)
	require.ErrorIs(t, err, ErrScimInvalid)
	got, err = s.ScimUserByExternalID(ctx, d, in.ExternalID)
	require.NoError(t, err)
	require.Equal(t, u.ScimUserInput, got.ScimUserInput)
}

func TestScimPage(t *testing.T) {
	ctx := t.Context()
	s, keys, raw, d, in := scimWriter(t)
	var ids []string
	for _, name := range []string{"z", "a", "b"} {
		in.ExternalID, in.UserName = name, name+"@example.com"
		u, _, err := s.CreateScimUser(ctx, keys, raw, in)
		require.NoError(t, err)
		ids = append(ids, u.ID)
	}
	var seen []string
	for _, start := range []int{1, 3} {
		rows, total, err := s.PageScimUsers(ctx, d, start, 2)
		require.NoError(t, err)
		require.EqualValues(t, 3, total)
		require.LessOrEqual(t, len(rows), 2)
		for _, u := range rows {
			seen = append(seen, u.ID)
		}
	}
	require.ElementsMatch(t, ids, seen)
}

func TestScimRevokedBeforeWrite(t *testing.T) {
	ctx := t.Context()
	s, keys, d := scimFixture(t)
	id, raw, err := s.IssueScimToken(ctx, keys, d.ID, time.Hour, "admin")
	require.NoError(t, err)
	_, err = s.AuthenticateScim(ctx, keys, raw)
	require.NoError(t, err)
	require.NoError(t, s.RevokeScimToken(ctx, d.ID, id))
	_, _, err = s.CreateScimUser(ctx, keys, raw, ScimUserInput{ExternalID: "x", UserName: "x@example.com", Active: true})
	require.ErrorIs(t, err, ErrScimDenied)
	require.Zero(t, count(t, s, &Identity{}))
	require.Zero(t, count(t, s, &ScimUser{}))
}

func TestScimSubjectOfAnUnlinkedUserIsAConflict(t *testing.T) {
	ctx := t.Context()
	s, keys, raw, d, in := scimWriter(t)
	_, _, err := s.CreateScimUser(ctx, keys, raw, in)
	require.NoError(t, err)
	require.NoError(t, s.sys(ctx).Where("connection_id = ?", d.ConnectionID).Delete(&IdentityLink{}).Error)
	in.UserName = "b@example.com"
	_, _, err = s.CreateScimUser(ctx, keys, raw, in)
	require.Equal(t, ErrScimConflict, err)
	require.EqualValues(t, 1, count(t, s, &ScimUser{}))
	require.EqualValues(t, 1, count(t, s, &Identity{}), "the refused creation left an identity behind")
}

func TestScimDeleteTwice(t *testing.T) {
	ctx := t.Context()
	s, keys, raw, d, in := scimWriter(t)
	u, _, err := s.CreateScimUser(ctx, keys, raw, in)
	require.NoError(t, err)
	_, err = s.AddMembership(ctx, u.IdentityID, d.TenantId, nil)
	require.NoError(t, err)
	require.ErrorIs(t, s.DeleteScimUser(ctx, keys, raw, u.ID, u.Version+1), ErrScimVersion)
	for range 2 {
		require.NoError(t, s.DeleteScimUser(ctx, keys, raw, u.ID, u.Version))
		_, err = s.ScimUserByID(ctx, d, u.ID)
		require.ErrorIs(t, err, ErrScimNotFound)
		_, err = s.ScimUserByExternalID(ctx, d, in.ExternalID)
		require.ErrorIs(t, err, ErrScimNotFound)
		_, err = s.ScimUserByUserName(ctx, d, in.UserName)
		require.ErrorIs(t, err, ErrScimNotFound)
		_, total, err := s.PageScimUsers(ctx, d, 1, 10)
		require.NoError(t, err)
		require.Zero(t, total)
	}
	id, err := s.IdentityByID(ctx, u.IdentityID)
	require.NoError(t, err)
	require.True(t, id.Enabled, "deleted the person's global access")
	mem, err := s.MembershipByIdentityTenant(ctx, id.ID, d.TenantId)
	require.NoError(t, err)
	require.True(t, mem.Enabled, "manual membership disabled")
	in.UserName = "another@example.com"
	_, _, err = s.CreateScimUser(ctx, keys, raw, in)
	require.ErrorIs(t, err, ErrScimConflict)
	require.EqualValues(t, 1, count(t, s, &Identity{}))
	require.ErrorIs(t, s.CreateIdentityLink(ctx, &IdentityLink{
		IdentityID: id.ID, ConnectionID: d.ConnectionID, Subject: in.ExternalID,
	}), ErrSubjectLinked)
}

func TestScimLeaverGroups(t *testing.T) {
	ctx := t.Context()
	s, keys, raw, d, in := scimWriter(t)
	u, _, err := s.CreateScimUser(ctx, keys, raw, in)
	require.NoError(t, err)
	r := Role{Token: "crew", Scope: ScopeTenant}
	require.NoError(t, s.CreateRole(ctx, &r))
	require.NoError(t, s.ReplaceIdpRoleMappings(ctx, d.ConnectionID, d.TenantId, []IdpRoleMapping{{GroupValue: "ops", RoleID: r.ID}}))
	g, _, err := s.CreateScimGroup(ctx, keys, raw, ScimGroupInput{ExternalID: "ops", DisplayName: "ops"}, []string{u.ID})
	require.NoError(t, err)
	require.NoError(t, s.SetScimGrants(ctx, d.ID, true))
	check := func(enabled bool) {
		m, err := s.MembershipByIdentityTenant(ctx, u.IdentityID, d.TenantId)
		require.NoError(t, err)
		require.Equal(t, enabled, m.Enabled)
		require.Equal(t, enabled, len(m.TenantRoles) > 0)
	}
	check(true)
	in.Active = false
	off, err := s.UpdateScimUser(ctx, keys, raw, u.ID, u.Version, in)
	require.NoError(t, err)
	check(false)
	again, err := s.UpdateScimUser(ctx, keys, raw, u.ID, u.Version, in)
	require.NoError(t, err)
	require.Equal(t, off.Version, again.Version)
	on, err := s.UpdateScimUser(ctx, keys, raw, u.ID, off.Version, u.ScimUserInput)
	require.NoError(t, err)
	check(false)
	current, err := s.ScimGroupByID(ctx, d, g.ID)
	require.NoError(t, err)
	require.Greater(t, current.Version, g.Version)
	_, err = s.ChangeScimGroupMembers(ctx, keys, raw, g.ID, current.Version, ScimMemberChanges{Add: []string{on.ID}})
	require.NoError(t, err)
	check(true)
	require.NoError(t, s.DeleteScimUser(ctx, keys, raw, u.ID, on.Version))
	check(false)
	_, err = s.UpdateScimUser(ctx, keys, raw, u.ID, on.Version, u.ScimUserInput)
	require.ErrorIs(t, err, ErrScimVersion)
	on, err = s.UpdateScimUser(ctx, keys, raw, u.ID, on.Version+1, u.ScimUserInput)
	require.NoError(t, err)
	check(false)
	ids, _, err := s.ScimGroupMembers(ctx, d, g.ID, "", 10)
	require.NoError(t, err)
	require.Empty(t, ids, "deleted user's edges survived")

	// An edge assigned while inactive is current, but grants nothing until activation.
	off, err = s.UpdateScimUser(ctx, keys, raw, u.ID, on.Version, in)
	require.NoError(t, err)
	current, err = s.ScimGroupByID(ctx, d, g.ID)
	require.NoError(t, err)
	_, err = s.ChangeScimGroupMembers(ctx, keys, raw, g.ID, current.Version, ScimMemberChanges{Add: []string{u.ID}})
	require.NoError(t, err)
	check(false)
	_, err = s.UpdateScimUser(ctx, keys, raw, u.ID, off.Version, u.ScimUserInput)
	require.NoError(t, err)
	check(true)
}

func TestScimLeaverRollbackAndIsolation(t *testing.T) {
	ctx := t.Context()
	s, keys, raw, d, in := scimWriter(t)
	u, _, err := s.CreateScimUser(ctx, keys, raw, in)
	require.NoError(t, err)
	other := ssoConnection(t, s, "other", IdpKindTenant)
	require.NoError(t, s.ReplaceConnectionTenants(ctx, other, []string{d.TenantId}))
	link := &IdentityLink{IdentityID: u.IdentityID, ConnectionID: other.ID, Subject: u.ExternalID}
	require.NoError(t, s.CreateIdentityLink(ctx, link))
	ssoTenant(t, s, "second")
	for _, tenant := range []string{d.TenantId, "second"} {
		_, err := s.AddMembership(ctx, u.IdentityID, tenant, nil)
		require.NoError(t, err)
	}
	require.NoError(t, s.MarkMembershipsManagedBy(ctx, u.IdentityID, []string{d.TenantId}, other.ID))
	g, _, err := s.CreateScimGroup(ctx, keys, raw, ScimGroupInput{DisplayName: "ops"}, []string{u.ID})
	require.NoError(t, err)
	db := s.sys(ctx)
	require.NoError(t, db.Exec("CREATE TRIGGER refuse_unlink BEFORE DELETE ON iam_identity_links BEGIN SELECT RAISE(ABORT, 'refused'); END").Error)
	require.ErrorContains(t, s.DeleteScimUser(ctx, keys, raw, u.ID, u.Version), "refused")
	got, err := s.ScimUserByID(ctx, d, u.ID)
	require.NoError(t, err)
	require.True(t, got.Active)
	ids, _, err := s.ScimGroupMembers(ctx, d, g.ID, "", 10)
	require.NoError(t, err)
	require.Equal(t, []string{u.ID}, ids)
	require.NoError(t, db.Exec("DROP TRIGGER refuse_unlink").Error)
	require.NoError(t, s.DeleteScimUser(ctx, keys, raw, u.ID, u.Version))
	stands, err := s.IdentityLinkStands(ctx, link.ID, u.IdentityID, other.ID)
	require.NoError(t, err)
	require.True(t, stands)
	for _, tenant := range []string{d.TenantId, "second"} {
		m, err := s.MembershipByIdentityTenant(ctx, u.IdentityID, tenant)
		require.NoError(t, err)
		require.True(t, m.Enabled)
	}
}
