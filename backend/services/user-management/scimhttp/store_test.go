// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package scimhttp

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/internal/iamtest"
	"github.com/devicechain-io/dc-user-management/schema"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type storeClient struct {
	t         *testing.T
	db        *gorm.DB
	store     *iam.Store
	keys      secrets.SecretStore
	raw, path string
	id        uint
}

// storeFixture serves one directory of the real store. path is where its people or groups are.
func storeFixture(t *testing.T, kind string) *storeClient {
	t.Helper()
	ctx := t.Context()
	db := sqlitetest.OpenMemory(t, nil, "_pragma=foreign_keys(1)")
	iamtest.Tables(t, db)
	for _, m := range schema.Migrations {
		require.NoError(t, m.Migrate(db), m.ID)
	}
	require.NoError(t, secrets.NewSecretStoreSchema().Migrate(db))
	var tier iam.TenantTier
	require.NoError(t, db.First(&tier).Error)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, rdb.RegisterTokenGrammar(db))
	key := make([]byte, 32)
	_, err := rand.Read(key)
	require.NoError(t, err)
	keys, err := secrets.NewFromConfig(ctx, config.SecretsConfiguration{RootKey: base64.StdEncoding.EncodeToString(key)}, db)
	require.NoError(t, err)
	s := iam.NewStore(&rdb.RdbManager{Database: db})
	require.NoError(t, s.CreateTenant(ctx, &iam.Tenant{Token: "acme", TierID: tier.ID, Enabled: true}))
	c := &iam.IdpConnection{Token: "oidc", Name: "oidc", Kind: iam.IdpKindTenant, Issuer: "https://idp.example", ClientID: "cid"}
	require.NoError(t, s.CreateIdpConnection(ctx, c))
	require.NoError(t, s.ReplaceConnectionTenants(ctx, c, []string{"acme"}))
	require.NoError(t, db.WithContext(core.WithSystemContext(ctx)).Model(c).Updates(map[string]any{"enabled": true, "discovery_approved_at": time.Now()}).Error)
	d, err := s.CreateScimDirectory(ctx, c.ID)
	require.NoError(t, err)
	_, err = s.AddIdpDomain(ctx, c.ID, "example.com", "admin")
	require.NoError(t, err)
	_, raw, err := s.IssueScimToken(ctx, keys, d.ID, time.Hour, "admin")
	require.NoError(t, err)
	return &storeClient{t, db, s, keys, raw, fmt.Sprintf("/scim/v2/%d/%s", d.ID, kind), d.ID}
}

func (c *storeClient) call(method, path, body, match string, status int) *httptest.ResponseRecorder {
	c.t.Helper()
	r := request(method, c.path+path, body)
	r.Header.Set("Authorization", "Bearer "+c.raw)
	if match != "" {
		r.Header.Set("If-Match", match)
	}
	w := serve(New(&StoreService{Store: c.store, Keys: c.keys}, base, nil), r)
	require.Equal(c.t, status, w.Code, "%s %s: %s", method, path, w.Body)
	return w
}
