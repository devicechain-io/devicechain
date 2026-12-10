// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package iam

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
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
	require.NoError(t, x.Commit().Error)
	require.ErrorIs(t, receive(t, done), ErrLinkSessionEnded)
	var n int64
	require.NoError(t, f.db.Model(&IdentityLink{}).Where("identity_id = ?", f.id.ID).Count(&n).Error)
	require.Zero(t, n, "a link was written after the reset")
}

// The other order: a link in flight holds the identity row, so a reset waits for it and then
// ends the sign-in the link was written under, with the rest.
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
	var factors []MfaFactor
	require.NoError(t, x.Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).
		Where("identity_id = ?", id.ID).Find(&factors).Error,
		"the waiting confirmation holds the factor: a delete holding the identity would deadlock on it")
	require.Len(t, factors, 1)
	require.NoError(t, x.Rollback().Error)
	require.ErrorIs(t, receive(t, done), ErrMfaCodeInvalid)
}
