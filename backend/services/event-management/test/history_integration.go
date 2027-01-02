// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package test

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

// HistoryStore initializes the migrated event hypertables in a dedicated test database.
func HistoryStore(t *testing.T, instance string) *rdb.RdbManager {
	t.Helper()
	env := func(key, fallback string) string {
		if value := os.Getenv(key); value != "" {
			return value
		}
		return fallback
	}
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
