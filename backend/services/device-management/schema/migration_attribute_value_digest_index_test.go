// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"errors"
	"slices"
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Exercise the production Postgres branch without connecting to a server.
// Only Name changes; DryRun records the frozen DDL without executing it.
type digestPostgresDialect struct{ gorm.Dialector }

func (digestPostgresDialect) Name() string { return "postgres" }

func TestAttributeValueDigestMigrationExpandAndReplay(t *testing.T) {
	migration := NewAttributeValueDigestIndexSchema()
	index := slices.IndexFunc(Migrations, func(m *gormigrate.Migration) bool { return m.ID == migration.ID })
	snapshotID := NewFleetTargetSnapshotsSchema().ID
	snapshots := slices.IndexFunc(Migrations, func(m *gormigrate.Migration) bool { return m.ID == snapshotID })
	require.GreaterOrEqual(t, snapshots, 0, "fleet target snapshots must be registered")
	require.Greater(t, index, snapshots, "the digest migration follows fleet target snapshots")
	require.Greater(t, migration.ID, "20270104120000")
	want := []string{
		`CREATE INDEX IF NOT EXISTS ix_entity_attributes_facet_digest ON "device-management".entity_attributes (tenant_id, entity_type, scope, attr_key, (md5(value)::uuid), entity_id) WHERE deleted_at IS NULL;`,
		`CREATE STATISTICS IF NOT EXISTS "device-management".st_entity_attributes_value_digest (dependencies) ON value, (md5(value)::uuid) FROM "device-management".entity_attributes;`,
		`ANALYZE "device-management".entity_attributes;`,
	}
	db := sqlitetest.OpenMemory(t, nil).Session(&gorm.Session{DryRun: true})
	var got []string
	var failAt int
	planted := errors.New("interrupted DDL")
	require.NoError(t, db.Callback().Raw().After("gorm:raw").Register("capture_digest_ddl", func(tx *gorm.DB) {
		got = append(got, tx.Statement.SQL.String())
		if failAt > 0 && len(got) == failAt {
			tx.AddError(planted)
		}
	}))
	require.NoError(t, migration.Migrate(db))
	require.Empty(t, got, "sqlite must not receive Postgres DDL")
	db.Dialector = digestPostgresDialect{db.Dialector}
	for range 2 {
		got = nil
		require.NoError(t, migration.Migrate(db))
		require.Equal(t, want, got, "expand only: no raw-value index or drop, with dependencies populated immediately")
	}
	for stop := 1; stop <= len(want); stop++ {
		got, failAt = nil, stop
		require.ErrorIs(t, migration.Migrate(db), planted)
		require.Equal(t, want[:stop], got, "propagate each DDL failure")
		got, failAt = nil, 0
		require.NoError(t, migration.Migrate(db))
		require.Equal(t, want, got, "restart every replay-safe statement after interruption")
	}
	got = nil
	require.Error(t, migration.Rollback(db), "rolling pods still need the access paths")
	require.Empty(t, got, "rollback drops nothing")
}
