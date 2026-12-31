// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func allowScimSaml(t *testing.T, s *Store, id uint, tenant string) {
	t.Helper()
	db := s.sys(t.Context())
	now := time.Now()
	require.NoError(t, db.Model(&SamlConnection{ConnectionID: id}).Updates(map[string]any{
		"enabled": true, "sso_url": "https://idp.example/sso", "sso_url_approved_at": now, "sso_url_approved_by": "op",
	}).Error)
	cert := SamlCertificate{ConnectionID: id, TenantId: tenant, Fingerprint: "f", KeyDigest: "k", Certificate: "c",
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour), State: SamlCertificateActive,
		StagedAt: now, StagedBy: "op", ConfirmedAt: &now, ConfirmedBy: "op"}
	require.NoError(t, db.Create(&cert).Error)
}

func scimFixture(t *testing.T) (*Store, secrets.SecretStore, *ScimDirectory) {
	t.Helper()
	ctx := t.Context()
	s, keys := newSsoFixture(t)
	ssoTenant(t, s, "acme")
	c, _ := samlConnectionFor(t, s, "acme-saml", "acme")
	allowScimSaml(t, s, c.ID, "acme")
	d, err := s.CreateScimDirectory(ctx, c.ID)
	require.NoError(t, err)
	return s, keys, d
}

func TestScimRotation(t *testing.T) {
	ctx := t.Context()
	s, keys, d := scimFixture(t)
	id, first, err := s.IssueScimToken(ctx, keys, d.ID, time.Hour, "admin")
	require.NoError(t, err)
	_, second, err := s.IssueScimToken(ctx, keys, d.ID, time.Hour, "admin")
	require.NoError(t, err)
	_, third, err := s.IssueScimToken(ctx, keys, d.ID, time.Hour, "admin")
	require.Error(t, err)
	require.Empty(t, third)
	for _, raw := range []string{first, second} {
		got, err := s.AuthenticateScim(ctx, keys, raw)
		require.NoError(t, err)
		require.Equal(t, d.ID, got.ID)
	}
	require.NoError(t, s.RevokeScimToken(ctx, d.ID, id))
	_, err = s.AuthenticateScim(ctx, keys, second)
	require.NoError(t, err)
	_, _, err = s.IssueScimToken(ctx, keys, d.ID, time.Hour, "admin")
	require.NoError(t, err)
}

func TestScimRevoked(t *testing.T) {
	ctx := t.Context()
	s, keys, d := scimFixture(t)
	id, raw, err := s.IssueScimToken(ctx, keys, d.ID, time.Hour, "admin")
	require.NoError(t, err)
	require.NoError(t, s.RevokeScimToken(ctx, d.ID, id))
	_, err = s.AuthenticateScim(ctx, keys, raw)
	require.ErrorIs(t, err, ErrScimDenied)
}

func TestScimExpired(t *testing.T) {
	ctx := t.Context()
	s, keys, d := scimFixture(t)
	id, raw, err := s.IssueScimToken(ctx, keys, d.ID, time.Hour, "admin")
	require.NoError(t, err)
	require.NoError(t, s.sys(ctx).Model(&ScimToken{}).Where("id = ?", id).Update("expires_at", time.Now().Add(-time.Hour)).Error)
	_, err = s.AuthenticateScim(ctx, keys, raw)
	require.ErrorIs(t, err, ErrScimDenied)
}

func TestScimTenantReuse(t *testing.T) {
	ctx := t.Context()
	s, keys := newSsoFixture(t)
	ssoTenant(t, s, "acme")
	c := ssoConnection(t, s, "acme-idp", IdpKindTenant)
	require.NoError(t, s.ReplaceConnectionTenants(ctx, c, []string{"acme"}))
	approveScimOidc(t, s, c)
	d, err := s.CreateScimDirectory(ctx, c.ID)
	require.NoError(t, err)
	_, raw, err := s.IssueScimToken(ctx, keys, d.ID, time.Hour, "admin")
	require.NoError(t, err)
	require.NoError(t, s.sys(ctx).Unscoped().Delete(&Tenant{}, d.TenantIncarnation).Error)
	ssoTenant(t, s, "acme")
	require.EqualValues(t, 1, count(t, s, &ScimToken{}))
	_, err = s.AuthenticateScim(ctx, keys, raw)
	require.ErrorIs(t, err, ErrScimDenied)
}

func TestScimTenantBoundary(t *testing.T) {
	ctx := t.Context()
	s, keys, d := scimFixture(t)
	ssoTenant(t, s, "other")
	c := ssoConnection(t, s, "other-idp", IdpKindTenant)
	require.NoError(t, s.ReplaceConnectionTenants(ctx, c, []string{"acme", "other"}))
	approveScimOidc(t, s, c)
	_, err := s.CreateScimDirectory(ctx, c.ID)
	require.Error(t, err)
	require.NoError(t, s.ReplaceConnectionTenants(ctx, c, []string{"other"}))
	other, err := s.CreateScimDirectory(ctx, c.ID)
	require.NoError(t, err)
	id, raw, err := s.IssueScimToken(ctx, keys, d.ID, time.Hour, "admin")
	require.NoError(t, err)
	require.Error(t, s.RevokeScimToken(ctx, other.ID, id))
	_, secret, _ := strings.Cut(raw, ".")
	_, err = s.AuthenticateScim(ctx, keys, fmt.Sprintf("%d.%s", other.ID, secret))
	require.ErrorIs(t, err, ErrScimDenied)
	_, err = s.LockScim(ctx, keys, raw)
	require.ErrorIs(t, err, gorm.ErrInvalidTransaction, "admitted with nothing to hold the locks")
	require.NoError(t, s.InTransaction(ctx, func(tx *Store) error {
		got, err := tx.LockScim(ctx, keys, raw)
		require.NoError(t, err)
		require.Equal(t, "acme", got.TenantId)
		require.Equal(t, d.TenantIncarnation, got.TenantIncarnation)
		return nil
	}))
	require.NoError(t, s.sys(ctx).Model(d).Update("active", false).Error)
	_, err = s.AuthenticateScim(ctx, keys, raw)
	require.ErrorIs(t, err, ErrScimDenied)
	require.NoError(t, s.sys(ctx).Where("tenant_id = ?", "acme").Delete(&IdpConnectionTenant{}).Error)
	require.Zero(t, count(t, s, &ScimToken{}))
	require.EqualValues(t, 1, count(t, s, &ScimDirectory{}))
}

func TestScimBearerNeverStoredOrLogged(t *testing.T) {
	ctx := t.Context()
	s, keys, d := scimFixture(t)
	var trace bytes.Buffer
	s.db.Database.Logger = logger.New(log.New(&trace, "", 0), logger.Config{LogLevel: logger.Info})
	_, raw, err := s.IssueScimToken(ctx, keys, d.ID, time.Hour, "admin")
	require.NoError(t, err)
	_, secret, ok := strings.Cut(raw, ".")
	require.True(t, ok)
	entropy, err := base64.RawURLEncoding.DecodeString(secret)
	require.NoError(t, err)
	require.Len(t, entropy, 32)
	var rows []map[string]any
	require.NoError(t, s.sys(ctx).Table("iam_scim_tokens").Find(&rows).Error)
	require.Len(t, rows, 1)
	require.False(t, strings.Contains(fmt.Sprint(rows), secret), "stored clear bearer")
	_, err = s.AuthenticateScim(ctx, keys, raw)
	require.False(t, bytes.Contains(trace.Bytes(), []byte(secret)), "logged clear bearer")
	require.NoError(t, err)
}

// Neither call says which tenant it is that is not there.
func TestScimRefusalDoesNotNameTheTenant(t *testing.T) {
	ctx := t.Context()
	s, keys, d := scimFixture(t)
	c, _ := samlConnectionFor(t, s, "second", "acme")
	allowScimSaml(t, s, c.ID, "acme")
	for _, gone := range []string{"enabled = false", "enabled = true, purge_state = 'purging'"} {
		require.NoError(t, s.sys(ctx).Exec("UPDATE iam_tenants SET "+gone+" WHERE token = 'acme'").Error)
		_, _, err := s.IssueScimToken(ctx, keys, d.ID, time.Hour, "admin")
		require.Equal(t, ErrScimDenied, err)
		_, err = s.CreateScimDirectory(ctx, c.ID)
		require.Equal(t, ErrScimDenied, err)
	}
}

func approveScimOidc(t *testing.T, s *Store, c *IdpConnection) {
	t.Helper()
	require.NoError(t, s.sys(t.Context()).Model(c).Updates(map[string]any{"enabled": true, "discovery_approved_at": time.Now()}).Error)
}

func TestScimDisabledOidc(t *testing.T) {
	ctx := t.Context()
	s, keys := newSsoFixture(t)
	ssoTenant(t, s, "acme")
	c := ssoConnection(t, s, "oidc", IdpKindTenant)
	require.NoError(t, s.ReplaceConnectionTenants(ctx, c, []string{"acme"}))
	approveScimOidc(t, s, c)
	d, err := s.CreateScimDirectory(ctx, c.ID)
	require.NoError(t, err)
	_, raw, err := s.IssueScimToken(ctx, keys, d.ID, time.Hour, "op")
	require.NoError(t, err)
	for col, value := range map[string]any{"enabled": false, "discovery_approved_at": nil} {
		approveScimOidc(t, s, c)
		require.NoError(t, s.sys(ctx).Model(c).Update(col, value).Error)
		_, err = s.AuthenticateScim(ctx, keys, raw)
		require.ErrorIs(t, err, ErrScimDenied, col)
		_, _, err = s.CreateScimGroup(ctx, keys, raw, ScimGroupInput{DisplayName: "ops"}, nil)
		require.ErrorIs(t, err, ErrScimDenied, col)
	}
}

// A provider that is told "not found" may take it that its people are gone. So only a refusal is a
// refusal, and a store that does not answer is an error of its own.
func TestScimAStoreThatFailsIsNotARefusal(t *testing.T) {
	for _, table := range []string{"iam_idp_connections", "iam_idp_connection_tenants", "iam_tenants", "iam_scim_directories", "secrets", "iam_scim_tokens"} {
		t.Run(table, func(t *testing.T) {
			ctx := t.Context()
			s, keys, d := scimFixture(t)
			_, raw, err := s.IssueScimToken(ctx, keys, d.ID, time.Hour, "op")
			require.NoError(t, err)
			down := errors.New("the store is down")
			require.NoError(t, s.sys(ctx).Callback().Query().Before("gorm:query").Register("test:down", func(q *gorm.DB) {
				if q.Statement.Table == table {
					_ = q.AddError(down)
				}
			}))
			_, err = s.AuthenticateScim(ctx, keys, raw)
			require.ErrorIs(t, err, down)
			require.NotErrorIs(t, err, ErrScimDenied)
			err = s.WithScimRead(ctx, keys, raw, d.ID, func(context.Context, *ScimDirectory) error { return nil })
			require.ErrorIs(t, err, down)
			require.NotErrorIs(t, err, ErrScimDenied)
		})
	}
	ctx := t.Context()
	s, keys, d := scimFixture(t)
	secret := strings.Repeat("A", 43)
	for _, raw := range []string{"", "x", "0." + secret, "99." + secret, fmt.Sprintf("%d.%s", d.ID, secret), "18446744073709551615." + secret} {
		_, err := s.AuthenticateScim(ctx, keys, raw)
		require.ErrorIs(t, err, ErrScimDenied, raw)
	}
	// Losing the key all digests use is not the caller's doing.
	_, raw, err := s.IssueScimToken(ctx, keys, d.ID, time.Hour, "op")
	require.NoError(t, err)
	require.NoError(t, s.sys(ctx).Exec("DELETE FROM secrets").Error)
	_, err = s.AuthenticateScim(ctx, keys, raw)
	require.ErrorIs(t, err, secrets.ErrSecretNotFound)
	require.NotErrorIs(t, err, ErrScimDenied)
}

// A second tenant would leave what the directory gave in the first with nobody who can take it
// away. Giving the tenant up takes everything along, and is how a directory is retired.
func TestScimAConnectionWithADirectoryServesItsTenantOnly(t *testing.T) {
	ctx := t.Context()
	s, keys := newSsoFixture(t)
	ssoTenant(t, s, "acme")
	ssoTenant(t, s, "other")
	c := ssoConnection(t, s, "oidc", IdpKindTenant)
	set := func(tenants ...string) error { return s.ReplaceConnectionTenants(ctx, c, tenants) }
	require.NoError(t, set("acme", "other"))
	require.NoError(t, set("acme"))
	_, err := s.AddIdpDomain(ctx, c.ID, "example.com", "op")
	require.NoError(t, err)
	approveScimOidc(t, s, c)
	for _, next := range [][]string{{}, {"other"}} {
		require.NoError(t, set("acme"))
		d, err := s.CreateScimDirectory(ctx, c.ID)
		require.NoError(t, err)
		_, raw, err := s.IssueScimToken(ctx, keys, d.ID, time.Hour, "op")
		require.NoError(t, err)
		r := Role{Token: fmt.Sprint("crew", len(next)), Scope: ScopeTenant}
		require.NoError(t, s.CreateRole(ctx, &r))
		require.NoError(t, s.ReplaceIdpRoleMappings(ctx, c.ID, "acme", []IdpRoleMapping{{GroupValue: "ops", RoleID: r.ID}}))
		name := fmt.Sprint("user", len(next))
		u, _, err := s.CreateScimUser(ctx, keys, raw, ScimUserInput{ExternalID: name, UserName: name + "@example.com", Active: true})
		require.NoError(t, err)
		_, _, err = s.CreateScimGroup(ctx, keys, raw, ScimGroupInput{ExternalID: "ops", DisplayName: "ops"}, []string{u.ID})
		require.NoError(t, err)
		require.NoError(t, s.SetScimGrants(ctx, d.ID, true))

		err = set("acme", "other")
		require.ErrorIs(t, err, ErrScimOneTenant)
		require.NoError(t, set("acme"))
		_, err = s.AuthenticateScim(ctx, keys, raw)
		require.NoError(t, err)

		require.NoError(t, set(next...))
		m, err := s.MembershipByIdentityTenant(ctx, u.IdentityID, "acme")
		require.NoError(t, err)
		require.False(t, m.Enabled)
		require.Zero(t, count(t, s, &ScimDirectory{}))
		require.Zero(t, count(t, s, &ScimToken{}))
		_, err = s.AuthenticateScim(ctx, keys, raw)
		require.ErrorIs(t, err, ErrScimDenied)
	}
	require.NoError(t, set("acme", "other"))
}

// The tenant of a SAML connection is fixed, so its directory is retired with the connection.
func TestScimDeletingAConnectionRetiresItsDirectory(t *testing.T) {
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
	u, _, err := s.CreateScimUser(ctx, keys, raw, ScimUserInput{ExternalID: "nia", UserName: "nia@example.com", Active: true})
	require.NoError(t, err)
	_, _, err = s.CreateScimGroup(ctx, keys, raw, ScimGroupInput{ExternalID: "ops", DisplayName: "ops"}, []string{u.ID})
	require.NoError(t, err)

	require.NoError(t, s.DeleteIdpConnection(ctx, keys, c))
	for _, model := range []any{&ScimDirectory{}, &ScimToken{}, &ScimUser{}, &ScimGroup{}} {
		require.Zero(t, count(t, s, model), "%T", model)
	}
	_, err = s.IdentityByID(ctx, u.IdentityID)
	require.NoError(t, err, "the account stays")
	_, err = s.AuthenticateScim(ctx, keys, raw)
	require.ErrorIs(t, err, ErrScimDenied)
}
