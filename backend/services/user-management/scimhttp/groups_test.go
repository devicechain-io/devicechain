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
	groupDoc   = `{"schemas":["urn:ietf:params:scim:schemas:core:2.0:Group"],"displayName":"Lab","externalId":"x"`
	groupOps   = `{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],"Operations":[`
	emptyGroup = groupDoc + `,"members":[]}`
)

type groupClient struct {
	t         *testing.T
	db        *gorm.DB
	store     *iam.Store
	keys      secrets.SecretStore
	raw, path string
	id        uint
}

func (c *groupClient) Authenticate(context.Context, string) (uint, error) { return c.id, nil }
func (c *groupClient) GroupStore() (*iam.Store, secrets.SecretStore)      { return c.store, c.keys }

func groupFixture(t *testing.T) *groupClient {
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
	return &groupClient{t, db, s, keys, raw, fmt.Sprintf("/scim/v2/%d/Groups", d.ID), d.ID}
}

func (c *groupClient) call(method, path, body, match string, status int) *httptest.ResponseRecorder {
	c.t.Helper()
	r := request(method, c.path+path, body)
	r.Header.Set("Authorization", "Bearer "+c.raw)
	if match != "" {
		r.Header.Set("If-Match", match)
	}
	w := serve(New(c, base, nil), r)
	require.Equal(c.t, status, w.Code, "%s %s: %s", method, path, w.Body)
	return w
}

func (c *groupClient) create() string {
	c.t.Helper()
	w := c.call("POST", "", emptyGroup, "", 201)
	var g struct {
		ID   string
		Meta struct{ Location, Version string }
	}
	require.NoError(c.t, json.Unmarshal(w.Body.Bytes(), &g))
	require.NotEmpty(c.t, g.ID)
	require.Equal(c.t, base+c.path+"/"+g.ID, g.Meta.Location)
	require.Equal(c.t, g.Meta.Location, w.Header().Get("Location"))
	require.Equal(c.t, g.Meta.Version, w.Header().Get("ETag"))
	return "/" + g.ID
}

func (c *groupClient) fill(n int) string {
	ctx := c.t.Context()
	path := c.create()
	for i := range n {
		name := fmt.Sprint(i)
		u, _, err := c.store.CreateScimUser(ctx, c.keys, c.raw, iam.ScimUserInput{ExternalID: name, UserName: name + "@example.com", Active: true})
		require.NoError(c.t, err)
		_, err = c.store.ChangeScimGroupMembers(ctx, c.keys, c.raw, path[1:], int64(i+1), iam.ScimMemberChanges{Add: []string{u.ID}})
		require.NoError(c.t, err)
	}
	return path
}

func TestGroupAllMembers(t *testing.T) {
	c := groupFixture(t)
	path := c.fill(101)
	w := c.call("GET", path, "", "", 200)
	var g struct{ Members []struct{ Value string } }
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &g))
	require.Len(t, g.Members, 101)
	require.Equal(t, `W/"102"`, w.Header().Get("ETag"))
	w = c.call("GET", "?filter=displayName+eq+%22lab%22&count=1", "", "", 200)
	require.Equal(t, 101, strings.Count(w.Body.String(), `"value"`))
	// The first page commits. Interrupt the second page before the last edge goes.
	pages := 0
	require.NoError(t, c.db.Callback().Delete().Before("gorm:delete").Register("test:interrupt", func(q *gorm.DB) {
		if q.Statement.Table == "iam_scim_group_members" {
			pages++
			if pages == 2 {
				_ = q.AddError(context.DeadlineExceeded)
			}
		}
	}))
	c.call("DELETE", path, "", `"102"`, 503)
	w = c.call("GET", path, "", "", 200)
	require.Equal(t, 1, strings.Count(w.Body.String(), `"value"`))
	require.Equal(t, `W/"103"`, w.Header().Get("ETag"))
	c.call("DELETE", path, "", `"102"`, 412)
	c.call("DELETE", path, "", "", 204)
	c.call("GET", path, "", "", 404)
}

func TestGroupExcludedMembers(t *testing.T) {
	c := groupFixture(t)
	path := c.create()
	require.NoError(t, c.db.Callback().Query().Before("gorm:query").Register("test:edges", func(q *gorm.DB) {
		require.NotEqual(t, "iam_scim_group_members", q.Statement.Table)
	}))
	for _, p := range []string{path, "?filter=externalId+eq+%22x%22&startIndex=1&count=2"} {
		sep := "?"
		if p[0] == '?' {
			sep = "&"
		}
		w := c.call("GET", p+sep+"excludedAttributes=members", "", "", 200)
		require.NotContains(t, w.Body.String(), `"members"`)
		require.Contains(t, w.Body.String(), `"displayName":"Lab"`)
	}
	w := c.call("GET", "?startIndex=2&count=0", "", "", 200)
	require.Contains(t, w.Body.String(), `"totalResults":1`)
	require.Contains(t, w.Body.String(), `"Resources":[]`)
}

func TestGroupOneEdit(t *testing.T) {
	c := groupFixture(t)
	path := c.fill(1)
	rename := `{"op":"replace","path":"displayName","value":"ops"},`
	missing := `{"op":"remove","path":"members[value eq \"missing\"]"}]}`
	w := c.call("PATCH", path, groupOps+rename+missing, "", 400)
	require.Contains(t, w.Body.String(), "noTarget")
	w = c.call("PATCH", path, groupOps+rename+`{"op":"remove","path":"members"}]}`, `"2"`, 204)
	require.Equal(t, `W/"3"`, w.Header().Get("ETag"))
	require.Empty(t, w.Body.String())
	w = c.call("PATCH", path+"?attributes=members,displayName", groupOps+`{"op":"remove","path":"members","value":[{"value":"missing"}]}]}`, "", 200)
	require.Contains(t, w.Body.String(), `"displayName":"ops"`)
	require.Contains(t, w.Body.String(), `"members":[]`)
	require.NotContains(t, w.Body.String(), "externalId")
	c.call("PATCH", path, groupOps+missing, "", 400)
}

func TestGroupPutRequiresMembers(t *testing.T) {
	c := groupFixture(t)
	path := c.fill(1)
	c.call("PUT", path, groupDoc+"}", "", 400)
	c.call("PUT", path, groupDoc+`,"members":null}`, "", 400)
	w := c.call("GET", path, "", "", 200)
	require.Contains(t, w.Body.String(), `"value"`)
	w = c.call("PUT", path, emptyGroup, `W/"2"`, 200)
	require.Contains(t, w.Body.String(), `"members":[]`)
}

func TestGroupReplacementLimit(t *testing.T) {
	c := groupFixture(t)
	path := c.fill(1001)
	c.call("PUT", path, emptyGroup, "", 413)
}

func TestGroupImmutableExternalID(t *testing.T) {
	c := groupFixture(t)
	path := c.create()
	for _, id := range []string{"other", ""} {
		w := c.call("PUT", path, strings.Replace(emptyGroup, `"x"`, fmt.Sprintf("%q", id), 1), "", 400)
		require.Contains(t, w.Body.String(), "mutability")
	}
}

func TestGroupStoreOutage(t *testing.T) {
	c := groupFixture(t)
	require.NoError(t, c.db.Callback().Query().Before("gorm:query").Register("test:outage", func(q *gorm.DB) {
		if q.Statement.Table == "iam_scim_groups" {
			_ = q.AddError(context.DeadlineExceeded)
		}
	}))
	c.call("GET", "/probe", "", "", 503)
}

func TestGroupReplayAndVersion(t *testing.T) {
	c := groupFixture(t)
	path := c.create()
	w := c.call("POST", "", emptyGroup, "", 409)
	require.Contains(t, w.Body.String(), "uniqueness")
	c.call("DELETE", path, "", `W/"0"`, 412)
	c.call("DELETE", path, "", "*", 204)
	c.raw = fmt.Sprintf("%d.revoked", c.id)
	w = c.call("POST", "", emptyGroup, "", 404)
	require.Empty(t, w.Body.String())
}
