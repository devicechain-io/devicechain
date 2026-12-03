// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-automation/schema"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb/partialupdatetest"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
)

// The guard between the reconciler migration's snapshot and the live models: nothing but this test
// notices a model that drifted from the DDL it reads and writes.
func TestReconcileModelsMatchTheMigration(t *testing.T) {
	migrated := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, schema.NewIntentsSchema().Migrate(migrated))
	require.NoError(t, schema.NewIntentReconcileSchema().Migrate(migrated))
	require.NoError(t, schema.NewIntentStatusEpochSchema().Migrate(migrated))
	require.NoError(t, schema.NewShadowStorageSchema().Migrate(migrated))
	live := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, live.AutoMigrate(ReconcileModels...))

	for _, table := range []string{"intent_runtime", "intent_plans"} {
		want := tableShape(t, migrated, table)
		require.NotEmpty(t, want, table)
		require.Equal(t, want, tableShape(t, live, table), table)
		for _, name := range indexNames(t, live, table) {
			require.Contains(t, indexNames(t, migrated, table), name, table)
		}
		require.Equal(t, checkOf(t, migrated, table), checkOf(t, live, table), table)
	}
	require.NotEmpty(t, checkOf(t, migrated, "intent_plans"), "the comparison must not be vacuous")
}

// Both tables are tenant-scoped and neither is audited: a runtime row rewritten every few seconds
// would drown the journal, and a plan is itself the record.
func TestReconcileModelsAreTenantScopedAndOutsideTheAuditJournal(t *testing.T) {
	db := partialupdatetest.NewSQLiteDB(t, ReconcileModels...)
	ctx := core.WithTenant(context.Background(), "acme")
	require.NoError(t, db.WithContext(ctx).Create(&IntentRuntime{IntentId: 1}).Error)
	require.NoError(t, db.WithContext(ctx).Create(&IntentPlan{IntentId: 1, Version: 1, Epoch: 1, ClaimGen: 1, Mode: "SHADOW",
		EvaluatedAt: time.Now(), InputsDigest: "d", ObservationDigest: "o", CompilerBuild: "b", Counts: "{}"}).Error)
	var n int64
	require.NoError(t, db.Raw(`SELECT count(*) FROM audit_events WHERE table_name LIKE '%intent_runtime' OR table_name LIKE '%intent_plans'`).Scan(&n).Error)
	require.Zero(t, n)

	var rt []IntentRuntime
	require.Error(t, db.Find(&rt).Error, "fail closed: no tenant in the context")
	require.NoError(t, db.WithContext(core.WithTenant(context.Background(), "globex")).Find(&rt).Error)
	require.Empty(t, rt)
	var rows []IntentRuntime
	require.NoError(t, db.WithContext(ctx).Find(&rows).Error)
	require.Equal(t, "acme", rows[0].TenantId, "the tenant is stamped from the context")
}
