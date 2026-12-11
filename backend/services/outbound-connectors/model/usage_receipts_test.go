// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/usagereceipt"
	"github.com/devicechain-io/dc-outbound-connectors/schema"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func receiptArea(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{
		NowFunc: func() time.Time { return time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC) },
	})
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	conn.SetMaxOpenConns(1)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, rdb.RegisterTenantFence(db))
	require.NoError(t, db.AutoMigrate(&rdb.PurgedTenant{}))
	require.NoError(t, schema.NewUsageConnectorReceiptsMigration().Migrate(db))
	return db
}

func TestDispatchReceiptKeepsFirstDatabaseStampPerTenantAndKey(t *testing.T) {
	db := receiptArea(t)
	receipts := NewDispatchReceipts(&rdb.RdbManager{Database: db})
	admitted := time.Now()
	first := usagereceipt.WithAdmittedAt(core.WithTenant(context.Background(), "first"), admitted)
	second := usagereceipt.WithAdmittedAt(core.WithTenant(context.Background(), "second"), admitted)
	systemDB := db.WithContext(core.WithSystemContext(context.Background()))
	require.NoError(t, receipts.WriteReceipts(first, []string{"logical-key"}))
	require.NoError(t, receipts.WriteReceipts(second, []string{"logical-key", "logical-key"}))

	var currentRows int
	require.NoError(t, systemDB.Raw("SELECT count(*) FROM tenant_usage_connector_receipts WHERE date(admitted_at) = CURRENT_DATE").
		Scan(&currentRows).Error)
	require.Equal(t, 2, currentRows, "one receipt per tenant with the database's UTC date")

	// A retry on a later day keeps the first day even when the earlier receipt
	// has the same logical key as another tenant's receipt.
	require.NoError(t, systemDB.Exec("UPDATE tenant_usage_connector_receipts SET admitted_at = '2001-01-01' WHERE tenant_id = ?", "first").Error)
	require.NoError(t, schema.NewUsageConnectorReceiptsMigration().Migrate(systemDB))
	require.NoError(t, receipts.WriteReceipts(first, []string{"logical-key"}))
	var day string
	require.NoError(t, systemDB.Raw("SELECT date(admitted_at) FROM tenant_usage_connector_receipts WHERE tenant_id = ?", "first").
		Scan(&day).Error)
	require.Equal(t, "2001-01-01", day, "replay and retries preserve the original admission day")
}

// TestADispatchReceiptDelayedPastAnErasureIsNotWritten admits a dispatch receipt, lets an
// erasure of its tenant run to completion (the fence lifted, the token released), and only then
// lets the batch write. The ordinary fence no longer stands, so the write must be refused by
// the receipt's admission instant: nothing is written for the token, and the loss is counted
// as tenant_purged.
func TestADispatchReceiptDelayedPastAnErasureIsNotWritten(t *testing.T) {
	db := receiptArea(t)
	systemDB := db.WithContext(core.WithSystemContext(context.Background()))
	lost := map[string]int{}
	var mu sync.Mutex
	batcher := usagereceipt.NewBatcher(NewDispatchReceipts(&rdb.RdbManager{Database: db}),
		func(reason string, n int) { mu.Lock(); lost[reason] += n; mu.Unlock() }, "connector dispatch")
	batcher.SetLinger(time.Hour) // the batch waits until Flush, after the erasure

	batcher.Admit("acme", "dispatch-before-erasure")
	epoch := time.Now()
	completed := epoch.Add(time.Millisecond)
	require.NoError(t, systemDB.Create(&rdb.PurgedTenant{Token: "acme", Epoch: epoch, PlantedAt: epoch,
		CompletedAt: &completed}).Error)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	batcher.Flush(ctx)
	var rows int64
	require.NoError(t, systemDB.Raw("SELECT count(*) FROM tenant_usage_connector_receipts WHERE tenant_id = ?", "acme").
		Scan(&rows).Error)
	require.Zero(t, rows, "a receipt admitted before the erasure was written after it")
	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, map[string]int{usagereceipt.LostTenantPurged: 1}, lost)
}
