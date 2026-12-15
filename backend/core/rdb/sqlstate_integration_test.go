// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package rdb

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestPostgresLockContention(t *testing.T) {
	db := advisoryPool(t).WithContext(advisoryContext(t))
	begin := func() *gorm.DB {
		tx := db.Begin()
		require.NoError(t, tx.Error)
		t.Cleanup(func() { require.NoError(t, tx.Rollback().Error) })
		return tx
	}
	lock := func(tx *gorm.DB, key int64) error {
		return tx.Exec("SELECT pg_advisory_xact_lock(?)", key).Error
	}
	key := time.Now().UnixNano()
	a := begin()
	require.NoError(t, lock(a, key))

	waiter := begin()
	require.NoError(t, waiter.Exec("SET LOCAL lock_timeout = '50ms'").Error)
	err := lock(waiter, key)
	require.Equal(t, "55P03", SQLState(err), "lock_timeout: %v", err)
	require.True(t, IsLockContention(err))

	// Both transactions already own one lock. Either can be the victim.
	b := begin()
	require.NoError(t, lock(b, key+1))
	done := make(chan error, 1)
	go func() { done <- lock(a, key+1) }()
	first, second := lock(b, key), <-done
	if first == nil {
		first, second = second, first
	}
	require.NoError(t, second)
	require.Equal(t, "40P01", SQLState(first), "deadlock: %v", first)
	require.True(t, IsLockContention(first))
}
