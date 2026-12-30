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
	require.Contains(tb, []string{"base", "off", "on"}, mode)
	for _, stmt := range []string{
		`CREATE TABLE IF NOT EXISTS export_enrollment (
			tenant_id varchar(128) PRIMARY KEY, incarnation bigint NOT NULL,
			export_id uuid NOT NULL, generation bigint NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS export_queue (
			LIKE measurement_events, incarnation bigint NOT NULL, export_id uuid NOT NULL,
			generation bigint NOT NULL, queue_id bigint GENERATED ALWAYS AS IDENTITY,
			PRIMARY KEY (tenant_id, generation, queue_id))`,
		`CREATE TABLE IF NOT EXISTS export_receipt (
			tenant_id varchar(128) NOT NULL, incarnation bigint NOT NULL, export_id uuid NOT NULL,
			occurred_time timestamptz NOT NULL, payload_id bytea NOT NULL,
			PRIMARY KEY (tenant_id, incarnation, export_id, occurred_time, payload_id))`,
		`TRUNCATE export_enrollment, export_queue, export_receipt RESTART IDENTITY`,
	} {
		require.NoError(tb, sys.Exec(stmt).Error)
	}
	require.NoError(tb, sys.Exec("INSERT INTO export_enrollment VALUES (?, 1, gen_random_uuid(), 1)", tenant).Error)
	if mode == "on" {
		require.NoError(tb, InstallExportCapture(db))
		ExportCostEnabled = true
	}
	tb.Cleanup(func() { ExportCostEnabled = false })
	return func(want int) {
		var stored, queued, receipts int
		require.NoError(tb, sys.Raw("SELECT count(*) FROM measurement_events WHERE tenant_id = ?", tenant).Scan(&stored).Error)
		require.NoError(tb, sys.Raw("SELECT count(*) FROM export_queue").Scan(&queued).Error)
		require.Equal(tb, want, stored)
		if mode != "on" {
			stored = 0
		}
		require.Equal(tb, stored, queued)
		require.NoError(tb, sys.Raw("SELECT count(*) FROM export_receipt").Scan(&receipts).Error)
		require.Equal(tb, stored, receipts)
		if b, ok := tb.(*testing.B); ok {
			b.ReportMetric(float64(queued), "queue-rows")
			b.Logf("export=%s queue=%d", mode, queued)
		}
	}
}
