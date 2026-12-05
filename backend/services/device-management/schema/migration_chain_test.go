// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/devicechain-io/dc-microservice/rdb/migrationreg"
)

// The chain this area runs starts with its frozen legacy prefix, byte-for-byte: the same IDs in
// the same order as testdata/frozen-migration-ids.txt, which was captured from the hand-written
// list the prefix replaced. That is what lets an existing database see exactly the pending
// sequence it saw before migrations registered themselves; anything registered since can only
// follow it. The file is never edited: a new migration registers itself instead.
func TestMigrationChainStartsWithItsFrozenPrefix(t *testing.T) {
	frozen, err := os.ReadFile("testdata/frozen-migration-ids.txt")
	require.NoError(t, err)
	require.NoError(t, MigrationChain.CheckFrozen(frozen, Migrations))
}

func TestControlMigrationsFollowLandedChain(t *testing.T) {
	// x509 certificate retirement is the latest migration main landed below
	// these control migrations.
	const landedID = "20270116000000"
	ids := strings.Split(migrationreg.IDs(Migrations), "\n")
	controlIDs := []string{
		NewControlJournalSchema().ID,
		NewControlJournalRetentionSchema().ID,
		NewControlFloorSchema().ID,
		NewControlGuardSchema().ID,
	}
	previous := slices.Index(ids, landedID)
	for _, id := range controlIDs {
		require.Greater(t, id, landedID)
		index := slices.Index(ids, id)
		require.Greater(t, index, previous, "migration %s must be registered in control migration order", id)
		previous = index
	}
}

func TestBoundedProbeIndexesAreInTheMigrationChain(t *testing.T) {
	id := NewBoundedProbeIndexesSchema().ID
	require.Condition(t, func() bool {
		for _, migration := range Migrations {
			if migration.ID == id {
				return true
			}
		}
		return false
	}, "the device-management chain must build the probe indexes on upgrade")
}

func TestBoundedProbeIndexKeysAndPredicates(t *testing.T) {
	definitions := map[string]string{}
	for _, index := range boundedProbeIndexes() {
		definitions[index.name] = index.definition
		// A line index keyed by the tenant alone is a trap: under the default random_page_cost
		// an operation's line reads walk it and filter every one of the tenant's planned lines.
		if index.table == (fleetProbeIndexSnapshot{}).TableName() {
			require.True(t, strings.HasPrefix(index.definition, "(tenant_id, operation_id, "), index.name)
		}
	}
	require.Len(t, definitions, 4)
	for index, predicate := range map[string]string{
		"ix_entity_attributes_device_orphan_probe":           "deleted_at IS NULL",
		"ix_entity_attributes_device_orphan_tombstone_probe": "deleted_at IS NOT NULL",
	} {
		require.Equal(t, `(tenant_id, entity_id) WHERE entity_type COLLATE "C" = 'device' AND `+predicate, definitions[index], index)
	}
	require.Equal(t, `(tenant_id, operation_id, ordinal) INCLUDE (id) WHERE posting = 'PLANNED' AND next_attempt_at IS NULL`,
		definitions["ix_fleet_operation_lines_due_first"])
	require.Equal(t, `(tenant_id, operation_id, next_attempt_at) INCLUDE (id, ordinal) WHERE posting = 'PLANNED' AND next_attempt_at IS NOT NULL`,
		definitions["ix_fleet_operation_lines_due_retry"])
}

func TestAttributeDeletedEntityIndexReplayUsesIdempotentDDL(t *testing.T) {
	db, err := gorm.Open(postgres.New(postgres.Config{DSN: "host=localhost"}), &gorm.Config{
		DryRun: true, DisableAutomaticPing: true,
	})
	require.NoError(t, err)
	var statements []string
	require.NoError(t, db.Callback().Raw().After("gorm:raw").Register("test:record_replayed_index", func(tx *gorm.DB) {
		statements = append(statements, tx.Statement.SQL.String())
	}))
	for range 2 {
		require.NoError(t, NewAttributeDeletedEntityIndexSchema().Migrate(db))
	}
	require.Len(t, statements, 2)
	for _, statement := range statements {
		require.Contains(t, statement, "CREATE INDEX IF NOT EXISTS ix_entity_attributes_deleted_entity")
	}
}
