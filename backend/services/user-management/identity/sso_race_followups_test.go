// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// inTxOnLockedRead runs fn once, inside the transaction, just before the first locking read
// of table: the moment a concurrent writer that committed while the read waited becomes
// visible to it. SQLite drops the locking clause but the statement still carries it.
func inTxOnLockedRead(t *testing.T, db *gorm.DB, name, table string, fn func(tx *gorm.DB)) *atomic.Bool {
	t.Helper()
	var fired atomic.Bool
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register(name, func(q *gorm.DB) {
		if q.Statement.Table != table || fired.Load() {
			return
		}
		if _, locked := q.Statement.Clauses["FOR"]; !locked {
			return
		}
		fired.Store(true)
		fn(q.Session(&gorm.Session{NewDB: true}))
	}))
	t.Cleanup(func() { _ = db.Callback().Query().Remove(name) })
	return &fired
}

// A sign-in's membership sync grants nothing through a connection disabled since the sign-in
// judged it: the sync reads the connection under its lock and refuses.
func TestMembershipSyncRefusesADisabledConnection(t *testing.T) {
	for name, disable := range map[string]bool{"control": false, "disabled": true} {
		t.Run(name, func(t *testing.T) {
			e := newSsoEnv(t)
			ctx := context.Background()
			e.mappedPat(t)
			id, err := e.store.IdentityByEmail(ctx, linkedEmail)
			require.NoError(t, err)
			conn := e.reloadConn(t, "acme-idp")
			link, err := e.store.IdentityLinkOn(ctx, id.ID, conn.ID)
			require.NoError(t, err)
			var role iam.Role
			require.NoError(t, e.db().WithContext(core.WithSystemContext(ctx)).Where("token = ?", "viewer").First(&role).Error)
			if disable {
				require.NoError(t, e.db().WithContext(core.WithSystemContext(ctx)).Model(&iam.IdpConnection{}).
					Where("id = ?", conn.ID).Update("enabled", false).Error)
			}
			changed, err := e.store.SyncManagedMembership(ctx, id.ID, "acme", conn.ID, link.ID, []iam.Role{role})
			if !disable {
				require.NoError(t, err)
				require.True(t, changed)
				require.NotNil(t, e.membership(t, linkedEmail, "acme"), "control: the sync grants the membership")
				return
			}
			require.ErrorIs(t, err, iam.ErrConnectionUnusable)
			require.False(t, changed)
			require.Nil(t, e.membership(t, linkedEmail, "acme"), "a disabled connection granted a membership")
		})
	}
}

// Approving a link with "convert" hands the connection only the memberships in tenants it
// still serves: one in a tenant it does not serve stays the administrator's.
func TestConvertingMembershipsTakesOnlyServedTenants(t *testing.T) {
	e := newSsoEnv(t)
	ctx := context.Background()
	e.linkedPat(t)
	e.addTenant(t, "other")
	id, err := e.store.IdentityByEmail(ctx, linkedEmail)
	require.NoError(t, err)
	require.NoError(t, e.db().WithContext(core.WithSystemContext(ctx)).
		Create(&iam.Membership{IdentityID: id.ID, TenantId: "other", Enabled: true}).Error)
	conn := e.reloadConn(t, "acme-idp")
	require.NoError(t, e.db().WithContext(core.WithSystemContext(ctx)).Model(&iam.Membership{}).
		Where("identity_id = ?", id.ID).Update("managed_by", nil).Error)

	require.NoError(t, e.store.MarkMembershipsManagedBy(ctx, id.ID, []string{"acme", "other"}, conn.ID))
	acme, other := e.membership(t, linkedEmail, "acme"), e.membership(t, linkedEmail, "other")
	require.NotNil(t, acme.ManagedBy, "the served tenant's membership was converted")
	require.Equal(t, conn.ID, *acme.ManagedBy)
	require.Nil(t, other.ManagedBy, "a membership in a tenant the connection does not serve was converted")
}

// Two deletes of one connection: the one that waited on the row while the other committed
// finds it gone, and answers as a delete of a missing connection does (false, no error).
func TestDeletingAConnectionAnotherDeleteRemovedIsIdempotent(t *testing.T) {
	e := newSsoEnv(t)
	ctx := context.Background()
	conn := e.reloadConn(t, "acme-idp")
	fired := inTxOnLockedRead(t, e.db(), "test:concurrent-delete", "iam_idp_connections", func(tx *gorm.DB) {
		require.NoError(t, tx.Exec("DELETE FROM iam_idp_connections WHERE id = ?", conn.ID).Error)
	})
	deleted, err := e.m.DeleteIdpConnection(ctx, "acme-idp")
	require.True(t, fired.Load(), "the concurrent delete was never staged")
	require.NoError(t, err)
	require.False(t, deleted)
}

// A confirmation whose sign-in a rotation ended is neither charged for a wrong code nor able to
// activate with a right one. A rotation that commits before the confirmation takes the identity
// row (which it holds from first to last, ahead of the factor) is seen there; the
// compare-and-set is the second line, staged here by a rotation inside the transaction once
// that row was read, which the row lock rules out between real transactions.
func TestEnrollmentConfirmationRotatedWhileWaitingOnTheFactor(t *testing.T) {
	for _, c := range []struct {
		name, table string
		right       bool
	}{
		{"wrong code, rotated before the identity lock", "iam_identities", false},
		{"right code, rotated before the identity lock", "iam_identities", true},
		{"right code, rotated after it (compare-and-set)", "iam_mfa_factors", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newMfaEnv(t)
			e.createMember(t, "pat@example.com", "pw-1")
			ctx := context.Background()
			ia, err := e.m.Login(ctx, "pat@example.com", "pw-1")
			require.NoError(t, err)
			_, err = e.m.BeginTotpEnrollment(ctx, ia.IdentityToken, "pw-1")
			require.NoError(t, err)
			checked, err := e.store.IdentityByEmail(ctx, "pat@example.com")
			require.NoError(t, err)
			fired := inTxOnLockedRead(t, e.m.db.Database, "test:rotate-in-confirmation", c.table, func(tx *gorm.DB) {
				require.NoError(t, tx.Exec("UPDATE iam_identities SET session_epoch = ? WHERE id = ?", "rotated-meanwhile", checked.ID).Error)
			})
			verify := func([]byte) (int64, bool, error) { return 1, c.right, nil }
			err = e.store.ConfirmMfaEnrollmentRotating(ctx, e.m.secrets, checked, verify, nil, time.Now())
			require.True(t, fired.Load(), "the rotation was never staged")
			require.ErrorIs(t, err, iam.ErrMfaSessionEnded)
			f, ferr := e.store.MfaFactorFor(ctx, checked.ID)
			require.NoError(t, ferr)
			require.Equal(t, iam.MfaStatePending, f.State, "an ended sign-in activated the factor")
			require.Zero(t, f.FailedCount, "an ended sign-in was charged for its code")
		})
	}
}

// A redemption refused after its session was recorded -- here an unlink that lands once the
// link was checked -- leaves no session record for "sign out everywhere" to count.
func TestSsoRedemptionRefusedAfterRecordingLeavesNoSession(t *testing.T) {
	e := newSsoEnv(t)
	ctx := context.Background()
	e.linkedPat(t)
	l, verifier, _, _ := e.signIn(t, "acme-idp", "sub-pat", linkedEmail)
	require.NotEmpty(t, l.Code)
	id, err := e.store.IdentityByEmail(ctx, linkedEmail)
	require.NoError(t, err)
	conn := e.reloadConn(t, "acme-idp")
	before := sessionKeysFor(t, e.m.refreshKV, linkedEmail)
	var fired atomic.Bool
	e.m.refreshKV = &putHookKV{KeyValue: e.m.refreshKV, beforeSessionPut: func() {
		fired.Store(true)
		_, err := e.store.DeleteIdentityLink(ctx, id.ID, conn.ID)
		require.NoError(t, err)
	}}
	_, err = e.m.CompleteSso(ctx, l.Code, verifier)
	require.True(t, fired.Load(), "the unlink was never staged")
	require.Error(t, err)
	require.ElementsMatch(t, before, sessionKeysFor(t, e.m.refreshKV, linkedEmail))
}
