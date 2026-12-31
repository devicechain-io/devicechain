// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package scimhttp

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"net/url"
	"strings"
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

const (
	userBody  = `{"schemas":["urn:ietf:params:scim:schemas:core:2.0:User"],"userName":"A@example.com","externalId":"Sub","displayName":"A"}`
	patchBody = `{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],"Operations":[`
)

type userClient func(method, path, body, match string, status int) *httptest.ResponseRecorder

func userFixture(t *testing.T) (userClient, *gorm.DB) {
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
	h := New(&StoreService{Store: s, Keys: keys}, base, nil)
	return func(method, path, body, match string, status int) *httptest.ResponseRecorder {
		t.Helper()
		r := request(method, fmt.Sprintf("/scim/v2/%d/Users%s", d.ID, path), body)
		r.Header.Set("Authorization", "Bearer "+raw)
		if match != "" {
			r.Header.Set("If-Match", match)
		}
		w := serve(h, r)
		require.Equal(t, status, w.Code, "%s %s: %s", method, path, w.Body)
		return w
	}, db
}

func createdUser(t *testing.T, call userClient) string {
	t.Helper()
	w := call("POST", "", userBody, "", 201)
	var u struct {
		ID     string
		Active bool
		Meta   struct{ Location, Version string }
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &u))
	require.True(t, u.Active)
	require.NotEmpty(t, u.ID)
	require.Equal(t, base+"/scim/v2/1/Users/"+u.ID, u.Meta.Location)
	require.Equal(t, u.Meta.Location, w.Header().Get("Location"))
	require.Equal(t, u.Meta.Version, w.Header().Get("ETag"))
	return "/" + u.ID
}

func TestUserDuplicatePOST(t *testing.T) {
	call, _ := userFixture(t)
	call("POST", "", strings.Replace(userBody, `"displayName":"A"`, `"active":false`, 1), "", 501)
	createdUser(t, call)
	w := call("POST", "", userBody, "", 409)
	require.Contains(t, w.Body.String(), `"scimType":"uniqueness"`)
}

func TestUserPatchKeepsInactive(t *testing.T) {
	call, _ := userFixture(t)
	path := createdUser(t, call)
	call("PATCH", path, patchBody+`{"op":"Replace","value":{"active":"False"}}]}`, `"1"`, 200)
	call("PATCH", path, patchBody+`{"op":"add","path":"displayName","value":"B"}]}`, "", 200)
	w := call("GET", path, "", "", 200)
	require.Contains(t, w.Body.String(), `"active":false`)
	require.Contains(t, w.Body.String(), `"displayName":"B"`)
}

func TestUserImmutable(t *testing.T) {
	call, _ := userFixture(t)
	path := createdUser(t, call)
	for _, edit := range []string{`"externalId":"Other"`, `"userName":"b@example.com"`} {
		w := call("PATCH", path, patchBody+`{"op":"replace","value":{"active":false,`+edit+`}}]}`, "", 400)
		require.Contains(t, w.Body.String(), `"scimType":"mutability"`)
	}
	put := strings.Replace(userBody, `"displayName":"A"`, `"active":true`, 1)
	call("PUT", path, strings.Replace(put, "Sub", "sub", 1), "", 400)
	call("PUT", path, userBody, "", 400)
	w := call("PUT", path, strings.Replace(put, `"externalId":"Sub",`, "", 1), `W/"1"`, 200)
	require.NotContains(t, w.Body.String(), "displayName")
	require.Contains(t, w.Body.String(), `"externalId":"Sub"`)
}

func TestUserDeleteVersion(t *testing.T) {
	call, _ := userFixture(t)
	path := createdUser(t, call)
	call("DELETE", path, "", `W/"9"`, 412)
	call("GET", path, "", "", 200)
	w := call("DELETE", path, "", `"1"`, 204)
	require.Empty(t, w.Body.String())
	call("GET", path, "", "", 404)
}

func TestUserWriteRace(t *testing.T) {
	call, db := userFixture(t)
	path := createdUser(t, call)
	// Simulate a competing commit after the read snapshot, just before the
	// writer reloads the user under its directory lock.
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:race", func(q *gorm.DB) {
		if q.Statement.Table == "iam_scim_users" && q.Statement.Unscoped {
			tx := q.Session(&gorm.Session{NewDB: true}).WithContext(core.WithSystemContext(t.Context()))
			require.NoError(t, tx.Model(&iam.ScimUser{}).Where("id = ?", path[1:]).UpdateColumn("version", gorm.Expr("version + 1")).Error)
		}
	}))
	call("DELETE", path, "", "", 409)
	call("DELETE", path, "", "*", 412)
	call("GET", path, "", "", 200)
}

func TestUserStoreOutage(t *testing.T) {
	call, db := userFixture(t)
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:down", func(q *gorm.DB) {
		if q.Statement.Table == "iam_scim_users" {
			_ = q.AddError(context.DeadlineExceeded)
		}
	}))
	w := call("GET", "/missing", "", "", 503)
	require.Contains(t, w.Body.String(), `"status":"503"`)
	require.NotEmpty(t, w.Header().Get("Retry-After"))
}

func TestUserOrderedPatch(t *testing.T) {
	call, _ := userFixture(t)
	path := createdUser(t, call)
	w := call("PATCH", path, patchBody+`{"op":"replace","path":"active","value":false},
		{"op":"replace","value":{"displayName":"New","externalId":"Sub","userName":"A@example.com"}}]}`, "*", 200)
	require.Contains(t, w.Body.String(), `"displayName":"New"`)
	require.Contains(t, w.Body.String(), `"active":false`)
	require.Equal(t, `W/"2"`, w.Header().Get("ETag"))
	require.Contains(t, w.Body.String(), `"version":"W/\"2\""`)
}

func TestUserFilteredTotal(t *testing.T) {
	call, _ := userFixture(t)
	path := createdUser(t, call)
	other := strings.NewReplacer("A@", "B@", "Sub", "Other").Replace(userBody)
	call("POST", "", other, "", 201)
	q := "?filter=" + url.QueryEscape(`userName eq "A@EXAMPLE.COM" and externalId eq "Sub"`)
	for _, page := range []string{"&count=0", "&startIndex=2"} {
		w := call("GET", q+page, "", "", 200)
		require.Contains(t, w.Body.String(), `"totalResults":1`)
		require.Contains(t, w.Body.String(), `"Resources":[]`)
	}
	w := call("GET", q+"&attributes=active", "", "", 200)
	require.Contains(t, w.Body.String(), `"id":"`+path[1:]+`"`)
	require.NotContains(t, w.Body.String(), "userName")
	for _, bad := range []string{"?count=1&count=2", "?startIndex=999999999999999999999", "?sortBy=id"} {
		call("GET", bad, "", "", 400)
	}
}
