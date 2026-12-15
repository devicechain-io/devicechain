// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package usagereceipt

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

type itReceipt struct {
	TenantId string `gorm:"size:128;primaryKey"`
	Key      string `gorm:"size:128;primaryKey"`
}

func (itReceipt) TableName() string { return "it_usage_receipts" }

func itDSN(t *testing.T, schema string) string {
	t.Helper()
	port := 5432
	if raw := os.Getenv("DC_IT_PGPORT"); raw != "" {
		p, err := strconv.Atoi(raw)
		require.NoError(t, err, "DC_IT_PGPORT must be a port number")
		port = p
	}
	host := "localhost"
	if h := os.Getenv("DC_IT_PGHOST"); h != "" {
		host = h
	}
	dsn := fmt.Sprintf("host=%s port=%d user=postgres password=postgres dbname=postgres sslmode=disable connect_timeout=5 statement_timeout=30000", host, port)
	if schema != "" {
		dsn += " search_path=" + schema
	}
	return dsn
}

// liveArea builds a service-shaped live handle in a schema of its own: tenant scope and erasure
// fence registered, the fence table and a receipt table created, and the live pool capped at ONE
// connection — the smallest legal setting, where any write sharing it would starve the action path.
func liveArea(t *testing.T) (*rdb.RdbManager, *gorm.DB) {
	t.Helper()
	schema := fmt.Sprintf("usagereceipt_it_%d", time.Now().UnixNano())
	admin, err := gorm.Open(postgres.Open(itDSN(t, "")), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	adminPool, err := admin.DB()
	require.NoError(t, err)
	require.NoError(t, admin.Exec(`CREATE SCHEMA "`+schema+`"`).Error)
	t.Cleanup(func() {
		_ = admin.Exec(`DROP SCHEMA "` + schema + `" CASCADE`).Error
		_ = adminPool.Close()
	})

	db, err := gorm.Open(postgres.Open(itDSN(t, schema)), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, rdb.RegisterTenantFence(db))
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = pool.Close() })
	sys := db.WithContext(core.WithSystemContext(context.Background()))
	require.NoError(t, sys.AutoMigrate(&rdb.PurgedTenant{}, &itReceipt{}))

	other, err := gorm.Open(postgres.Open(itDSN(t, schema)), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	otherPool, err := other.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = otherPool.Close() })
	return &rdb.RdbManager{Database: db}, other
}

func insertReceipts(db *gorm.DB, tenant string, keys []string) error {
	rows := make([]itReceipt, 0, len(keys))
	for _, k := range keys {
		rows = append(rows, itReceipt{TenantId: tenant, Key: k})
	}
	return db.Clauses(clause.OnConflict{DoNothing: true}).Create(&rows).Error
}

// stallAndProbe locks the receipt table from an unrelated session, starts a receipt write
// through store, and reports how long an ordinary read on the LIVE pool takes while that write
// is stalled on the lock.
func stallAndProbe(t *testing.T, live *rdb.RdbManager, other *gorm.DB, store Store) time.Duration {
	t.Helper()
	lock := other.Begin()
	require.NoError(t, lock.Error)
	require.NoError(t, lock.Exec(`LOCK TABLE it_usage_receipts IN ACCESS EXCLUSIVE MODE`).Error)
	defer lock.Rollback()

	b := NewBatcher(store, nil, "test")
	b.SetLinger(time.Millisecond)
	b.Admit("acme", "k1")
	// Wait until the receipt insert is actually waiting on the lock.
	require.Eventually(t, func() bool {
		var waiting int
		_ = other.Raw(`SELECT count(*) FROM pg_stat_activity WHERE wait_event_type = 'Lock'
			AND query LIKE '%it_usage_receipts%'`).Scan(&waiting).Error
		return waiting > 0
	}, 10*time.Second, 10*time.Millisecond, "the receipt write never reached the lock")

	// The probe touches nothing the lock covers: all it needs is a live connection.
	ctx, cancel := context.WithTimeout(core.WithSystemContext(context.Background()), 2*time.Second)
	defer cancel()
	start := time.Now()
	var n int64
	err := live.DB(ctx).Raw(`SELECT 1`).Scan(&n).Error
	took := time.Since(start)
	if err != nil {
		took = 2 * time.Second
	}
	lock.Rollback()
	b.Flush(context.Background())
	return took
}

// TestAStalledReceiptWriteDoesNotHoldTheLivePool is the isolation the receipt pools exist for:
// a receipt insert stalled on a lock waits on its OWN connection, so a read on a one-connection
// live pool — the action path's connector or provider resolution — goes ahead at once. The
// negative control writes the same receipt through the live pool and shows the read starve.
func TestAStalledReceiptWriteDoesNotHoldTheLivePool(t *testing.T) {
	t.Run("receipt pools", func(t *testing.T) {
		live, other := liveArea(t)
		pools := NewPools(live)
		t.Cleanup(func() { require.NoError(t, pools.Close()) })
		took := stallAndProbe(t, live, other, StoreFunc(func(ctx context.Context, keys []string) error {
			db, err := pools.DB(ctx)
			if err != nil {
				return err
			}
			tenant, _ := core.TenantFromContext(ctx)
			return insertReceipts(db, tenant, keys)
		}))
		require.Less(t, took, 500*time.Millisecond, "the live pool waited behind a stalled receipt write")
		var written int64
		require.NoError(t, other.Raw(`SELECT count(*) FROM it_usage_receipts`).Scan(&written).Error)
		require.EqualValues(t, 1, written, "the receipt was written once the lock was released")
	})
	t.Run("negative control: the live pool", func(t *testing.T) {
		live, other := liveArea(t)
		took := stallAndProbe(t, live, other, StoreFunc(func(ctx context.Context, keys []string) error {
			tenant, _ := core.TenantFromContext(ctx)
			return insertReceipts(live.DB(ctx), tenant, keys)
		}))
		require.GreaterOrEqual(t, took, time.Second, "the control must show the starvation the pools prevent")
	})
}

// TestTheReceiptPoolKeepsTheErasureFence pins that the receipt pool refuses a fenced tenant's
// write exactly as the live pool does.
func TestTheReceiptPoolKeepsTheErasureFence(t *testing.T) {
	live, other := liveArea(t)
	pools := NewPools(live)
	t.Cleanup(func() { require.NoError(t, pools.Close()) })
	now := time.Now().UTC()
	require.NoError(t, other.Create(&rdb.PurgedTenant{Token: "erased", Epoch: now, PlantedAt: now}).Error)
	ctx := core.WithTenant(context.Background(), "erased")
	db, err := pools.DB(ctx)
	require.NoError(t, err)
	require.ErrorIs(t, insertReceipts(db, "erased", []string{"k"}), rdb.ErrTenantPurged)
}

func TestReadDailyPostgresUTCAndTenantIsolation(t *testing.T) {
	live, _ := liveArea(t)
	sys := core.WithSystemContext(t.Context())
	db := live.DB(sys)
	require.NoError(t, db.AutoMigrate(&dailyReceipt{}))
	// New York switches to daylight time at 07:00 UTC on March 10.
	midnight := time.Date(2024, 3, 10, 0, 0, 0, 0, time.UTC)
	first := midnight.AddDate(0, 0, -1)
	last := midnight.AddDate(0, 0, 1)
	for _, tenant := range []string{"acme", "beta"} {
		require.NoError(t, db.Create(&[]dailyReceipt{
			{tenant, first.Add(-time.Microsecond)},
			{tenant, first},
			{tenant, midnight.Add(-time.Microsecond)},
			{tenant, midnight},
			{tenant, midnight.Add(time.Microsecond)},
			{tenant, midnight.Add(7*time.Hour - time.Microsecond)},
			{tenant, midnight.Add(7 * time.Hour)},
			{tenant, last.AddDate(0, 0, 1)},
		}).Error)
	}

	// SET LOCAL and both reads share a single PostgreSQL session.
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		pinned := &rdb.RdbManager{Database: tx}
		for _, zone := range []string{"America/New_York", "Asia/Tokyo"} {
			require.NoError(t, tx.Exec("SELECT set_config('TimeZone', ?, true)", zone).Error)
			days, err := ReadDaily(sys, pinned, &dailyReceipt{}, "acme", first, last)
			require.NoError(t, err, zone)
			require.Equal(t, []UsageDay{
				{"acme", first, 2, "LOWER_BOUND"},
				{"acme", midnight, 4, "LOWER_BOUND"},
				{"acme", last, 0, "LOWER_BOUND"},
			}, days, zone)
		}
		return nil
	}))
}
