// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import (
	"context"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func TestLockPinned(t *testing.T) {
	db := newTestDB(t)
	a := db.WithContext(core.WithTenant(context.Background(), "A"))
	b := db.WithContext(core.WithTenant(context.Background(), "B"))
	other := widget{Name: "other tenant"}
	require.NoError(t, b.Create(&other).Error)
	require.NoError(t, a.Create(&widget{Name: "first"}).Error)
	pinned := widget{Name: "pinned"}
	require.NoError(t, a.Create(&pinned).Error)

	row, err := LockPinned[widget](a, pinned.ID, "UPDATE")
	require.ErrorIs(t, err, gorm.ErrInvalidTransaction)
	require.Nil(t, row)

	// SQLite omits FOR in SQL, so observe the requested mode before rendering.
	var locks []string
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:locks", func(q *gorm.DB) {
		if lock, ok := q.Statement.Clauses["FOR"].Expression.(clause.Locking); ok {
			locks = append(locks, lock.Strength)
		}
	}))
	require.NoError(t, a.Transaction(func(tx *gorm.DB) error {
		modes := []string{"UPDATE", "SHARE", "NO KEY UPDATE"}
		for _, mode := range modes {
			row, err := LockPinned[widget](tx, pinned.ID, mode)
			require.NoError(t, err)
			require.Equal(t, pinned, *row)
		}
		for _, mode := range []string{"", "UPDATE NOWAIT"} {
			row, err := LockPinned[widget](tx, pinned.ID, mode)
			require.Error(t, err)
			require.Nil(t, row)
		}
		require.Equal(t, modes, locks)

		row, err := LockPinned[widget](tx, other.ID, "UPDATE")
		require.ErrorIs(t, err, gorm.ErrRecordNotFound)
		require.Nil(t, row)
		row, err = LockPinned[widget](tx.WithContext(context.Background()), pinned.ID, "UPDATE")
		require.ErrorIs(t, err, core.ErrNoTenant)
		require.Nil(t, row)
		return nil
	}))
}
