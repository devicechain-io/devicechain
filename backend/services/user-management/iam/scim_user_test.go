// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/stretchr/testify/require"
)

func scimWriter(t *testing.T) (*Store, secrets.SecretStore, string, *ScimDirectory, ScimUserInput) {
	t.Helper()
	s, keys, d := scimFixture(t)
	_, err := s.AddIdpDomain(t.Context(), d.ConnectionID, "example.com", "admin")
	require.NoError(t, err)
	_, raw, err := s.IssueScimToken(t.Context(), keys, d.ID, time.Hour, "admin")
	require.NoError(t, err)
	return s, keys, raw, d, ScimUserInput{ExternalID: "Sub", UserName: "A@Example.com", DisplayName: "A", Active: true}
}

func TestScimCreateRetry(t *testing.T) {
	ctx := t.Context()
	s, keys, raw, d, in := scimWriter(t)
	u, err := s.CreateScimUser(ctx, keys, raw, in)
	require.NoError(t, err)
	require.NotEmpty(t, u.ID)
	require.NotEqual(t, u.UserName, u.ID)
	in.UserName = "a@example.com"
	again, err := s.CreateScimUser(ctx, keys, raw, in)
	require.NoError(t, err)
	require.Equal(t, u.ID, again.ID)
	require.EqualValues(t, 1, count(t, s, &ScimUser{}))
	require.EqualValues(t, 1, count(t, s, &Identity{}))
	id, err := s.IdentityByEmail(ctx, in.UserName)
	require.NoError(t, err)
	require.Empty(t, id.PasswordHash)
	link, err := s.LinkBySubject(ctx, d.ConnectionID, in.ExternalID)
	require.NoError(t, err)
	require.Equal(t, id.ID, link.IdentityID)
	require.Equal(t, id.ID, u.IdentityID)
	in.UserName = "other@example.com"
	_, err = s.CreateScimUser(ctx, keys, raw, in)
	require.ErrorIs(t, err, ErrScimConflict)
	require.NoError(t, s.sys(ctx).Where("connection_id = ?", d.ConnectionID).Delete(&IdpConnectionTenant{}).Error)
	require.Zero(t, count(t, s, &ScimUser{}))
}

func TestScimAddressCollision(t *testing.T) {
	ctx := t.Context()
	s, keys, raw, _, in := scimWriter(t)
	ssoIdentity(t, s, "a@example.com")
	before, err := s.IdentityByEmail(ctx, "a@example.com")
	require.NoError(t, err)
	_, err = s.CreateScimUser(ctx, keys, raw, in)
	require.ErrorIs(t, err, ErrScimCollision)
	after, err := s.IdentityByEmail(ctx, before.Email)
	require.NoError(t, err)
	require.Equal(t, before, after)
	require.Zero(t, count(t, s, &IdentityLink{}))
	require.Zero(t, count(t, s, &Membership{}))
	require.Zero(t, count(t, s, &ScimUser{}))
}

func TestScimRefusesDomain(t *testing.T) {
	s, keys, raw, _, in := scimWriter(t)
	in.UserName = "a@sub.example.com"
	_, err := s.CreateScimUser(t.Context(), keys, raw, in)
	require.ErrorIs(t, err, ErrScimDomain)
	require.Zero(t, count(t, s, &Identity{}))
}

func TestScimImmutableSubject(t *testing.T) {
	ctx := t.Context()
	s, keys, raw, d, in := scimWriter(t)
	u, err := s.CreateScimUser(ctx, keys, raw, in)
	require.NoError(t, err)
	in.ExternalID = "sub"
	_, err = s.UpdateScimUser(ctx, keys, raw, u.ID, u.Version, in)
	require.ErrorIs(t, err, ErrScimInvalid)
	got, err := s.ScimUserByID(ctx, d, u.ID)
	require.NoError(t, err)
	require.Equal(t, "Sub", got.ExternalID)
}

func TestScimStaleVersion(t *testing.T) {
	ctx := t.Context()
	s, keys, raw, d, in := scimWriter(t)
	u, err := s.CreateScimUser(ctx, keys, raw, in)
	require.NoError(t, err)
	in.DisplayName = "New"
	v, err := s.UpdateScimUser(ctx, keys, raw, u.ID, u.Version, in)
	require.NoError(t, err)
	require.Greater(t, v.Version, u.Version)
	in.DisplayName = "Stale"
	_, err = s.UpdateScimUser(ctx, keys, raw, u.ID, u.Version, in)
	require.ErrorIs(t, err, ErrScimVersion)
	got, err := s.ScimUserByID(ctx, d, u.ID)
	require.NoError(t, err)
	require.Equal(t, "New", got.DisplayName)
}

func TestScimDirectoryIsolation(t *testing.T) {
	ctx := t.Context()
	s, keys, raw, d, in := scimWriter(t)
	u, err := s.CreateScimUser(ctx, keys, raw, in)
	require.NoError(t, err)
	c, _ := samlConnectionFor(t, s, "second", d.TenantId)
	b, err := s.CreateScimDirectory(ctx, c.ID)
	require.NoError(t, err)
	_, bearer, err := s.IssueScimToken(ctx, keys, b.ID, time.Hour, "admin")
	require.NoError(t, err)
	_, err = s.ScimUserByID(ctx, b, u.ID)
	require.ErrorIs(t, err, ErrScimNotFound)
	_, err = s.ScimUserByExternalID(ctx, b, in.ExternalID)
	require.ErrorIs(t, err, ErrScimNotFound)
	_, err = s.ScimUserByUserName(ctx, b, in.UserName)
	require.ErrorIs(t, err, ErrScimNotFound)
	in.DisplayName = "crossed"
	_, err = s.UpdateScimUser(ctx, keys, bearer, u.ID, u.Version, in)
	require.ErrorIs(t, err, ErrScimNotFound)
	_, total, err := s.PageScimUsers(ctx, b, 1, 100)
	require.NoError(t, err)
	require.Zero(t, total)
}

func TestScimRefusedChanges(t *testing.T) {
	ctx := t.Context()
	s, keys, raw, d, in := scimWriter(t)
	u, err := s.CreateScimUser(ctx, keys, raw, in)
	require.NoError(t, err)
	got, err := s.ScimUserByUserName(ctx, d, in.UserName)
	require.NoError(t, err)
	require.Equal(t, u.ID, got.ID)
	in.UserName = "new@example.com"
	_, err = s.UpdateScimUser(ctx, keys, raw, u.ID, u.Version, in)
	require.ErrorIs(t, err, ErrScimInvalid)
	in.UserName, in.Active = u.UserName, false
	_, err = s.UpdateScimUser(ctx, keys, raw, u.ID, u.Version, in)
	require.ErrorIs(t, err, ErrScimUnsupported)
	require.ErrorIs(t, s.DeleteScimUser(ctx, keys, raw, u.ID), ErrScimUnsupported)
	got, err = s.ScimUserByExternalID(ctx, d, in.ExternalID)
	require.NoError(t, err)
	require.Equal(t, u.ScimUserInput, got.ScimUserInput)
}

func TestScimPage(t *testing.T) {
	ctx := t.Context()
	s, keys, raw, d, in := scimWriter(t)
	var ids []string
	for _, name := range []string{"z", "a", "b"} {
		in.ExternalID, in.UserName = name, name+"@example.com"
		u, err := s.CreateScimUser(ctx, keys, raw, in)
		require.NoError(t, err)
		ids = append(ids, u.ID)
	}
	var seen []string
	for _, start := range []int{1, 3} {
		rows, total, err := s.PageScimUsers(ctx, d, start, 2)
		require.NoError(t, err)
		require.EqualValues(t, 3, total)
		require.LessOrEqual(t, len(rows), 2)
		for _, u := range rows {
			seen = append(seen, u.ID)
		}
	}
	require.ElementsMatch(t, ids, seen)
}

func TestScimRevokedBeforeWrite(t *testing.T) {
	ctx := t.Context()
	s, keys, d := scimFixture(t)
	id, raw, err := s.IssueScimToken(ctx, keys, d.ID, time.Hour, "admin")
	require.NoError(t, err)
	_, err = s.AuthenticateScim(ctx, keys, raw)
	require.NoError(t, err)
	require.NoError(t, s.RevokeScimToken(ctx, d.ID, id))
	_, err = s.CreateScimUser(ctx, keys, raw, ScimUserInput{ExternalID: "x", UserName: "x@example.com", Active: true})
	require.ErrorIs(t, err, ErrScimDenied)
	require.Zero(t, count(t, s, &Identity{}))
	require.Zero(t, count(t, s, &ScimUser{}))
}

func TestScimSubjectOfAnUnlinkedUserIsAConflict(t *testing.T) {
	ctx := t.Context()
	s, keys, raw, d, in := scimWriter(t)
	_, err := s.CreateScimUser(ctx, keys, raw, in)
	require.NoError(t, err)
	require.NoError(t, s.sys(ctx).Where("connection_id = ?", d.ConnectionID).Delete(&IdentityLink{}).Error)
	in.UserName = "b@example.com"
	_, err = s.CreateScimUser(ctx, keys, raw, in)
	require.Equal(t, ErrScimConflict, err)
	require.EqualValues(t, 1, count(t, s, &ScimUser{}))
	require.EqualValues(t, 1, count(t, s, &Identity{}), "the refused creation left an identity behind")
}
