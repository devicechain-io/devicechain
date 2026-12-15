// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type snapshotResolver struct {
	mapResolver
	generation uint64
}

func (r *snapshotResolver) ShardPlacement(tenant string) (int, uint64, error) {
	group, err := r.ShardGroup(tenant)
	return group, r.generation, err
}

func TestReadSnapshotReuse(t *testing.T) {
	m, home, shard := shardFixture(t)
	placement := mapResolver{"a": 1, "b": 1}
	resolver := &snapshotResolver{mapResolver: placement}
	enable(t, m, resolver, shard)
	other := &RdbManager{Database: shard}
	ctx, cancel := context.WithTimeout(tenantCtxOf("a"), 3*time.Second)
	defer cancel()
	want, _ := ctx.Deadline()
	err := m.ReadSnapshot(ctx, SnapshotOptions{}, func(ctx context.Context, tx *gorm.DB) error {
		require.Same(t, shard.Callback(), tx.Callback())
		require.Same(t, tx.Statement.ConnPool, m.DB(ctx).Statement.ConnPool)
		inner := SnapshotOptions{Timeout: time.Nanosecond}
		require.NoError(t, m.ReadSnapshot(ctx, inner, func(nested context.Context, db *gorm.DB) error {
			got, _ := nested.Deadline()
			require.Equal(t, want, got)
			require.Same(t, tx.Statement.ConnPool, db.Statement.ConnPool)
			return nil
		}))

		refuse := func(manager *RdbManager, changed context.Context) {
			t.Helper()
			err := manager.ReadSnapshot(changed, SnapshotOptions{}, func(context.Context, *gorm.DB) error {
				t.Fatal("entered a snapshot with a different owner")
				return nil
			})
			require.ErrorIs(t, err, errSnapshotMismatch)
			require.ErrorIs(t, manager.DB(changed).Exec("SELECT 1").Error, errSnapshotMismatch)
		}
		refuse(other, ctx)
		refuse(m, core.WithTenant(ctx, "b"))
		refuse(m, core.WithSystemContext(ctx))
		refuse(m, auth.WithClaims(ctx, &auth.Claims{}))
		placement["a"] = 0
		refuse(m, ctx)
		require.ErrorIs(t, ReadSnapshotDB(ctx, tx, inner, nil), errSnapshotMismatch)
		placement["a"] = 1
		resolver.generation++
		refuse(m, ctx)
		placement["a"] = 0
		return nil
	})
	require.NoError(t, err)
	require.Same(t, home.Callback(), m.DB(ctx).Callback())
}

func TestReadSnapshotDB(t *testing.T) {
	base := sqlitetest.OpenMemory(t, nil)
	other := base.WithContext(t.Context())
	other.Statement.ConnPool = sqlitetest.OpenMemory(t, nil).Statement.ConnPool
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	want, _ := ctx.Deadline()
	unexpected := func(*gorm.DB) error { return nil }
	sentinel := errors.New("stop")
	err := ReadSnapshotDB(context.Background(), base.WithContext(ctx), SnapshotOptions{}, func(tx *gorm.DB) error {
		ctx := tx.Statement.Context
		got, _ := ctx.Deadline()
		require.Equal(t, want, got)
		require.NoError(t, ReadSnapshotDB(ctx, base, SnapshotOptions{}, func(nested *gorm.DB) error {
			require.Same(t, tx.Statement.ConnPool, nested.Statement.ConnPool)
			return nil
		}))
		require.ErrorIs(t, ReadSnapshotDB(ctx, other, SnapshotOptions{}, unexpected), errSnapshotMismatch)
		require.ErrorIs(t, ReadSnapshotDB(core.WithSystemContext(ctx), tx, SnapshotOptions{}, nil), errSnapshotMismatch)
		return sentinel
	})
	require.ErrorIs(t, err, sentinel)
	tx := base.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	require.Error(t, ReadSnapshotDB(ctx, tx, SnapshotOptions{}, nil))
}

// Observe the actual arguments to BeginTx and SET LOCAL without requiring
// a server in the unit suite. SQLite supplies the underlying transaction.
type snapshotPool struct {
	*sql.DB
	options *sql.TxOptions
	local   []any
}

func (p *snapshotPool) BeginTx(ctx context.Context, opts *sql.TxOptions) (gorm.ConnPool, error) {
	p.options = opts
	tx, err := p.DB.BeginTx(ctx, nil)
	return &snapshotTx{tx, p}, err
}

type snapshotTx struct {
	*sql.Tx
	pool *snapshotPool
}

func (tx *snapshotTx) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	tx.pool.local = append(tx.pool.local, query)
	tx.pool.local = append(tx.pool.local, args...)
	return driver.RowsAffected(0), nil
}

type snapshotPostgres struct{ gorm.Dialector }

func (snapshotPostgres) Name() string { return "postgres" }

func TestSnapshotOptions(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	conns, err := db.DB()
	require.NoError(t, err)
	require.NoError(t, ReadSnapshotDB(t.Context(), db, SnapshotOptions{}, func(tx *gorm.DB) error {
		deadline, ok := tx.Statement.Context.Deadline()
		require.True(t, ok)
		require.WithinDuration(t, time.Now().Add(5*time.Second), deadline, time.Second)
		return nil
	}))
	require.Error(t, ReadSnapshotDB(t.Context(), db, SnapshotOptions{Timeout: -1}, nil))
	pool := &snapshotPool{DB: conns}
	db.Statement.ConnPool = pool
	opts := SnapshotOptions{Timeout: time.Minute, StatementTimeout: 100 * time.Millisecond, LockTimeout: time.Microsecond}
	check := func(tx *gorm.DB) error {
		deadline, ok := tx.Statement.Context.Deadline()
		require.True(t, ok)
		require.WithinDuration(t, time.Now().Add(opts.Timeout), deadline, time.Second)
		return nil
	}
	require.NoError(t, ReadSnapshotDB(t.Context(), db, opts, check))
	require.Nil(t, pool.options)
	require.Empty(t, pool.local)
	db.Dialector = snapshotPostgres{db.Dialector}
	require.NoError(t, ReadSnapshotDB(t.Context(), db, opts, check))
	require.Equal(t, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}, pool.options)
	require.Equal(t, []any{
		"SELECT set_config(?, ?, true)", "statement_timeout", "100ms",
		"SELECT set_config(?, ?, true)", "lock_timeout", "1ms",
	}, pool.local)
}

type snapshotParent struct {
	ID uint
	TenantScoped
	Children []snapshotChild
}

type snapshotChild struct {
	ID               uint
	SnapshotParentID uint
	TenantScoped
}

func (snapshotParent) DefaultOrder() string { return "snapshot_parents.id DESC" }

func TestFindPageSnapshot(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, db.AutoMigrate(&snapshotParent{}, &snapshotChild{}))
	require.NoError(t, RegisterTenantScoping(db))
	m := &RdbManager{Database: db}
	ctx := tenantCtxOf("a")
	require.NoError(t, m.DB(ctx).Create(&[]snapshotParent{{ID: 1}, {ID: 2}}).Error)
	require.NoError(t, m.DB(tenantCtxOf("b")).Create(&snapshotParent{ID: 3}).Error)
	require.NoError(t, m.DB(ctx).Create(&snapshotChild{SnapshotParentID: 2}).Error)

	var reads []string
	var conn gorm.ConnPool
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:snapshot", func(q *gorm.DB) {
		if conn == nil {
			conn = q.Statement.ConnPool
			require.IsType(t, &sql.Tx{}, conn)
		}
		require.Same(t, conn, q.Statement.ConnPool)
		reads = append(reads, q.Statement.Table)
	}))
	var rows []snapshotParent
	filter := func(q *gorm.DB) *gorm.DB { return q.Preload("Children") }
	page, err := m.FindPage(ctx, &snapshotParent{}, filter, Pagination{PageSize: 1}, &rows)
	require.NoError(t, err)
	require.EqualValues(t, 2, page.TotalRecords)
	require.Len(t, rows, 1)
	require.EqualValues(t, 2, rows[0].ID)
	require.Len(t, rows[0].Children, 1)
	require.Equal(t, []string{"snapshot_parents", "snapshot_parents", "snapshot_children"}, reads)
}

func TestFindPageErrors(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, db.AutoMigrate(&listCountRow{}))
	require.NoError(t, RegisterTenantScoping(db))
	m := &RdbManager{Database: db}
	var rows []listCountRow
	_, err := m.FindPage(t.Context(), &listCountRow{}, nil, Pagination{}, &rows)
	require.ErrorIs(t, err, core.ErrNoTenant)
	ctx := tenantCtxOf("a")
	require.NoError(t, m.DB(ctx).Create(&listCountRow{Name: "found"}).Error)
	page, err := m.FindPage(ctx, &listCountRow{}, func(q *gorm.DB) *gorm.DB {
		return q.Preload("Missing")
	}, Pagination{}, &rows)
	require.Error(t, err)
	require.Zero(t, page)
}
