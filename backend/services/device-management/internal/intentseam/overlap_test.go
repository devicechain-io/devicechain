// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package intentseam_test

import (
	"testing"

	"github.com/devicechain-io/dc-device-management/internal/intentseam"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func frozenOverlapTargets(t *testing.T, db *gorm.DB, tenant string, firstID int, left, right string) (intentseam.Target, intentseam.Target) {
	t.Helper()
	for _, ddl := range []string{
		`CREATE TABLE IF NOT EXISTS entity_groups (id INTEGER PRIMARY KEY, tenant_id TEXT, token TEXT,
member_type TEXT, membership_mode TEXT, deleted_at TEXT)`,
		`CREATE TABLE IF NOT EXISTS entity_group_versions (id INTEGER PRIMARY KEY, tenant_id TEXT,
entity_group_id INTEGER, version INTEGER, selector TEXT, member_type TEXT, deleted_at TEXT)`,
	} {
		require.NoError(t, db.Exec(ddl).Error)
	}
	for i, selector := range []string{left, right} {
		token := []string{"left", "right"}[i]
		require.NoError(t, db.Exec(`INSERT INTO entity_groups VALUES (?, ?, ?, 'device', 'dynamic', NULL)`,
			firstID+i, tenant, token).Error)
		require.NoError(t, db.Exec(`INSERT INTO entity_group_versions VALUES (?, ?, ?, 1, ?, 'device', NULL)`,
			firstID+i, tenant, firstID+i, selector).Error)
	}
	return intentseam.Target{GroupToken: "left", Version: 1}, intentseam.Target{GroupToken: "right", Version: 1}
}

// Execute the production SQL on a small portable relational fixture. The PostgreSQL
// integration suite separately exercises the transaction budgets and query plans.
func TestOverlapCountsBothDesiredTargetsWithinTenant(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	for _, ddl := range []string{
		`CREATE TABLE devices (id INTEGER PRIMARY KEY, tenant_id TEXT, deleted_at TEXT)`,
		`CREATE TABLE entity_attributes (id INTEGER PRIMARY KEY, tenant_id TEXT, deleted_at TEXT,
entity_type TEXT, entity_id INTEGER, scope TEXT, attr_key TEXT, value_type TEXT, value TEXT)`,
	} {
		require.NoError(t, db.Exec(ddl).Error)
	}
	// A has five members, B four, their intersection three. A deleted member
	// and the other tenant's matching device must not inflate that answer.
	for id := 1; id <= 8; id++ {
		tenant := "a"
		var deleted any
		if id == 7 {
			deleted = "2026-12-01"
		}
		if id == 8 {
			tenant = "b"
		}
		require.NoError(t, db.Exec(`INSERT INTO devices VALUES (?, ?, ?)`, id, tenant, deleted).Error)
		for _, key := range []string{"left", "right"} {
			if (key == "left" && id <= 5) || (key == "right" && id >= 3) || id >= 7 {
				require.NoError(t, db.Exec(`INSERT INTO entity_attributes
(tenant_id, entity_type, entity_id, scope, attr_key, value_type, value)
VALUES (?, 'device', ?, 'SHARED', ?, 'STRING', 'yes')`, tenant, id, key).Error)
			}
		}
	}
	for i, tenant := range []string{"a", "b", "empty"} {
		a, b := frozenOverlapTargets(t, db, tenant, 2*i+1, `attr["left"] == "yes"`, `attr["right"] == "yes"`)
		row, err := intentseam.IntersectOnSnapshot(db, tenant, a, b)
		require.NoError(t, err)
		require.False(t, row.Rejected)
		want := map[string]int64{"a": 3, "b": 1, "empty": 0}[tenant]
		require.Equal(t, want, row.OverlapCount, "tenant %s", tenant)
		require.Equal(t, want > 0, row.Intersects)
		require.False(t, row.OverlapCountCapped)
	}
	// Frozen versions of one group are separate targets, even with the same token.
	require.NoError(t, db.Exec(`INSERT INTO entity_group_versions VALUES
(7, 'a', 1, 2, 'attr["right"] == "yes"', 'device', NULL)`).Error)
	row, err := intentseam.IntersectOnSnapshot(db, "a", intentseam.Target{GroupToken: "left", Version: 1}, intentseam.Target{GroupToken: "left", Version: 2})
	require.NoError(t, err)
	require.Equal(t, int64(3), row.OverlapCount)
	// A group visible only to another tenant is refused, never counted.
	require.NoError(t, db.Exec(`UPDATE entity_groups SET token = 'only-in-b' WHERE tenant_id = 'b' AND token = 'right'`).Error)
	row, err = intentseam.IntersectOnSnapshot(db, "a", intentseam.Target{GroupToken: "left", Version: 1}, intentseam.Target{GroupToken: "only-in-b", Version: 1})
	require.NoError(t, err)
	require.True(t, row.Rejected)
	require.Equal(t, intentseam.CodeGroupNotFound, row.Code)
}

func TestOverlapCountStopsAtDocumentedMaximum(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, db.Exec(`CREATE TABLE devices (id INTEGER PRIMARY KEY, tenant_id TEXT, deleted_at TEXT)`).Error)
	require.NoError(t, db.Exec(`CREATE TABLE entity_attributes (id INTEGER PRIMARY KEY, tenant_id TEXT, deleted_at TEXT,
entity_type TEXT, entity_id INTEGER, scope TEXT, attr_key TEXT, value_type TEXT, value TEXT)`).Error)
	// One more than the published cap: dropping LIMIT must change the answer.
	require.NoError(t, db.Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < 1001)
INSERT INTO devices SELECT i, 'a', NULL FROM n`).Error)
	require.NoError(t, db.Exec(`INSERT INTO devices VALUES (2000, 'b', NULL)`).Error)
	a, b := frozenOverlapTargets(t, db, "a", 1, `!("excluded" in attr)`, `!("excluded" in attr)`)
	for _, n := range []int64{1001, 1000, 999} {
		row, err := intentseam.IntersectOnSnapshot(db, "a", a, b)
		require.NoError(t, err)
		require.False(t, row.Rejected)
		require.Equal(t, min(n, 1000), row.OverlapCount)
		require.True(t, row.Intersects)
		require.Equal(t, n >= 1000, row.OverlapCountCapped, "the cap is a lower bound even at exactly 1000")
		require.NoError(t, db.Exec(`DELETE FROM devices WHERE id = ?`, n).Error)
	}
}
