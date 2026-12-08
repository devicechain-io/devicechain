// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

// The share-path tests on a real PostgreSQL, through the real migration chain: the store's
// tenant scoping, the expiry comparison at microsecond precision, and the budget upsert are
// asked of the server that will answer them.
//
//	DC_IT_PGHOST=127.0.0.1 DC_IT_PGPORT=$PORT go test -tags integration -count=1 ./sharecheck/ -run TestSharePath -v
package sharecheck_test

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

func init() {
	pathDB = func(t *testing.T) *rdb.RdbManager {
		t.Helper()
		port := 5432
		if raw := os.Getenv("DC_IT_PGPORT"); raw != "" {
			p, err := strconv.Atoi(raw)
			require.NoError(t, err)
			port = p
		}
		host := "localhost"
		if h := os.Getenv("DC_IT_PGHOST"); h != "" {
			host = h
		}
		ctx := context.Background()
		instance := fmt.Sprintf("sharepath%d", time.Now().UnixNano())
		require.NoError(t, rdbtest.EnsureDatabase(ctx, host, port, "postgres", "postgres", instance, ""))
		mgr := &rdb.RdbManager{
			Microservice: &core.Microservice{InstanceId: instance, FunctionalArea: "dashboard-management"},
			Migrations:   model.Migrations,
			InstanceConfig: config.DatastoreConfiguration{Type: "postgres", Configuration: map[string]interface{}{
				"hostname": host, "port": port, "username": "postgres", "password": "postgres", "sslMode": "disable",
			}},
		}
		require.NoError(t, mgr.ExecuteInitialize(ctx))
		t.Cleanup(func() {
			if sqldb, err := mgr.Database.DB(); err == nil {
				_ = sqldb.Close()
			}
		})
		return mgr
	}
}
