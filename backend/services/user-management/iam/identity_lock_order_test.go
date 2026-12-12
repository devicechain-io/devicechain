// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// SQLite omits FOR UPDATE from the SQL, but GORM still exposes the locking
// read. Check the actual owner and transaction before each dependent write.
func TestIdentityLockedBeforeLinkAndMembershipWrites(t *testing.T) {
	s := newSsoStore(t)
	ctx := context.Background()
	db := s.sys(ctx)
	conn := ssoConnection(t, s, "ops", IdpKindInstance)
	id := ssoIdentity(t, s, "pat@example.com")
	ssoTenant(t, s, "acme")
	mem, err := s.AddMembership(ctx, id.ID, "acme", nil)
	require.NoError(t, err)

	var locked gorm.ConnPool
	var strength string
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:identity-lock", func(q *gorm.DB) {
		lock, ok := q.Statement.Clauses["FOR"].Expression.(clause.Locking)
		if q.Statement.Table == "iam_identities" && ok {
			rows := *q.Statement.Dest.(*[]Identity)
			require.Len(t, rows, 1)
			require.Equal(t, id.ID, rows[0].ID)
			locked = q.Statement.ConnPool
			strength = lock.Strength
		}
	}))
	var writes []string
	check := func(q *gorm.DB) {
		table := q.Statement.Table
		if table == "iam_identity_links" || table == "iam_memberships" {
			require.Same(t, locked, q.Statement.ConnPool, "missing identity lock before writing %s", table)
			locked = nil
			writes = append(writes, table+" after "+strength)
		}
	}
	require.NoError(t, db.Callback().Create().Before("gorm:create").Register("test:locked-insert", check))
	require.NoError(t, db.Callback().Delete().Before("gorm:delete").Register("test:locked-delete", check))

	for _, byID := range []bool{false, true} {
		link := &IdentityLink{IdentityID: id.ID, ConnectionID: conn.ID, Subject: "pat", CreatedBy: "test"}
		require.NoError(t, s.CreateIdentityLink(ctx, link))
		var removed bool
		if byID {
			removed, err = s.DeleteIdentityLinkByID(ctx, id.ID, link.ID)
		} else {
			removed, err = s.DeleteIdentityLink(ctx, id.ID, conn.ID)
		}
		require.NoError(t, err)
		require.True(t, removed)
	}
	require.NoError(t, s.RemoveMembership(ctx, mem))
	// Link writers take FOR UPDATE, as ClearPassword does; membership removal takes FOR NO KEY
	// UPDATE, which conflicts with both but not with another tenant's foreign-key check.
	const link = "iam_identity_links after UPDATE"
	require.Equal(t, []string{link, link, link, link, "iam_memberships after NO KEY UPDATE"}, writes)
}
