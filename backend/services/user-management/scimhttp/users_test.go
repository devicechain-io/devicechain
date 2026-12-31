// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package scimhttp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const (
	userBody  = `{"schemas":["urn:ietf:params:scim:schemas:core:2.0:User"],"userName":"A@example.com","externalId":"Sub","displayName":"A"}`
	patchBody = `{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],"Operations":[`
)

type userClient func(method, path, body, match string, status int) *httptest.ResponseRecorder

func userFixture(t *testing.T) (userClient, *gorm.DB) {
	c := storeFixture(t, "Users")
	return c.call, c.db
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

// Providers send name parts beside what they mean to change. They are accepted and not stored, as
// in a POST or a PUT, and the change beside them is made.
func TestUserPatchAcceptsNameParts(t *testing.T) {
	call, _ := userFixture(t)
	path := createdUser(t, call)
	const parts = `"givenName":"Ann","familyName":"Lee","formatted":"Ann Lee"`
	for version, ops := range []string{
		`{"op":"replace","value":{"name":{` + parts + `},"displayName":"V2"}}`,
		`{"op":"replace","value":{"name.givenName":"Ann","displayName":"V3"}}`,
		`{"op":"replace","path":"name.givenName","value":"Ann"},{"op":"add","path":"name.familyName","value":"Lee"},
			{"op":"remove","path":"name.formatted"},{"op":"replace","path":"displayName","value":"V4"}`,
	} {
		w := call("PATCH", path, patchBody+ops+`]}`, "", 200)
		require.Contains(t, w.Body.String(), fmt.Sprintf(`"displayName":"V%d"`, version+2), ops)
		require.NotContains(t, w.Body.String(), "Ann")
	}
	// Alone they change nothing, so neither does the version.
	w := call("PATCH", path, patchBody+`{"op":"replace","path":"name.formatted","value":"Ann Lee"}]}`, "", 200)
	require.Equal(t, `W/"4"`, w.Header().Get("ETag"))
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
	logs := captureLogs(t)
	w := call("GET", "/missing", "", "", 503)
	require.Contains(t, logs.String(), "request_id="+w.Header().Get("X-Request-Id"))
	require.Contains(t, logs.String(), "context.deadlineExceededError")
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
