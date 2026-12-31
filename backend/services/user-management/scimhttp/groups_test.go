// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package scimhttp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const (
	groupDoc   = `{"schemas":["urn:ietf:params:scim:schemas:core:2.0:Group"],"displayName":"Lab","externalId":"x"`
	groupOps   = `{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],"Operations":[`
	emptyGroup = groupDoc + `,"members":[]}`
)

func (c *storeClient) create() string {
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

func (c *storeClient) fill(n int) string {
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
	c := storeFixture(t, "Groups")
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
	c := storeFixture(t, "Groups")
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
	c := storeFixture(t, "Groups")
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
	c := storeFixture(t, "Groups")
	path := c.fill(1)
	c.call("PUT", path, groupDoc+"}", "", 400)
	c.call("PUT", path, groupDoc+`,"members":null}`, "", 400)
	w := c.call("GET", path, "", "", 200)
	require.Contains(t, w.Body.String(), `"value"`)
	w = c.call("PUT", path, emptyGroup, `W/"2"`, 200)
	require.Contains(t, w.Body.String(), `"members":[]`)
}

func TestGroupReplacementLimit(t *testing.T) {
	c := storeFixture(t, "Groups")
	path := c.fill(1001)
	c.call("PUT", path, emptyGroup, "", 413)
}

func TestGroupImmutableExternalID(t *testing.T) {
	c := storeFixture(t, "Groups")
	path := c.create()
	for _, id := range []string{"other", ""} {
		w := c.call("PUT", path, strings.Replace(emptyGroup, `"x"`, fmt.Sprintf("%q", id), 1), "", 400)
		require.Contains(t, w.Body.String(), "mutability")
	}
}

func TestGroupStoreOutage(t *testing.T) {
	c := storeFixture(t, "Groups")
	require.NoError(t, c.db.Callback().Query().Before("gorm:query").Register("test:outage", func(q *gorm.DB) {
		if q.Statement.Table == "iam_scim_groups" {
			_ = q.AddError(context.DeadlineExceeded)
		}
	}))
	c.call("GET", "/probe", "", "", 503)
}

func TestGroupReplayAndVersion(t *testing.T) {
	c := storeFixture(t, "Groups")
	path := c.create()
	w := c.call("POST", "", emptyGroup, "", 409)
	require.Contains(t, w.Body.String(), "uniqueness")
	c.call("DELETE", path, "", `W/"0"`, 412)
	c.call("DELETE", path, "", "*", 204)
}

// A token revoked between admission and the write is refused exactly as at the door.
func TestARefusalInsideTheWriteLooksLikeAnyOther(t *testing.T) {
	for kind, body := range map[string]string{"Groups": emptyGroup, "Users": userBody} {
		c := storeFixture(t, kind)
		asked := 0
		require.NoError(t, c.db.Callback().Query().Before("gorm:query").Register("test:revoke", func(q *gorm.DB) {
			if q.Statement.Table != "iam_scim_tokens" {
				return
			}
			if asked++; asked == 2 {
				tx := q.Session(&gorm.Session{NewDB: true}).WithContext(core.WithSystemContext(t.Context()))
				require.NoError(t, tx.Model(&iam.ScimToken{}).Where("directory_id = ?", c.id).UpdateColumn("revoked_at", time.Now()).Error)
			}
		}))
		hidden(t, c.call("POST", "", body, "", 404))
		require.Equal(t, 2, asked)
	}
}

// Another change right after this one does not turn a write that succeeded into a refusal.
func TestGroupAnswersWithWhatFollowedTheWrite(t *testing.T) {
	c := storeFixture(t, "Groups")
	path := c.create()
	done := false
	require.NoError(t, c.db.Callback().Query().Before("gorm:query").Register("test:follow", func(q *gorm.DB) {
		if q.Statement.Table != "iam_scim_groups" || done {
			return
		}
		result := q.Session(&gorm.Session{NewDB: true}).
			Exec("UPDATE iam_scim_groups SET version = 3, display_name = 'later' WHERE id = ? AND version = 2", path[1:])
		require.NoError(t, result.Error)
		done = result.RowsAffected == 1
	}))
	w := c.call("PUT", path, strings.Replace(emptyGroup, "Lab", "mine", 1), "", 200)
	require.True(t, done)
	require.Equal(t, `W/"3"`, w.Header().Get("ETag"))
	require.Contains(t, w.Body.String(), `"displayName":"later"`)
}

func TestGroupTakenName(t *testing.T) {
	c := storeFixture(t, "Groups")
	c.create()
	w := c.call("POST", "", strings.NewReplacer("Lab", "Other", `"x"`, `"y"`).Replace(emptyGroup), "", 201)
	path := w.Header().Get("Location")
	w = c.call("PATCH", path[strings.LastIndex(path, "/"):], groupOps+`{"op":"replace","path":"displayName","value":"Lab"}]}`, "", 409)
	require.Contains(t, w.Body.String(), "uniqueness")
}
