// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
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

func TestClearPasswordRechecksSystemRolesAfterLocking(t *testing.T) {
	e := newSsoEnv(t)
	ctx := context.Background()
	e.linkedPat(t)
	_, err := e.admin.SetPassword(ctx, linkedEmail, "pw-pat")
	require.NoError(t, err)
	before, err := e.store.IdentityByEmail(ctx, linkedEmail)
	require.NoError(t, err)

	// Grant a system role after the initial identity lookup has loaded its associations.
	// The tenant connection can no longer be the identity's only way in.
	const callback = "test:grant-before-clear-password-lock"
	var granted bool
	require.NoError(t, e.db().Callback().Query().After("gorm:after_query").Register(callback, func(q *gorm.DB) {
		if q.Statement.Table == "iam_identities" && !granted {
			granted = true
			e.grantSuperuser(t, linkedEmail)
		}
	}))
	t.Cleanup(func() { _ = e.db().Callback().Query().Remove(callback) })

	cleared, err := e.m.ClearPassword(ctx, linkedEmail)
	require.True(t, granted)
	require.ErrorIs(t, err, ErrClearPasswordNoOtherWayIn)
	require.Nil(t, cleared)
	after, err := e.store.IdentityByID(ctx, before.ID)
	require.NoError(t, err)
	require.NotEmpty(t, after.SystemRoles)
	require.Equal(t, before.PasswordHash, after.PasswordHash)
	require.Equal(t, before.SessionEpoch, after.SessionEpoch)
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

// A system role removed between the redemption's first read of the identity and its re-read
// after recording the session is not minted into the token: the re-read is what the token is
// issued from, as a password sign-in's is. A role granted in that window to an identity signing
// in through a TENANT connection refuses the code, as the first read would have.
func TestSsoRedemptionMintsFromTheIdentityItReread(t *testing.T) {
	t.Run("instance connection, role removed", func(t *testing.T) {
		e := newSsoEnv(t)
		ctx := context.Background()
		e.addConnection(t, "ops-idp", iam.IdpKindInstance, "")
		e.ssoIdentity(t, "root@ops.example", "", "", "acme")
		e.grantSuperuser(t, "root@ops.example")
		require.NoError(t, e.m.LinkIdentity(ctx, "root@ops.example", "ops-idp", "sub-root"))
		l, verifier, _, _ := e.signIn(t, "ops-idp", "sub-root", "root@ops.example")
		require.NotEmpty(t, l.Code)
		var fired atomic.Bool
		e.m.refreshKV = &putHookKV{KeyValue: e.m.refreshKV, beforeSessionPut: func() {
			fired.Store(true)
			_, err := e.admin.SetSystemRoles(ctx, "root@ops.example", nil)
			require.NoError(t, err)
		}}
		ia, err := e.m.CompleteSso(ctx, l.Code, verifier)
		require.True(t, fired.Load(), "the removal was never staged")
		require.NoError(t, err)
		require.False(t, ia.Superuser, "the removed role must not be reported")
		claims, err := e.m.validator.ValidateIdentity(ia.IdentityToken)
		require.NoError(t, err)
		require.Empty(t, claims.Roles, "the removed role must not be minted")
		require.False(t, claims.HasAuthority(auth.UserWrite), "the removed authorities must not be minted")
	})
	t.Run("tenant connection, role granted", func(t *testing.T) {
		e := newSsoEnv(t)
		ctx := context.Background()
		e.linkedPat(t)
		l, verifier, _, _ := e.signIn(t, "acme-idp", "sub-pat", linkedEmail)
		require.NotEmpty(t, l.Code)
		before := sessionKeysFor(t, e.m.refreshKV, linkedEmail)
		var fired atomic.Bool
		e.m.refreshKV = &putHookKV{KeyValue: e.m.refreshKV, beforeSessionPut: func() {
			fired.Store(true)
			e.grantSuperuser(t, linkedEmail)
		}}
		_, err := e.m.CompleteSso(ctx, l.Code, verifier)
		require.True(t, fired.Load(), "the grant was never staged")
		require.ErrorIs(t, err, ErrSsoCodeInvalid)
		require.ElementsMatch(t, before, sessionKeysFor(t, e.m.refreshKV, linkedEmail))
	})
}
