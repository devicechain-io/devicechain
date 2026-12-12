// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Run the PostgreSQL path over the fixture's real connection pool. Record the
// isolation requested from PostgreSQL and let SQLite use its own snapshot.
type delegatedAlarmSnapshotPool struct {
	*sql.DB
	options []sql.TxOptions
}

func (p *delegatedAlarmSnapshotPool) BeginTx(ctx context.Context, options *sql.TxOptions) (*sql.Tx, error) {
	var opts sql.TxOptions
	if options != nil {
		opts = *options
	}
	p.options = append(p.options, opts)
	return p.DB.BeginTx(ctx, nil)
}

func (r delegatedAlarmRig) postgresPool(t *testing.T) *delegatedAlarmSnapshotPool {
	t.Helper()
	db, err := r.db.DB()
	require.NoError(t, err)
	pool := &delegatedAlarmSnapshotPool{DB: db}
	r.db.Dialector = permitTestDialect{r.db.Dialector}
	r.db.ConnPool, r.db.Statement.ConnPool = pool, pool
	return pool
}

func TestDelegatedAlarmSubmitNeedsOnlyOneConnection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newDelegatedAlarmRig(t)
		digest := r.preview(t, r.req).Digest
		pool := r.postgresPool(t)
		// Only the lock statements are PostgreSQL-specific. A second checkout
		// while holding the ledger transaction exhausts this one-slot pool.
		locks, reads := 0, 0
		raw := r.db.Callback().Raw().Get("gorm:raw")
		require.NoError(t, r.db.Callback().Raw().Replace("gorm:raw", func(tx *gorm.DB) {
			if strings.Contains(tx.Statement.SQL.String(), "pg_advisory_xact_lock") {
				locks++
				return
			}
			raw(tx)
		}))
		require.NoError(t, r.db.Callback().Query().After("gorm:query").Register("test:locked_visibility", func(tx *gorm.DB) {
			if locks == 2 && !tx.DryRun && (tx.Statement.Table == "alarms" || tx.Statement.Table == "devices") {
				reads++
			}
		}))
		ctx, cancel := context.WithTimeout(r.ctx, time.Second)
		defer cancel()
		row, err := r.api.SubmitDelegatedAlarmACK(ctx, r.req, "single-slot", digest)
		require.NoError(t, err)
		require.Equal(t, digest, row.Digest)
		require.Zero(t, pool.Stats().WaitCount)
		require.Equal(t, sql.LevelReadCommitted, pool.options[len(pool.options)-1].Isolation)
		require.LessOrEqual(t, MaxProposalAlarms, rdb.MaxLookupKeys)
		require.Equal(t, 1, reads, "the locked alarm and ownership check must share one statement snapshot")
	})
}

func TestDelegatedAlarmListCountAndPageShareSnapshot(t *testing.T) {
	// WAL allows a second connection to commit while the reader holds its snapshot.
	db := sqlitetest.OpenDSN(t, filepath.Join(t.TempDir(), "ledger.db")+"?_pragma=journal_mode(WAL)", nil)
	r := newDelegatedAlarmRigOn(t, db)
	first := r.submit(t, r.req, "first")
	pool := r.postgresPool(t)
	pool.SetMaxOpenConns(2)
	inserted := false
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:after_count", func(tx *gorm.DB) {
		if _, count := tx.Statement.Dest.(*int64); !count || tx.Statement.Table != "delegated_alarm_proposals" || inserted {
			return
		}
		inserted = true
		next := *first
		next.ID, next.Token, next.RequestId = 0, "dap_second", "second"
		require.NoError(t, r.api.RDB.DB(r.operator).Create(&next).Error)
	}))
	page := rdb.Pagination{PageNumber: 1, PageSize: 10}
	rows, stats, err := r.api.ListDelegatedAlarmProposals(r.ctx, "acme", page)
	require.NoError(t, err)
	require.True(t, inserted)
	require.EqualValues(t, 1, stats.TotalRecords)
	require.Len(t, rows, 1)
	require.Equal(t, first.Token, rows[0].Token)
	require.Equal(t, sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}, pool.options[0])
	rows, stats, err = r.api.ListDelegatedAlarmProposals(r.ctx, "acme", page)
	require.NoError(t, err)
	require.EqualValues(t, 2, stats.TotalRecords)
	require.Len(t, rows, 2)
	require.Equal(t, "dap_second", rows[0].Token)
}
