// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"encoding/base64"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// earlierIdpConnection is iam_idp_connections as a pod of the release before SAML knows it:
// its columns, frozen. It must never gain Protocol; the point is that such a pod does not.
type earlierIdpConnection struct {
	ID                   uint `gorm:"primarykey"`
	CreatedAt            time.Time
	UpdatedAt            time.Time
	Token, Name, Kind    string
	Enabled              bool
	Issuer, ClientID     string
	ClientSecretRef      string
	Scopes               []string `gorm:"serializer:json"`
	EmailClaim           string
	GroupsClaim          string
	RequiredClaims       map[string]string `gorm:"serializer:json"`
	RequiredAmr          []string          `gorm:"serializer:json"`
	JitEnabled           bool
	DefaultTenantRoles   []string `gorm:"serializer:json"`
	SessionMaxAgeSeconds int
	ProviderSignOut      bool
	CaBundle             string
	DiscoverySnapshot    *DiscoverySnapshot `gorm:"serializer:json"`
	DiscoveryApprovedAt  *time.Time
	DiscoveryApprovedBy  string
}

func (earlierIdpConnection) TableName() string { return "iam_idp_connections" }

// earlierUsable is that pod's whole decision to begin, complete and redeem a sign-in.
func earlierUsable(c earlierIdpConnection) bool {
	return c.Enabled && c.DiscoverySnapshot != nil && c.DiscoveryApprovedAt != nil
}

// samlSealed is a real secret store over the store's own database.
func samlSealed(t *testing.T, s *Store) secrets.SecretStore {
	t.Helper()
	sealed, err := secrets.NewFromConfig(context.Background(),
		config.SecretsConfiguration{RootKey: base64.StdEncoding.EncodeToString(make([]byte, 32))}, s.db.Database)
	require.NoError(t, err)
	return sealed
}

func samlConnectionFor(t *testing.T, s *Store, token, tenant string) (*IdpConnection, *SamlConnection) {
	t.Helper()
	c := &IdpConnection{Token: token, Name: token, Kind: IdpKindTenant}
	settings := &SamlConnection{TenantId: tenant}
	_, err := s.CreateSamlConnection(context.Background(), samlSealed(t, s), []byte("key"), c, settings,
		SamlProposal{EntityID: "https://" + token + ".idp.example/entity"}, "admin")
	require.NoError(t, err)
	return c, settings
}

func (s *Store) earlier(t *testing.T, id uint) earlierIdpConnection {
	t.Helper()
	var c earlierIdpConnection
	require.NoError(t, s.sys(context.Background()).First(&c, id).Error)
	return c
}

// An insert that does not name the protocol, which is every insert an earlier pod makes, is an
// OpenID Connect connection, and this release goes on treating it as one.
func TestAnEarlierPodsInsertIsAnOidcConnection(t *testing.T) {
	s := newSsoStore(t)
	now := time.Now()
	old := earlierIdpConnection{Token: "old", Name: "Old", Kind: "tenant", Enabled: true, Issuer: "https://idp.example",
		ClientID: "cid", EmailClaim: "email", SessionMaxAgeSeconds: 43200, JitEnabled: true,
		DiscoverySnapshot: &DiscoverySnapshot{Issuer: "https://idp.example"}, DiscoveryApprovedAt: &now}
	require.NoError(t, s.sys(context.Background()).Create(&old).Error)
	got, err := s.IdpConnectionByToken(context.Background(), "old")
	require.NoError(t, err)
	require.Equal(t, IdpProtocolOidc, got.Protocol)
	require.True(t, got.Enabled)
}

// 🔴 The rolling-upgrade guarantee: an earlier pod refuses a SAML row by its own rules, and
// nothing that pod can write changes that.
func TestAnEarlierPodRefusesASamlConnectionAndCannotMakeItUsable(t *testing.T) {
	s := newSsoStore(t)
	ssoTenant(t, s, "acme")
	c, _ := samlConnectionFor(t, s, "acme-saml", "acme")
	db := s.sys(context.Background())

	row := s.earlier(t, c.ID)
	require.False(t, earlierUsable(row))
	// Its session check reads only this, so a session is refused there too, and it does not
	// count the connection as a way into a tenant that requires single sign-on.
	require.False(t, row.Enabled)

	now := time.Now()
	for name, write := range map[string]map[string]any{
		"enabling it":                     {"enabled": true},
		"approving its discovery":         {"discovery_approved_at": now},
		"storing a fetched discovery":     {"discovery_snapshot": `{"issuer":"x"}`},
		"just-in-time provisioning":       {"jit_enabled": true},
		"turning it into an instance one": {"kind": "instance"},
		"an unknown protocol":             {"protocol": "wsfed"},
	} {
		require.Error(t, db.Model(&earlierIdpConnection{}).Where("id = ?", c.ID).Updates(write).Error, name)
	}
	// A control: the same statement shape works on a column that carries no trust.
	require.NoError(t, db.Model(&earlierIdpConnection{}).Where("id = ?", c.ID).Updates(map[string]any{"name": "New"}).Error)
	require.False(t, earlierUsable(s.earlier(t, c.ID)))
}

// The SAML settings go with the row they hang off, whichever release removes it: an earlier
// pod's delete and tenant change do not name the new tables.
func TestSamlSettingsGoWithTheConnectionAndWithItsTenant(t *testing.T) {
	for name, remove := range map[string]func(db *gorm.DB, id uint) error{
		"connection deleted": func(db *gorm.DB, id uint) error {
			if err := db.Exec("DELETE FROM iam_idp_connection_tenants WHERE connection_id = ?", id).Error; err != nil {
				return err
			}
			return db.Exec("DELETE FROM iam_idp_connections WHERE id = ?", id).Error
		},
		"tenant no longer served": func(db *gorm.DB, id uint) error {
			return db.Exec("DELETE FROM iam_idp_connection_tenants WHERE connection_id = ? AND tenant_id = 'acme'", id).Error
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSsoStore(t)
			ssoTenant(t, s, "acme")
			c, _ := samlConnectionFor(t, s, "acme-saml", "acme")
			require.EqualValues(t, 1, count(t, s, &SamlConnection{}))
			require.NoError(t, remove(s.sys(context.Background()), c.ID))
			require.Zero(t, count(t, s, &SamlConnection{}))
		})
	}
}

func TestASamlConnectionIsBoundToOneLiveTenant(t *testing.T) {
	s := newSsoStore(t)
	ctx := context.Background()
	ssoTenant(t, s, "acme")
	c, settings := samlConnectionFor(t, s, "acme-saml", "acme")
	tenant, err := s.TenantByToken(ctx, "acme")
	require.NoError(t, err)
	require.Equal(t, tenant.ID, settings.TenantIncarnation)
	served, err := s.ConnectionTenants(ctx, c.ID)
	require.NoError(t, err)
	require.Equal(t, []string{"acme"}, served)

	for _, bad := range []string{"nobody", "leaving"} {
		if bad == "leaving" {
			ssoTenant(t, s, bad)
			require.NoError(t, s.sys(ctx).Model(&Tenant{}).Where("token = ?", bad).Update("purge_state", "purging").Error)
		}
		_, err := s.CreateSamlConnection(ctx, samlSealed(t, s), []byte("key"), &IdpConnection{Token: bad, Name: bad, Kind: IdpKindTenant}, &SamlConnection{TenantId: bad}, SamlProposal{EntityID: "x"}, "admin")
		require.ErrorIs(t, err, ErrUnknownTenant, bad)
		_, err = s.IdpConnectionByToken(ctx, bad)
		require.ErrorIs(t, err, gorm.ErrRecordNotFound, "the refused connection left a row")
	}
	_, err = s.CreateSamlConnection(ctx, samlSealed(t, s), []byte("key"), &IdpConnection{Token: "i", Name: "i", Kind: IdpKindInstance},
		&SamlConnection{TenantId: "acme"}, SamlProposal{EntityID: "x"}, "admin")
	require.ErrorIs(t, err, ErrInvalidIdpConnection)
	require.ErrorIs(t, s.CreateIdpConnection(ctx, &IdpConnection{Token: "p", Name: "p", Kind: IdpKindTenant, Protocol: IdpProtocolSaml}), ErrInvalidIdpConnection)
}

// A trust change whose row went away while it was judged is refused, not reported as done.
func TestASamlTrustChangeThatMeetsNoRowIsRefused(t *testing.T) {
	s := newSsoStore(t)
	ssoTenant(t, s, "acme")
	c, _ := samlConnectionFor(t, s, "acme-saml", "acme")
	_, _, err := s.changeSamlTrust(context.Background(), c.ID, false, func(tx *gorm.DB, _ *IdpConnection, t *samlTrust) (bool, error) {
		return true, tx.Exec("DELETE FROM iam_saml_connections").Error
	})
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	require.EqualValues(t, 1, count(t, s, &SamlConnection{}), "the refused change was kept")
}

// A SAML connection does not count among the OpenID Connect ones a tenant can sign in through,
// even if its row were enabled, which the database refuses unless told not to check.
func TestASamlConnectionIsNoWayInForATenantThatRequiresSso(t *testing.T) {
	s := newSsoStore(t)
	ssoTenant(t, s, "acme")
	c, _ := samlConnectionFor(t, s, "acme-saml", "acme")
	db := s.sys(context.Background())
	require.NoError(t, db.Exec("PRAGMA ignore_check_constraints = ON").Error)
	require.NoError(t, db.Exec("UPDATE iam_idp_connections SET enabled = true WHERE id = ?", c.ID).Error)
	n, err := s.CountEnabledConnectionsServing(context.Background(), "acme", 0)
	require.NoError(t, err)
	require.Zero(t, n)
}

// An assertion is used once on its connection. What has ended is cleared away, and by then its
// own date refuses it here too, however long ago it was checked.
func TestASamlAssertionIsUsedOnce(t *testing.T) {
	s := newSsoStore(t)
	ctx := context.Background()
	ssoTenant(t, s, "acme")
	_, one := samlConnectionFor(t, s, "one", "acme")
	_, two := samlConnectionFor(t, s, "two", "acme")
	later := time.Now().Add(time.Hour)
	ids := func() []string {
		var out []string
		require.NoError(t, s.sys(ctx).Model(&SamlAssertion{}).Order("connection_id, assertion_id").Pluck("assertion_id", &out).Error)
		return out
	}
	require.NoError(t, s.UseSamlAssertion(ctx, one, "a", later))
	require.ErrorIs(t, s.UseSamlAssertion(ctx, one, "a", later), ErrSamlReplayed)
	require.ErrorIs(t, s.UseSamlAssertion(ctx, one, "a", later.Add(time.Hour)), ErrSamlReplayed)
	require.NoError(t, s.UseSamlAssertion(ctx, two, "a", later), "another provider's IDs are its own")
	require.ErrorIs(t, s.UseSamlAssertion(ctx, one, "late", time.Now().Add(-time.Millisecond)), ErrSamlReplayed)
	require.Equal(t, []string{"a", "a"}, ids())

	require.NoError(t, s.sys(ctx).Model(&SamlAssertion{}).Where("connection_id = ?", one.ConnectionID).Update("expires_at", time.Now().Add(-time.Second)).Error)
	require.NoError(t, s.UseSamlAssertion(ctx, one, "b", later))
	require.Equal(t, []string{"b", "a"}, ids(), "only what has ended goes")
}
