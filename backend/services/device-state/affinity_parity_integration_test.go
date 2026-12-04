// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package main

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-state/model"
	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestDeviceAffinityOffParityPostgres(t *testing.T) {
	var baseline []byte
	t.Run("legacy", func(t *testing.T) {
		baseline = replayProjection(t, `{}`, newParityPostgres, legacyProjectionComponents)
	})
	assertProjectionOffParity(t, baseline, newParityPostgres)
}

func newParityPostgres(t *testing.T) *gorm.DB {
	t.Helper()
	env := func(key, fallback string) string {
		if value := os.Getenv(key); value != "" {
			return value
		}
		return fallback
	}
	host := env("DC_IT_PGHOST", "localhost")
	port, err := strconv.Atoi(env("DC_IT_PGPORT", "5432"))
	require.NoError(t, err)
	user, password := env("DC_IT_PGUSER", "postgres"), env("DC_IT_PGPASSWORD", "postgres")
	instance := fmt.Sprintf("dsaffinity%d", time.Now().UnixNano())
	ctx := context.Background()
	require.NoError(t, rdbtest.EnsureDatabase(ctx, host, port, user, password, instance, ""))
	mgr := &rdb.RdbManager{
		Microservice: &core.Microservice{InstanceId: instance, FunctionalArea: "device-state"},
		Migrations:   model.Migrations,
		InstanceConfig: mscfg.DatastoreConfiguration{
			Type: "postgres",
			Configuration: map[string]any{
				"hostname": host, "port": port, "username": user, "password": password,
			},
		},
	}
	require.NoError(t, mgr.ExecuteInitialize(ctx))
	sqlDB, err := mgr.Database.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
	// The affinity migration creates its eight tables on every install, `off` included; what `off`
	// must never do is put a row in them. Checked once the replay is over (cleanups run last-in,
	// first-out, so this runs before the pool closes).
	sys := mgr.Database.WithContext(core.WithSystemContext(ctx))
	var tables []string
	require.NoError(t, sys.Raw(`
		SELECT c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'device-state' AND c.relkind IN ('r', 'p')
		AND left(c.relname, length('projection_affinity_')) = 'projection_affinity_' ORDER BY 1`).Scan(&tables).Error)
	require.Len(t, tables, 8, "the affinity migration's tables")
	t.Cleanup(func() {
		for _, table := range tables {
			var n int64
			require.NoError(t, sys.Raw(`SELECT count(*) FROM "device-state".`+table).Scan(&n).Error)
			require.Zero(t, n, "an off replay wrote to %s", table)
		}
	})
	return mgr.Database.Session(&gorm.Session{NowFunc: func() time.Time { return parityClock }})
}
