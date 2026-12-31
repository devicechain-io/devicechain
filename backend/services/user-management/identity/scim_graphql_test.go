// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-user-management/identity"
	"github.com/stretchr/testify/require"
)

type scimWire struct {
	Id, Connection, Tenant string
	Endpoint               *string
	GrantsFromScim         bool
	UserCount, GroupCount  int
	Tokens                 []struct {
		Id, CreatedBy, CreatedAt, ExpiresAt string
		RevokedAt                           *string
	}
}

const scimFields = `{id connection tenant endpoint grantsFromScim userCount groupCount createdAt tokens{id createdBy createdAt expiresAt revokedAt}}`

var scimDocs = map[string]string{
	"createScimDirectory": `mutation($c:String!){createScimDirectory(token:$c)` + scimFields + `}`,
	"issueScimToken":      `mutation($c:String!,$dir:ID!,$d:Int!){issueScimToken(token:$c,directory:$dir,expiresInDays:$d){id value}}`,
	"setScimGrants":       `mutation($c:String!,$dir:ID!,$on:Boolean!){setScimGrants(token:$c,directory:$dir,enabled:$on)` + scimFields + `}`,
	"revokeScimToken":     `mutation($c:String!,$id:ID!){revokeScimToken(token:$c,tokenId:$id)}`,
	"deleteScimDirectory": `mutation($c:String!,$dir:ID!,$confirm:String!){deleteScimDirectory(token:$c,directory:$dir,confirm:$confirm)}`,
}

const readScim = `query($c:String!){scimDirectory(token:$c)` + scimFields + `}`

// The whole of a directory's life over the admin wire: who may take each step, what still works
// with the switch off, and where a token's value may be seen.
func TestScimDirectoriesOverTheWire(t *testing.T) {
	logged := identity.CaptureLogs(t)
	s := newSsoServed(t)
	s.s.MigrateScim()
	s.s.Manager.SetScimPreview(true)
	s.s.EnsureRole("system", "user-reader", "user:read")
	s.s.EnsureRole("system", "user-writer", "user:read", "user:write")
	s.s.EnsureRole("tenant", "boss", "device:read", "device:write")
	signIn := func(email, password string) string {
		var out struct{ IdentityToken string }
		post(t, s.pub, loginSu, map[string]any{"e": email, "p": password}, "", "", "").field(t, "login", &out)
		return out.IdentityToken
	}
	operator := func(email, role string) string {
		s.s.CreateIdentity(email, "its-password")
		s.s.GrantSystemRole(email, role)
		return signIn(email, "its-password")
	}
	su, reader, writer := signIn(s.s.SuperuserEmail, s.s.SuperuserPassword), operator("reader@example.com", "user-reader"), operator("writer@example.com", "user-writer")
	vars := map[string]any{"c": s.s.Connection, "d": 90, "on": true, "id": "1", "dir": "1", "confirm": s.s.Connection}
	call := func(name, as string) wireReply { return post(t, s.admin, scimDocs[name], vars, as, "", "") }
	read := func() *scimWire {
		var d *scimWire
		post(t, s.admin, readScim, vars, reader, "", "").field(t, "scimDirectory", &d)
		return d
	}

	require.Equal(t, http.StatusUnauthorized, post(t, s.admin, readScim, vars, "", "", "").Status)
	for name := range scimDocs {
		require.Equal(t, http.StatusUnauthorized, call(name, "").Status, name)
		require.Contains(t, call(name, reader).failed(t), "missing required authority", name)
	}
	// Whoever does not hold what the connection grants does not decide who gets it.
	var mapped any
	post(t, s.admin, `mutation($c:String!){setIdpRoleMappings(connection:$c,tenant:"acme",mappings:[{group:"ops",role:"boss"}]){token}}`,
		vars, su, "", "").field(t, "setIdpRoleMappings", &mapped)
	for _, name := range []string{"createScimDirectory", "issueScimToken", "setScimGrants", "deleteScimDirectory"} {
		require.Equal(t, "ESCALATION", call(name, writer).code(t), name)
	}

	require.Nil(t, read())
	for _, name := range []string{"issueScimToken", "setScimGrants"} {
		require.Contains(t, call(name, su).failed(t), "no SCIM directory", name)
	}
	var d scimWire
	call("createScimDirectory", su).field(t, "createScimDirectory", &d)
	require.Equal(t, "acme", d.Tenant)
	vars["dir"] = d.Id
	require.Equal(t, s.s.Connection, d.Connection)
	require.Contains(t, *d.Endpoint, "/api/user-management/scim/v2/")
	require.False(t, d.GrantsFromScim)
	twice := call("createScimDirectory", su)
	require.Equal(t, "CONFLICT", twice.code(t))
	require.Contains(t, twice.failed(t), "already has a SCIM directory")

	for _, days := range []int{0, -1, 366} {
		vars["d"] = days
		require.Contains(t, call("issueScimToken", su).failed(t), "1 to 365 days")
	}
	require.Empty(t, read().Tokens)
	var values []string
	for _, days := range []int{1, 365} {
		vars["d"] = days
		var issued struct{ Id, Value string }
		call("issueScimToken", su).field(t, "issueScimToken", &issued)
		require.NotEmpty(t, issued.Value)
		values = append(values, issued.Value)
		vars["id"] = issued.Id
	}
	require.Contains(t, call("issueScimToken", su).failed(t), "at most two tokens")
	listed := read()
	require.Len(t, listed.Tokens, 2)
	require.Equal(t, s.s.SuperuserEmail, listed.Tokens[0].CreatedBy)
	require.Equal(t, vars["id"], listed.Tokens[0].Id)

	require.Contains(t, call("setScimGrants", su).failed(t), `"ops" needs a SCIM group`)
	post(t, s.admin, `mutation($c:String!){setIdpRoleMappings(connection:$c,tenant:"acme",mappings:[]){token}}`, vars, su, "", "").field(t, "setIdpRoleMappings", &mapped)
	call("setScimGrants", su).field(t, "setScimGrants", &d)
	require.True(t, d.GrantsFromScim)

	// Off, nothing opens access any more, and everything that shows or closes it works.
	s.s.Manager.SetScimPreview(false)
	for _, name := range []string{"createScimDirectory", "issueScimToken", "setScimGrants"} {
		require.Equal(t, "FEATURE_SWITCHED_OFF", call(name, su).code(t), name)
	}
	for _, want := range []bool{true, false} {
		var revoked bool
		call("revokeScimToken", writer).field(t, "revokeScimToken", &revoked)
		require.Equal(t, want, revoked)
	}
	require.NotNil(t, read().Tokens[1].RevokedAt)
	for _, wrong := range []string{"", "acme", strings.ToUpper(s.s.Connection)} {
		vars["confirm"] = wrong
		require.Contains(t, call("deleteScimDirectory", writer).failed(t), "confirm with the ID or the name", wrong)
	}
	require.NotNil(t, read())
	vars["confirm"] = s.s.Connection
	for _, want := range []bool{true, false} {
		var removed bool
		call("deleteScimDirectory", writer).field(t, "deleteScimDirectory", &removed)
		require.Equal(t, want, removed)
	}
	require.Nil(t, read())

	journal := s.s.Journal()
	for _, what := range []string{"directory created", "token 1 issued for 1 days", "token 2 issued for 365 days",
		"grants from the directory switched on", "token 2 revoked", "directory deleted"} {
		require.Equal(t, 1, strings.Count(journal, s.s.Connection+" "+what+`"`), what)
	}
	for _, value := range values {
		_, secret, _ := strings.Cut(value, ".")
		require.NotContains(t, journal, secret)
		require.NotContains(t, logged.String(), secret)
	}
	require.NotContains(t, journal, "digest")
}

// The name confirms as well as the ID does, and an operator is told why a connection will not do.
func TestScimDirectoryRefusalsAndTheNameAsConfirmation(t *testing.T) {
	s := newSsoServed(t)
	s.s.MigrateScim()
	s.s.Manager.SetScimPreview(true)
	var su struct{ IdentityToken string }
	post(t, s.pub, loginSu, map[string]any{"e": s.s.SuperuserEmail, "p": s.s.SuperuserPassword}, "", "", "").field(t, "login", &su)
	vars := map[string]any{"c": s.s.Connection}
	call := func(doc string) wireReply { return post(t, s.admin, doc, vars, su.IdentityToken, "", "") }
	enable := func(on string) {
		require.Empty(t, call(`mutation($c:String!){updateIdpConnection(token:$c,request:{enabled:`+on+`}){token}}`).Errors)
	}
	enable("false")
	require.Contains(t, call(scimDocs["createScimDirectory"]).failed(t), "people can sign in through")
	enable("true")
	require.Empty(t, call(scimDocs["createScimDirectory"]).Errors)
	require.Empty(t, call(`mutation($c:String!){updateIdpConnection(token:$c,request:{name:"Acme people"}){token}}`).Errors)
	var d scimWire
	call(readScim).field(t, "scimDirectory", &d)
	vars["confirm"], vars["dir"] = "Acme people", d.Id
	r := call(scimDocs["deleteScimDirectory"])
	require.Empty(t, r.Errors)
	require.JSONEq(t, `true`, string(r.Data["deleteScimDirectory"]))

	vars["c"] = "nobody"
	require.JSONEq(t, `null`, string(call(readScim).Data["scimDirectory"]))
	require.Contains(t, call(scimDocs["deleteScimDirectory"]).failed(t), "not found")
}

// A page that still shows a directory acts on that one only. The one that took its place, here for
// another tenant, is not touched, whatever the page asks for.
func TestScimAStalePageDoesNotReachTheNextDirectory(t *testing.T) {
	s := newSsoServed(t)
	s.s.MigrateScim()
	s.s.Manager.SetScimPreview(true)
	var su struct{ IdentityToken string }
	post(t, s.pub, loginSu, map[string]any{"e": s.s.SuperuserEmail, "p": s.s.SuperuserPassword}, "", "", "").field(t, "login", &su)
	vars := map[string]any{"c": s.s.Connection, "d": 30, "on": true, "confirm": s.s.Connection}
	call := func(doc string) wireReply { return post(t, s.admin, doc, vars, su.IdentityToken, "", "") }
	create := func() (d scimWire) {
		call(scimDocs["createScimDirectory"]).field(t, "createScimDirectory", &d)
		vars["dir"] = d.Id
		return d
	}
	s.s.AddTenant("beta")
	seen := create()
	require.Empty(t, call(scimDocs["deleteScimDirectory"]).Errors)
	require.Empty(t, call(`mutation($c:String!){setIdpConnectionTenants(token:$c,tenants:["beta"]){token}}`).Errors)
	next := create()
	require.Equal(t, "beta", next.Tenant)
	require.NotEqual(t, seen.Id, next.Id)
	for _, dir := range []string{seen.Id, "", "-1", "x"} {
		vars["dir"] = dir
		for _, name := range []string{"issueScimToken", "setScimGrants", "deleteScimDirectory"} {
			require.Equal(t, "STALE_WRITE", call(scimDocs[name]).code(t), "%s %q", name, dir)
		}
	}
	var now scimWire
	call(readScim).field(t, "scimDirectory", &now)
	require.Equal(t, next, now)
	require.NotContains(t, s.s.Journal(), "not finished")
}
