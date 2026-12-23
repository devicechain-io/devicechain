// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestBusyTableLockOrder(t *testing.T) {
	// Writer order is deliberate, even when it isn't lexical.
	tables := []string{`"owner".z`, `"owner".a`}
	sql, err := busyTableLock(ShareRowExclusive, tables)
	require.NoError(t, err)
	require.Equal(t, `LOCK TABLE "owner".z, "owner".a IN SHARE ROW EXCLUSIVE MODE`, sql)
	sql, err = busyTableLock(AccessExclusive, tables[:1])
	require.NoError(t, err)
	require.Equal(t, `LOCK TABLE "owner".z IN ACCESS EXCLUSIVE MODE`, sql)
	_, err = busyTableLock(ShareRowExclusive, nil)
	require.Error(t, err)
	_, err = busyTableLock("ROW EXCLUSIVE", tables)
	require.Error(t, err)
}

func TestAlterBusyTablesCancellation(t *testing.T) {
	for _, cancelAt := range []string{"reset", "change"} {
		t.Run(cancelAt, func(t *testing.T) {
			db := sqlitetest.OpenMemory(t, nil)
			canceled := &pgconn.PgError{Code: "57014"}
			resets, changes := 0, 0
			// Keep SQLite's transactions, but report no holders and intercept
			// the PostgreSQL SET and LOCK statements.
			require.NoError(t, db.Callback().Row().Before("gorm:row").Register("test:free", func(tx *gorm.DB) {
				tx.Statement.SQL.Reset()
				tx.Statement.SQL.WriteString("SELECT 0 AS busy, 0 AS stuck")
				tx.Statement.Vars = nil
			}))
			require.NoError(t, db.Callback().Raw().Replace("gorm:raw", func(tx *gorm.DB) {
				if tx.Statement.SQL.String() == "SET LOCAL statement_timeout = DEFAULT" {
					resets++
					if cancelAt == "reset" && resets == 1 {
						tx.AddError(canceled)
					}
				}
			}))

			ctx := WithMigrationLockBudget(t.Context(), time.Minute)
			err := AlterBusyTables(ctx, db, ShareRowExclusive, []string{"a", "b"}, func(*gorm.DB) error {
				changes++
				if cancelAt == "change" && changes == 1 {
					return canceled
				}
				return nil
			})
			if cancelAt == "reset" {
				require.NoError(t, err)
				require.Equal(t, 2, resets)
			} else {
				require.Same(t, canceled, err)
				require.Equal(t, 1, resets)
			}
			require.Equal(t, 1, changes)
		})
	}
}
