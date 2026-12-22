// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package rdb

import (
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// A v1.18 pod keeps its pgx statement cache across the upgrade. Pin the
// connection so a cold pool checkout cannot masquerade as recovery.
func TestPostgresCachedReadsAfterAddColumn(t *testing.T) {
	_, db := openPgxPair(t, pgxClassicDSN(t, ""), quietGorm)
	require.NoError(t, db.WithContext(t.Context()).Connection(func(conn *gorm.DB) error {
		db := conn.Session(&gorm.Session{})
		require.NoError(t, db.Exec("CREATE TEMP TABLE cached_reads (id integer PRIMARY KEY, name text)").Error)
		require.NoError(t, db.Exec("INSERT INTO cached_reads VALUES (1, 'old')").Error)

		read := func(query *gorm.DB, projected bool) error {
			var row cachedReadRow
			err := cachedReadByID(query, projected).First(&row).Error
			if err == nil {
				require.Equal(t, cachedReadRow{ID: 1, Name: "old"}, row)
			}
			return err
		}
		locked := func(tx *gorm.DB) error {
			return read(tx.Clauses(clause.Locking{Strength: "UPDATE"}), false)
		}
		require.NoError(t, read(db, false))
		require.NoError(t, db.Transaction(locked))
		require.NoError(t, read(db, true))

		// Credentials change shape twice, with time to prepare a fresh
		// plan between the two commits.
		for _, column := range []string{"prior_unit boolean NOT NULL DEFAULT false", "replacement_generation bigint"} {
			require.NoError(t, db.Exec("ALTER TABLE cached_reads ADD COLUMN "+column).Error)
			// Negative control: the same DDL leaves a named projection unchanged.
			require.NoError(t, read(db, true))
			for _, run := range []func() error{
				func() error { return read(db, false) },
				// Notification state uses FOR UPDATE. Restart the transaction
				// after rollback, since the failed statement aborts it.
				func() error { return db.Transaction(locked) },
			} {
				err := run()
				require.Equal(t, "0A000", SQLState(err), "first reuse: %v", err)
				require.ErrorContains(t, err, "cached plan must not change result type")
				require.NoError(t, run(), "pgx should re-prepare the invalidated statement")
			}
		}
		return nil
	}))
}
