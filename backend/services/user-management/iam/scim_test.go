// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"log"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/stretchr/testify/require"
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
	require.ErrorIs(t, err, ErrScimDenied)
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
