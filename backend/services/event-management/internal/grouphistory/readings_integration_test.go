// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package grouphistory

import (
	"os"
	"strconv"
	"testing"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
	"github.com/stretchr/testify/require"
)

// Run the same identity and expiry witnesses against the migrated hypertables.
func TestIntegrationGroupHistory(t *testing.T) {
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
	db := manager.Database.WithContext(core.WithSystemContext(t.Context()))
	for _, tc := range []struct {
		name  string
		check func(*testing.T, *rdb.RdbManager)
	}{
		{"tenant", checkTenantJoin},
		{"reused token", checkRecreatedDevice},
		{"expiry", checkHistoryGrid},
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
