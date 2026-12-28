// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb"
	putest "github.com/devicechain-io/dc-microservice/rdb/partialupdatetest"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func favouriteStore(t *testing.T) (*Store, *gorm.DB, *Membership) {
	t.Helper()
	db := putest.NewSQLiteDB(t, &Membership{}, &Favourite{})
	s := NewStore(&rdb.RdbManager{Database: db})
	ctx := context.Background()
	member := &Membership{TenantId: "acme", IdentityID: 1, Enabled: true}
	require.NoError(t, s.sys(ctx).Create(member).Error)
	return s, db, member
}

func TestFavouriteIsolation(t *testing.T) {
	s, _, member := favouriteStore(t)
	ctx := context.Background()
	for _, row := range []Favourite{
		{TenantId: "acme", MembershipID: member.ID, Kind: "PAGE", PageKey: "home"},
		{TenantId: "acme", MembershipID: member.ID + 1, Kind: "PAGE", PageKey: "private"},
		// A damaged row must also fail the tenant filter.
		{TenantId: "other", MembershipID: member.ID, Kind: "PAGE", PageKey: "foreign"},
	} {
		require.NoError(t, s.sys(ctx).Create(&row).Error)
	}
	got, err := s.Favourites(ctx, member, nil, false)
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, "home", got[0].PageKey)
}

// SQLite drops FOR UPDATE from rendered SQL. Observe the requested lock
// before the decision read. PostgreSQL exercises actual concurrent writers.
func TestFavouriteLimitUnderLock(t *testing.T) {
	s, db, member := favouriteStore(t)
	ctx := context.Background()
	var locked gorm.ConnPool
	var checked bool
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:favourite-lock", func(q *gorm.DB) {
		lock, _ := q.Statement.Clauses["FOR"].Expression.(clause.Locking)
		if q.Statement.Table == "iam_memberships" && lock.Strength == "UPDATE" {
			locked = q.Statement.ConnPool
		}
		if q.Statement.Table == "iam_favourites" {
			_, inTx := q.Statement.ConnPool.(gorm.TxCommitter)
			checked = inTx && locked == q.Statement.ConnPool
		}
	}))
	_, err := s.Favourites(ctx, member, &Favourite{Kind: "PAGE", PageKey: "home"}, true)
	require.NoError(t, err)
	require.True(t, checked, "limit read must follow a membership update lock in the same transaction")
}
