// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package processor

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/devicechain-io/dc-dashboard-management/model"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
	"github.com/stretchr/testify/require"
)

func TestPostgresShareSweepHonorsPreviousReplicaLock(t *testing.T) {
	host := "127.0.0.1"
	if h := os.Getenv("DC_IT_PGHOST"); h != "" {
		host = h
	}
	port := 5432
	if p := os.Getenv("DC_IT_PGPORT"); p != "" {
		var err error
		port, err = strconv.Atoi(p)
		require.NoError(t, err)
	}
	instance := fmt.Sprintf("dashsweep%d", time.Now().UnixNano())
	require.NoError(t, rdbtest.EnsureDatabase(t.Context(), host, port, "postgres", "postgres", instance, ""))
	mgr := &rdb.RdbManager{
		Microservice: &core.Microservice{InstanceId: instance, FunctionalArea: "dashboard-management"},
		Migrations:   model.Migrations,
		InstanceConfig: config.DatastoreConfiguration{Type: "postgres", Configuration: map[string]interface{}{
			"hostname": host, "port": port, "username": "postgres", "password": "postgres", "sslMode": "disable",
		}},
	}
	require.NoError(t, mgr.ExecuteInitialize(t.Context()))
	db, err := mgr.Database.DB()
	require.NoError(t, err)
	defer db.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	api := model.NewApi(mgr)
	dash, err := api.CreateDashboard(core.WithTenant(ctx, "t1"), &model.DashboardCreateRequest{Token: "d", Definition: "{}"})
	require.NoError(t, err)
	share(t, mgr.Database, "t1", dash.ID, "customer", "gone", time.Now().Add(-time.Hour))
	old, err := db.Conn(ctx)
	require.NoError(t, err)
	defer old.Close()
	// Keep the old session reserved so the new runner cannot reenter its lock.
	held, err := old.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer held.Rollback()
	_, err = held.ExecContext(ctx, "SELECT pg_advisory_xact_lock($1)", previousSweepKey)
	require.NoError(t, err)
	lookup := &existenceLookup{afterLookup: func() {
		var free bool
		require.NoError(t, old.QueryRowContext(ctx, "SELECT pg_try_advisory_xact_lock($1)", previousSweepKey).Scan(&free))
		require.False(t, free, "sweep released the lock before completing the lookup")
	}}
	api.ShareTargets = lookup
	s := &ShareSweep{API: api}
	require.ErrorIs(t, s.Run(ctx), core.ErrPassSkipped)
	require.Zero(t, lookup.calls)
	require.Equal(t, []string{"t1/customer:gone"}, remaining(t, mgr.Database))
	require.NoError(t, held.Rollback())
	require.NoError(t, s.Run(ctx))
	require.Empty(t, remaining(t, mgr.Database))
	require.NoError(t, s.Run(ctx))
	require.Equal(t, 1, lookup.calls)
}
