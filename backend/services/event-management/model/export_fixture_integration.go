// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// SetupExportCost runs before workers start. Only the enrolled arm takes the writer barrier.
// An empty mode leaves the original benchmarks usable without the experiment.
func SetupExportCost(tb testing.TB, db *gorm.DB, tenant, mode string) func(int) {
	tb.Helper()
	sys := db.WithContext(core.WithSystemContext(context.Background()))
	if mode == "" {
		return func(int) {}
	}
	require.Contains(tb, []string{"base", "off", "on", "marker"}, mode)
	for _, stmt := range []string{
		`CREATE TABLE IF NOT EXISTS export_enrollment (
			tenant_id varchar(128) PRIMARY KEY, incarnation bigint NOT NULL,
			export_id uuid NOT NULL, generation bigint NOT NULL)`,
		`ALTER TABLE measurement_events ADD COLUMN IF NOT EXISTS batch_id bigint`,
		`CREATE SEQUENCE IF NOT EXISTS export_batch_seq`,
		`CREATE TABLE IF NOT EXISTS export_markers (
			tenant_id varchar(128) NOT NULL, export_id uuid NOT NULL, batch_id bigint NOT NULL,
			lo timestamptz NOT NULL, hi timestamptz NOT NULL, n integer NOT NULL CHECK (n > 0),
			PRIMARY KEY (tenant_id, export_id, batch_id))`,
		// Rebuild the disposable queue so LIKE also matches on a reused first-experiment DB.
		`DROP TABLE IF EXISTS export_queue`,
		`CREATE TABLE export_queue (
			LIKE measurement_events, incarnation bigint NOT NULL, export_id uuid NOT NULL,
			generation bigint NOT NULL, queue_id bigint GENERATED ALWAYS AS IDENTITY,
			PRIMARY KEY (tenant_id, generation, queue_id))`,
		`CREATE TABLE IF NOT EXISTS export_receipt (
			tenant_id varchar(128) NOT NULL, incarnation bigint NOT NULL, export_id uuid NOT NULL,
			occurred_time timestamptz NOT NULL, payload_id bytea NOT NULL,
			PRIMARY KEY (tenant_id, incarnation, export_id, occurred_time, payload_id))`,
		`TRUNCATE export_markers, export_enrollment, export_queue, export_receipt RESTART IDENTITY`,
	} {
		require.NoError(tb, sys.Exec(stmt).Error)
	}
	require.NoError(tb, sys.Exec("INSERT INTO export_enrollment VALUES (?, 1, gen_random_uuid(), 1)", tenant).Error)
	require.NoError(tb, configureExportCost(db, mode))
	tb.Cleanup(func() { ExportCostEnabled = false })
	return func(want int) {
		var stored, queued, receipts int
		require.NoError(tb, sys.Raw("SELECT count(*) FROM measurement_events WHERE tenant_id = ?", tenant).Scan(&stored).Error)
		require.NoError(tb, sys.Raw("SELECT count(*) FROM export_queue").Scan(&queued).Error)
		require.Equal(tb, want, stored)
		var markers, readings, tagged int
		require.NoError(tb, sys.Raw(`SELECT count(*), coalesce(sum(n), 0) FROM export_markers`).
			Row().Scan(&markers, &readings))
		require.NoError(tb, sys.Raw(`SELECT count(batch_id) FROM measurement_events WHERE tenant_id = ?`, tenant).Scan(&tagged).Error)
		if mode == "marker" {
			require.Equal(tb, want, tagged)
			require.Equal(tb, want, readings)
			// Check every range against the source after timing, including missing or stale batches.
			var bad int
			require.NoError(tb, sys.Raw(`WITH actual AS (
				SELECT tenant_id, batch_id, min(occurred_time) lo, max(occurred_time) hi, count(*) n
				FROM measurement_events WHERE tenant_id = ? GROUP BY tenant_id, batch_id)
				SELECT count(*) FROM actual a FULL JOIN export_markers m USING (tenant_id, batch_id)
				LEFT JOIN export_enrollment e USING (tenant_id, export_id)
				WHERE e.export_id IS NULL OR (a.lo, a.hi, a.n) IS DISTINCT FROM (m.lo, m.hi, m.n)`, tenant).Scan(&bad).Error)
			require.Zero(tb, bad)
		} else {
			require.Zero(tb, markers)
			require.Zero(tb, tagged)
		}
		if mode != "on" {
			stored = 0
		}
		require.Equal(tb, stored, queued)
		require.NoError(tb, sys.Raw("SELECT count(*) FROM export_receipt").Scan(&receipts).Error)
		require.Equal(tb, stored, receipts)
		if b, ok := tb.(*testing.B); ok {
			b.ReportMetric(float64(markers), "marker-rows")
			b.ReportMetric(float64(readings), "marked-readings")
			b.ReportMetric(float64(queued), "queue-rows")
			b.Logf("export=%s queue=%d markers=%d readings=%d", mode, queued, markers, readings)
		}
	}
}
