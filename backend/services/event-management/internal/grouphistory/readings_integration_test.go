// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package grouphistory

import (
	"fmt"
	"os"
	"strconv"
	"testing"

	"github.com/devicechain-io/dc-event-management/internal/fleetseries"
	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/limit"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
	"github.com/stretchr/testify/require"
)

func historyManager(t *testing.T) *rdb.RdbManager {
	t.Helper()
	env := func(key, fallback string) string {
		if value := os.Getenv(key); value != "" {
			return value
		}
		return fallback
	}
	const instance = "itgrouphistory"
	port, err := strconv.Atoi(env("DC_IT_PGPORT", "5432"))
	require.NoError(t, err)
	host, user := env("DC_IT_PGHOST", "127.0.0.1"), env("DC_IT_PGUSER", "postgres")
	pass := env("DC_IT_PGPASSWORD", "devicechain")
	require.NoError(t, rdbtest.EnsureDatabase(t.Context(), host, port, user, pass, instance, ""))
	manager := &rdb.RdbManager{
		Microservice: &core.Microservice{InstanceId: instance, FunctionalArea: "event-management"},
		Migrations:   model.Migrations,
		InstanceConfig: config.DatastoreConfiguration{
			Type: "timescaledb",
			Configuration: map[string]any{
				"hostname": host, "port": port, "username": user, "password": pass,
			},
		},
	}
	require.NoError(t, manager.ExecuteInitialize(t.Context()))
	pool, err := manager.Database.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = pool.Close() })
	return manager
}

// Run the same identity and expiry witnesses against the migrated hypertables.
func TestIntegrationGroupHistory(t *testing.T) {
	manager := historyManager(t)
	db := manager.Database.WithContext(core.WithSystemContext(t.Context()))
	for _, tc := range []struct {
		name  string
		check func(*testing.T, *rdb.RdbManager)
	}{
		{"tenant", checkTenantJoin},
		{"reused token", checkRecreatedDevice},
		{"replaced group", checkReplacedGroup},
		{"candidate limit", checkCandidateLimit},
		{"expiry", checkHistoryGrid}, // Leave the cross-chunk fixture for MeasurementChunks.
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, db.Exec(`TRUNCATE "event-management".events, "event-management".measurement_events,
				"event-management".entity_deletion_watermarks, "event-management".device_token_holders`).Error)
			tc.check(t, manager)
		})
	}
	chunks, err := model.NewApi(manager).MeasurementChunks(core.WithTenant(t.Context(), "sample"))
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(chunks), 2)
}

// A group whose devices were all replaced under their old tokens needs the
// parent of every reading. It must still be answered within the budget.
func checkReplacedGroup(t *testing.T, manager *rdb.RdbManager) {
	const devices, minutes = 1000, 120
	grid := historyGrid()
	db := manager.Database.WithContext(core.WithSystemContext(t.Context()))
	each := ` FROM generate_series(1, 1000) d, generate_series(0, 119) m`
	require.NoError(t, db.Exec(`INSERT INTO entity_deletion_watermarks (tenant_id, entity_type, entity_token, deleted_time)
		SELECT 'sample', 'device', 'meter-' || d, ? FROM generate_series(1, 1000) d`, grid.From).Error)
	require.NoError(t, db.Exec(`INSERT INTO events
		(tenant_id, device_token, event_id, device_incarnation, occurred_time, event_type, processed_time)
		SELECT 'sample', 'meter-' || d, int4send(d * 1000 + m), 0, CAST(? AS timestamptz) - m * interval '4 seconds', 2, ?`+each,
		grid.To, grid.To).Error)
	require.NoError(t, db.Exec(`INSERT INTO measurement_events
		(tenant_id, device_token, event_id, payload_id, occurred_time, event_type, name, unit, data_type, value)
		SELECT 'sample', 'meter-' || d, int4send(d * 1000 + m), int4send(d * 1000 + m),
		       CAST(? AS timestamptz) - m * interval '4 seconds', 2, 'power', 'kW', 'DOUBLE', d`+each, grid.To).Error)
	require.NoError(t, db.Exec("ANALYZE events, measurement_events").Error)
	members := make(map[string]uint64, devices)
	for d := 1; d <= devices; d++ {
		members[fmt.Sprintf("meter-%d", d)] = uint64(d)
	}
	got, err := Readings(viewer(t), manager, members, grid)
	require.NoError(t, err)
	require.Len(t, got, devices*minutes)
}

func checkCandidateLimit(t *testing.T, manager *rdb.RdbManager) {
	grid := historyGrid()
	db := manager.Database.WithContext(core.WithSystemContext(t.Context()))
	require.NoError(t, db.Exec(`INSERT INTO measurement_events
		(tenant_id, device_token, event_id, payload_id, occurred_time, event_type, name, unit, data_type, value)
		SELECT 'sample', 'meter', int4send(i), int4send(i), ?, 1, 'power', 'kW', 'DOUBLE', i
		FROM generate_series(1, CAST(? AS integer)) i`, grid.To, fleetseries.MaxReadings+1).Error)
	got, err := Readings(viewer(t), manager, map[string]uint64{"meter": 7}, grid)
	require.Nil(t, got)
	refusal, ok := limit.As(err)
	require.True(t, ok, "expected a candidate refusal, got %v", err)
	require.Equal(t, fleetseries.MaxReadings+1, refusal.Got)
}
