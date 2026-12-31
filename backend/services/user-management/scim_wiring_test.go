// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	microconfig "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/devicechain-io/dc-user-management/config"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/schema"
	"github.com/stretchr/testify/require"
)

const scimIssuer = "https://iot.example.com/api/user-management"

func scimSwitch(t *testing.T, value string) func(string) string {
	return func(name string) string {
		require.Equal(t, config.ScimPreviewEnv, name)
		return value
	}
}

// The SCIM address is served on an instance that has a public address and opted in, on the
// public side only. A value nobody can have meant stops the service, with or without an address.
func TestScimIsServedOnlyWhereItIsSwitchedOn(t *testing.T) {
	paths := []string{"/scim/v2", "/scim/v2/", "/scim/v2/1/Users"}
	for _, c := range []struct {
		issuer, value string
		served        bool
	}{
		{scimIssuer, "true", true}, {scimIssuer, "", false}, {scimIssuer, "false", false}, {"", "true", false},
	} {
		ms := newUserManagementForRoutes(t, c.issuer)
		registerKeyHandlers()
		registerOAuthHandlersIfEnabled()
		registerSsoHandlersIfEnabled()
		require.NoError(t, registerScimHandlerIfEnabled(nil, scimSwitch(t, c.value)))
		for _, path := range paths {
			require.Equal(t, c.served, registeredPattern(ms, path) != "", "%+v %s", c, path)
			w := httptest.NewRecorder()
			ms.Mux().ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
			require.Equal(t, http.StatusNotFound, w.Code, "%+v %s", c, path)
			_, pattern := internalAuthMux().Handler(httptest.NewRequest(http.MethodGet, path, nil))
			require.Empty(t, pattern, path)
		}
	}
	for _, issuer := range []string{scimIssuer, ""} {
		for _, bad := range []string{"TRUE", "1", "yes"} {
			newUserManagementForRoutes(t, issuer)
			require.Error(t, registerScimHandlerIfEnabled(nil, scimSwitch(t, bad)), bad)
		}
	}
}

// What stands at the address asks the identity store: a token opens its own directory, anything
// else is "not found", and a store that cannot answer is never "not found".
func TestScimAsksTheIdentityStore(t *testing.T) {
	ctx := core.WithSystemContext(t.Context())
	db := sqlitetest.OpenMemory(t, nil)
	for _, m := range schema.Migrations {
		require.NoError(t, m.Migrate(db), m.ID)
	}
	require.NoError(t, secrets.NewSecretStoreSchema().Migrate(db))
	root := make([]byte, 32)
	_, err := rand.Read(root)
	require.NoError(t, err)
	keys, err := secrets.NewFromConfig(ctx, microconfig.SecretsConfiguration{RootKey: base64.StdEncoding.EncodeToString(root)}, db)
	require.NoError(t, err)

	ms := newUserManagementForRoutes(t, scimIssuer)
	prev := RdbManager
	t.Cleanup(func() { RdbManager = prev })
	RdbManager = &rdb.RdbManager{Database: db}
	store := newIAMStore()
	var tier iam.TenantTier
	require.NoError(t, db.WithContext(ctx).First(&tier).Error)
	require.NoError(t, store.CreateTenant(ctx, &iam.Tenant{Token: "acme", TierID: tier.ID, Enabled: true}))
	c := &iam.IdpConnection{Token: "oidc", Name: "oidc", Kind: iam.IdpKindTenant, Issuer: "https://idp.example", ClientID: "cid"}
	require.NoError(t, store.CreateIdpConnection(ctx, c))
	require.NoError(t, store.ReplaceConnectionTenants(ctx, c, []string{"acme"}))
	require.NoError(t, db.WithContext(ctx).Model(c).Updates(map[string]any{"enabled": true, "discovery_approved_at": time.Now()}).Error)
	d, err := store.CreateScimDirectory(ctx, c.ID)
	require.NoError(t, err)
	id, raw, err := store.IssueScimToken(ctx, keys, d.ID, time.Hour, "op")
	require.NoError(t, err)

	require.NoError(t, registerScimHandlerIfEnabled(keys, scimSwitch(t, "true")))
	path := fmt.Sprintf("/scim/v2/%d/ServiceProviderConfig", d.ID)
	get := func() *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Header.Set("Authorization", "Bearer "+raw)
		w := httptest.NewRecorder()
		ms.Mux().ServeHTTP(w, r)
		return w
	}
	w := get()
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), scimIssuer+path)

	require.NoError(t, store.RevokeScimToken(ctx, d.ID, id))
	require.Equal(t, http.StatusNotFound, get().Code)

	conn, err := db.DB()
	require.NoError(t, err)
	require.NoError(t, conn.Close())
	require.Equal(t, http.StatusServiceUnavailable, get().Code)
}
