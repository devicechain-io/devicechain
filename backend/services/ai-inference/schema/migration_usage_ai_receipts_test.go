// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUsageAIReceiptsMigrationPreservesReceiptsOnReplay(t *testing.T) {
	db := newMigratedDB(t)
	// Insert through literal SQL: the shipped chain must create the table, and replay must
	// keep its rows without relying on the runtime model's shape.
	require.NoError(t, db.Exec(`INSERT INTO tenant_usage_ai_receipts (tenant_id, receipt_id, admitted_at)
		VALUES ('acme', 'r-1', '2001-01-01 00:00:00')`).Error)
	require.NoError(t, NewUsageAIReceiptsMigration().Migrate(db))
	var day string
	result := db.Raw("SELECT date(admitted_at) FROM tenant_usage_ai_receipts WHERE tenant_id = ? AND receipt_id = ?",
		"acme", "r-1").Scan(&day)
	require.NoError(t, result.Error)
	require.EqualValues(t, 1, result.RowsAffected)
	require.Equal(t, "2001-01-01", day)
	require.Error(t, NewUsageAIReceiptsMigration().Rollback(db), "receipts are never rolled back")
}
