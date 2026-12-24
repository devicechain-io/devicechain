// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/devicechain-io/dc-microservice/rdb"
)

// A caller with no deadline still gets a bounded snapshot: the context fn reads under carries a
// deadline no later than ReadSnapshotTimeout from now, and a nested snapshot keeps that same
// bound rather than starting a new one. Without the bound the deadline is simply absent.
func TestReadSnapshotIsBoundedForACallerWithNoDeadline(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	s := NewStore(&rdb.RdbManager{Database: db})
	start := time.Now()
	require.NoError(t, s.ReadSnapshot(context.Background(), func(ctx context.Context) error {
		deadline, ok := ctx.Deadline()
		require.True(t, ok, "a snapshot must carry a deadline even when its caller did not")
		require.False(t, deadline.After(start.Add(ReadSnapshotTimeout+time.Second)))
		return s.ReadSnapshot(ctx, func(inner context.Context) error {
			d2, ok := inner.Deadline()
			require.True(t, ok)
			require.Equal(t, deadline, d2)
			return nil
		})
	}))
}

// A snapshot that outlives its bound is ended with the context's error, not left open.
func TestReadSnapshotPastItsBoundFails(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	s := NewStore(&rdb.RdbManager{Database: db})
	prev := ReadSnapshotTimeout
	ReadSnapshotTimeout = 50 * time.Millisecond
	t.Cleanup(func() { ReadSnapshotTimeout = prev })
	err = s.ReadSnapshot(context.Background(), func(ctx context.Context) error {
		// Bounded wait: an unbounded snapshot must FAIL this test, not hang it.
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Second):
			return errors.New("the snapshot outlived its bound")
		}
	})
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestTenantMembersPageSnapshotDeadline(t *testing.T) {
	s, db := newEpochTestStore(t)
	id := createIdentity(t, s, "snapshot-member@example.com")
	_, err := s.AddMembership(t.Context(), id.ID, "acme", nil)
	require.NoError(t, err)

	var deadlines []time.Time
	require.NoError(t, db.Callback().Query().Before("gorm:query").
		Register("test:members_page_deadline", func(q *gorm.DB) {
			deadline, ok := q.Statement.Context.Deadline()
			require.True(t, ok, "every page query must have a deadline")
			deadlines = append(deadlines, deadline)
		}))

	deadline := time.Now().Add(time.Minute)
	ctx, cancel := context.WithDeadline(t.Context(), deadline)
	defer cancel()
	rows, page, err := s.TenantMembers(ctx, "acme", MemberSearchCriteria{})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.EqualValues(t, 1, page.TotalRecords)
	require.GreaterOrEqual(t, len(deadlines), 3, "must observe count, page and identity reads")
	for _, got := range deadlines {
		require.Equal(t, deadline, got, "page queries must keep the caller deadline")
	}

	deadlines = nil
	start := time.Now()
	_, _, err = s.TenantMembers(t.Context(), "acme", MemberSearchCriteria{})
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(deadlines), 3)
	require.WithinDuration(t, start.Add(5*time.Second), deadlines[0], time.Second)
	for _, got := range deadlines {
		require.Equal(t, deadlines[0], got, "page queries must share the fallback deadline")
	}
}
