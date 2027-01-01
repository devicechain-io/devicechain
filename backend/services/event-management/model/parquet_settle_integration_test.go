// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestIntegrationParquetSettleFullRun(t *testing.T) {
	db := systemDB(newPostgresManager(t, freshInstance(t, "itsettle")))
	c := seedClaim(t, db, "a")
	c.page, c.capacity = 0, 0
	const n = 100_000
	markers := make([]ParquetMarker, n)
	for i := range markers {
		markers[i] = ParquetMarker{TenantId: "a", ExportID: "x", BatchID: int64(i + 1), Count: 1}
	}
	require.NoError(t, rdb.CreateChunked(c.DB, markers).Error)
	// Explain the actual bound statements before statistics are available.
	seen := map[string]bool{}
	explain := func(tx *gorm.DB) {
		q := tx.Statement.SQL.String()
		if !strings.Contains(q, "batch_id IN") || len(tx.Statement.Vars) < rdb.KeyBatchSize {
			return
		}
		name := strings.Fields(q)[0] + " " + tx.Statement.Table
		if seen[name] {
			return
		}
		seen[name] = true
		rows, err := tx.Statement.ConnPool.QueryContext(t.Context(), "EXPLAIN "+q, tx.Statement.Vars...)
		require.NoError(t, err)
		defer rows.Close()
		var plan []string
		for rows.Next() {
			var line string
			require.NoError(t, rows.Scan(&line))
			plan = append(plan, line)
		}
		require.NoError(t, rows.Err())
		require.Regexp(t, "Index Cond: .*batch_id >= .*batch_id <= ", strings.Join(plan, "\n"), name)
	}
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:explain", explain))
	require.NoError(t, db.Callback().Update().After("gorm:update").Register("test:explain", explain))
	require.NoError(t, db.Callback().Delete().After("gorm:delete").Register("test:explain", explain))
	pin := firstClaim(t, c)
	for {
		done, err := c.Assign(pin)
		require.NoError(t, err)
		if done {
			break
		}
	}
	res := c.DB.Model(&ParquetResult{}).Where("run_id = ?", pin.RunID).
		Updates(map[string]any{"found": 1, "already_published": 1})
	require.NoError(t, res.Error)
	require.EqualValues(t, n, res.RowsAffected)
	root := freezeSettlement(t, c, pin, n, 0, n, 0)
	require.NoError(t, c.Renew(pin))
	require.NoError(t, c.Settle(pin, root.RootKey, settlementDigest, root.RootLength))
	require.Len(t, seen, 4) // marker and gap reads, assignment update, marker delete
	for _, row := range []any{&ParquetMarker{}, &ParquetRunMarker{}} {
		var count int64
		require.NoError(t, c.DB.Model(row).Count(&count).Error)
		require.Zero(t, count)
	}
}
