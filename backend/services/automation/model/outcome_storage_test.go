// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-automation/schema"
	"github.com/devicechain-io/dc-microservice/rdb/partialupdatetest"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
)

func TestOutcomeModelsMatchAndRequireTenant(t *testing.T) {
	migrated := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, schema.NewOutcomesSchema().Migrate(migrated))
	live := sqlitetest.OpenMemory(t, nil)
	db := partialupdatetest.NewSQLiteDB(t, &outcomeRuntime{}, &OutcomeVersion{}, &OutcomeDecision{}, &OutcomeApproval{})
	for table, row := range map[string]any{
		"outcome_runtime":   &outcomeRuntime{},
		"outcome_versions":  &OutcomeVersion{Token: "room"},
		"outcome_decisions": &OutcomeDecision{Token: "room"},
		"outcome_approvals": &OutcomeApproval{},
	} {
		require.NoError(t, live.AutoMigrate(row))
		require.NotEmpty(t, tableShape(t, migrated, table))
		require.Equal(t, tableShape(t, migrated, table), tableShape(t, live, table))
		require.Error(t, db.Find(row).Error)
		require.NoError(t, db.WithContext(tenantCtx(tenantA)).Create(row).Error)
		var count int64
		require.NoError(t, db.WithContext(tenantCtx(tenantB)).Model(row).Count(&count).Error)
		require.Zero(t, count)
		require.NoError(t, db.WithContext(tenantCtx(tenantA)).Model(row).Count(&count).Error)
		require.EqualValues(t, 1, count)
	}
}

func TestOutcomePruneKeepsApprovalEvidence(t *testing.T) {
	outcomeRetention(t, sqliteStorage(t))
}

func outcomeRetention(t *testing.T, st storage) {
	api := st.api(newStoreSeam())
	now := time.Now().UTC()
	for _, tenant := range []string{tenantA, tenantB} {
		for i, digest := range []string{"pinned", "expired", "excess", "recent"} {
			at := now.Add(-time.Duration(3-i) * time.Minute)
			if i < 2 {
				at = at.Add(-JournalRetention)
			}
			require.NoError(t, st.raw(`INSERT INTO outcome_decisions
				(tenant_id, digest, token, version, evaluated_at, evidence, action, reason)
				VALUES (?, ?, 'room', 1, ?, '{}', 'HOLD', '')`, tenant, digest, at))
		}
	}
	require.NoError(t, st.raw(`INSERT INTO outcome_approvals
		(tenant_id, digest, decision_digest, evidence, reviews) VALUES (?, 'review', 'pinned', '{}', '[]')`, tenantA))
	read := func(tenant string) []string {
		var digests []string
		require.NoError(t, api.RDB.DB(tenantCtx(tenant)).Model(&OutcomeDecision{}).
			Where("tenant_id = ?", tenant).Order("evaluated_at").Pluck("digest", &digests).Error)
		return digests
	}
	// Age alone, then count alone. The same digest across tenants must not
	// make either the pin or the removal cross the tenant boundary.
	p := Pruner{API: api, Limits: PruneLimits{Keep: 4, Batch: 1}}
	require.NoError(t, p.Pass(t.Context()))
	require.Equal(t, []string{"pinned", "excess", "recent"}, read(tenantA))
	require.Equal(t, []string{"expired", "excess", "recent"}, read(tenantB))
	p.Limits.Keep = 1
	require.NoError(t, p.Pass(t.Context()))
	require.Equal(t, []string{"pinned", "recent"}, read(tenantA))
	require.Equal(t, []string{"excess", "recent"}, read(tenantB))
	require.NoError(t, st.raw("UPDATE outcome_approvals SET revoked_at = ? WHERE tenant_id = ?", now, tenantA))
	require.NoError(t, p.Pass(t.Context()))
	require.Equal(t, []string{"recent"}, read(tenantA))
	require.Equal(t, []string{"recent"}, read(tenantB))
}
