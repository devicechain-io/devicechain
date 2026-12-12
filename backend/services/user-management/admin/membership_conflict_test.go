// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package admin

import (
	"context"
	"testing"

	"github.com/devicechain-io/dc-microservice/conflict"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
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
