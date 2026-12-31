// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/schema"
	"github.com/stretchr/testify/require"
)

// samlDirectory is the SAML connection in use with a directory that owns its people: Nia, whom
// the provider knows as nia, in the group crew, which gives the role reader.
type samlDirectory struct {
	*samlEnv
	raw   string
	d     *iam.ScimDirectory
	u     *iam.ScimUser
	group *iam.ScimGroup
}

func newSamlDirectory(t *testing.T) *samlDirectory {
	t.Helper()
	e := &samlDirectory{samlEnv: newOpenSamlEnv(t)}
	db := e.sysDB()
	require.NoError(t, db.AutoMigrate(&iam.ScimDirectory{}, &iam.ScimToken{}))
	require.NoError(t, schema.NewScimUserMigration().Migrate(db))
	require.NoError(t, schema.NewScimGroupMigration().Migrate(db))
	require.NoError(t, schema.NewScimLeaverMigration().Migrate(db))
	conn := e.detail().Connection
	_, err := e.store.AddIdpDomain(e.ctx, conn.ID, "crew.example", "op")
	require.NoError(t, err)
	e.d, err = e.store.CreateScimDirectory(e.ctx, conn.ID)
	require.NoError(t, err)
	_, e.raw, err = e.store.IssueScimToken(e.ctx, e.m.secrets, e.d.ID, time.Hour, "op")
	require.NoError(t, err)
	e.u, _, err = e.store.CreateScimUser(e.ctx, e.m.secrets, e.raw, iam.ScimUserInput{ExternalID: "nia", UserName: "nia@crew.example", Active: true})
	require.NoError(t, err)
	e.tenantRole(t, "reader", "device:read")
	e.tenantRole(t, "writer", "device:write")
	e.gives("reader")
	e.group, _, err = e.store.CreateScimGroup(e.ctx, e.m.secrets, e.raw, iam.ScimGroupInput{ExternalID: "crew", DisplayName: "crew"}, []string{e.u.ID})
	require.NoError(t, err)
	require.NoError(t, e.store.SetScimGrants(e.ctx, e.d.ID, true))
	return e
}

// gives makes the group give role from the next sign-in or change on.
func (e *samlDirectory) gives(role string) {
	e.t.Helper()
	r, err := e.store.CatalogueRoleByScopeToken(e.ctx, iam.ScopeTenant, role)
	require.NoError(e.t, err)
	require.NoError(e.t, e.store.ReplaceIdpRoleMappings(e.ctx, e.d.ConnectionID, "acme", []iam.IdpRoleMapping{{GroupValue: "crew", RoleID: r.ID}}))
}

func (e *samlDirectory) nia() *samlVisit {
	v := e.visit()
	v.answer.assertion = []string{">person-1<", ">nia<"}
	return v
}

// A SAML sign-in brings the roles the directory's groups give up to date, and nothing the
// assertion says adds to them.
func TestASamlSignInAppliesTheDirectorysGroups(t *testing.T) {
	e := newSamlDirectory(t)
	roles := func() []string { return roleTokensOf(e.membership(t, e.u.UserName, "acme")) }
	require.Equal(t, []string{"reader"}, roles())
	e.gives("writer")
	require.Equal(t, []string{"reader"}, roles())
	e.answered(e.nia())
	require.Equal(t, []string{"writer"}, roles())

	// A link the directory did not make is not one of its people.
	l := e.post("acme-saml", e.visit().form())
	require.Empty(t, l.Code)
	require.Equal(t, 1, e.metrics.count("acme-saml", SsoOutcomeRefusedConnectionUnusable))
	require.Zero(t, e.metrics.count("acme-saml", SsoOutcomeServerError))
}

func TestASamlSignInFailsClosedWhenTheGroupsCannotBeApplied(t *testing.T) {
	e := newSamlDirectory(t)
	v := e.nia()
	e.exec("DROP TABLE iam_scim_group_members")
	l := e.post("acme-saml", v.form())
	require.Empty(t, l.Code)
	require.Equal(t, 1, e.metrics.count("acme-saml", SsoOutcomeServerError))
}

// Somebody the directory deactivates or deletes loses the SAML session, the pending code and the
// way in, until the directory activates them again; and then only a new sign-in counts.
func TestADirectoryLeaverIsOutOfSaml(t *testing.T) {
	for name, leave := range map[string]func(e *samlDirectory) error{
		"deactivated": func(e *samlDirectory) error {
			in := e.u.ScimUserInput
			in.Active = false
			_, err := e.store.UpdateScimUser(e.ctx, e.m.secrets, e.raw, e.u.ID, e.u.Version, in)
			return err
		},
		"deleted": func(e *samlDirectory) error {
			return e.store.DeleteScimUser(e.ctx, e.m.secrets, e.raw, e.u.ID, e.u.Version)
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newSamlDirectory(t)
			v := e.nia()
			got, err := e.m.CompleteSso(e.ctx, e.answered(v), v.verifier)
			require.NoError(t, err)
			pair, err := e.m.SelectTenant(e.ctx, got.IdentityToken, "acme")
			require.NoError(t, err)
			pending := e.nia()
			code := e.answered(pending)

			require.NoError(t, leave(e))
			_, err = e.m.Refresh(e.ctx, pair.RefreshToken)
			require.ErrorIs(t, err, ErrInvalidToken)
			_, err = e.m.CompleteSso(e.ctx, code, pending.verifier)
			require.ErrorIs(t, err, ErrSsoCodeInvalid)
			require.Empty(t, e.post("acme-saml", e.nia().form()).Code)
			require.ErrorIs(t, e.store.CreateIdentityLink(e.ctx, &iam.IdentityLink{
				IdentityID: e.u.IdentityID, ConnectionID: e.d.ConnectionID, Subject: "nia", CreatedBy: "op",
			}), iam.ErrSubjectLinked, "an operator linked somebody the directory let go")

			_, err = e.store.UpdateScimUser(e.ctx, e.m.secrets, e.raw, e.u.ID, e.u.Version+1, e.u.ScimUserInput)
			require.NoError(t, err)
			_, err = e.m.Refresh(e.ctx, pair.RefreshToken)
			require.Error(t, err, "the old session came back")
			v = e.nia()
			_, err = e.m.CompleteSso(e.ctx, e.answered(v), v.verifier)
			require.NoError(t, err)
		})
	}
}
