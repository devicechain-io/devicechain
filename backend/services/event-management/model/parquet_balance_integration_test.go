// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/stretchr/testify/require"
)

func TestIntegrationParquetBalance(t *testing.T) {
	api := newPostgresApi(t, freshInstance(t, "itbalance"))
	db := systemDB(api.RDB)
	at := time.Now().UTC().Truncate(time.Microsecond)
	c := seedClaim(t, db, "a", 1)
	require.NoError(t, db.Model(&ParquetMarker{}).Where("tenant_id = ?", "a").
		Updates(map[string]any{"earliest": at, "latest": at, "count": 2}).Error)
	require.NoError(t, db.Exec(`INSERT INTO "event-management".measurement_events
		(tenant_id, occurred_time, payload_id, event_id, device_token, event_type, name, value, batch_id)
		VALUES ('a', ?, ?, ?, 'd', 1, 'x', 1, 1)`, at, []byte{1}, []byte{2}).Error)
	pin := firstClaim(t, c)
	balanceCounts(t, c, 1, 1, 0)
	require.NoError(t, c.CheckpointEmpty(pin, ChunkRange{at, at.Add(time.Microsecond)}, nil, true))
	for range 2 {
		require.NoError(t, api.BalanceParquet(c.DB.Statement.Context, pin))
		require.NoError(t, NewParquetGapsSchema().Migrate(db))
	}
	require.Len(t, balanceGaps(t, c), 1)
	plan, err := tenantpurge.Classify(t.Context(), db)
	require.NoError(t, err)
	require.Contains(t, plan.OfClass(tenantpurge.ClassDirect), tenantpurge.Entry{
		Table: tenantpurge.Table{Schema: "event-management", Name: "parquet_gaps"}, Class: tenantpurge.ClassDirect, Column: "tenant_id",
	})
	_, err = tenantpurge.Sweep(db.Statement.Context, db, plan, "a", at, nil)
	require.NoError(t, err)
	var count int64
	require.NoError(t, db.Model(&ParquetGap{}).Count(&count).Error)
	require.Zero(t, count)
}
