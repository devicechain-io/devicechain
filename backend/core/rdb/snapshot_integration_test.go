// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package rdb

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func (staleItWidget) DefaultOrder() string { return "stale_it_widgets.id ASC" }

func TestPostgresFindPageConcurrentInsert(t *testing.T) {
	db := staleItDB(t)
	m := &RdbManager{Database: db}
	ctx := db.Statement.Context
	require.NoError(t, db.Create(&staleItWidget{Name: "first"}).Error)
	inserted := false
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:after_count", func(q *gorm.DB) {
		if _, counting := q.Statement.Dest.(*int64); counting && !inserted {
			inserted = true
			// A second connection commits before the page SELECT starts.
			require.NoError(t, db.Create(&staleItWidget{Name: "late"}).Error)
		}
	}))
	var rows []staleItWidget
	page, err := m.FindPage(ctx, &staleItWidget{}, nil, Pagination{}, &rows)
	require.NoError(t, err)
	require.True(t, inserted)
	require.EqualValues(t, 1, page.TotalRecords)
	require.Len(t, rows, 1)
	require.Equal(t, "first", rows[0].Name)
	next, err := m.FindPage(ctx, &staleItWidget{}, nil, Pagination{}, &rows)
	require.NoError(t, err)
	require.EqualValues(t, 2, next.TotalRecords)
	require.Len(t, rows, 2)
}

func TestPostgresSnapshotReadOnly(t *testing.T) {
	db := staleItDB(t)
	opts := SnapshotOptions{StatementTimeout: 500 * time.Millisecond, LockTimeout: 40 * time.Millisecond}
	err := ReadSnapshotDB(db.Statement.Context, db, opts, func(tx *gorm.DB) error {
		var statement, lock string
		require.NoError(t, tx.Raw("SHOW statement_timeout").Row().Scan(&statement))
		require.NoError(t, tx.Raw("SHOW lock_timeout").Row().Scan(&lock))
		require.Equal(t, "500ms", statement)
		require.Equal(t, "40ms", lock)
		return tx.Create(&staleItWidget{Name: "forbidden"}).Error
	})
	var pgErr *pgconn.PgError
	require.ErrorAs(t, err, &pgErr)
	require.Equal(t, "25006", pgErr.Code)
}
