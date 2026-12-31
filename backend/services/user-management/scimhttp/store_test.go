// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package scimhttp

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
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

// Somebody deletes the row after the request has read it and before it holds the lock. That is a
// changed resource, not an outage the provider should wait out.
func TestARowDeletedDuringTheRequestIsAChange(t *testing.T) {
	const patch = `{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],"Operations":[%s]}`
	for kind, c := range map[string]struct{ table, create, edit, gone string }{
		"Groups": {"iam_scim_groups", `{"schemas":["urn:ietf:params:scim:schemas:core:2.0:Group"],"displayName":"Ops"}`,
			`{"op":"replace","path":"displayName","value":"New"}`, "DELETE FROM iam_scim_groups"},
		"Users": {"iam_scim_users", `{"schemas":["urn:ietf:params:scim:schemas:core:2.0:User"],"externalId":"nia","userName":"nia@example.com","active":true}`,
			`{"op":"replace","path":"active","value":false}`, "UPDATE iam_scim_users SET deleted_at = CURRENT_TIMESTAMP, active = false, version = version + 1"},
	} {
		t.Run(kind, func(t *testing.T) {
			f := storeFixture(t, kind)
			var made struct{ ID string }
			require.NoError(t, json.Unmarshal(f.call("POST", "", c.create, "", 201).Body.Bytes(), &made))
			writing, raced := false, 0
			require.NoError(t, f.db.Callback().Query().Before("gorm:query").Register("test:gone", func(db *gorm.DB) {
				// The deletion rolls back with the refused write, so each request meets it anew.
				// Only a write's lookup locks the row (a group) or also finds a deleted one (a user).
				_, locks := db.Statement.Clauses["FOR"]
				if db.Statement.Table == c.table && (locks || db.Statement.Unscoped) && !writing {
					writing = true
					raced++
					require.NoError(t, db.Session(&gorm.Session{NewDB: true}).Exec(c.gone).Error)
				}
			}))
			for match, status := range map[string]int{`W/"1"`: 412, "": 409} {
				writing = false
				w := f.call("PATCH", "/"+made.ID, fmt.Sprintf(patch, c.edit), match, status)
				require.Empty(t, w.Header().Get("Retry-After"))
			}
			require.Equal(t, 2, raced)
		})
	}
}
