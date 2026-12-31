// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"errors"
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// failWrites makes the next n deletes and updates of table fail with err, and counts them all.
func failWrites(t *testing.T, s *Store, table string, n int, err error) *int {
	t.Helper()
	seen := new(int)
	hook := func(db *gorm.DB) {
		if db.DryRun || db.Statement.Table != table {
			return
		}
		if *seen++; *seen <= n {
			_ = db.AddError(err)
		}
	}
	cb := s.sys(context.Background()).Callback()
	require.NoError(t, cb.Create().After("gorm:create").Register("test:fail", hook))
	require.NoError(t, cb.Update().After("gorm:update").Register("test:fail", hook))
	require.NoError(t, cb.Delete().After("gorm:delete").Register("test:fail", hook))
	return seen
}

// A group write or an identity's deletion that PostgreSQL ends for another transaction runs again
// from the start, a bounded number of times. Any other failure is returned at once.
func TestScimWritesRunAgainAfterADeadlock(t *testing.T) {
	ctx := t.Context()
	deadlock, broken := &pgconn.PgError{Code: "40P01"}, errors.New("store down")
	type fixture struct {
		s     *Store
		write func() error
		done  func(t *testing.T)
	}
	setup := func(t *testing.T, name string) fixture {
		s, keys, raw, d, in := scimWriter(t)
		u, err := s.CreateScimUser(ctx, keys, raw, in)
		require.NoError(t, err)
		g, err := s.CreateScimGroup(ctx, keys, raw, ScimGroupInput{DisplayName: "Ops"}, nil)
		require.NoError(t, err)
		now := func(t *testing.T) *ScimGroup {
			got, err := s.ScimGroupByID(ctx, d, g.ID)
			require.NoError(t, err)
			require.Equal(t, g.Version+1, got.Version)
			return got
		}
		switch name {
		case "create":
			return fixture{s, func() error {
				_, err := s.CreateScimGroup(ctx, keys, raw, ScimGroupInput{DisplayName: "New"}, []string{u.ID})
				return err
			}, func(t *testing.T) {
				require.EqualValues(t, 2, count(t, s, &ScimGroup{}))
				require.EqualValues(t, 1, count(t, s, &scimGroupMember{}))
			}}
		case "rename":
			return fixture{s, func() error {
				_, err := s.RenameScimGroup(ctx, keys, raw, g.ID, g.Version, "New")
				return err
			}, func(t *testing.T) { require.Equal(t, "New", now(t).DisplayName) }}
		case "members":
			return fixture{s, func() error {
				_, err := s.ChangeScimGroupMembers(ctx, keys, raw, g.ID, g.Version, ScimMemberChanges{Add: []string{u.ID}})
				return err
			}, func(t *testing.T) { now(t); require.EqualValues(t, 1, count(t, s, &scimGroupMember{})) }}
		case "delete":
			return fixture{s, func() error { return s.DeleteScimGroup(ctx, keys, raw, g.ID, g.Version) },
				func(t *testing.T) { require.Zero(t, count(t, s, &ScimGroup{})) }}
		}
		id, err := s.IdentityByID(ctx, u.IdentityID)
		require.NoError(t, err)
		return fixture{s, func() error { return s.DeleteIdentity(ctx, keys, id) },
			func(t *testing.T) { require.Zero(t, count(t, s, &Identity{})) }}
	}
	for name, table := range map[string]string{"create": "iam_scim_groups", "rename": "iam_scim_groups",
		"members": "iam_scim_groups", "delete": "iam_scim_groups", "delete identity": "iam_identities"} {
		t.Run(name+"/twice", func(t *testing.T) {
			f := setup(t, name)
			seen := failWrites(t, f.s, table, 2, deadlock)
			require.NoError(t, f.write())
			require.Equal(t, 3, *seen)
			f.done(t)
		})
		t.Run(name+"/always", func(t *testing.T) {
			f := setup(t, name)
			seen := failWrites(t, f.s, table, 100, deadlock)
			err := f.write()
			require.Equal(t, conflictAttempts, *seen)
			if name != "delete identity" {
				require.ErrorIs(t, err, deadlock)
				return
			}
			var stale *rdb.StaleWriteError
			require.ErrorAs(t, err, &stale, "the operator is not told to try again")
			require.EqualValues(t, 1, count(t, f.s, &Identity{}))
		})
		t.Run(name+"/other failure", func(t *testing.T) {
			f := setup(t, name)
			seen := failWrites(t, f.s, table, 100, broken)
			require.ErrorIs(t, f.write(), broken)
			require.Equal(t, 1, *seen)
		})
	}
}

// A rename that could not read the mappings is not told that its name is taken.
func TestScimRenameReturnsTheStoreError(t *testing.T) {
	ctx := t.Context()
	s, keys, raw, _, _ := scimWriter(t)
	g, err := s.CreateScimGroup(ctx, keys, raw, ScimGroupInput{DisplayName: "Ops"}, nil)
	require.NoError(t, err)
	broken := errors.New("store down")
	require.NoError(t, s.sys(ctx).Callback().Query().Before("gorm:query").Register("test:broken", func(db *gorm.DB) {
		if db.Statement.Table == "iam_idp_role_mappings" {
			_ = db.AddError(broken)
		}
	}))
	_, err = s.RenameScimGroup(ctx, keys, raw, g.ID, g.Version, "New")
	require.ErrorIs(t, err, broken)
}
