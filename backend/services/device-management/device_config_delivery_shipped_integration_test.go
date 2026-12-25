// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package main

import (
	"context"
	"fmt"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-device-management/schema"
	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
)

// TestShippedConfigDeliveryOnPostgres runs the configuration delivery loop's tests on
// PostgreSQL. A build that enforces claims publishes an ordinary tenant's desired
// configuration only there, so on SQLite they are on hack/claims-enforced-tests.txt
// with this function as their counterpart.
func TestShippedConfigDeliveryOnPostgres(t *testing.T) {
	deliveryStore = postgresDeliveryStore
	t.Cleanup(func() { deliveryStore = sqliteDeliveryStore })

	for name, test := range map[string]func(*testing.T){
		"TestConfigurationDeliveryLoop":                    TestConfigurationDeliveryLoop,
		"TestForgedReportsAreRefused":                      TestForgedReportsAreRefused,
		"TestMalformedAndOversizedReportsAreDeadLettered":  TestMalformedAndOversizedReportsAreDeadLettered,
		"TestReportsAreTenantIsolated":                     TestReportsAreTenantIsolated,
		"TestUpdateFamilyReportsAreLeftToUpdateManagement": TestUpdateFamilyReportsAreLeftToUpdateManagement,
	} {
		t.Run(name, test)
	}
}

// postgresDeliveryStore gives each test a migrated database of its own, as the
// in-memory store does: these tests share tenant names.
func postgresDeliveryStore(t *testing.T) *rdb.RdbManager {
	t.Helper()
	host := preflightEnv("DC_IT_PGHOST", "127.0.0.1")
	port, err := strconv.Atoi(preflightEnv("DC_IT_PGPORT", "5432"))
	require.NoError(t, err)
	user, password := preflightEnv("DC_IT_PGUSER", "postgres"), preflightEnv("DC_IT_PGPASSWORD", "postgres")
	instance := fmt.Sprintf("dcdelivery%d", time.Now().UnixNano())
	require.NoError(t, rdbtest.EnsureDatabase(t.Context(), host, port, user, password, instance, ""))
	mgr := rdb.NewRdbManager(&core.Microservice{InstanceId: instance, FunctionalArea: "device-management"},
		core.NewNoOpLifecycleCallbacks(), schema.Migrations,
		mscfg.DatastoreConfiguration{Type: "postgres95",
			Configuration: map[string]any{"hostname": host, "port": port, "username": user, "password": password}},
		mscfg.MicroserviceDatastoreConfiguration{MaxOpenConnections: 5})
	require.NoError(t, mgr.ExecuteInitialize(context.Background()))
	t.Cleanup(func() {
		if pool, err := mgr.Database.DB(); err == nil {
			_ = pool.Close()
		}
	})
	return mgr
}
