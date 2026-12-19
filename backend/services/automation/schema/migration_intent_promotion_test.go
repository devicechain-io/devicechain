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
	require.NoError(t, NewIntentsSchema().Migrate(db))
	require.NoError(t, db.Exec("INSERT INTO intent_runtime (intent_id, tenant_id) VALUES (10, 'acme')").Error)
	migration := NewIntentPromotionSchema()
	require.Equal(t, migration.ID, Migrations[len(Migrations)-1].ID)
	require.NoError(t, migration.Migrate(db))
	require.NoError(t, db.Create(&intentActuationPolicySnapshot{TenantId: "acme", Enabled: true,
		Generation: 1, ChangedAt: time.Now(), ChangedBy: "admin"}).Error)
	require.NoError(t, db.Create(&intentPromotionSnapshot{TenantId: "acme", Digest: "review", Evidence: "{}", Reviews: "[]"}).Error)
	require.NoError(t, migration.Migrate(db))
	require.NoError(t, db.Exec("UPDATE intent_runtime SET status = 'SATISFIED' WHERE intent_id = 10").Error)
	// A previous release's column lists omit both new nullable columns.
	require.NoError(t, db.Exec(`INSERT INTO intents (id, tenant_id, token, name, owner, lifecycle, draft_digest)
		VALUES (20, 'acme', 'old', 'old', 'author', 'SHADOW', 'old-draft')`).Error)
	require.NoError(t, db.Exec(`UPDATE intents SET draft_digest = 'another-old-draft' WHERE id = 20`).Error)
	require.NoError(t, db.Exec(`INSERT INTO intent_versions
		(tenant_id, intent_id, version, spec, spec_digest, spec_schema, compiler_build,
		group_token, group_version, point_key, class, published_by)
		VALUES ('acme', 20, 1, '{}', 'another-old-draft', 1, 'build', 'group', 1, 'key', 'SCHEDULE', 'old-pod')`).Error)
	var n int64
	require.NoError(t, db.Raw("SELECT count(*) FROM intents WHERE id = 20 AND draft_authors IS NULL").Scan(&n).Error)
	require.EqualValues(t, 1, n)
	require.NoError(t, db.Raw("SELECT count(*) FROM intent_versions WHERE intent_id = 20 AND authors IS NULL").Scan(&n).Error)
	require.EqualValues(t, 1, n)
	require.NoError(t, db.Model(&intentActuationPolicySnapshot{}).Where("tenant_id = ? AND enabled = ?", "acme", true).Count(&n).Error)
	require.EqualValues(t, 1, n)
	require.NoError(t, db.Model(&intentPromotionSnapshot{}).Where("tenant_id = ? AND digest = ?", "acme", "review").Count(&n).Error)
	require.EqualValues(t, 1, n)
}
