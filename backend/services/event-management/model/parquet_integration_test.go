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

func TestIntegrationParquetMigrationReplay(t *testing.T) {
	m := NewParquetSchema()
	mgr := newPostgresManagerWith(t, freshInstance(t, "itparquet"), migrationsBefore(t, m.ID))
	db := systemDB(mgr)
	twoChunkSeed(t, db)
	compressAllBut(t, db, "measurement_events", 1)
	for range 2 {
		require.NoError(t, m.Migrate(db))
	}
	var rows int64
	require.NoError(t, db.Raw(`SELECT count(*) FROM "event-management".measurement_events WHERE batch_id IS NULL`).Scan(&rows).Error)
	require.EqualValues(t, 4, rows)
	require.NoError(t, db.Raw(`SELECT sum(count_value) FROM "event-management".measurement_rollups`).Scan(&rows).Error)
	require.EqualValues(t, 4, rows)
	require.NoError(t, db.Exec(`SELECT nextval('"event-management".export_batch_seq')`).Error)

	plan, err := tenantpurge.Classify(db.Statement.Context, db)
	require.NoError(t, err)
	for _, name := range []string{"parquet_exports", "parquet_markers"} {
		require.Contains(t, plan.OfClass(tenantpurge.ClassDirect), tenantpurge.Entry{
			Table: tenantpurge.Table{Schema: "event-management", Name: name}, Class: tenantpurge.ClassDirect, Column: "tenant_id",
		})
	}
}
func parquetReading(tenant string, hour int) *MeasurementEventCreateRequest {
	at := time.Date(2025, 1, 1, hour, 0, 0, 0, time.UTC)
	return &MeasurementEventCreateRequest{Event: pgEvent(tenant, "d", "", at, "temp"),
		EntryOccurredTime: at, Name: "temp", Value: f64(21)}
}
