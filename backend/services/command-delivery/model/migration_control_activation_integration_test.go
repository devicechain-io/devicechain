// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

// v116ControlPolicy is the previous release's policy projection, read whole-row by its journal.
type v116ControlPolicy struct {
	TenantId  string `gorm:"primaryKey;size:128"`
	Requested string
	Effective string
	Revision  int64
	SyncedAt  time.Time
}

func (v116ControlPolicy) TableName() string { return `"command-delivery".control_admission_policies` }

// An old pod's policy read is a whole-row SELECT its pooled connection has already prepared, and
// a failed read stamps its journal rows SHADOW at revision 0 as though it had succeeded. The
// activation migration, run mid-roll, must leave that prepared statement valid: the warmed
// connection reads the same revision straight after it. Adding a column to the policy table
// instead fails this read with "cached plan must not change result type".
func TestControlActivationKeepsAWarmedOldPolicyReadOnPostgres(t *testing.T) {
	api := newPostgresApiOn(t, "dccontrolactivationroll")
	db := api.RDB.DB(core.WithSystemContext(context.Background()))
	// Back to the previous release's surface, so the migration runs while the old read is warm.
	require.NoError(t, db.Exec(`DROP TABLE IF EXISTS "command-delivery".control_activation_stages`).Error)
	require.NoError(t, db.Exec(`INSERT INTO "command-delivery".control_admission_policies
(tenant_id, requested, effective, revision, synced_at) VALUES ('roll', 'INHERIT', 'SHADOW', 7, now())
ON CONFLICT (tenant_id) DO UPDATE SET revision = 7, synced_at = now()`).Error)
	// One pooled connection, so the read before and after the migration share a statement cache,
	// as a pooled connection of an old pod does.
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	read := func() (v116ControlPolicy, error) {
		var policy v116ControlPolicy
		return policy, db.Where("tenant_id = ?", "roll").Take(&policy).Error
	}
	policy, err := read()
	require.NoError(t, err)
	require.EqualValues(t, 7, policy.Revision)
	require.NoError(t, NewControlActivationSchema().Migrate(db))
	policy, err = read()
	require.NoError(t, err, "the old pod's prepared policy read survives the migration")
	require.EqualValues(t, 7, policy.Revision)
	var columns []string
	require.NoError(t, db.Raw(`SELECT attname FROM pg_catalog.pg_attribute
WHERE attrelid = '"command-delivery".control_admission_policies'::regclass AND attnum > 0 AND NOT attisdropped
ORDER BY attnum`).Scan(&columns).Error)
	require.Equal(t, []string{"tenant_id", "requested", "effective", "revision", "synced_at", "activation_epoch"}, columns,
		"the whole chain leaves the policy table in the previous release's shape")
	var stages int64
	require.NoError(t, db.Raw(`SELECT count(*) FROM pg_catalog.pg_tables
WHERE schemaname = 'command-delivery' AND tablename = 'control_activation_stages'`).Scan(&stages).Error)
	require.EqualValues(t, 1, stages)
}
