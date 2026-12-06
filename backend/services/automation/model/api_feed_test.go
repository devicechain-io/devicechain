// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestIntentFeed(t *testing.T) {
	intentFeedSuite(t, sqliteStorage)
}

func intentFeedSuite(t *testing.T, open storageOpener) {
	st := open(t)
	api := st.api(newStoreSeam())
	ctx := tenantCtx(tenantA)
	in := mustPublish(t, api, tenantA, create(t, api, tenantA, "feed", spec{}))
	other := create(t, api, tenantA, "other-feed", spec{})
	foreign := create(t, api, tenantB, "foreign-feed", spec{})
	codec, err := NewFeedCursors(strings.Repeat("01", 32))
	require.NoError(t, err)
	replica, err := NewFeedCursors(strings.Repeat("02", 32) + "," + strings.Repeat("01", 32))
	require.NoError(t, err)
	page, err := api.ReadIntentFeed(ctx, codec, in.Token, "", false, 1)
	require.NoError(t, err)
	require.True(t, page.HasMore)
	require.Len(t, page.Edges, 1)
	require.Equal(t, EventCreated, page.Edges[0].Event.Kind)
	require.NotEmpty(t, page.Edges[0].Cursor)
	next, err := api.ReadIntentFeed(ctx, replica, in.Token, page.Edges[0].Cursor, false, 1)
	require.NoError(t, err)
	require.Len(t, next.Edges, 1, "resume is exclusive")
	require.Equal(t, EventPublished, next.Edges[0].Event.Kind, "resume must not repeat the cursor event")
	require.False(t, next.HasMore)
	empty, err := api.ReadIntentFeed(ctx, replica, in.Token, next.NextCursor, false, 1)
	require.NoError(t, err)
	require.Empty(t, empty.Edges)
	require.NotEmpty(t, empty.NextCursor)
	require.Equal(t, 24*time.Hour, empty.ExpiresAt.Sub(empty.CoverageFrom.Add(7*24*time.Hour)))

	_, err = api.ReadIntentFeed(ctx, codec, other.Token, page.NextCursor, false, 1)
	require.ErrorIs(t, err, ErrInvalidFeedCursor, "a cursor for another intent must be refused")
	_, err = api.ReadIntentFeed(tenantCtx(tenantB), codec, foreign.Token, page.NextCursor, false, 1)
	require.ErrorIs(t, err, ErrInvalidFeedCursor)
	_, foreignErr := api.ReadIntentFeed(ctx, codec, foreign.Token, "", false, 1)
	_, absentErr := api.ReadIntentFeed(tenantCtx("absent-tenant"), codec, foreign.Token, "", false, 1)
	require.Error(t, absentErr)
	require.EqualError(t, foreignErr, absentErr.Error())

	checkpoint, err := codec.open(page.NextCursor)
	require.NoError(t, err)
	checkpoint.ExpiresAt = time.Unix(1, 0)
	expired, err := codec.seal(checkpoint)
	require.NoError(t, err)
	got, err := api.ReadIntentFeed(ctx, codec, in.Token, expired, false, 1)
	require.ErrorIs(t, err, ErrExpiredFeedCursor)
	require.Nil(t, got)
}

func TestIntentFeedTailReadsOneSnapshot(t *testing.T) {
	st := sqliteStorage(t)
	api := st.api(newStoreSeam())
	ctx := tenantCtx(tenantA)
	in := mustPublish(t, api, tenantA, create(t, api, tenantA, "tail", spec{}))
	codec, err := NewFeedCursors(strings.Repeat("01", 32))
	require.NoError(t, err)
	db := api.RDB.DB(ctx)
	var statusTx, headTx gorm.ConnPool
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:tail-status", func(q *gorm.DB) {
		if q.Statement.Table == "intent_runtime" || strings.Contains(q.Statement.SQL.String(), "intent_runtime") {
			statusTx = q.Statement.ConnPool
		}
	}))
	require.NoError(t, db.Callback().Row().After("gorm:row").Register("test:tail-head", func(q *gorm.DB) {
		if strings.Contains(q.Statement.SQL.String(), "UNION ALL") {
			headTx = q.Statement.ConnPool
		}
	}))
	tail, err := api.ReadIntentFeed(ctx, codec, in.Token, "", true, 25)
	require.NoError(t, err)
	require.NotNil(t, tail.Snapshot)
	require.Equal(t, in.Epoch, tail.Snapshot.Epoch)
	require.Empty(t, tail.Edges)
	require.NotNil(t, statusTx, "TAIL must read the current status")
	require.Implements(t, (*gorm.TxCommitter)(nil), statusTx, "TAIL status must come from a snapshot transaction")
	require.Same(t, statusTx, headTx, "TAIL status and head must share one snapshot transaction")
	_, err = api.Suspend(ctx, in.Token, nil, person)
	require.NoError(t, err)
	next, err := api.ReadIntentFeed(ctx, codec, in.Token, tail.NextCursor, false, 25)
	require.NoError(t, err)
	require.Len(t, next.Edges, 1)
	require.Equal(t, EventSuspended, next.Edges[0].Event.Kind)
}
