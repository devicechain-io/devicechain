// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package parquet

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

func TestIntegrationParquetWorker(t *testing.T) {
	env := func(key, fallback string) string {
		if v := os.Getenv(key); v != "" {
			return v
		}
		return fallback
	}
	port, err := strconv.Atoi(env("DC_IT_PGPORT", "5432"))
	require.NoError(t, err)
	instance := "itworker" + core.RandomHexToken()
	require.NoError(t, rdbtest.EnsureDatabase(t.Context(), env("DC_IT_PGHOST", "127.0.0.1"), port,
		env("DC_IT_PGUSER", "postgres"), env("DC_IT_PGPASSWORD", "devicechain"), instance, ""))
	mgr := &rdb.RdbManager{
		Microservice: &core.Microservice{InstanceId: instance, FunctionalArea: "event-management"},
		Migrations:   model.Migrations,
		InstanceConfig: config.DatastoreConfiguration{
			Type: "timescaledb",
			Configuration: map[string]interface{}{
				"hostname": env("DC_IT_PGHOST", "127.0.0.1"), "port": port,
				"username": env("DC_IT_PGUSER", "postgres"), "password": env("DC_IT_PGPASSWORD", "devicechain"),
			},
		},
		MicroserviceConfig: config.MicroserviceDatastoreConfiguration{},
	}
	require.NoError(t, mgr.ExecuteInitialize(t.Context()))
	t.Cleanup(func() {
		if sqldb, err := mgr.Database.DB(); err == nil {
			_ = sqldb.Close()
		}
	})
	published(t, seed(t, model.NewApi(mgr)), 2, 2, 0)
}
