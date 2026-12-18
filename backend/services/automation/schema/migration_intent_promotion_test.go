// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestPromotionMigrationReplaysAndLeavesOldWritesUsable(t *testing.T) {
	db := migrated(t)
	require.NoError(t, db.Exec("INSERT INTO intent_runtime (intent_id, tenant_id) VALUES (10, 'acme')").Error)
	migration := NewIntentPromotionSchema()
	require.Equal(t, migration.ID, Migrations[len(Migrations)-1].ID)
	require.NoError(t, migration.Migrate(db))
	require.NoError(t, db.Create(&intentActuationPolicySnapshot{TenantId: "acme", Enabled: true,
		Generation: 1, ChangedAt: time.Now(), ChangedBy: "admin"}).Error)
	require.NoError(t, db.Create(&intentPromotionSnapshot{TenantId: "acme", Digest: "review", Evidence: "{}", Reviews: "[]"}).Error)
	require.NoError(t, migration.Migrate(db))
	require.NoError(t, db.Exec("UPDATE intent_runtime SET status = 'SATISFIED' WHERE intent_id = 10").Error)
	var n int64
	require.NoError(t, db.Model(&intentActuationPolicySnapshot{}).Where("tenant_id = ? AND enabled = ?", "acme", true).Count(&n).Error)
	require.EqualValues(t, 1, n)
	require.NoError(t, db.Model(&intentPromotionSnapshot{}).Where("tenant_id = ? AND digest = ?", "acme", "review").Count(&n).Error)
	require.EqualValues(t, 1, n)
}
