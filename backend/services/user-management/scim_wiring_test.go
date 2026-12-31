// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	microconfig "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/identity"
	"github.com/devicechain-io/dc-user-management/schema"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/stretchr/testify/require"
)

const scimIssuer = "https://iot.example.com/api/user-management"

func switchScim(t *testing.T, value string) {
	t.Helper()
	require.NoError(t, configureScim(IdentityManager, func(name string) string {
		require.Equal(t, "DC_SCIM_PREVIEW", name, "the chart sets this name")
		return value
	}))
}

// The SCIM address is served on an instance that has a public address and opted in, on the
// public side only. A value nobody can have meant stops the service.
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
		switchScim(t, c.value)
		require.NoError(t, registerScimHandlerIfEnabled(nil))
		for _, path := range paths {
			require.Equal(t, c.served, registeredPattern(ms, path) != "", "%+v %s", c, path)
			w := httptest.NewRecorder()
			ms.Mux().ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
			require.Equal(t, http.StatusNotFound, w.Code, "%+v %s", c, path)
			_, pattern := internalAuthMux().Handler(httptest.NewRequest(http.MethodGet, path, nil))
			require.Empty(t, pattern, path)
		}
	}
	for _, bad := range []string{"TRUE", "1", "yes"} {
		require.Error(t, configureScim(&identity.Manager{}, func(string) string { return bad }), bad)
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

	switchScim(t, "true")
	require.NoError(t, registerScimHandlerIfEnabled(keys))
	path := fmt.Sprintf("/scim/v2/%d/ServiceProviderConfig", d.ID)
	require.Equal(t, scimIssuer+path, identity.ScimEndpoint(scimIssuer, d.ID)+"/ServiceProviderConfig", "what the operator is shown is what is served")
	get := func() *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Header.Set("Authorization", "Bearer "+raw)
		w := httptest.NewRecorder()
		ms.Mux().ServeHTTP(w, r)
		return w
	}
	w := get()
	require.Equal(t, http.StatusOK, w.Code)
	people := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/scim/v2/%d/Users", d.ID), nil)
	r.Header.Set("Authorization", "Bearer "+raw)
	ms.Mux().ServeHTTP(people, r)
	require.Equal(t, http.StatusOK, people.Code, "the handler has the store: %s", people.Body)
	require.Contains(t, w.Body.String(), scimIssuer+path)

	require.NoError(t, store.RevokeScimToken(ctx, d.ID, id))
	require.Equal(t, http.StatusNotFound, get().Code)

	conn, err := db.DB()
	require.NoError(t, err)
	require.NoError(t, conn.Close())
	require.Equal(t, http.StatusServiceUnavailable, get().Code)
}

// Behind an ingress nobody named, all callers are one source and share its limit. The operator is told.
func TestScimWarnsWhenAllCallersShareOneLimit(t *testing.T) {
	for _, c := range []struct {
		value   string
		proxies []string
		warned  bool
	}{{"true", nil, true}, {"true", []string{"10.0.0.0/8"}, false}, {"", nil, false}} {
		ms := newUserManagementForRoutes(t, scimIssuer)
		ms.InstanceConfiguration.Infrastructure.Http.TrustedProxies = c.proxies
		switchScim(t, c.value)
		var out bytes.Buffer
		prev := log.Logger
		log.Logger = zerolog.New(&out)
		err := registerScimHandlerIfEnabled(nil)
		log.Logger = prev
		require.NoError(t, err)
		require.Equal(t, c.warned, strings.Contains(out.String(), "infrastructure.http.trustedProxies"), "%+v: %s", c, out.String())
	}
}
