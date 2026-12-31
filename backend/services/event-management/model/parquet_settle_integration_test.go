// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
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
	start := time.Now()
	require.NoError(t, c.Settle(pin, root.RootKey, settlementDigest, root.RootLength))
	elapsed := time.Since(start)
	t.Logf("settled %d markers in %s", n, elapsed)
	require.Less(t, elapsed, ParquetTurn)
	for _, row := range []any{&ParquetMarker{}, &ParquetRunMarker{}} {
		var count int64
		require.NoError(t, c.DB.Model(row).Count(&count).Error)
		require.Zero(t, count)
	}
}
