// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package admin

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/conflict"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// A second membership for the same identity in the same tenant is a uniqueness
// conflict: it keeps its own sentence and carries the CONFLICT code, which is what
// dcctl's `sim create` tolerates on a re-run. Before the code existed its wording
// matched none of the phrases dcctl looked for, so a re-run stopped here.
func TestAddMembershipTwiceIsAConflict(t *testing.T) {
	s := newPurgeTestService(t)
	ctx := context.Background()
	createTenant(t, s, "acme")
	_, err := s.CreateIdentity(ctx, CreateIdentityInput{Email: "someone@example.com", Password: "hunter2hunter2", Enabled: true})
	require.NoError(t, err)
	_, err = s.AddMembership(ctx, "someone@example.com", "acme", nil)
	require.NoError(t, err)

	_, err = s.AddMembership(ctx, "someone@example.com", "acme", nil)
	require.ErrorIs(t, err, ErrAlreadyMember)
	require.True(t, conflict.Is(err), "a duplicate membership is not a conflict: %v", err)
	require.Equal(t, "identity already has a membership in this tenant", err.Error())
}

func TestOperatorMembershipInsertSharesTheIdentityLockTransaction(t *testing.T) {
	s, db := newPurgeTestServiceDB(t)
	ctx := t.Context()
	createTenant(t, s, "acme")
	id, err := s.CreateIdentity(ctx, CreateIdentityInput{Email: "member@example.com", Password: "member-password", Enabled: true})
	require.NoError(t, err)

	// SQLite drops FOR UPDATE from the generated SQL. Observe the requested lock
	// and the insert at the GORM boundary to verify they share a transaction.
	var lockTx, insertTx gorm.ConnPool
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:identity_lock_transaction", func(tx *gorm.DB) {
		_, locking := tx.Statement.Clauses["FOR"]
		if locking && tx.Statement.Table == (iam.Identity{}).TableName() {
			lockTx = tx.Statement.ConnPool
		}
	}))
	require.NoError(t, db.Callback().Create().Before("gorm:create").Register("test:membership_insert_transaction", func(tx *gorm.DB) {
		if mem, ok := tx.Statement.Dest.(*iam.Membership); ok && mem.IdentityID == id.ID && mem.TenantId == "acme" {
			insertTx = tx.Statement.ConnPool
		}
	}))

	_, err = s.AddMembership(ctx, id.Email, "acme", nil)
	require.NoError(t, err)
	_, transactional := lockTx.(gorm.TxCommitter)
	require.True(t, transactional, "the identity lock must be acquired in a transaction")
	require.Same(t, lockTx, insertTx, "the membership must be inserted before the identity lock transaction ends")
}

func TestTenantMembershipChangeLocksIdentityBeforeReadingAndWritingMembership(t *testing.T) {
	e := newPlaneEnv(t)
	e.member(t, "boss@acme.example", "acme", []string{iam.TenantAdminRoleToken})
	const target = "worker@acme.example"
	e.member(t, target, "acme", nil)
	targetIdentity, err := e.s.iam.IdentityByEmail(t.Context(), target)
	require.NoError(t, err)
	targetID := targetIdentity.ID

	// SQLite omits row locks in SQL. Observe the lock request, the membership read
	// used for authorization, and the write at the GORM callback boundary.
	var steps []string
	var lockTx, readTx, writeTx gorm.ConnPool
	require.NoError(t, e.db.Callback().Query().Before("gorm:query").Register("test:membership_edit_query_order", func(tx *gorm.DB) {
		if locking, ok := tx.Statement.Clauses["FOR"].Expression.(clause.Locking); ok && tx.Statement.Table == (iam.Identity{}).TableName() {
			require.Equal(t, "NO KEY UPDATE", locking.Strength)
			where := tx.Statement.Clauses["WHERE"].Expression.(clause.Where)
			require.Contains(t, where.Exprs, clause.Expr{SQL: "id = ?", Vars: []any{targetID}})
			steps = append(steps, "identity lock")
			lockTx = tx.Statement.ConnPool
		}
		if _, ok := tx.Statement.Dest.(*iam.Membership); ok {
			if _, inTx := tx.Statement.ConnPool.(gorm.TxCommitter); inTx {
				steps = append(steps, "membership read")
				readTx = tx.Statement.ConnPool
			}
		}
	}))
	require.NoError(t, e.db.Callback().Update().Before("gorm:update").Register("test:membership_edit_update_order", func(tx *gorm.DB) {
		if tx.Statement.Table == (iam.Membership{}).TableName() {
			steps = append(steps, "membership write")
			writeTx = tx.Statement.ConnPool
		}
	}))

	_, err = e.s.SetMemberScope(boss(), target, customers("c1"))
	require.NoError(t, err)
	// The first read only establishes that the target is a member here (nothing is locked
	// for an address this tenant cannot see); the decision rests on the read under the lock.
	require.Equal(t, []string{"membership read", "identity lock", "membership read", "membership write"}, steps)
	_, transactional := lockTx.(gorm.TxCommitter)
	require.True(t, transactional, "the identity lock must be acquired in a transaction")
	require.Same(t, lockTx, readTx)
	require.Same(t, lockTx, writeTx)
}

// A tenant administrator naming an address that is not a member of the tenant (here, a
// member of another tenant) takes no lock on that identity: the identity is global, and a
// lock would make this tenant's request wait on, and so time, the other tenant's activity.
func TestTenantMembershipChangeLocksNoIdentityOutsideTheTenant(t *testing.T) {
	e := newPlaneEnv(t)
	e.member(t, "boss@acme.example", "acme", []string{iam.TenantAdminRoleToken})
	const outsider = "worker@globex.example"
	e.member(t, outsider, "globex", nil)
	locks := 0
	require.NoError(t, e.db.Callback().Query().Before("gorm:query").Register("test:outsider_lock", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Clauses["FOR"].Expression.(clause.Locking); ok && tx.Statement.Table == (iam.Identity{}).TableName() {
			locks++
		}
	}))
	_, err := e.s.SetMemberScope(boss(), outsider, customers("c1"))
	require.ErrorIs(t, err, ErrMemberNotFound)
	require.Zero(t, locks, "an identity outside the tenant was locked")
}

// The tenant plane reads the member, locks that identity, and reads again. If the identity is
// deleted and its address re-added between the first read and the lock, the lock holds no row
// and the second read resolves the REPLACEMENT, unlocked. The change must not land on it: the
// identity read under the lock must be the one that was locked.
func TestTenantMembershipChangeRefusesAnIdentityReplacedBeforeTheLock(t *testing.T) {
	e := newPlaneEnv(t)
	e.member(t, "boss@acme.example", "acme", []string{iam.TenantAdminRoleToken})
	const target = "worker@acme.example"
	e.member(t, target, "acme", nil)
	original, err := e.s.iam.IdentityByEmail(t.Context(), target)
	require.NoError(t, err)

	var replacement iam.Identity
	swapped := false
	require.NoError(t, e.db.Callback().Query().Before("gorm:query").Register("test:replace_before_lock", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Clauses["FOR"].Expression.(clause.Locking); !ok || swapped ||
			tx.Statement.Table != (iam.Identity{}).TableName() {
			return
		}
		swapped = true
		// Another writer, committed before the lock: the identity is deleted and its address
		// re-added, a member of the same tenant.
		w := tx.Session(&gorm.Session{NewDB: true, Context: core.WithSystemContext(context.Background())}).Unscoped()
		require.NoError(t, w.Exec("DELETE FROM iam_memberships WHERE identity_id = ?", original.ID).Error)
		require.NoError(t, w.Exec("DELETE FROM iam_identities WHERE id = ?", original.ID).Error)
		replacement = iam.Identity{Email: target, Enabled: true, SessionEpoch: iam.NewSessionEpoch()}
		require.NoError(t, w.Create(&replacement).Error)
		require.NoError(t, w.Exec("INSERT INTO iam_memberships (created_at, updated_at, identity_id, tenant_id, enabled) VALUES (?, ?, ?, 'acme', true)",
			time.Now(), time.Now(), replacement.ID).Error)
	}))

	// The swap rides the operation's own transaction (SQLite has one writer), so a refusal rolls
	// it back with everything else: what is judged is whether a membership write was attempted.
	writes := 0
	require.NoError(t, e.db.Callback().Update().Before("gorm:update").Register("test:replaced_write", func(tx *gorm.DB) {
		if tx.Statement.Table == (iam.Membership{}).TableName() {
			writes++
		}
	}))

	_, err = e.s.SetMemberScope(boss(), target, customers("c1"))
	require.True(t, swapped, "the lock was never requested")
	require.NotEqual(t, original.ID, replacement.ID)
	require.ErrorIs(t, err, ErrMemberNotFound, "the change went ahead on an identity that was not locked")
	require.Zero(t, writes, "the replacement's membership was written")
}
