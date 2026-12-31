// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestScimReadAdmission(t *testing.T) {
	ctx := t.Context()
	s, keys, d := scimFixture(t)
	id, raw, err := s.IssueScimToken(ctx, keys, d.ID, time.Hour, "admin")
	require.NoError(t, err)
	read := func(directoryID uint) error {
		return s.WithScimRead(ctx, keys, raw, directoryID, func(context.Context, *ScimDirectory) error {
			t.Fatal("refused credential reached callback")
			return nil
		})
	}
	require.ErrorIs(t, read(d.ID+1), ErrScimDenied)
	require.NoError(t, s.RevokeScimToken(ctx, d.ID, id))
	require.ErrorIs(t, read(d.ID), ErrScimDenied)
	_, raw, err = s.IssueScimToken(ctx, keys, d.ID, time.Hour, "admin")
	require.NoError(t, err)
	require.NoError(t, s.sys(ctx).Model(&SamlConnection{ConnectionID: d.ConnectionID}).Update("enabled", false).Error)
	require.ErrorIs(t, read(d.ID), ErrScimDenied)
	require.NoError(t, s.sys(ctx).Model(&SamlConnection{ConnectionID: d.ConnectionID}).Update("enabled", true).Error)
	require.NoError(t, s.sys(ctx).Unscoped().Delete(&Tenant{}, d.TenantIncarnation).Error)
	ssoTenant(t, s, d.TenantId)
	require.ErrorIs(t, read(d.ID), ErrScimDenied)
}

func TestScimReadExpired(t *testing.T) {
	ctx := t.Context()
	s, keys, d := scimFixture(t)
	id, raw, err := s.IssueScimToken(ctx, keys, d.ID, time.Hour, "admin")
	require.NoError(t, err)
	require.NoError(t, s.sys(ctx).Model(&ScimToken{ID: id}).Update("expires_at", time.Now().Add(-time.Hour)).Error)
	err = s.WithScimRead(ctx, keys, raw, d.ID, func(context.Context, *ScimDirectory) error {
		t.Fatal("expired token admitted")
		return nil
	})
	require.ErrorIs(t, err, ErrScimDenied)
}

func TestScimReadUserFilters(t *testing.T) {
	ctx := t.Context()
	s, keys, raw, d, in := scimWriter(t)
	u, _, err := s.CreateScimUser(ctx, keys, raw, in)
	require.NoError(t, err)
	for _, tc := range []struct {
		filter ScimFilter
		total  int
	}{
		{ScimFilter{{"id", u.ID}}, 1},
		{ScimFilter{{"userName", "A@EXAMPLE.COM"}, {"externalId", "Sub"}}, 1},
		{ScimFilter{{"id", u.ID}, {"externalId", "sub"}}, 0},
		{ScimFilter{{"userName", "probe"}}, 0},
	} {
		rows, total, err := s.ReadScimUsers(ctx, d, tc.filter, 1, 1)
		require.NoError(t, err)
		require.EqualValues(t, tc.total, total, tc.filter)
		require.Len(t, rows, tc.total)
	}
	_, _, err = s.ReadScimUsers(ctx, d, ScimFilter{{"displayName", "A"}}, 1, 1)
	require.ErrorIs(t, err, ErrScimInvalid)
}

func TestScimReadFilterBeforePage(t *testing.T) {
	ctx := t.Context()
	s, keys, raw, d, _ := scimWriter(t)
	var ids []string
	for _, name := range []string{"Ops", "OPS", "Other"} {
		g, _, err := s.CreateScimGroup(ctx, keys, raw, ScimGroupInput{DisplayName: name, ExternalID: name}, nil)
		require.NoError(t, err)
		if name != "Other" {
			ids = append(ids, g.ID)
		}
	}
	slices.Sort(ids)
	filter := ScimFilter{{"displayName", "ops"}}
	rows, total, err := s.ReadScimGroups(ctx, d, filter, 2, 1, false)
	require.NoError(t, err)
	require.EqualValues(t, 2, total)
	require.Len(t, rows, 1)
	require.Equal(t, ids[1], rows[0].ID)
	rows, total, err = s.ReadScimGroups(ctx, d, ScimFilter{{"id", ids[0]}}, 2, 1, false)
	require.NoError(t, err)
	require.Empty(t, rows)
	require.EqualValues(t, 1, total)
	rows, total, err = s.ReadScimGroups(ctx, d, filter, 1, 0, true)
	require.NoError(t, err)
	require.Empty(t, rows)
	require.EqualValues(t, 2, total)
	_, total, err = s.ReadScimGroups(ctx, d, append(filter, ScimPredicate{"externalId", "OPS"}), 1, 1, false)
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	_, _, err = s.ReadScimGroups(ctx, d, ScimFilter{{"id", "a"}, {"id", "b"}, {"id", "c"}}, 1, 1, false)
	require.ErrorIs(t, err, ErrScimInvalid)
}

func TestScimReadDirectoryScope(t *testing.T) {
	ctx := t.Context()
	s, keys, raw, d, in := scimWriter(t)
	u, _, err := s.CreateScimUser(ctx, keys, raw, in)
	require.NoError(t, err)
	g, _, err := s.CreateScimGroup(ctx, keys, raw, ScimGroupInput{DisplayName: "Ops"}, []string{u.ID})
	require.NoError(t, err)
	c, _ := samlConnectionFor(t, s, "second", d.TenantId)
	allowScimSaml(t, s, c.ID, d.TenantId)
	other, err := s.CreateScimDirectory(ctx, c.ID)
	require.NoError(t, err)
	_, total, err := s.ReadScimUsers(ctx, other, ScimFilter{{"externalId", in.ExternalID}}, 1, 1)
	require.NoError(t, err)
	require.Zero(t, total)
	rows, total, err := s.ReadScimGroups(ctx, other, ScimFilter{{"displayName", "ops"}}, 1, 1, true)
	require.NoError(t, err)
	require.Zero(t, total)
	require.Empty(t, rows)
	_, err = s.ReadScimGroup(ctx, other, g.ID, true)
	require.ErrorIs(t, err, ErrScimNotFound)
}

func TestScimReadMemberSnapshot(t *testing.T) {
	ctx := t.Context()
	s, keys, raw, d, in := scimWriter(t)
	u, _, err := s.CreateScimUser(ctx, keys, raw, in)
	require.NoError(t, err)
	g, _, err := s.CreateScimGroup(ctx, keys, raw, ScimGroupInput{DisplayName: "Ops"}, []string{u.ID})
	require.NoError(t, err)
	var admitted gorm.ConnPool
	require.NoError(t, s.sys(ctx).Callback().Query().Before("gorm:query").Register("test:scim-snapshot", func(q *gorm.DB) {
		if q.Statement.Table == "iam_scim_tokens" {
			admitted = q.Statement.ConnPool
		}
		if q.Statement.Table == "iam_scim_group_members" || q.Statement.Table == "iam_scim_users" || q.Statement.Table == "iam_scim_groups" {
			require.NotNil(t, admitted)
			require.Same(t, admitted, q.Statement.ConnPool, q.Statement.Table)
		}
	}))
	stop := errors.New("caller stopped")
	err = s.WithScimRead(ctx, keys, raw, d.ID, func(ctx context.Context, got *ScimDirectory) error {
		require.Equal(t, d.ID, got.ID)
		_, bounded := ctx.Deadline()
		require.True(t, bounded)
		ids, _, err := s.ScimGroupMembers(ctx, got, g.ID, "", 1)
		require.NoError(t, err)
		require.Equal(t, []string{u.ID}, ids)
		_, _, err = s.PageScimUsers(ctx, got, 1, 1)
		require.NoError(t, err)
		_, _, err = s.PageScimGroups(ctx, got, 1, 1)
		require.NoError(t, err)
		return stop
	})
	require.ErrorIs(t, err, stop)
}

func TestScimReadAllMembers(t *testing.T) {
	ctx := t.Context()
	s, keys, raw, d, in := scimWriter(t)
	var ids []string
	for i := range 101 {
		in.ExternalID, in.UserName = fmt.Sprint(i), fmt.Sprintf("p%d@example.com", i)
		u, _, err := s.CreateScimUser(ctx, keys, raw, in)
		require.NoError(t, err)
		ids = append(ids, u.ID)
	}
	g, _, err := s.CreateScimGroup(ctx, keys, raw, ScimGroupInput{DisplayName: "Ops"}, ids[:100])
	require.NoError(t, err)
	g, err = s.ChangeScimGroupMembers(ctx, keys, raw, g.ID, g.Version, ScimMemberChanges{Add: ids[100:]})
	require.NoError(t, err)
	first := ids[0]
	other, _, err := s.CreateScimGroup(ctx, keys, raw, ScimGroupInput{DisplayName: "Field"}, []string{first})
	require.NoError(t, err)
	slices.Sort(ids)
	one, err := s.ReadScimGroup(ctx, d, g.ID, true)
	require.NoError(t, err)
	require.Equal(t, g.Version, one.Version)
	require.Equal(t, ids, one.MemberIDs)

	queries := 0
	require.NoError(t, s.sys(ctx).Callback().Query().Before("gorm:query").Register("test:scim-edges", func(q *gorm.DB) {
		if q.Statement.Table == "iam_scim_group_members" {
			queries++
		}
	}))
	groups, total, err := s.ReadScimGroups(ctx, d, nil, 1, 100, true)
	require.NoError(t, err)
	require.EqualValues(t, 2, total)
	require.Len(t, groups, 2)
	require.Equal(t, 1, queries)
	for _, row := range groups {
		if row.ID == other.ID {
			require.Equal(t, []string{first}, row.MemberIDs)
		} else {
			require.Equal(t, g.ID, row.ID)
			require.Equal(t, ids, row.MemberIDs)
		}
	}
}

func TestScimReadExcludedMembers(t *testing.T) {
	ctx := t.Context()
	s, keys, raw, d, _ := scimWriter(t)
	g, _, err := s.CreateScimGroup(ctx, keys, raw, ScimGroupInput{DisplayName: "Ops"}, nil)
	require.NoError(t, err)
	require.NoError(t, s.sys(ctx).Callback().Query().Before("gorm:query").Register("test:no-edges", func(q *gorm.DB) {
		require.NotEqual(t, "iam_scim_group_members", q.Statement.Table)
	}))
	_, err = s.ReadScimGroup(ctx, d, g.ID, false)
	require.NoError(t, err)
	_, _, err = s.ReadScimGroups(ctx, d, nil, 1, 1, false)
	require.NoError(t, err)
}
