// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Exercise the migration itself, independent of the provider's admission and
// replay checks. Every insert has a distinct directory ID and request ID.
func TestPlacementLocalUniqueness(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
	for _, m := range Migrations {
		if m.ID == "20270701000001" {
			require.NoError(t, m.Migrate(db))
		}
	}

	const insert = `INSERT INTO provider_placements
		(id, request_id, project_id, cluster_id, enrollment_uid, instance_uid, instance_name,
		 token, pending, https, mqtt, registered_at, registered_by, retired_at, retired_by)
		VALUES (?, ?, ?, 'cluster', 'enrollment', 'instance', 'test',
		 'local', ?, '', '', CURRENT_TIMESTAMP, '{}', ?, ?) ON CONFLICT DO NOTHING`
	require.NoError(t, db.Exec(insert, "retired", "request-1", "a", false, "2027-01-01", "{}").Error)
	pending := db.Exec(insert, "pending", "request-2", "a", true, nil, nil)
	require.NoError(t, pending.Error)
	require.EqualValues(t, 1, pending.RowsAffected, "retirement must release the token")
	other := db.Exec(insert, "active", "request-3", "b", false, nil, nil)
	require.NoError(t, other.Error)
	require.Zero(t, other.RowsAffected, "a pending reservation must exclude even another project")
}
