// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

// The pool metrics are registered by the START PATH, asked of a real PostgreSQL server.
//
// pool_metrics_test.go drives registerPoolMetrics directly, so it cannot see the call being
// dropped from initializePostgres: every unit test would stay green while no service exported
// a single pool series. This initializes an area the way a service does and gathers.
//
//	DC_IT_PGPORT=$PORT go test -tags integration -count=1 -run PoolMetrics ./rdb/... -v
package rdb

import (
	"context"
	"testing"

	"github.com/go-gormigrate/gormigrate/v2"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
)

type poolMetricsWidget struct {
	ID uint `gorm:"primaryKey"`
}

func TestPoolMetricsAreRegisteredByInitialization(t *testing.T) {
	ctx := context.Background()
	host, port := itServer(t)
	const instance = "rdbpoolmetrics"
	require.NoError(t, rdbtest.EnsureDatabase(ctx, host, port, "postgres", "postgres", instance, ""))

	reg := prometheus.NewRegistry()
	ms := &core.Microservice{InstanceId: instance, FunctionalArea: "pool-area"}
	ms.UseMetricsRegistry(reg)
	mgr := &RdbManager{
		Microservice:       ms,
		MicroserviceConfig: config.MicroserviceDatastoreConfiguration{MaxOpenConnections: 6},
		Migrations: []*gormigrate.Migration{{
			ID:      "20261201000000",
			Migrate: func(tx *gorm.DB) error { return tx.AutoMigrate(&poolMetricsWidget{}) },
		}},
		InstanceConfig: config.DatastoreConfiguration{
			Type: "postgres",
			Configuration: map[string]interface{}{
				"hostname": host, "port": port, "username": "postgres", "password": "postgres",
				"sslMode": "disable",
			},
		},
	}
	// Nothing is registered before the pool exists: the gather below is the call site's.
	require.Empty(t, gatherPools(t, reg))
	require.NoError(t, mgr.ExecuteInitialize(ctx))
	sqldb, err := mgr.Database.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqldb.Close() })

	got := gatherPools(t, reg)
	for _, name := range append(append([]string{}, poolGauges...), poolCounters...) {
		_, ok := got[name][poolLabelPrimary]
		assert.True(t, ok, "%s{pool=%q} missing after initialization", name, poolLabelPrimary)
	}
	assert.Equal(t, 6.0, got["max_open_connections"][poolLabelPrimary].value)
	assert.GreaterOrEqual(t, got["open_connections"][poolLabelPrimary].value, 1.0,
		"the migrations ran on this pool, so it has opened a connection")
}
