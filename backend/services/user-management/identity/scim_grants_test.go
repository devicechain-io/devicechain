// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/schema"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func migrateScim(t *testing.T, db *gorm.DB) {
	t.Helper()
	require.NoError(t, schema.NewScimMigration().Migrate(db))
	require.NoError(t, schema.NewScimGrantsMigration().Migrate(db))
	require.NoError(t, schema.NewScimUserMigration().Migrate(db))
	require.NoError(t, schema.NewScimGroupMigration().Migrate(db))
	require.NoError(t, schema.NewScimLeaverMigration().Migrate(db))
}

func scimLogin(t *testing.T) (*ssoEnv, *iam.ScimDirectory, string, *iam.ScimUser) {
	t.Helper()
	ctx := t.Context()
	e := newSsoEnv(t)
	migrateScim(t, e.sysDB())
	e.tenantRole(t, "reader", "device:read")
	e.tenantRole(t, "writer", "device:write")
	e.jit(t, "acme-idp", true, "writer")
	e.idpGroups("ops")
	d, err := e.store.CreateScimDirectory(ctx, e.reloadConn(t, "acme-idp").ID)
	require.NoError(t, err)
	_, raw, err := e.store.IssueScimToken(ctx, e.m.secrets, d.ID, time.Hour, "admin")
	require.NoError(t, err)
	u, _, err := e.store.CreateScimUser(ctx, e.m.secrets, raw, iam.ScimUserInput{ExternalID: "nia", UserName: newcomer, Active: true})
	require.NoError(t, err)
	return e, d, raw, u
}

func TestScimIgnoresAssertion(t *testing.T) {
	e, d, raw, u := scimLogin(t)
	ctx := t.Context()
	_, _, err := e.store.CreateScimGroup(ctx, e.m.secrets, raw, iam.ScimGroupInput{ExternalID: "ext", DisplayName: "ops"}, []string{u.ID})
	require.NoError(t, err)
	require.Nil(t, e.membership(t, newcomer, "acme"))
	e.mapping(t, "acme-idp", "acme", "ops", "writer")
	e.signInOK(t, "acme-idp", "nia", newcomer)
	require.Equal(t, []string{"writer"}, roleTokensOf(e.membership(t, newcomer, "acme")))
	e.mapping(t, "acme-idp", "acme", "ext", "reader")
	require.NoError(t, e.store.SetScimGrants(t.Context(), d.ID, true))
	require.Equal(t, []string{"reader"}, roleTokensOf(e.membership(t, newcomer, "acme")))
	e.signInOK(t, "acme-idp", "nia", newcomer)
	require.Equal(t, []string{"reader"}, roleTokensOf(e.membership(t, newcomer, "acme")))
	e.mapping(t, "acme-idp", "acme", "ops", "writer")
	e.signInOK(t, "acme-idp", "nia", newcomer)
	require.False(t, e.membership(t, newcomer, "acme").Enabled)
	require.NoError(t, e.store.SetScimGrants(ctx, d.ID, false))
	e.signInOK(t, "acme-idp", "nia", newcomer)
	require.Equal(t, []string{"writer"}, roleTokensOf(e.membership(t, newcomer, "acme")))
}

func TestScimRequiresExactActiveUser(t *testing.T) {
	e, d, _, u := scimLogin(t)
	require.NoError(t, e.store.SetScimGrants(t.Context(), d.ID, true))
	check := func(sub, email string) {
		l, _, _, _ := e.signIn(t, "acme-idp", sub, email)
		require.Equal(t, "refused", l.Error)
		require.Empty(t, l.Code)
	}
	check("unknown", linkedEmail)
	_, err := e.store.IdentityByEmail(t.Context(), linkedEmail)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	require.NoError(t, e.sysDB().Model(u).Update("external_id", "other").Error)
	check("nia", newcomer)
	require.NoError(t, e.sysDB().Model(u).Updates(map[string]any{"external_id": "nia", "active": false}).Error)
	check("nia", newcomer)
}

func TestScimFinalRoleDuringLogin(t *testing.T) {
	e, d, raw, u := scimLogin(t)
	ctx := t.Context()
	require.NoError(t, e.store.SetScimGrants(t.Context(), d.ID, true))
	g, _, err := e.store.CreateScimGroup(ctx, e.m.secrets, raw, iam.ScimGroupInput{ExternalID: "ops", DisplayName: "ops"}, []string{u.ID})
	require.NoError(t, err)
	e.mapping(t, "acme-idp", "acme", "ops", "writer")
	got, _ := e.signInOK(t, "acme-idp", "nia", newcomer)
	pair, err := e.m.SelectTenant(ctx, got.IdentityToken, "acme")
	require.NoError(t, err)

	// Commit removal between the callback's subject lookup and its grant decision.
	removed := false
	require.NoError(t, e.db().Callback().Query().After("gorm:query").Register("test:remove", func(db *gorm.DB) {
		if !removed && db.Statement.Table == "iam_identity_links" {
			removed = true
			_, err := e.store.ChangeScimGroupMembers(ctx, e.m.secrets, raw, g.ID, g.Version, iam.ScimMemberChanges{Remove: []string{u.ID}})
			require.NoError(t, err)
			_, err = e.m.Refresh(ctx, pair.RefreshToken)
			require.ErrorIs(t, err, ErrInvalidToken, "old tenant session survived")
		}
	}))
	e.signInOK(t, "acme-idp", "nia", newcomer)
	require.True(t, removed)
	mem := e.membership(t, newcomer, "acme")
	require.False(t, mem.Enabled)
	require.Empty(t, mem.TenantRoles)
}

// A store that fails while the groups are applied is not a refusal: nobody is told that the
// connection cannot be used, and nobody is signed in.
func TestScimStoreFailureDuringLoginIsAServerError(t *testing.T) {
	for _, table := range []string{"iam_scim_directories", "iam_scim_users", "iam_roles", "iam_idp_connections", "iam_idp_connection_tenants", "iam_tenants"} {
		e, d, raw, u := scimLogin(t)
		require.NoError(t, e.store.SetScimGrants(t.Context(), d.ID, true))
		_, _, err := e.store.CreateScimGroup(t.Context(), e.m.secrets, raw, iam.ScimGroupInput{ExternalID: "ops", DisplayName: "ops"}, []string{u.ID})
		require.NoError(t, err)
		e.mapping(t, "acme-idp", "acme", "ops", "writer")
		armed := false
		require.NoError(t, e.db().Callback().Query().Before("gorm:query").Register("test:broken", func(db *gorm.DB) {
			_, open := db.Statement.ConnPool.(gorm.TxCommitter)
			if open && !db.DryRun && db.Statement.Table == table {
				armed = true
				_ = db.AddError(errBroken)
			}
		}))
		l, _, _, _ := e.signIn(t, "acme-idp", "nia", newcomer)
		require.True(t, armed, table)
		require.Empty(t, l.Code, table)
		require.Equal(t, 1, e.metrics.count("acme-idp", SsoOutcomeServerError), "%s: %v", table, e.metrics.logins)
	}
}

func TestScimDeleteDuringSignIn(t *testing.T) {
	e, _, raw, u := scimLogin(t)
	ctx := t.Context()
	landing, verifier, _, _ := e.signIn(t, "acme-idp", "nia", newcomer)
	require.NotEmpty(t, landing.Code)
	// Commit after redemption read the exact link, before it records the session.
	deleted := false
	require.NoError(t, e.db().Callback().Query().After("gorm:query").Register("test:leaver", func(db *gorm.DB) {
		if !deleted && db.Statement.Table == "iam_identity_links" {
			deleted = true
			require.NoError(t, e.store.DeleteScimUser(ctx, e.m.secrets, raw, u.ID, u.Version))
		}
	}))
	got, err := e.m.CompleteSso(ctx, landing.Code, verifier)
	require.True(t, deleted)
	require.Error(t, err)
	require.Nil(t, got)
	require.False(t, e.membership(t, newcomer, "acme").Enabled)
}

func TestScimDeleteBeforeRedemption(t *testing.T) {
	e, d, raw, u := scimLogin(t)
	ctx := t.Context()
	l, verifier, _, _ := e.signIn(t, "acme-idp", "nia", newcomer)
	require.NotEmpty(t, l.Code)
	require.NoError(t, e.store.DeleteScimUser(ctx, e.m.secrets, raw, u.ID, u.Version))
	_, err := e.m.CompleteSso(ctx, l.Code, verifier)
	require.ErrorIs(t, err, ErrSsoCodeInvalid)
	// Neither turning off directory writes nor a changed address permits JIT reuse.
	require.NoError(t, e.sysDB().Model(d).Update("active", false).Error)
	l, _, _, _ = e.signIn(t, "acme-idp", "nia", linkedEmail)
	require.Empty(t, l.Code)
	_, err = e.store.IdentityByEmail(ctx, linkedEmail)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

func TestScimLeaverManualAccess(t *testing.T) {
	e, d, raw, u := scimLogin(t)
	ctx := t.Context()
	_, err := e.admin.SetPassword(ctx, newcomer, "pw-1")
	require.NoError(t, err)
	_, err = e.admin.AddMembership(ctx, newcomer, "acme", nil)
	require.NoError(t, err)
	_, password := e.login(t, newcomer, "pw-1")
	got, _ := e.signInOK(t, "acme-idp", "nia", newcomer)
	pair, err := e.m.SelectTenant(ctx, got.IdentityToken, "acme")
	require.NoError(t, err)
	oauth := e.oauthSession(t, got.IdentityToken)
	_, old := e.sessionOf(t, got.IdentityToken)
	in := u.ScimUserInput
	in.Active = false
	off, err := e.store.UpdateScimUser(ctx, e.m.secrets, raw, u.ID, u.Version, in)
	require.NoError(t, err)
	require.True(t, e.membership(t, newcomer, "acme").Enabled, "manual membership disabled")
	_, err = e.m.Refresh(ctx, password.RefreshToken)
	require.NoError(t, err)
	_, err = e.m.Refresh(ctx, pair.RefreshToken)
	require.ErrorIs(t, err, ErrInvalidToken, "refresh ignored revoked link")
	_, err = e.refreshOAuth(oauth.RefreshToken)
	assertOAuthErrorCode(t, err, "invalid_grant")
	_, err = e.store.UpdateScimUser(ctx, e.m.secrets, raw, u.ID, off.Version, u.ScimUserInput)
	require.NoError(t, err)
	link, err := e.store.LinkBySubject(ctx, d.ConnectionID, u.ExternalID)
	require.NoError(t, err)
	require.NotEqual(t, old.LinkID, link.ID, "reactivation reused link")
	_, err = e.m.SelectTenant(ctx, got.IdentityToken, "acme")
	require.ErrorIs(t, err, ErrInvalidToken)
	e.signInOK(t, "acme-idp", "nia", newcomer)
}

func TestScimDeleteAfterResolution(t *testing.T) {
	e, _, raw, u := scimLogin(t)
	ctx := t.Context()
	e.signInOK(t, "acme-idp", "nia", newcomer)
	require.True(t, e.membership(t, newcomer, "acme").Enabled)
	deleted := false
	require.NoError(t, e.db().Callback().Query().After("gorm:query").Register("test:resolved", func(db *gorm.DB) {
		if !deleted && db.Statement.Table == "iam_identity_links" {
			deleted = true
			require.NoError(t, e.store.DeleteScimUser(ctx, e.m.secrets, raw, u.ID, u.Version))
		}
	}))
	l, _, _, _ := e.signIn(t, "acme-idp", "nia", newcomer)
	require.True(t, deleted)
	require.Empty(t, l.Code)
	require.False(t, e.membership(t, newcomer, "acme").Enabled)
}

// Without the directory the connection's own rules decide again, for the people it held as well.
func TestScimSignInsDecideAgainAfterTheDirectoryIsDeleted(t *testing.T) {
	e, d, _, _ := scimLogin(t)
	e.mapping(t, "acme-idp", "acme", "ops", "writer")
	require.NoError(t, e.sysDB().Model(d).Update("grants_from_scim", true).Error)
	e.signInOK(t, "acme-idp", "nia", newcomer)
	require.Nil(t, e.membership(t, newcomer, "acme"))
	done, err := e.m.DeleteScimDirectory(t.Context(), "acme-idp", d.ID, "acme-idp")
	require.NoError(t, err)
	require.True(t, done)
	e.signInOK(t, "acme-idp", "nia", newcomer)
	require.Equal(t, []string{"writer"}, roleTokensOf(e.membership(t, newcomer, "acme")))
}
