// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestProviderRealmRefusesInstanceRows(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	store := NewStore(&rdb.RdbManager{Database: db})
	tables := []string{"iam_identities", "iam_tenants", "iam_memberships", "iam_roles", "iam_invitations", "iam_idp_connections", "iam_identity_links", "iam_service_accounts", "iam_oauth_clients"}
	require.Error(t, store.CheckProviderRealm(t.Context(), nil))
	for _, table := range tables {
		create := "CREATE TABLE " + table + " (password_from_invitation boolean)"
		require.NoError(t, db.Exec(create).Error)
	}
	require.NoError(t, store.CheckProviderRealm(t.Context(), nil))
	for _, table := range tables {
		insert := "INSERT INTO " + table + " VALUES (true)"
		clearTable := "DELETE FROM " + table
		require.NoError(t, db.Exec(insert).Error)
		require.Error(t, store.CheckProviderRealm(t.Context(), nil), table)
		require.NoError(t, db.Exec(clearTable).Error)
	}
}

// With sign-in off no client may exist. With it on only the configured registration must exist,
// and any difference in it refuses the realm, as does a second client beside it.
func TestProviderRealmAdmitsOnlyTheConfiguredClient(t *testing.T) {
	login := &ProviderClient{ClientID: "fleet-console", Callback: "https://console.example/callback"}
	exact := func() *OAuthClient {
		return &OAuthClient{ClientId: login.ClientID, RedirectURIs: []string{login.Callback}, Scopes: []string{"openid"}, Enabled: true}
	}
	check := func(t *testing.T, login *ProviderClient, clients ...*OAuthClient) error {
		t.Helper()
		db := sqlitetest.OpenMemory(t, nil)
		require.NoError(t, db.AutoMigrate(&Tenant{}, &Membership{}, &Role{}, &Invitation{}, &IdpConnection{},
			&IdentityLink{}, &ServiceAccount{}, &Identity{}, &OAuthClient{}))
		for _, c := range clients {
			require.NoError(t, db.Create(c).Error)
		}
		return NewStore(&rdb.RdbManager{Database: db}).CheckProviderRealm(t.Context(), login)
	}
	require.NoError(t, check(t, login, exact()))
	require.Error(t, check(t, login), "refuse startup before the signer can be minted")
	require.NoError(t, check(t, nil), "keys-only startup needs no client")
	require.Error(t, check(t, nil, exact()), "sign-in is off")
	for name, change := range map[string]func(*OAuthClient){
		"client":       func(c *OAuthClient) { c.ClientId = "other" },
		"callback":     func(c *OAuthClient) { c.RedirectURIs = []string{"https://other.example/callback"} },
		"two":          func(c *OAuthClient) { c.RedirectURIs = append(c.RedirectURIs, "https://other.example/callback") },
		"scope":        func(c *OAuthClient) { c.Scopes = []string{"openid", "read-only"} },
		"confidential": func(c *OAuthClient) { c.SecretHash = "hash" },
		"disabled":     func(c *OAuthClient) { c.Enabled = false },
		"deleted":      func(c *OAuthClient) { c.DeletedAt = gorm.DeletedAt{Time: time.Now(), Valid: true} },
	} {
		t.Run(name, func(t *testing.T) {
			c := exact()
			change(c)
			require.Error(t, check(t, login, c))
		})
	}
	second := exact()
	second.ClientId = "second"
	require.Error(t, check(t, login, exact(), second))
	require.Error(t, check(t, login, second, exact()))
}
