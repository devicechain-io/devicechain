// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package iam

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// A password reset in flight (the identity row written, not committed): the self-service link
// waits on the row, then finds the sign-in it was begun under ended and writes nothing.
func TestSsoPgSelfServiceLinkWaitsForAResetInFlight(t *testing.T) {
	f := newSsoPgFixture(t)
	ctx := context.Background()
	require.NoError(t, f.db.Where("id = ?", f.link.ID).Delete(&IdentityLink{}).Error)
	before := f.id.SessionEpoch
	require.NotEmpty(t, before)

	x := f.db.Begin()
	require.NoError(t, x.Error)
	require.NoError(t, x.Model(&Identity{}).Where("id = ?", f.id.ID).Update("session_epoch", "reset-in-flight").Error)
	done := async(func() error {
		return f.s.CreateSelfServiceLink(ctx, &IdentityLink{IdentityID: f.id.ID, ConnectionID: f.conn.ID,
			Subject: "sub-new", CreatedBy: "test"}, before, true)
	})
	requireWaiting(t, done, "the link")
	requireLockWaiter(t, f.db)
	require.NoError(t, x.Commit().Error)
	require.ErrorIs(t, receive(t, done), ErrLinkSessionEnded)
	var n int64
	require.NoError(t, f.db.Model(&IdentityLink{}).Where("identity_id = ?", f.id.ID).Count(&n).Error)
	require.Zero(t, n, "a link was written after the reset")
}

// The other order: a link in flight holds the identity row, so a reset waits for it. The link
// commits and stands; the reset then ends the sign-in it was written under, with the rest.
func TestSsoPgAResetWaitsForASelfServiceLinkInFlight(t *testing.T) {
	f := newSsoPgFixture(t)
	require.NoError(t, f.db.Where("id = ?", f.link.ID).Delete(&IdentityLink{}).Error)
	y := f.db.Begin()
	require.NoError(t, y.Error)
	require.NoError(t, createSelfServiceLinkIn(y, &IdentityLink{IdentityID: f.id.ID, ConnectionID: f.conn.ID,
		Subject: "sub-new", CreatedBy: "test"}, f.id.SessionEpoch, true))
	done := async(func() error {
		return f.db.Model(&Identity{}).Where("id = ?", f.id.ID).Update("session_epoch", "reset-after").Error
	})
	requireWaiting(t, done, "the reset")
	requireLockWaiter(t, f.db)
	require.NoError(t, y.Commit().Error)
	require.NoError(t, receive(t, done))
}

// Confirming an enrolment takes the identity row before the factor, the order an identity
// delete takes them in: with the identity row held by a delete in flight, the confirmation
// waits WITHOUT holding the factor, so the delete can still take it (no deadlock).
func TestMfaPgConfirmationTakesTheIdentityBeforeTheFactor(t *testing.T) {
	s, store := newMfaPostgres(t)
	ctx := context.Background()
	id := &Identity{Email: "lock-order@example.com", Enabled: true}
	require.NoError(t, s.CreateIdentity(ctx, id))
	_, err := s.BeginMfaEnrollment(ctx, store, id.ID, mfaSeed)
	require.NoError(t, err)
	db := s.sys(ctx)

	x := db.Begin()
	require.NoError(t, x.Error)
	var held []Identity
	require.NoError(t, x.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").Where("id = ?", id.ID).Find(&held).Error)
	done := async(func() error {
		return s.ConfirmMfaEnrollmentRotating(ctx, store, id, stepVerify(0, false), nil, time.Now())
	})
	requireWaiting(t, done, "the confirmation")
	requireLockWaiter(t, db)
	var factors []MfaFactor
	require.NoError(t, x.Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).
		Where("identity_id = ?", id.ID).Find(&factors).Error,
		"the waiting confirmation holds the factor: a delete holding the identity would deadlock on it")
	require.Len(t, factors, 1)
	require.NoError(t, x.Rollback().Error)
	require.ErrorIs(t, receive(t, done), ErrMfaCodeInvalid)
}

// An operator's reset and a person's own disable take the identity row before the factor too:
// with the identity held, each waits WITHOUT holding the factor. So does replacing the recovery
// codes, whose insert reaches for the identity row through the codes' foreign key: holding the
// factor while it waited there, it would deadlock against any of the others.
func TestMfaPgResetAndDisableTakeTheIdentityBeforeTheFactor(t *testing.T) {
	for name, remove := range map[string]func(s *Store, store secrets.SecretStore, id *Identity) error{
		"recovery codes replaced": func(s *Store, _ secrets.SecretStore, id *Identity) error {
			return s.ReplaceMfaRecoveryCodes(context.Background(), id.ID, []string{"digest-a", "digest-b"})
		},
		"operator reset": func(s *Store, store secrets.SecretStore, id *Identity) error {
			return s.ResetMfa(context.Background(), store, id, "")
		},
		"own disable": func(s *Store, store secrets.SecretStore, id *Identity) error {
			return s.DisableMfa(context.Background(), store, id)
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, store := newMfaPostgres(t)
			id, _ := pgFactor(t, s, store, "lock-order-"+strings.ReplaceAll(name, " ", "-")+"@example.com")
			db := s.sys(context.Background())
			x := db.Begin()
			require.NoError(t, x.Error)
			var held []Identity
			require.NoError(t, x.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").Where("id = ?", id.ID).Find(&held).Error)
			done := async(func() error { return remove(s, store, id) })
			requireWaiting(t, done, name)
			requireLockWaiter(t, db)
			var factors []MfaFactor
			require.NoError(t, x.Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).
				Where("identity_id = ?", id.ID).Find(&factors).Error,
				"the waiting %s holds the factor: a transaction holding the identity would deadlock on it", name)
			require.NoError(t, x.Rollback().Error)
			require.NoError(t, receive(t, done))
		})
	}
}

// requireLockWaiter asserts that some session of this database is waiting on a lock right now,
// so a "the other side waited" test is about a lock and not about timing.
func requireLockWaiter(t *testing.T, db *gorm.DB) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		var n int64
		require.NoError(t, db.Raw(`SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&n).Error)
		if n > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("no session is waiting on a lock: the other side is not blocked by the one held")
		}
		time.Sleep(50 * time.Millisecond)
	}
}
