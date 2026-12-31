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
