// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

// SCIM tokens against the writers they race, on a REAL PostgreSQL: SQLite drops the row locks
// that hold the limit of two live tokens and that make a revocation final.
//
//	DC_IT_PGHOST=127.0.0.1 DC_IT_PGPORT=$PORT go test -tags "integration claims_dormant" -count=1 -run ScimPg ./iam/ -v
package iam

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func (f *samlPg) directory(t *testing.T, c *IdpConnection) *ScimDirectory {
	t.Helper()
	d, err := f.s.CreateScimDirectory(context.Background(), c.ID)
	require.NoError(t, err)
	return d
}

func (f *samlPg) issue(d *ScimDirectory) (uint, string, error) {
	return f.s.IssueScimToken(context.Background(), f.sec, d.ID, time.Hour, "op")
}

// hold runs fn in a transaction that stays open until the returned function is called.
func (f *samlPg) hold(t *testing.T, fn func(tx *Store) error) (commit func() error) {
	t.Helper()
	held, release := make(chan struct{}), make(chan struct{})
	done := async(func() error {
		return f.s.InTransaction(context.Background(), func(tx *Store) error {
			err := fn(tx)
			close(held)
			<-release
			return err
		})
	})
	<-held
	return func() error { close(release); return receive(t, done) }
}

// The first tokens of two directories also race to create the one key all digests use.
func TestScimPgIssuersTogetherLeaveTwoLiveTokens(t *testing.T) {
	f := newSamlPg(t)
	other := f.connection("other-saml")
	require.NoError(t, f.create(context.Background(), other))
	type issued struct {
		raw string
		err error
	}
	directories := []*ScimDirectory{f.directory(t, f.conn), f.directory(t, other)}
	start, results := make(chan struct{}), make([]chan issued, len(directories))
	const issuers = 3
	for i, d := range directories {
		results[i] = make(chan issued, issuers)
		for range issuers {
			go func() {
				<-start
				_, raw, err := f.issue(d)
				results[i] <- issued{raw, err}
			}()
		}
	}
	close(start)
	for i, d := range directories {
		live := 0
		for range issuers {
			got := <-results[i]
			if got.err != nil {
				require.ErrorIs(t, got.err, ErrScimDenied)
				continue
			}
			live++
			admitted, err := f.s.AuthenticateScim(context.Background(), f.sec, got.raw)
			require.NoError(t, err, "a token that was handed out does not work")
			require.Equal(t, d.ID, admitted.ID)
		}
		require.Equal(t, 2, live)
	}
	require.EqualValues(t, 4, count(t, f.s, &ScimToken{}))
}

// A revocation that has returned is final: a write admitted before it has committed, and one
// that comes after it is refused.
func TestScimPgRevokeAgainstAnAdmittedWrite(t *testing.T) {
	ctx := context.Background()
	setup := func(t *testing.T) (f *samlPg, d *ScimDirectory, id uint, raw string) {
		t.Helper()
		f = newSamlPg(t)
		d = f.directory(t, f.conn)
		id, raw, err := f.issue(d)
		require.NoError(t, err)
		return f, d, id, raw
	}
	admit := func(f *samlPg, raw string) func(tx *Store) error {
		return func(tx *Store) error { _, err := tx.LockScim(ctx, f.sec, raw); return err }
	}
	t.Run("write first", func(t *testing.T) {
		f, d, id, raw := setup(t)
		commit := f.hold(t, admit(f, raw))
		revoked := async(func() error { return f.s.RevokeScimToken(ctx, d.ID, id) })
		requireWaiting(t, revoked, "the revocation")
		require.NoError(t, commit())
		require.NoError(t, receive(t, revoked))
		_, err := f.s.AuthenticateScim(ctx, f.sec, raw)
		require.ErrorIs(t, err, ErrScimDenied)
	})
	t.Run("revoke first", func(t *testing.T) {
		f, d, id, raw := setup(t)
		commit := f.hold(t, func(tx *Store) error { return tx.RevokeScimToken(ctx, d.ID, id) })
		written := async(func() error { return f.s.InTransaction(ctx, admit(f, raw)) })
		requireWaiting(t, written, "the write")
		require.NoError(t, commit())
		require.ErrorIs(t, receive(t, written), ErrScimDenied)
	})
	t.Run("purge first", func(t *testing.T) {
		f, _, _, raw := setup(t)
		require.ErrorIs(t, f.cutFirst(t, func(ctx context.Context) error { return f.s.InTransaction(ctx, admit(f, raw)) }), ErrScimDenied)
		f.erase(t)
		require.Zero(t, count(t, f.s, &ScimToken{}))
		require.Zero(t, count(t, f.s, &ScimDirectory{}))
	})
}

// provisioning is a directory that may create people at example.com.
func (f *samlPg) provisioning(t *testing.T) (raw string, in ScimUserInput) {
	t.Helper()
	_, err := f.s.AddIdpDomain(context.Background(), f.conn.ID, "example.com", "op")
	require.NoError(t, err)
	_, raw, err = f.issue(f.directory(t, f.conn))
	require.NoError(t, err)
	return raw, ScimUserInput{ExternalID: "person-1", UserName: "ada@example.com", DisplayName: "Ada", Active: true}
}

func TestScimPgCreationsTogetherMakeOneUser(t *testing.T) {
	f := newSamlPg(t)
	raw, in := f.provisioning(t)
	type made struct {
		u   *ScimUser
		err error
	}
	const creations = 5
	start, results := make(chan struct{}), make(chan made, creations)
	for range creations {
		go func() {
			<-start
			u, err := f.s.CreateScimUser(context.Background(), f.sec, raw, in)
			results <- made{u, err}
		}()
	}
	close(start)
	ids := map[string]bool{}
	for range creations {
		got := <-results
		require.NoError(t, got.err)
		ids[got.u.ID] = true
	}
	require.Len(t, ids, 1)
	require.EqualValues(t, 1, count(t, f.s, &ScimUser{}))
	require.EqualValues(t, 1, count(t, f.s, &IdentityLink{}))
	require.EqualValues(t, 1, count(t, f.s, &Identity{}))
}

// A domain that has been taken away lets nobody in who was not already there.
func TestScimPgCreateAgainstRemovingTheDomain(t *testing.T) {
	ctx := context.Background()
	remove := func(s *Store, f *samlPg) error {
		_, err := s.RemoveIdpDomain(ctx, f.conn.ID, "example.com")
		return err
	}
	create := func(s *Store, f *samlPg, raw string, in ScimUserInput) error {
		_, err := s.CreateScimUser(ctx, f.sec, raw, in)
		return err
	}
	t.Run("create first", func(t *testing.T) {
		f := newSamlPg(t)
		raw, in := f.provisioning(t)
		commit := f.hold(t, func(tx *Store) error { return create(tx, f, raw, in) })
		removed := async(func() error { return remove(f.s, f) })
		requireWaiting(t, removed, "the removal")
		require.NoError(t, commit())
		require.NoError(t, receive(t, removed))
		require.EqualValues(t, 1, count(t, f.s, &ScimUser{}))
	})
	t.Run("remove first", func(t *testing.T) {
		f := newSamlPg(t)
		raw, in := f.provisioning(t)
		commit := f.hold(t, func(tx *Store) error { return remove(tx, f) })
		created := async(func() error { return create(f.s, f, raw, in) })
		requireWaiting(t, created, "the creation")
		require.NoError(t, commit())
		require.ErrorIs(t, receive(t, created), ErrScimDomain)
		require.Zero(t, count(t, f.s, &Identity{}))
	})
}

// grouped is count users, each a member of both of two groups.
func (f *samlPg) grouped(t *testing.T, count int) (raw string, users []*ScimUser, groups []*ScimGroup) {
	t.Helper()
	ctx := context.Background()
	raw, in := f.provisioning(t)
	var ids []string
	for i := range count {
		in.ExternalID, in.UserName = fmt.Sprint("person-", i), fmt.Sprintf("p%d@example.com", i)
		u, err := f.s.CreateScimUser(ctx, f.sec, raw, in)
		require.NoError(t, err)
		users, ids = append(users, u), append(ids, u.ID)
	}
	for _, name := range []string{"Ops", "Field"} {
		g, err := f.s.CreateScimGroup(ctx, f.sec, raw, ScimGroupInput{DisplayName: name}, ids)
		require.NoError(t, err)
		groups = append(groups, g)
	}
	return raw, users, groups
}

func (f *samlPg) members(t *testing.T, g *ScimGroup) (version int64, ids []string) {
	t.Helper()
	var now ScimGroup
	require.NoError(t, f.db.Take(&now, "id = ?", g.ID).Error)
	require.NoError(t, f.db.Model(&scimGroupMember{}).Where("group_id = ?", g.ID).Order("user_id").Pluck("user_id", &ids).Error)
	return now.Version, ids
}

// Deleting a user locks the user and then, in its trigger, the user's groups. A change of the
// members must take the same order: each side waits for the other, and neither is a deadlock.
func TestScimPgMemberChangeAgainstDeletingTheUser(t *testing.T) {
	ctx := context.Background()
	type fixture struct {
		*samlPg
		raw   string
		users []*ScimUser
		g     *ScimGroup
	}
	setup := func(t *testing.T) *fixture {
		f := newSamlPg(t)
		raw, users, groups := f.grouped(t, 2)
		return &fixture{f, raw, users, groups[0]}
	}
	drop := func(f *fixture, s *Store) error {
		return s.sys(ctx).Unscoped().Where("id = ?", f.users[0].IdentityID).Delete(&Identity{}).Error
	}
	remove := func(f *fixture, s *Store) error {
		_, err := s.ChangeScimGroupMembers(ctx, f.sec, f.raw, f.g.ID, f.g.Version, ScimMemberChanges{Remove: []string{f.users[0].ID}})
		return err
	}
	t.Run("change first", func(t *testing.T) {
		f := setup(t)
		commit := f.hold(t, func(tx *Store) error { return remove(f, tx) })
		dropped := async(func() error { return drop(f, f.s) })
		requireWaiting(t, dropped, "the deletion")
		require.NoError(t, commit())
		require.NoError(t, receive(t, dropped))
		version, ids := f.members(t, f.g)
		require.Equal(t, []string{f.users[1].ID}, ids)
		require.Equal(t, f.g.Version+1, version)
	})
	t.Run("deletion first", func(t *testing.T) {
		f := setup(t)
		commit := f.hold(t, func(tx *Store) error { return drop(f, tx) })
		changed := async(func() error { return remove(f, f.s) })
		requireWaiting(t, changed, "the change")
		require.NoError(t, commit())
		require.ErrorIs(t, receive(t, changed), ErrScimInvalid)
		version, ids := f.members(t, f.g)
		require.Equal(t, []string{f.users[1].ID}, ids)
		require.Equal(t, f.g.Version+1, version, "the group did not notice that a member went")
	})
	// The deletion holds the user and is stopped before its trigger reaches the group.
	t.Run("deletion half way", func(t *testing.T) {
		f := setup(t)
		blocker := f.db.Begin()
		require.NoError(t, blocker.Error)
		defer blocker.Rollback()
		require.NoError(t, blocker.Exec(`SELECT 1 FROM "user-management".iam_scim_groups WHERE id = ? FOR UPDATE`, f.g.ID).Error)
		dropped := async(func() error { return drop(f, f.s) })
		requireWaiting(t, dropped, "the deletion")
		changed := async(func() error { return remove(f, f.s) })
		requireWaiting(t, changed, "the change")
		require.NoError(t, blocker.Commit().Error)
		require.NoError(t, receive(t, dropped))
		require.ErrorIs(t, receive(t, changed), ErrScimInvalid)
	})
}

// Users of the same groups that are deleted at once, however often, never deadlock.
func TestScimPgUsersOfTheSameGroupsDeletedTogether(t *testing.T) {
	f := newSamlPg(t)
	const people = 12
	_, users, groups := f.grouped(t, people)
	start, results := make(chan struct{}), make(chan error, people)
	for _, u := range users {
		go func() {
			<-start
			results <- f.s.sys(context.Background()).Unscoped().Where("id = ?", u.IdentityID).Delete(&Identity{}).Error
		}()
	}
	close(start)
	for range people {
		require.NoError(t, <-results)
	}
	for _, g := range groups {
		version, ids := f.members(t, g)
		require.Empty(t, ids)
		require.Equal(t, g.Version+people, version)
	}
}
