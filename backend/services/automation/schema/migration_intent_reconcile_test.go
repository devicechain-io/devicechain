// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

var reconcileTables = []string{"intent_runtime", "intent_plans"}

func migrated(t *testing.T) *gorm.DB {
	t.Helper()
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, NewIntentReconcileSchema().Migrate(db))
	return db
}

const insertPlan = `INSERT INTO intent_plans (tenant_id, intent_id, version, epoch, claim_gen, mode, evaluated_at,
 inputs_digest, observation_digest, compiler_build, counts) VALUES ('acme', %d, 1, 1, %d, '%s', CURRENT_TIMESTAMP, 'd', 'o', 'b', '{}')`

func TestTheReconcileMigrationCreatesItsTablesAndReplays(t *testing.T) {
	db := migrated(t)
	m := NewIntentReconcileSchema()
	for _, table := range reconcileTables {
		require.True(t, db.Migrator().HasTable(table), table)
	}
	for _, ix := range intentReconcileIndexes {
		require.True(t, indexExists(t, db, ix.Name), ix.Name)
	}
	require.NoError(t, db.Exec(`INSERT INTO intent_runtime (intent_id, tenant_id) VALUES (1, 'acme')`).Error)
	for range 2 {
		require.NoError(t, m.Migrate(db))
	}
	var n int64
	require.NoError(t, db.Raw(`SELECT count(*) FROM intent_runtime`).Scan(&n).Error)
	require.Equal(t, int64(1), n, "a replay over a populated database loses nothing")
}

// Migrations run without a transaction and replay from the top, so a failure after any statement
// must leave a state the replay completes.
func TestTheReconcileMigrationRecoversFromEveryPartialFailure(t *testing.T) {
	for _, ix := range intentReconcileIndexes {
		t.Run(ix.Name, func(t *testing.T) {
			db := migrated(t)
			require.NoError(t, db.Exec(fmt.Sprintf(`DROP INDEX "%s"`, ix.Name)).Error)
			require.NoError(t, NewIntentReconcileSchema().Migrate(db))
			require.True(t, indexExists(t, db, ix.Name))
		})
	}
	for _, table := range reconcileTables {
		t.Run("missing "+table, func(t *testing.T) {
			db := migrated(t)
			require.NoError(t, db.Exec(`DROP TABLE "`+table+`"`).Error)
			require.NoError(t, NewIntentReconcileSchema().Migrate(db))
			require.True(t, db.Migrator().HasTable(table))
			for _, ix := range intentReconcileIndexes {
				require.True(t, indexExists(t, db, ix.Name), ix.Name)
			}
		})
	}
}

// One evaluation, at most one plan row; the same intent may record again at another claim, and a
// different intent at the same claim number.
func TestAPlanIsUniquePerEvaluation(t *testing.T) {
	db := migrated(t)
	require.NoError(t, db.Exec(fmt.Sprintf(insertPlan, 1, 1, "SHADOW")).Error)
	require.Error(t, db.Exec(fmt.Sprintf(insertPlan, 1, 1, "SHADOW")).Error, "the same (intent, claim_gen) twice")
	require.NoError(t, db.Exec(fmt.Sprintf(insertPlan, 1, 2, "SHADOW")).Error)
	require.NoError(t, db.Exec(fmt.Sprintf(insertPlan, 2, 1, "SHADOW")).Error)
}

func TestThePlanModeCheckHoldsTheVocabulary(t *testing.T) {
	db := migrated(t)
	require.NoError(t, db.Exec(fmt.Sprintf(insertPlan, 1, 1, "SHADOW")).Error)
	require.NoError(t, db.Exec(fmt.Sprintf(insertPlan, 1, 2, "ACTIVE")).Error)
	require.Error(t, db.Exec(fmt.Sprintf(insertPlan, 1, 3, "DRY")).Error)
}

// The runtime row's column for a status code is exactly as wide as the longest code a status can
// carry: the rejection prefix plus the longest code a refusal may have. There is no slack, so a
// longer prefix has to widen the column in a migration of its own.
func TestTheStatusCodeColumnFitsTheLongestCode(t *testing.T) {
	const longest = len(intent.StatusTargetRejectedPrefix) + 48
	require.Equal(t, 64, longest)
	f, ok := reflect.TypeOf(intentRuntimeSnapshot{}).FieldByName("StatusCode")
	require.True(t, ok)
	require.Contains(t, f.Tag.Get("gorm"), fmt.Sprintf("size:%d", longest))
}

// A runtime row records no plan and a plan is not unique per intent: the nullable counters read as
// unknown, never zero.
func TestTheNullableEvidenceColumnsDefaultToUnknown(t *testing.T) {
	db := migrated(t)
	require.NoError(t, db.Exec(fmt.Sprintf(insertPlan, 1, 1, "SHADOW")).Error)
	var row struct {
		JoinedCount, LeftCount, BacklogReconciles *int32
		BulkChangeReady                           *bool
		CeilingExceeded                           bool
		TargetRejectedCode                        string
	}
	require.NoError(t, db.Raw(`SELECT joined_count, left_count, backlog_reconciles, bulk_change_ready, ceiling_exceeded, target_rejected_code FROM intent_plans`).Scan(&row).Error)
	require.Nil(t, row.JoinedCount)
	require.Nil(t, row.LeftCount)
	require.Nil(t, row.BacklogReconciles)
	require.Nil(t, row.BulkChangeReady)
	require.False(t, row.CeilingExceeded)
	require.Equal(t, "", row.TargetRejectedCode)
}
