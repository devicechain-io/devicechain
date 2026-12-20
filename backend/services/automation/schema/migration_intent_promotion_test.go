// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestPromotionKeepsOldSelectStarShapes(t *testing.T) {
	db := migrated(t)
	require.NoError(t, NewIntentsSchema().Migrate(db))
	columns := func(table string) []string {
		t.Helper()
		rows, err := db.Table(table).Limit(0).Rows()
		require.NoError(t, err)
		defer rows.Close()
		names, err := rows.Columns()
		require.NoError(t, err)
		return names
	}
	intents, versions := columns("intents"), columns("intent_versions")
	require.NoError(t, NewIntentPromotionSchema().Migrate(db))
	require.Equal(t, intents, columns("intents"))
	require.Equal(t, versions, columns("intent_versions"))
}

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
	// A previous release writes neither draft nor published attribution.
	require.NoError(t, db.Exec(`INSERT INTO intents (id, tenant_id, token, name, owner, lifecycle, draft_digest)
		VALUES (20, 'acme', 'old', 'old', 'author', 'SHADOW', 'old-draft')`).Error)
	require.NoError(t, db.Exec(`INSERT INTO intent_versions
		(tenant_id, intent_id, version, spec, spec_digest, spec_schema, compiler_build,
		group_token, group_version, point_key, class, published_by)
		VALUES ('acme', 20, 1, '{}', 'old-draft', 1, 'build', 'group', 1, 'key', 'SCHEDULE', 'old-pod')`).Error)
	var n int64
	require.NoError(t, db.Model(&intentAuthorshipSnapshot{}).Where("intent_id = ?", 20).Count(&n).Error)
	require.Zero(t, n)
	// An old pod can edit away and back without reviving the original binding.
	require.NoError(t, db.Exec(`INSERT INTO intent_authorship (tenant_id, intent_id, version, draft_authors)
		VALUES ('acme', 20, 0, 'old-draft binding')`).Error)
	for _, digest := range []string{"another-old-draft", "old-draft"} {
		require.NoError(t, db.Exec(`UPDATE intents SET draft_digest = ? WHERE id = 20`, digest).Error)
	}
	var draft intentAuthorshipSnapshot
	require.NoError(t, db.Where("tenant_id = ? AND intent_id = ? AND version = 0", "acme", 20).Take(&draft).Error)
	require.False(t, draft.DraftAuthors.Valid)
	require.NoError(t, db.Model(&intentActuationPolicySnapshot{}).Where("tenant_id = ? AND enabled = ?", "acme", true).Count(&n).Error)
	require.EqualValues(t, 1, n)
	require.NoError(t, db.Model(&intentPromotionSnapshot{}).Where("tenant_id = ? AND digest = ?", "acme", "review").Count(&n).Error)
	require.EqualValues(t, 1, n)
}
