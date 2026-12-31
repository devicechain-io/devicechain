// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package iam

import (
	"context"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestScimPgReadDuringRevocation(t *testing.T) {
	ctx := t.Context()
	f := newSamlPg(t)
	d := f.directory(t, f.conn)
	id, raw, err := f.issue(d)
	require.NoError(t, err)
	var revoked <-chan error
	err = f.s.WithScimRead(ctx, f.sec, raw, d.ID, func(read context.Context, got *ScimDirectory) error {
		revoked = async(func() error { return f.s.RevokeScimToken(ctx, d.ID, id) })
		requireWaiting(t, revoked, "revocation during admitted read")
		_, _, err := f.s.PageScimUsers(read, got, 1, 1)
		return err
	})
	require.NoError(t, err)
	require.NoError(t, receive(t, revoked))
	err = f.s.WithScimRead(ctx, f.sec, raw, d.ID, func(context.Context, *ScimDirectory) error {
		t.Fatal("revoked token admitted")
		return nil
	})
	require.ErrorIs(t, err, ErrScimDenied)
}

func TestScimPgReadDuringMemberChange(t *testing.T) {
	ctx := t.Context()
	f := newSamlPg(t)
	raw, users, groups := f.grouped(t, 100)
	g := groups[0]
	extra, _, err := f.s.CreateScimUser(ctx, f.sec, raw, ScimUserInput{UserName: "extra@example.com", ExternalID: "extra", Active: true})
	require.NoError(t, err)
	before, err := f.s.ChangeScimGroupMembers(ctx, f.sec, raw, g.ID, g.Version, ScimMemberChanges{Add: []string{extra.ID}})
	require.NoError(t, err)
	ids := []string{extra.ID}
	for _, u := range users {
		ids = append(ids, u.ID)
	}
	slices.Sort(ids)
	require.NoError(t, f.s.WithScimRead(ctx, f.sec, raw, g.DirectoryID, func(read context.Context, d *ScimDirectory) error {
		first, cursor, err := f.s.ScimGroupMembers(read, d, g.ID, "", 100)
		require.NoError(t, err)
		require.NotNil(t, cursor)
		// A separate connection commits the removal of the last edge between pages.
		_, err = f.s.ChangeScimGroupMembers(ctx, f.sec, raw, g.ID, before.Version, ScimMemberChanges{Remove: ids[100:]})
		require.NoError(t, err)
		last, _, err := f.s.ScimGroupMembers(read, d, g.ID, *cursor, 100)
		require.NoError(t, err)
		require.Equal(t, ids, append(first, last...))
		page, _, err := f.s.ReadScimGroups(read, d, ScimFilter{{"id", g.ID}}, 1, 1, true)
		require.NoError(t, err)
		require.Len(t, page, 1)
		require.Equal(t, before.Version, page[0].Version)
		require.Equal(t, ids, page[0].MemberIDs)
		return nil
	}))
	version, members := f.members(t, g)
	require.Equal(t, before.Version+1, version)
	require.Equal(t, ids[:100], members)
}
