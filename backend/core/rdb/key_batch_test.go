// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import (
	"errors"
	"slices"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestForEachKeyBatchSortsDedupesAndBoundsEveryBatch(t *testing.T) {
	keys := make([]uint, 0, 2*KeyBatchSize+10)
	for i := 2*KeyBatchSize + 4; i >= 0; i-- {
		keys = append(keys, uint(i), uint(i)) // descending, every key twice
	}
	original := slices.Clone(keys)
	var seen []uint
	var sizes []int
	require.NoError(t, ForEachKeyBatch(keys, func(batch []uint) error {
		sizes = append(sizes, len(batch))
		seen = append(seen, batch...)
		return nil
	}))
	require.Equal(t, original, keys, "the caller's slice is not modified")
	require.Equal(t, []int{KeyBatchSize, KeyBatchSize, 5}, sizes)
	require.True(t, slices.IsSorted(seen), "one ascending order across every batch")
	require.Len(t, seen, 2*KeyBatchSize+5, "each key once")
}

func TestForEachKeyBatchCallsNothingForNoKeys(t *testing.T) {
	require.NoError(t, ForEachKeyBatch[string](nil, func([]string) error {
		t.Fatal("no batch for no keys")
		return nil
	}))
	got, err := LoadByKeyBatches[int, string](nil, func([]string) ([]int, error) { return []int{1}, nil })
	require.NoError(t, err)
	require.Empty(t, got)
}

func TestForEachKeyBatchStopsAtTheFirstError(t *testing.T) {
	keys := make([]int, 3*KeyBatchSize)
	for i := range keys {
		keys[i] = i
	}
	boom := errors.New("second batch")
	calls := 0
	err := ForEachKeyBatch(keys, func([]int) error {
		calls++
		if calls == 2 {
			return boom
		}
		return nil
	})
	require.ErrorIs(t, err, boom)
	require.Equal(t, 2, calls, "no batch runs after the one that failed")

	got, err := LoadByKeyBatches(keys, func(batch []int) ([]int, error) {
		if batch[0] >= KeyBatchSize {
			return batch, boom
		}
		return batch, nil
	})
	require.ErrorIs(t, err, boom)
	require.Nil(t, got, "a failed load returns nothing, not the batches before it")
}

type keyBatchRow struct {
	ID uint `gorm:"primaryKey;autoIncrement:false"`
}

type keyBatchMark struct {
	ID uint `gorm:"primaryKey;autoIncrement:false"`
}

// keyBatchDB has one row for every id in [1, n].
func keyBatchDB(t *testing.T, n int) (*gorm.DB, []uint) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqldb, err := db.DB()
	require.NoError(t, err)
	sqldb.SetMaxOpenConns(1) // one in-memory database
	require.NoError(t, db.AutoMigrate(&keyBatchRow{}, &keyBatchMark{}))
	ids := make([]uint, n)
	rows := make([]keyBatchRow, n)
	for i := range ids {
		ids[i] = uint(i + 1)
		rows[i] = keyBatchRow{ID: ids[i]}
	}
	require.NoError(t, db.CreateInBatches(rows, 5000).Error)
	return db, ids
}

// TestLoadByKeyBatchesReadsMoreKeysThanOneStatementMayBind: one IN over every key is refused by
// the database (SQLite's ceiling is lower than PostgreSQL's MaxBindParameters, the case is the
// same); the batches read them all.
func TestLoadByKeyBatchesReadsMoreKeysThanOneStatementMayBind(t *testing.T) {
	db, ids := keyBatchDB(t, MaxBindParameters+1)
	var all []uint
	require.Error(t, db.Model(&keyBatchRow{}).Where("id IN ?", ids).Pluck("id", &all).Error,
		"the control: one statement over every key is refused")

	got, err := LoadByKeyBatches(ids, func(batch []uint) ([]uint, error) {
		var found []uint
		err := db.Model(&keyBatchRow{}).Where("id IN ?", batch).Order("id").Pluck("id", &found).Error
		return found, err
	})
	require.NoError(t, err)
	require.Equal(t, ids, got)
}

// TestAFailedSecondBatchRollsBackTheFirst: the batches run in the caller's transaction, so a
// failure in a later batch undoes what an earlier one wrote.
func TestAFailedSecondBatchRollsBackTheFirst(t *testing.T) {
	db, ids := keyBatchDB(t, 2*KeyBatchSize)
	boom := errors.New("second batch")
	err := db.Transaction(func(tx *gorm.DB) error {
		return ForEachKeyBatch(ids, func(batch []uint) error {
			if batch[0] > KeyBatchSize {
				return boom
			}
			marks := make([]keyBatchMark, len(batch))
			for i, id := range batch {
				marks[i] = keyBatchMark{ID: id}
			}
			return tx.Create(&marks).Error
		})
	})
	require.ErrorIs(t, err, boom)
	var n int64
	require.NoError(t, db.Model(&keyBatchMark{}).Count(&n).Error)
	require.Zero(t, n, "the first batch's writes are rolled back with the transaction")
}
