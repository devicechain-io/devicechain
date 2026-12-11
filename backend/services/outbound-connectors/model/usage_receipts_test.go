// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-outbound-connectors/schema"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestDispatchReceiptKeepsFirstDatabaseStampPerTenantAndKey(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{
		NowFunc: func() time.Time { return time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC) },
	})
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, rdb.RegisterTenantFence(db))
	require.NoError(t, db.AutoMigrate(&rdb.PurgedTenant{}))
	require.NoError(t, schema.NewUsageConnectorReceiptsMigration().Migrate(db))
	receipts := NewDispatchReceipts(&rdb.RdbManager{Database: db})
	first := core.WithTenant(context.Background(), "first")
	second := core.WithTenant(context.Background(), "second")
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
