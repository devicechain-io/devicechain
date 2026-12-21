// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package purge

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/partition"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/schema"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
)

// newPostgresHarness is newHarness over the full user-management chain on its own database,
// on a database of its own.
func newPostgresHarness(t *testing.T, stores ...Store) *harness {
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
	instance := fmt.Sprintf("umpurge%d", time.Now().UnixNano())
	require.NoError(t, rdbtest.EnsureDatabase(ctx, host, port, "postgres", "postgres", instance, ""))
	mgr := &rdb.RdbManager{
		Microservice: &core.Microservice{InstanceId: instance, FunctionalArea: "user-management"},
		Migrations:   schema.Migrations,
		InstanceConfig: config.DatastoreConfiguration{Type: "postgres", Configuration: map[string]interface{}{
			"hostname": host, "port": port, "username": "postgres", "password": "postgres", "sslMode": "disable",
		}},
	}
	require.NoError(t, mgr.ExecuteInitialize(ctx))
	pool, err := mgr.Database.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = pool.Close() })
	store := iam.NewStore(mgr)
	h := &harness{t: t, iam: store, clock: time.Now().UTC().Truncate(time.Microsecond)}
	ms := &core.Microservice{FunctionalArea: "user-management"}
	h.reg = prometheus.NewRegistry()
	ms.UseMetricsRegistry(h.reg)
	h.coord = NewCoordinator(ms, store, mgr, stores, time.Minute, settleWindow, tokenHoldWindow, core.NewNoOpLifecycleCallbacks())
	h.coord.now = func() time.Time { return h.clock }
	return h
}

// strict sets the database default and drops the pooled connections, so every later
// transaction that names no isolation of its own starts at it.
func (h *harness) strict(level string) {
	h.t.Helper()
	db := h.coord.db.Database
	require.NoError(h.t, db.Exec(fmt.Sprintf("ALTER DATABASE %q SET default_transaction_isolation = '%s'", h.coord.db.Microservice.InstanceId, level)).Error)
	pool, err := db.DB()
	require.NoError(h.t, err)
	pool.SetMaxIdleConns(0)
	pool.SetMaxIdleConns(10)
	var got string
	require.NoError(h.t, db.Raw("SHOW default_transaction_isolation").Scan(&got).Error)
	require.Equal(h.t, level, got)
}

// A pinned tenant's purge completes even where the database defaults to a stricter isolation
// than READ COMMITTED. Completion removes the pin, and the placement guard refuses a pin change
// from a stricter transaction, so the coordinator runs its open-purge transactions at READ
// COMMITTED. The planted control runs the same purge at the inherited default and shows it
// would retry forever.
func TestAPinnedPurgeCompletesUnderAStrictDefaultIsolation(t *testing.T) {
	for _, level := range []string{"repeatable read", "serializable"} {
		for _, planted := range []bool{false, true} {
			name := level
			if planted {
				name += "/planted: inherited isolation"
			}
			t.Run(name, func(t *testing.T) {
				h := newPostgresHarness(t, &fakeStore{name: "rdb", rows: 3})
				ctx := context.Background()
				tier := &iam.TenantTier{Token: "purge-tier"}
				require.NoError(t, h.iam.CreateTenantTier(ctx, tier))
				tenant := &iam.Tenant{Token: "acme", TierID: tier.ID}
				require.NoError(t, h.iam.CreateTenant(ctx, tenant))
				table, err := h.iam.EnsurePlacement(ctx, partition.DefaultP)
				require.NoError(t, err)
				vp := (table.VPartition(h.coord.db.Microservice.InstanceId, "acme") + 1) % partition.DefaultP
				require.NoError(t, h.iam.SetTenantOverride(ctx, "acme", vp))
				require.NoError(t, h.iam.BeginTenantPurge(ctx, tenant, h.clock))
				h.strict(level)
				if planted {
					openPurgeIsolation = sql.LevelDefault
					t.Cleanup(func() { openPurgeIsolation = sql.LevelReadCommitted })
				}
				h.pass()
				h.clock = h.clock.Add(settleWindow + time.Second)
				err = h.passResult()
				if planted {
					require.ErrorContains(t, err, "READ COMMITTED")
					require.True(t, h.exists("acme"), "the inherited isolation leaves the purge open")
					return
				}
				require.NoError(t, err)
				require.False(t, h.exists("acme"), "the purge completed")
				var pins int64
				require.NoError(t, h.coord.db.Database.Model(&iam.TenantVPartitionOverride{}).Where("tenant_token = ?", "acme").Count(&pins).Error)
				require.Zero(t, pins, "the pin went with the token")
			})
		}
	}
}
