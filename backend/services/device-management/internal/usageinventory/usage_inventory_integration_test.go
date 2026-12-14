// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package usageinventory_test

import (
	"context"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/internal/usageinventory"
	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestInventoryFenceReleasesFrozenSealerOnPostgres(t *testing.T) {
	env := func(key, fallback string) string {
		if v := os.Getenv(key); v != "" {
			return v
		}
		return fallback
	}
	port, err := strconv.Atoi(env("DC_IT_PGPORT", "5432"))
	require.NoError(t, err)
	host, user, pass := env("DC_IT_PGHOST", "127.0.0.1"), env("DC_IT_PGUSER", "postgres"), env("DC_IT_PGPASSWORD", "postgres")
	const instance = "dcinventoryfence"
	require.NoError(t, rdbtest.EnsureDatabase(t.Context(), host, port, user, pass, instance, ""))
	mgr := &rdb.RdbManager{
		Microservice: &core.Microservice{InstanceId: instance, FunctionalArea: "device-management"},
		Migrations:   schema.Migrations,
		InstanceConfig: config.DatastoreConfiguration{
			Type: "postgres95",
			Configuration: map[string]interface{}{
				"hostname": host, "port": port, "username": user, "password": pass,
			},
		},
	}
	require.NoError(t, mgr.ExecuteInitialize(t.Context()))
	pool, err := mgr.Database.DB()
	require.NoError(t, err)
	defer pool.Close()

	// Put the cutoff just ahead of the server clock so the real fence runs
	// at any hour. Simulate a frozen client immediately after acquisition
	// (the old path) or the one lock-holding statement (the new path).
	raw := mgr.Database.Callback().Raw()
	require.NoError(t, raw.Before("gorm:raw").Register("test:cutoff", func(tx *gorm.DB) {
		if strings.Contains(tx.Statement.SQL.String(), "SELECT set_config('devicechain.inventory_cutoff'") {
			tx.Statement.Vars[0] = time.Now().UTC().Add(time.Second).Format(time.RFC3339Nano)
		}
	}))
	parked, release := make(chan struct{}), make(chan struct{})
	require.NoError(t, raw.After("gorm:raw").Register("test:freeze", func(tx *gorm.DB) {
		if tx.Error == nil && strings.Contains(tx.Statement.SQL.String(), `LOCK TABLE "device-management".devices IN SHARE MODE`) {
			close(parked)
			<-release
		}
	}))
	ctx, cancel := context.WithTimeout(t.Context(), 7*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		now := time.Now().UTC().Truncate(24 * time.Hour).Add(-time.Second)
		done <- usageinventory.SealUsageInventory(ctx, mgr, now)
	}()
	select {
	case <-parked:
	case err := <-done:
		t.Fatalf("no inventory fence: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	start := time.Now()
	_, err = pool.ExecContext(ctx, `DELETE FROM "device-management".devices WHERE false`)
	close(release)
	require.NoError(t, err)
	require.Less(t, time.Since(start), 4*time.Second)
	require.Error(t, <-done, "a server-aborted snapshot must not report success")
}
