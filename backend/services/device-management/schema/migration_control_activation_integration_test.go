// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package schema

import (
	"testing"
	"time"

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

func (v116ControlPolicy) TableName() string { return "control_admission_policies" }

// An old pod's policy read is a whole-row SELECT its pooled connection has already prepared, and
// a failed read stamps its journal rows SHADOW at revision 0 as though it had succeeded. The
// activation migration, run mid-roll, must leave that prepared statement valid: the warmed
// connection reads the same revision straight after it. Adding a column to the policy table
// instead fails this read with "cached plan must not change result type".
func TestControlActivationKeepsAWarmedOldPolicyReadOnPostgres(t *testing.T) {
	db := fleetExecutionV2Postgres(t)
	require.NoError(t, NewControlJournalSchema().Migrate(db))
	require.NoError(t, db.Exec(`ALTER TABLE control_admission_policies ADD COLUMN activation_epoch bigint
CONSTRAINT control_guard_shadow_only CHECK (activation_epoch IS NULL)`).Error)
	require.NoError(t, db.Exec(`INSERT INTO control_admission_policies (tenant_id, requested, effective, revision, synced_at)
VALUES ('acme', 'INHERIT', 'SHADOW', 7, now())`).Error)
	// One pooled connection, so the read before and after the migration share a statement cache,
	// as a pooled connection of an old pod does.
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	read := func() (v116ControlPolicy, error) {
		var policy v116ControlPolicy
		return policy, db.Where("tenant_id = ?", "acme").Take(&policy).Error
	}
	policy, err := read()
	require.NoError(t, err)
	require.EqualValues(t, 7, policy.Revision)
	require.NoError(t, NewControlActivationSchema().Migrate(db))
	policy, err = read()
	require.NoError(t, err, "the old pod's prepared policy read survives the migration")
	require.EqualValues(t, 7, policy.Revision)
	require.NoError(t, NewControlActivationSchema().Migrate(db), "the migration replays")
}
