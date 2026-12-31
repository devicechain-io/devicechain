// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestParquetDestinationProjection(t *testing.T) {
	api, store, d := lifecycleDB(t)
	got, err := api.ParquetStatus(store.DB.Statement.Context)
	require.NoError(t, err)
	require.Equal(t, d.Prefix, got.Prefix)
	require.True(t, got.Ready)
}

func TestParquetSummarySnapshot(t *testing.T) {
	api, claims, _ := unscannedFixture(t, 1, 2)
	db := api.RDB.Database
	require.NoError(t, NewParquetDestinationSchema().Migrate(db))
	var snapshot gorm.ConnPool
	seen := map[string]bool{}
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("status_snapshot", func(tx *gorm.DB) {
		if _, ok := tx.Statement.ConnPool.(gorm.TxCommitter); !ok {
			t.Errorf("%s read outside the snapshot", tx.Statement.Table)
		}
		if snapshot == nil {
			snapshot = tx.Statement.ConnPool
		}
		require.True(t, snapshot == tx.Statement.ConnPool, "mixed snapshots")
		seen[tx.Statement.Table] = true
	}))
	status, err := api.ParquetStatus(claims.DB.Statement.Context)
	require.NoError(t, err)
	require.EqualValues(t, 2, status.Pending)
	for _, table := range []string{"parquet_exports", "parquet_destinations", "parquet_markers", "parquet_jobs", "parquet_runs"} {
		require.True(t, seen[table], table)
	}
}
