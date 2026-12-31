// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func TestScimPreservesManual(t *testing.T) {
	ctx := t.Context()
	s, keys, raw, d, in := scimWriter(t)
	u, _, err := s.CreateScimUser(ctx, keys, raw, in)
	require.NoError(t, err)
	r := Role{Token: "crew", Scope: ScopeTenant}
	require.NoError(t, s.CreateRole(ctx, &r))
	require.NoError(t, s.ReplaceIdpRoleMappings(ctx, d.ConnectionID, d.TenantId, []IdpRoleMapping{{GroupValue: "ops", RoleID: r.ID}}))
	mem, err := s.AddScopedMembership(ctx, u.IdentityID, d.TenantId, nil, nil, true)
	require.NoError(t, err)
	check := func() {
		got, err := s.MembershipByIdentityTenant(ctx, u.IdentityID, d.TenantId)
		require.NoError(t, err)
		require.Equal(t, mem.ID, got.ID)
		require.Nil(t, got.ManagedBy)
		require.True(t, got.Enabled)
		require.Empty(t, got.TenantRoles)
	}
	g, _, err := s.CreateScimGroup(ctx, keys, raw, ScimGroupInput{ExternalID: "ops", DisplayName: "ops"}, []string{u.ID})
	require.NoError(t, err)
	require.NoError(t, s.SetScimGrants(ctx, d.ID, true))
	check()
	g, err = s.RenameScimGroup(ctx, keys, raw, g.ID, g.Version, "new")
	require.NoError(t, err)
	g, err = s.ChangeScimGroupMembers(ctx, keys, raw, g.ID, g.Version, ScimMemberChanges{Replace: true})
	require.NoError(t, err)
	check()
	require.NoError(t, s.DeleteScimGroup(ctx, keys, raw, g.ID, g.Version))
	check()
}

func TestScimOnlyApprovedTenantRoles(t *testing.T) {
	ctx := t.Context()
	s, keys, raw, d, in := scimWriter(t)
	u, _, err := s.CreateScimUser(ctx, keys, raw, in)
	require.NoError(t, err)
	require.NoError(t, s.SetScimGrants(ctx, d.ID, true))
	for _, role := range []Role{
		{Token: "system", Scope: ScopeSystem},
		{Token: "full", Scope: ScopeTenant, Authorities: []string{"*"}},
		{Token: "owned", Scope: ScopeTenant, TenantID: &d.TenantId},
		{Token: "unmapped", Scope: ScopeTenant},
	} {
		require.NoError(t, s.CreateRole(ctx, &role))
		if role.Token != "unmapped" {
			require.NoError(t, s.ReplaceIdpRoleMappings(ctx, d.ConnectionID, d.TenantId, []IdpRoleMapping{{GroupValue: role.Token, RoleID: role.ID}}))
		}
		_, _, err = s.CreateScimGroup(ctx, keys, raw, ScimGroupInput{ExternalID: role.Token, DisplayName: role.Token}, []string{u.ID})
		require.NoError(t, err)
		require.Zero(t, count(t, s, &Membership{}), role.Token)
	}
}

func TestScimSwitchIsolatesDirectory(t *testing.T) {
	ctx := t.Context()
	s, keys, raw, d, in := scimWriter(t)
	u, _, err := s.CreateScimUser(ctx, keys, raw, in)
	require.NoError(t, err)
	ssoTenant(t, s, "other")
	c, _ := samlConnectionFor(t, s, "other-idp", "other")
	allowScimSaml(t, s, c.ID, "other")
	other, err := s.CreateScimDirectory(ctx, c.ID)
	require.NoError(t, err)
	// This empty directory must never even lock acme's only identity.
	foreign := false
	require.NoError(t, s.sys(ctx).Callback().Query().Before("gorm:query").Register("test:foreign", func(db *gorm.DB) {
		foreign = foreign || db.Statement.Table == "iam_identities"
	}))
	require.NoError(t, s.SetScimGrants(ctx, other.ID, true))
	require.False(t, foreign, "recomputed a member from another directory")
	r := Role{Token: "crew", Scope: ScopeTenant}
	require.NoError(t, s.CreateRole(ctx, &r))
	require.NoError(t, s.ReplaceIdpRoleMappings(ctx, d.ConnectionID, d.TenantId, []IdpRoleMapping{{GroupValue: "ops", RoleID: r.ID}}))
	// Cross a page boundary in both directions.
	ids := []string{u.ID}
	for i := range maxScimMembers {
		in.ExternalID = fmt.Sprint(i)
		in.UserName = in.ExternalID + "@example.com"
		next, _, err := s.CreateScimUser(ctx, keys, raw, in)
		require.NoError(t, err)
		ids = append(ids, next.ID)
	}
	g, _, err := s.CreateScimGroup(ctx, keys, raw, ScimGroupInput{ExternalID: "ops", DisplayName: "ops"}, ids[:maxScimMembers])
	require.NoError(t, err)
	g, err = s.ChangeScimGroupMembers(ctx, keys, raw, g.ID, g.Version, ScimMemberChanges{Add: ids[maxScimMembers:]})
	require.NoError(t, err)
	require.NoError(t, s.SetScimGrants(ctx, d.ID, true))
	require.NoError(t, s.SetScimGrants(ctx, d.ID, true))
	require.EqualValues(t, len(ids), count(t, s, &Membership{}))
	db := s.sys(ctx)
	require.NoError(t, db.Exec("CREATE TRIGGER stop_delete BEFORE DELETE ON iam_scim_groups BEGIN SELECT RAISE(ABORT, 'interrupted'); END").Error)
	require.ErrorContains(t, s.DeleteScimGroup(ctx, keys, raw, g.ID, g.Version), "interrupted")
	got, err := s.ScimGroupByID(ctx, d, g.ID)
	require.NoError(t, err)
	// The first page of members is gone with what the group gave them.
	require.Equal(t, g.Version+1, got.Version)
	require.EqualValues(t, 1, count(t, s, &scimGroupMember{}))
	var live int64
	require.NoError(t, db.Model(&Membership{}).Where("enabled = ?", true).Count(&live).Error)
	require.EqualValues(t, 1, live)
	require.NoError(t, db.Exec("DROP TRIGGER stop_delete").Error)
	require.ErrorIs(t, s.DeleteScimGroup(ctx, keys, raw, g.ID, g.Version), ErrScimVersion)
	g = got
	var token ScimToken
	require.NoError(t, db.Where("directory_id = ?", d.ID).Take(&token).Error)
	require.NoError(t, s.RevokeScimToken(ctx, d.ID, token.ID))
	require.ErrorIs(t, s.DeleteScimGroup(ctx, keys, raw, g.ID, g.Version), ErrScimDenied)
	require.EqualValues(t, 1, count(t, s, &scimGroupMember{}))
	_, raw, err = s.IssueScimToken(ctx, keys, d.ID, time.Hour, "op")
	require.NoError(t, err)
	require.NoError(t, s.DeleteScimGroup(ctx, keys, raw, g.ID, g.Version))
	require.NoError(t, s.sys(ctx).Model(&Membership{}).Where("enabled = ?", true).Count(&live).Error)
	require.Zero(t, live)
}

func TestScimReadsGroupsUnderLock(t *testing.T) {
	ctx := t.Context()
	s := newSsoStore(t)
	ssoTenant(t, s, "acme")
	c := ssoConnection(t, s, "oidc", IdpKindTenant)
	require.NoError(t, s.ReplaceConnectionTenants(ctx, c, []string{"acme"}))
	db := s.sys(ctx)
	approveScimOidc(t, s, c)
	d, err := s.CreateScimDirectory(ctx, c.ID)
	require.NoError(t, err)
	id := ssoIdentity(t, s, "user@example.com")
	link := &IdentityLink{IdentityID: id.ID, ConnectionID: c.ID, Subject: "user"}
	require.NoError(t, s.CreateIdentityLink(ctx, link))
	require.NoError(t, db.Create(&ScimUser{ID: "u", DirectoryID: d.ID, TenantId: d.TenantId, IdentityID: id.ID,
		ScimUserInput: ScimUserInput{ExternalID: link.Subject, UserName: id.Email, Active: true}}).Error)
	require.NoError(t, s.SetScimGrants(ctx, d.ID, true))
	var held gorm.ConnPool
	read := false
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:order", func(db *gorm.DB) {
		st := db.Statement
		lock, _ := st.Clauses["FOR"].Expression.(clause.Locking)
		if st.Table == "iam_idp_connection_tenants" && lock.Strength == "UPDATE" {
			held = st.ConnPool
		}
		if st.Table == "iam_scim_groups" || st.Table == "iam_scim_group_members" {
			read = true
			require.NotNil(t, held, "group read before writer lock")
			require.Same(t, held, st.ConnPool)
		}
	}))
	require.NoError(t, s.SyncScimLogin(ctx, d.ID, link))
	require.True(t, read)
}

// A SAML connection's own switch and trust decide whether a sign-in may change a membership, and
// what an assertion says never does.
func TestScimLoginFollowsTheSamlConnection(t *testing.T) {
	ctx := t.Context()
	s, keys, raw, d, in := scimWriter(t)
	u, _, err := s.CreateScimUser(ctx, keys, raw, in)
	require.NoError(t, err)
	require.NoError(t, s.SetScimGrants(ctx, d.ID, true))
	link, err := s.LinkBySubject(ctx, d.ConnectionID, u.ExternalID)
	require.NoError(t, err)
	db := s.sys(ctx)
	settings := db.Model(&SamlConnection{ConnectionID: d.ConnectionID})
	denied := func() {
		_, err := s.AuthenticateScim(ctx, keys, raw)
		require.ErrorIs(t, err, ErrScimDenied)
	}
	require.NoError(t, settings.Update("enabled", false).Error)
	denied()
	require.ErrorIs(t, s.SyncScimLogin(ctx, d.ID, link), ErrScimDenied, "switched off")
	cert := db.Model(&SamlCertificate{}).Where("connection_id = ?", d.ConnectionID)
	require.NoError(t, cert.Update("not_after", time.Now().Add(-time.Minute)).Error)
	require.NoError(t, settings.Update("enabled", true).Error)
	denied()
	require.ErrorIs(t, s.SyncScimLogin(ctx, d.ID, link), ErrScimDenied, "nothing is trusted")
	require.NoError(t, cert.Update("not_after", time.Now().Add(time.Hour)).Error)
	require.NoError(t, s.SyncScimLogin(ctx, d.ID, link))
	require.NoError(t, s.SetScimGrants(ctx, d.ID, false))
	_, err = s.SyncManagedMembership(ctx, u.IdentityID, d.TenantId, d.ConnectionID, link.ID, nil)
	require.ErrorIs(t, err, ErrConnectionUnusable, "a SAML assertion decided a membership")
}

func TestScimExternalIDOnly(t *testing.T) {
	ctx := t.Context()
	s, keys, raw, d, in := scimWriter(t)
	u, _, err := s.CreateScimUser(ctx, keys, raw, in)
	require.NoError(t, err)
	r := Role{Token: "crew", Scope: ScopeTenant}
	require.NoError(t, s.CreateRole(ctx, &r))
	require.NoError(t, s.ReplaceIdpRoleMappings(ctx, d.ConnectionID, d.TenantId, []IdpRoleMapping{{GroupValue: "ops", RoleID: r.ID}}))
	_, _, err = s.CreateScimGroup(ctx, keys, raw, ScimGroupInput{DisplayName: "ops"}, []string{u.ID})
	require.NoError(t, err)
	require.ErrorContains(t, s.SetScimGrants(ctx, d.ID, true), "ops")
	writer, err := s.ScimGrantDirectory(ctx, d.ConnectionID)
	require.NoError(t, err)
	require.Zero(t, writer)
	_, _, err = s.CreateScimGroup(ctx, keys, raw, ScimGroupInput{ExternalID: "ops", DisplayName: "another"}, nil)
	require.NoError(t, err)
	require.NoError(t, s.SetScimGrants(ctx, d.ID, true))
	require.Zero(t, count(t, s, &Membership{}))
}

// Whoever disabled the connection first can still hand the roles back to it. Only the directory's
// own work, and giving it the roles, need a connection people can sign in through.
func TestScimGrantsAreHandedBackWithoutAUsableConnection(t *testing.T) {
	ctx := t.Context()
	s, keys := newSsoFixture(t)
	ssoTenant(t, s, "acme")
	c := ssoConnection(t, s, "oidc", IdpKindTenant)
	require.NoError(t, s.ReplaceConnectionTenants(ctx, c, []string{"acme"}))
	_, err := s.AddIdpDomain(ctx, c.ID, "example.com", "op")
	require.NoError(t, err)
	approveScimOidc(t, s, c)
	d, err := s.CreateScimDirectory(ctx, c.ID)
	require.NoError(t, err)
	_, raw, err := s.IssueScimToken(ctx, keys, d.ID, time.Hour, "op")
	require.NoError(t, err)
	u, _, err := s.CreateScimUser(ctx, keys, raw, ScimUserInput{ExternalID: "user", UserName: "user@example.com", Active: true})
	require.NoError(t, err)
	r := Role{Token: "crew", Scope: ScopeTenant}
	require.NoError(t, s.CreateRole(ctx, &r))
	require.NoError(t, s.ReplaceIdpRoleMappings(ctx, c.ID, "acme", []IdpRoleMapping{{GroupValue: "ops", RoleID: r.ID}}))
	_, _, err = s.CreateScimGroup(ctx, keys, raw, ScimGroupInput{ExternalID: "ops", DisplayName: "ops"}, []string{u.ID})
	require.NoError(t, err)
	link, err := s.LinkBySubject(ctx, c.ID, "user")
	require.NoError(t, err)
	granted := func() bool {
		m, err := s.MembershipByIdentityTenant(ctx, u.IdentityID, "acme")
		require.NoError(t, err)
		return m.Enabled
	}
	for col, value := range map[string]any{"enabled": false, "discovery_approved_at": nil} {
		approveScimOidc(t, s, c)
		require.NoError(t, s.SetScimGrants(ctx, d.ID, true))
		require.True(t, granted())
		require.NoError(t, s.sys(ctx).Model(c).Update(col, value).Error)
		require.ErrorIs(t, s.SetScimGrants(ctx, d.ID, true), ErrScimDenied, col)
		require.ErrorIs(t, s.SyncScimLogin(ctx, d.ID, link), ErrScimDenied, col)
		require.NoError(t, s.SetScimGrants(ctx, d.ID, false), col)
		require.False(t, granted())
		writer, err := s.ScimGrantDirectory(ctx, c.ID)
		require.NoError(t, err)
		require.Zero(t, writer)
		require.ErrorIs(t, s.SetScimGrants(ctx, d.ID, true), ErrScimDenied, col)
	}
	// A tenant that is switched off is left alone, whichever way.
	require.NoError(t, s.sys(ctx).Model(&Tenant{}).Where("token = ?", "acme").Update("enabled", false).Error)
	require.ErrorIs(t, s.SetScimGrants(ctx, d.ID, false), ErrScimDenied)
}

// Once people have lost what the assertion gave them, the switch goes through. A group that is
// deleted meanwhile leaves a mapping that gives nobody anything.
func TestScimTheSwitchFinishesWhenAGroupGoesMeanwhile(t *testing.T) {
	ctx := t.Context()
	s, keys, raw, d, _ := scimWriter(t)
	r := Role{Token: "crew", Scope: ScopeTenant}
	require.NoError(t, s.CreateRole(ctx, &r))
	require.NoError(t, s.ReplaceIdpRoleMappings(ctx, d.ConnectionID, d.TenantId, []IdpRoleMapping{{GroupValue: "ops", RoleID: r.ID}}))
	g, _, err := s.CreateScimGroup(ctx, keys, raw, ScimGroupInput{ExternalID: "ops", DisplayName: "ops"}, nil)
	require.NoError(t, err)
	fillScimGroup(t, s, d, g, maxScimMembers+1)
	db := s.sys(ctx)
	var users []ScimUser
	require.NoError(t, db.Find(&users).Error)
	for _, u := range users {
		require.NoError(t, db.Create(&Membership{IdentityID: u.IdentityID, TenantId: d.TenantId, Enabled: true, ManagedBy: &d.ConnectionID, TenantRoles: []Role{r}}).Error)
	}
	require.NoError(t, db.Exec(`CREATE TRIGGER lose_group AFTER UPDATE ON iam_memberships BEGIN DELETE FROM iam_scim_groups; END`).Error)
	require.NoError(t, s.SetScimGrants(ctx, d.ID, true))
	writer, err := s.ScimGrantDirectory(ctx, d.ConnectionID)
	require.NoError(t, err)
	require.Equal(t, d.ID, writer)
	var live int64
	require.NoError(t, db.Model(&Membership{}).Where("enabled = ?", true).Count(&live).Error)
	require.Zero(t, live)
}
