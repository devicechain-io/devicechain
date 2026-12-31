// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestScimGroupAtomicRetry(t *testing.T) {
	ctx := t.Context()
	s, keys, raw, d, in := scimWriter(t)
	u, _, err := s.CreateScimUser(ctx, keys, raw, in)
	require.NoError(t, err)
	input := ScimGroupInput{ExternalID: "sub", DisplayName: "Ops"}
	g, created, err := s.CreateScimGroup(ctx, keys, raw, input, []string{u.ID})
	require.NoError(t, err)
	require.True(t, created)
	again, created, err := s.CreateScimGroup(ctx, keys, raw, input, []string{u.ID})
	require.NoError(t, err)
	require.False(t, created)
	require.Equal(t, g.ID, again.ID)
	require.EqualValues(t, 1, count(t, s, &ScimGroup{}))
	_, _, err = s.CreateScimGroup(ctx, keys, raw, input, nil)
	require.ErrorIs(t, err, ErrScimConflict)
	_, bad := s.ChangeScimGroupMembers(ctx, keys, raw, g.ID, g.Version, ScimMemberChanges{Remove: []string{u.ID}, Add: []string{"unknown"}})
	got, err := s.ScimGroupByID(ctx, d, g.ID)
	require.NoError(t, err)
	require.Equal(t, g.Version, got.Version)
	ids, _, err := s.ScimGroupMembers(ctx, d, g.ID, "", 10)
	require.NoError(t, err)
	require.Equal(t, []string{u.ID}, ids)
	require.ErrorIs(t, bad, ErrScimInvalid)
	id, err := s.IdentityByID(ctx, u.IdentityID)
	require.NoError(t, err)
	require.NoError(t, s.DeleteIdentity(ctx, keys, id))
	require.Zero(t, count(t, s, &ScimUser{}))
	require.Zero(t, count(t, s, &scimGroupMember{}))
	require.ErrorIs(t, s.DeleteScimGroup(ctx, keys, raw, g.ID, g.Version), ErrScimVersion)
}

func TestScimGroupIsolation(t *testing.T) {
	ctx := t.Context()
	s, keys, raw, d, in := scimWriter(t)
	u, _, err := s.CreateScimUser(ctx, keys, raw, in)
	require.NoError(t, err)
	name := ScimGroupInput{DisplayName: "Ops"}
	a, _, err := s.CreateScimGroup(ctx, keys, raw, name, nil)
	require.NoError(t, err)
	c, _ := samlConnectionFor(t, s, "second", d.TenantId)
	allowScimSaml(t, s, c.ID, d.TenantId)
	b, err := s.CreateScimDirectory(ctx, c.ID)
	require.NoError(t, err)
	_, token, err := s.IssueScimToken(ctx, keys, b.ID, time.Hour, "admin")
	require.NoError(t, err)
	_, err = s.ScimGroupByID(ctx, b, a.ID)
	require.ErrorIs(t, err, ErrScimNotFound)
	require.ErrorIs(t, s.DeleteScimGroup(ctx, keys, token, a.ID, a.Version), ErrScimVersion)
	g, _, err := s.CreateScimGroup(ctx, keys, token, name, nil)
	require.NoError(t, err)
	_, err = s.ChangeScimGroupMembers(ctx, keys, token, g.ID, g.Version, ScimMemberChanges{Add: []string{u.ID}})
	require.ErrorIs(t, err, ErrScimInvalid)
	require.Error(t, s.sys(ctx).Create(&scimGroupMember{g.ID, u.ID, b.ID, b.TenantId}).Error)
	require.Zero(t, count(t, s, &scimGroupMember{}))
}

func TestScimGroupVersionAndLimit(t *testing.T) {
	ctx := t.Context()
	s, keys, raw, d, in := scimWriter(t)
	u, _, err := s.CreateScimUser(ctx, keys, raw, in)
	require.NoError(t, err)
	g, _, err := s.CreateScimGroup(ctx, keys, raw, ScimGroupInput{DisplayName: "Ops"}, nil)
	require.NoError(t, err)
	v, err := s.RenameScimGroup(ctx, keys, raw, g.ID, g.Version, "ops")
	require.NoError(t, err)
	require.Greater(t, v.Version, g.Version)
	add := ScimMemberChanges{Add: []string{u.ID}}
	many := make([]string, 101)
	_, err = s.ChangeScimGroupMembers(ctx, keys, raw, g.ID, v.Version, ScimMemberChanges{Add: many})
	require.ErrorIs(t, err, ErrScimTooManyMembers)
	_, err = s.ChangeScimGroupMembers(ctx, keys, raw, g.ID, g.Version, add)
	require.ErrorIs(t, err, ErrScimVersion)
	w, err := s.ChangeScimGroupMembers(ctx, keys, raw, g.ID, v.Version, add)
	require.NoError(t, err)
	require.Greater(t, w.Version, v.Version)
	same, err := s.ChangeScimGroupMembers(ctx, keys, raw, g.ID, w.Version, add)
	require.NoError(t, err)
	require.Equal(t, w.Version, same.Version)
	require.ErrorIs(t, s.DeleteScimGroup(ctx, keys, raw, g.ID, v.Version), ErrScimVersion)
	require.NoError(t, s.DeleteScimGroup(ctx, keys, raw, g.ID, w.Version))
	require.Zero(t, count(t, s, &scimGroupMember{}))
	_, err = s.ScimUserByID(ctx, d, u.ID)
	require.NoError(t, err)
}

func TestScimGroupPaging(t *testing.T) {
	ctx := t.Context()
	s, keys, raw, d, in := scimWriter(t)
	var users, groups []string
	for _, name := range []string{"z", "a", "b"} {
		in.ExternalID, in.UserName = name, name+"@example.com"
		u, _, err := s.CreateScimUser(ctx, keys, raw, in)
		require.NoError(t, err)
		users = append(users, u.ID)
		g, _, err := s.CreateScimGroup(ctx, keys, raw, ScimGroupInput{DisplayName: name}, nil)
		require.NoError(t, err)
		groups = append(groups, g.ID)
	}
	slices.Sort(groups)
	slices.Sort(users)
	head, _, err := s.PageScimGroups(ctx, d, 1, 1)
	require.NoError(t, err)
	require.Len(t, head, 1)
	rows, total, err := s.PageScimGroups(ctx, d, 2, 2)
	require.NoError(t, err)
	require.EqualValues(t, 3, total)
	require.Len(t, rows, 2)
	require.Equal(t, groups, []string{head[0].ID, rows[0].ID, rows[1].ID})
	g, err := s.ScimGroupByDisplayName(ctx, d, "a")
	require.NoError(t, err)
	v, err := s.ChangeScimGroupMembers(ctx, keys, raw, g.ID, g.Version, ScimMemberChanges{Replace: true, Add: users})
	require.NoError(t, err)
	first, next, err := s.ScimGroupMembers(ctx, d, g.ID, "", 2)
	require.NoError(t, err)
	require.NotNil(t, next)
	last, end, err := s.ScimGroupMembers(ctx, d, g.ID, *next, 2)
	require.NoError(t, err)
	require.Nil(t, end)
	require.Equal(t, users, append(first, last...))
	_, err = s.ChangeScimGroupMembers(ctx, keys, raw, g.ID, v.Version, ScimMemberChanges{Remove: users[:1]})
	require.NoError(t, err)
	ids, _, err := s.ScimGroupMembers(ctx, d, g.ID, "", 10)
	require.NoError(t, err)
	require.Equal(t, users[1:], ids)
	require.NoError(t, s.sys(ctx).Where("connection_id = ?", d.ConnectionID).Delete(&IdpConnectionTenant{}).Error)
	require.Zero(t, count(t, s, &ScimGroup{}))
	require.Zero(t, count(t, s, &scimGroupMember{}))
}

func TestScimOrderedGroupEdit(t *testing.T) {
	ctx := t.Context()
	s, keys, raw, d, in := scimWriter(t)
	u, _, err := s.CreateScimUser(ctx, keys, raw, in)
	require.NoError(t, err)
	g, _, err := s.CreateScimGroup(ctx, keys, raw, ScimGroupInput{DisplayName: "old"}, nil)
	require.NoError(t, err)
	name := "new"
	rename := ScimGroupOperation{Rename: &name}
	add := ScimGroupOperation{Members: ScimMemberChanges{Add: []string{u.ID}}}
	remove := ScimGroupOperation{Members: ScimMemberChanges{Remove: []string{u.ID}}}
	replace := ScimGroupOperation{Members: ScimMemberChanges{Replace: true}}
	edit := func(ops ...ScimGroupOperation) error {
		_, err := s.ApplyScimGroupEdit(ctx, keys, raw, g.ID, g.Version, ops)
		return err
	}
	require.ErrorIs(t, edit(rename, add, ScimGroupOperation{Members: ScimMemberChanges{Add: []string{"unknown"}}}), ErrScimInvalid)
	got, err := s.ScimGroupByID(ctx, d, g.ID)
	require.NoError(t, err)
	require.Equal(t, g.DisplayName, got.DisplayName)
	require.Equal(t, g.Version, got.Version)
	require.Zero(t, count(t, s, &scimGroupMember{}))
	require.ErrorIs(t, edit(slices.Repeat([]ScimGroupOperation{add}, 101)...), ErrScimTooManyMembers)
	twice := ScimGroupOperation{Members: ScimMemberChanges{Add: []string{u.ID, u.ID}}}
	require.NoError(t, edit(twice, rename, remove, replace, add))
	got, err = s.ScimGroupByID(ctx, d, g.ID)
	require.NoError(t, err)
	require.Equal(t, name, got.DisplayName)
	require.Equal(t, g.Version+1, got.Version)
	require.EqualValues(t, 1, count(t, s, &scimGroupMember{}))
	require.ErrorIs(t, edit(remove), ErrScimVersion)
}

// A provider repeats a removal whose answer it lost, and one that is refused holds up everything
// after it. So removing somebody who is not there succeeds and changes nothing.
func TestScimRemovingSomebodyWhoIsNotInTheGroup(t *testing.T) {
	for name, grants := range map[string]bool{"groups only": false, "groups give roles": true} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			s, keys, raw, d, in := scimWriter(t)
			u, _, err := s.CreateScimUser(ctx, keys, raw, in)
			require.NoError(t, err)
			foreign := otherScimUser(t, s, keys)
			require.NoError(t, s.SetScimGrants(ctx, d.ID, grants))
			g, _, err := s.CreateScimGroup(ctx, keys, raw, ScimGroupInput{DisplayName: "ops"}, []string{u.ID})
			require.NoError(t, err)
			change := func(changes ScimMemberChanges, version int64, members int) {
				t.Helper()
				g, err = s.ChangeScimGroupMembers(ctx, keys, raw, g.ID, g.Version, changes)
				require.NoError(t, err)
				require.Equal(t, version, g.Version)
				require.EqualValues(t, members, count(t, s, &scimGroupMember{}))
			}
			change(ScimMemberChanges{Remove: []string{"unknown", foreign}}, 1, 1)
			change(ScimMemberChanges{Remove: []string{"unknown", u.ID}}, 2, 0)
			change(ScimMemberChanges{Remove: []string{u.ID}}, 2, 0)
			change(ScimMemberChanges{Add: []string{u.ID}, Remove: []string{"unknown"}}, 3, 1)
			for _, add := range []string{"unknown", foreign} {
				_, err := s.ChangeScimGroupMembers(ctx, keys, raw, g.ID, g.Version, ScimMemberChanges{Add: []string{add}, Remove: []string{u.ID}})
				require.ErrorIs(t, err, ErrScimInvalid)
			}
			require.EqualValues(t, 1, count(t, s, &scimGroupMember{}))
		})
	}
}

// otherScimUser is a person of another tenant's directory.
func otherScimUser(t *testing.T, s *Store, keys secrets.SecretStore) string {
	t.Helper()
	ctx := t.Context()
	ssoTenant(t, s, "other")
	c, _ := samlConnectionFor(t, s, "other-idp", "other")
	allowScimSaml(t, s, c.ID, "other")
	_, err := s.AddIdpDomain(ctx, c.ID, "other.example", "op")
	require.NoError(t, err)
	d, err := s.CreateScimDirectory(ctx, c.ID)
	require.NoError(t, err)
	_, raw, err := s.IssueScimToken(ctx, keys, d.ID, time.Hour, "op")
	require.NoError(t, err)
	u, _, err := s.CreateScimUser(ctx, keys, raw, ScimUserInput{ExternalID: "o", UserName: "o@other.example", Active: true})
	require.NoError(t, err)
	return u.ID
}

// fillScimGroup puts people into a group directly, as many as it takes many changes to add.
func fillScimGroup(t *testing.T, s *Store, d *ScimDirectory, g *ScimGroup, people int) {
	t.Helper()
	db := s.sys(t.Context())
	rows := make([]scimGroupMember, people)
	for i := range rows {
		id := ssoIdentity(t, s, fmt.Sprintf("crowd%d@example.com", i))
		u := ScimUser{ID: uuid.NewString(), DirectoryID: d.ID, TenantId: d.TenantId, IdentityID: id.ID, Version: 1,
			ScimUserInput: ScimUserInput{ExternalID: id.Email, UserName: id.Email, Active: true}}
		require.NoError(t, db.Create(&u).Error)
		rows[i] = scimGroupMember{g.ID, u.ID, d.ID, d.TenantId}
	}
	require.NoError(t, db.CreateInBatches(&rows, 100).Error)
}

// A replacement is one transaction, so it is refused where it would hold everybody else up for
// long. Smaller steps and the deletion remain.
func TestScimReplacingALargeGroupIsRefused(t *testing.T) {
	ctx := t.Context()
	s, keys, raw, d, _ := scimWriter(t)
	g, _, err := s.CreateScimGroup(ctx, keys, raw, ScimGroupInput{DisplayName: "ops"}, nil)
	require.NoError(t, err)
	fillScimGroup(t, s, d, g, maxScimReplace+1)
	var one string
	require.NoError(t, s.sys(ctx).Model(&scimGroupMember{}).Limit(1).Pluck("user_id", &one).Error)
	replace := ScimMemberChanges{Replace: true, Add: []string{one}}
	_, err = s.ChangeScimGroupMembers(ctx, keys, raw, g.ID, g.Version, replace)
	require.ErrorIs(t, err, ErrScimTooManyMembers)
	require.ErrorContains(t, err, "delete the group")
	require.EqualValues(t, maxScimReplace+1, count(t, s, &scimGroupMember{}))
	g, err = s.ChangeScimGroupMembers(ctx, keys, raw, g.ID, g.Version, ScimMemberChanges{Remove: []string{one}})
	require.NoError(t, err)
	_, err = s.ChangeScimGroupMembers(ctx, keys, raw, g.ID, g.Version, replace)
	require.NoError(t, err)
	require.EqualValues(t, 1, count(t, s, &scimGroupMember{}))
}

// Every page of a deletion asks again whether the caller may.
func TestScimADeletionStopsWhenTheTokenIsRevoked(t *testing.T) {
	ctx := t.Context()
	s, keys, raw, d, _ := scimWriter(t)
	g, _, err := s.CreateScimGroup(ctx, keys, raw, ScimGroupInput{DisplayName: "ops"}, nil)
	require.NoError(t, err)
	fillScimGroup(t, s, d, g, 2*maxScimMembers+1)
	require.NoError(t, s.sys(ctx).Exec(`CREATE TRIGGER revoke AFTER UPDATE ON iam_scim_groups
		BEGIN UPDATE iam_scim_tokens SET revoked_at = created_at; END`).Error)
	require.ErrorIs(t, s.DeleteScimGroup(ctx, keys, raw, g.ID, g.Version), ErrScimDenied)
	require.EqualValues(t, maxScimMembers+1, count(t, s, &scimGroupMember{}))
}

// The caller read the version once. An edit that comes between two pages of the deletion does not
// leave the rest of the members in a group somebody asked to have removed.
func TestScimAnEditBetweenPagesDoesNotStopADeletion(t *testing.T) {
	ctx := t.Context()
	s, keys, raw, d, _ := scimWriter(t)
	g, _, err := s.CreateScimGroup(ctx, keys, raw, ScimGroupInput{DisplayName: "ops"}, nil)
	require.NoError(t, err)
	fillScimGroup(t, s, d, g, maxScimMembers+1)
	require.NoError(t, s.sys(ctx).Exec(`CREATE TRIGGER rename_group AFTER UPDATE ON iam_scim_groups
		BEGIN UPDATE iam_scim_groups SET version = version + 1, display_name = 'renamed' WHERE id = NEW.id; END`).Error)
	require.ErrorIs(t, s.DeleteScimGroup(ctx, keys, raw, g.ID, g.Version+1), ErrScimVersion)
	require.EqualValues(t, maxScimMembers+1, count(t, s, &scimGroupMember{}))
	require.NoError(t, s.DeleteScimGroup(ctx, keys, raw, g.ID, g.Version))
	require.Zero(t, count(t, s, &scimGroupMember{}))
	require.Zero(t, count(t, s, &ScimGroup{}))
}

// Somebody else can finish a deletion between two of its pages. The group is gone, as asked.
func TestScimADeletionFinishedBySomebodyElseSucceeds(t *testing.T) {
	ctx := t.Context()
	s, keys, raw, d, _ := scimWriter(t)
	g, _, err := s.CreateScimGroup(ctx, keys, raw, ScimGroupInput{DisplayName: "ops"}, nil)
	require.NoError(t, err)
	fillScimGroup(t, s, d, g, maxScimMembers+1)
	require.NoError(t, s.sys(ctx).Exec(`CREATE TRIGGER finish_group AFTER UPDATE ON iam_scim_groups
		BEGIN DELETE FROM iam_scim_groups WHERE id = NEW.id; END`).Error)
	require.NoError(t, s.DeleteScimGroup(ctx, keys, raw, g.ID, g.Version))
	require.Zero(t, count(t, s, &ScimGroup{}))
	require.ErrorIs(t, s.DeleteScimGroup(ctx, keys, raw, g.ID, g.Version), ErrScimVersion, "a first page")
}
