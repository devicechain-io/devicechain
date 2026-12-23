// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package processor

import (
	"cmp"
	"context"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
	"github.com/devicechain-io/dc-notification-management/model"
	"github.com/devicechain-io/dc-notification-management/schema"
	"github.com/stretchr/testify/require"
)

func escalationPostgres(t *testing.T) (*model.Api, *model.Api, context.Context) {
	t.Helper()
	port, err := strconv.Atoi(cmp.Or(os.Getenv("DC_IT_PGPORT"), "5432"))
	require.NoError(t, err)
	host := cmp.Or(os.Getenv("DC_IT_PGHOST"), "localhost")
	user := cmp.Or(os.Getenv("DC_IT_PGUSER"), "postgres")
	password := cmp.Or(os.Getenv("DC_IT_PGPASSWORD"), "devicechain")
	const instance = "itnotifreservation"
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)
	require.NoError(t, rdbtest.EnsureDatabase(ctx, host, port, user, password, instance, ""))
	newAPI := func() *model.Api {
		mgr := &rdb.RdbManager{
			Microservice: &core.Microservice{InstanceId: instance, FunctionalArea: "notification-management"},
			Migrations:   schema.Migrations,
			InstanceConfig: config.DatastoreConfiguration{Type: "postgres", Configuration: map[string]any{
				"hostname": host, "port": port, "username": user, "password": password,
			}},
		}
		require.NoError(t, mgr.ExecuteInitialize(ctx))
		pool, err := mgr.Database.DB()
		require.NoError(t, err)
		pool.SetMaxOpenConns(1)
		t.Cleanup(func() { require.NoError(t, pool.Close()) })
		return model.NewApi(mgr, nil)
	}
	return newAPI(), newAPI(), ctx
}

// TestIntegrationEscalationLeases covers the schema and model directly.
func TestIntegrationEscalationLeases(t *testing.T) {
	api, replica, ctx := escalationPostgres(t)
	ctx = core.WithTenant(ctx, "lease-model-"+strconv.FormatInt(time.Now().UnixNano(), 10))
	now := time.Now().UTC().Truncate(time.Microsecond)
	require.NoError(t, api.RecordNotification(ctx, "a", "key", "CRITICAL", now, now))
	rows, err := replica.OpenNotificationStates(ctx)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	claim, err := api.ReserveEscalation(ctx, rows[0], time.Minute)
	require.NoError(t, err)
	require.NotNil(t, claim)
	require.Equal(t, 1, claim.Tier)
	require.NoError(t, api.SettleEscalation(ctx, claim, now))
	rows, err = replica.OpenNotificationStates(ctx)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, 1, rows[0].EscalationLevel)
	require.False(t, rows[0].HasPendingEscalation())
}
