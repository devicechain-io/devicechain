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
	// hold runs fn in a transaction that stays open until the returned function is called.
	hold := func(t *testing.T, f *samlPg, fn func(tx *Store) error) (commit func() error) {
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
		commit := hold(t, f, admit(f, raw))
		revoked := async(func() error { return f.s.RevokeScimToken(ctx, d.ID, id) })
		requireWaiting(t, revoked, "the revocation")
		require.NoError(t, commit())
		require.NoError(t, receive(t, revoked))
		_, err := f.s.AuthenticateScim(ctx, f.sec, raw)
		require.ErrorIs(t, err, ErrScimDenied)
	})
	t.Run("revoke first", func(t *testing.T) {
		f, d, id, raw := setup(t)
		commit := hold(t, f, func(tx *Store) error { return tx.RevokeScimToken(ctx, d.ID, id) })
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
