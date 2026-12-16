// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func TestOneMembershipBatchWithMoreRolesThanOneStatementCanBind(t *testing.T) {
	s, db := newEpochTestStore(t)
	ctx := context.Background()
	for _, email := range []string{"one@example.com", "two@example.com", "none@example.com"} {
		id := createIdentity(t, s, email)
		_, err := s.AddScopedMembership(ctx, id.ID, "acme", nil, nil, true)
		require.NoError(t, err)
	}
	const n = rdb.MaxBindParameters + 1
	require.NoError(t, db.Exec(`WITH RECURSIVE seq(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM seq WHERE i < ?)
		INSERT INTO iam_roles (id, scope, token, authorities)
		SELECT i, ?, 'role-' || i, '["alarm:read"]' FROM seq`, n, ScopeTenant).Error)
	require.NoError(t, db.Exec(`INSERT INTO iam_membership_tenant_roles (membership_id, role_id)
		SELECT 1, id FROM iam_roles ORDER BY id DESC`).Error)
	require.NoError(t, db.Exec("INSERT INTO iam_membership_tenant_roles (membership_id, role_id) VALUES (2, ?)", n).Error)

	ms, err := s.TenantMemberships(ctx, "acme")
	require.NoError(t, err)
	require.Len(t, ms, 3)
	require.Len(t, ms[0].TenantRoles, n)
	for i, role := range ms[0].TenantRoles {
		if role.ID != uint(i+1) {
			t.Fatalf("role %d out of order at index %d", role.ID, i)
		}
	}
	require.Equal(t, []string{"alarm:read"}, ms[0].TenantRoles[n-1].Authorities)
	require.Equal(t, []Role{ms[0].TenantRoles[n-1]}, ms[1].TenantRoles)
	require.Empty(t, ms[2].TenantRoles)
}

func TestApproverCandidatesBatchBothIdentitiesAndFactors(t *testing.T) {
	s, db := newEpochTestStore(t)
	require.NoError(t, db.AutoMigrate(&MfaFactor{}))
	// Even after excluding a disabled identity, a single MFA query would overflow.
	const n = rdb.MaxBindParameters + 2
	require.NoError(t, db.Exec(`WITH RECURSIVE seq(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM seq WHERE i < ?)
		INSERT INTO iam_identities (id, email, enabled, password_hash)
		SELECT i, 'candidate-' || i || '@example.com', i <> 2, '' FROM seq`, n).Error)
	for _, id := range []uint{1, 2, n} {
		require.NoError(t, db.Create(&MfaFactor{IdentityID: id, Kind: MfaKindTotp, State: MfaStateActive}).Error)
	}
	ids := make([]uint, n)
	for i := range ids {
		ids[i] = uint(i + 1)
	}
	// 65k rows through SQLite outlast the production snapshot bound under the race detector.
	prev := ReadSnapshotTimeout
	ReadSnapshotTimeout = time.Minute
	t.Cleanup(func() { ReadSnapshotTimeout = prev })
	var got map[uint]bool
	err := s.ReadSnapshot(context.Background(), func(ctx context.Context) error {
		var err error
		got, err = s.ApproverCandidates(ctx, ids)
		return err
	})
	require.NoError(t, err)
	require.Equal(t, map[uint]bool{1: true, n: true}, got)
}

// SQLite omits FOR from SQL. Inspect the lock clause and the rows each
// batch reached. The PostgreSQL test checks the actual blocking behavior.
func TestMembershipLocksReachTheSecondBatchInOrder(t *testing.T) {
	s, db := newEpochTestStore(t)
	ids := make([]uint, rdb.KeyBatchSize+1)
	for i := range ids {
		ids[i] = uint(len(ids) - i)
	}
	require.NoError(t, db.Exec(`INSERT INTO iam_identities (id, email, enabled, password_hash)
		VALUES (1, 'first@example.com', true, ''), (?, 'last@example.com', true, '')`, len(ids)).Error)
	var seen []uint
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:identity-locks", func(tx *gorm.DB) {
		if rows, ok := tx.Statement.Dest.(*[]Identity); ok {
			lock, ok := tx.Statement.Clauses["FOR"].Expression.(clause.Locking)
			require.True(t, ok)
			require.Equal(t, "NO KEY UPDATE", lock.Strength)
			for _, row := range *rows {
				seen = append(seen, row.ID)
			}
		}
	}))
	ctx := context.Background()
	require.NoError(t, s.InTransaction(ctx, func(tx *Store) error {
		locked, err := tx.LockIdentitiesForMembership(ctx, ids)
		require.NoError(t, err)
		require.Equal(t, map[uint]bool{1: true, uint(len(ids)): true}, locked)
		return nil
	}))
	require.Equal(t, []uint{1, uint(len(ids))}, seen)
}
