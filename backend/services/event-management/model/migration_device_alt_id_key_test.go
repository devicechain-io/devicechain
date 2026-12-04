// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// TestDeviceAltIdKeySnapshot pins the migration's own snapshot by value and its place in the
// chain: appended last, after the per-device index.
func TestDeviceAltIdKeySnapshot(t *testing.T) {
	assert.Equal(t, deviceAltIdKeySnapshot{
		table:    "events",
		name:     "idx_events_tenant_device_alt_id",
		columns:  "tenant_id, device_token, alt_id, occurred_time",
		where:    "alt_id IS NOT NULL",
		replaces: "idx_events_tenant_alt_id",
	}, deviceAltIdKey)

	m := NewDeviceAltIdKeySchema()
	assert.Equal(t, "20261010000000", m.ID)
	assert.Greater(t, m.ID, NewTenantDeviceIndexSchema().ID)
	at := migrationPosition(t, m.ID)
	assert.Equal(t, at+1, migrationPosition(t, NewCalculatedBackfillSchema().ID),
		"the next migration appended is the job table's; this one is no longer last")
	assert.Nil(t, m.Rollback)
	assert.Contains(t, deviceAltIdKeyManualAdvice, deviceAltIdKey.name)
}

// The hand-run build is chunk by chunk and, like the migration's own, has no IF NOT EXISTS: a
// leftover of that name must fail the statement loudly rather than be skipped as built.
func TestDeviceAltIdKeyManualStatements(t *testing.T) {
	assert.Contains(t, deviceAltIdKeyManualBuild, "CREATE UNIQUE INDEX idx_events_tenant_device_alt_id")
	assert.Contains(t, deviceAltIdKeyManualBuild, "(tenant_id, device_token, alt_id, occurred_time) WHERE alt_id IS NOT NULL")
	assert.NotContains(t, deviceAltIdKeyManualBuild, "transaction_per_chunk", "not accepted for a unique, partial index")
	assert.NotContains(t, deviceAltIdKeyManualBuild, "IF NOT EXISTS")
	assert.Equal(t, `DROP INDEX IF EXISTS "event-management".idx_events_tenant_device_alt_id`, deviceAltIdKeyManualDrop)
}

// migrationPosition is where the migration with id sits in the chain, failing if it is absent.
func migrationPosition(t *testing.T, id string) int {
	t.Helper()
	for i, m := range Migrations {
		if m.ID == id {
			return i
		}
	}
	t.Fatalf("migration %s is not in the chain", id)
	return -1
}

// The startup migration runs with Preview disabled too. Capture the statements
// without executing PostgreSQL DDL so the default package gate exercises this contract.
func TestReplayGuardsMigrationLeavesTheLiveIndexAlone(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	recorder := &replayMigrationSQL{Interface: logger.Default}
	db = db.Session(&gorm.Session{DryRun: true, Logger: recorder})
	require.NoError(t, NewReplayGuardsSchema().Migrate(db))
	require.NoError(t, NewReplayGuardsSchema().Migrate(db))
	require.Contains(t, strings.Join(recorder.statements, "\n"), "device_incarnation")
	for _, statement := range recorder.statements {
		require.NotContains(t, statement, "idx_events_incarnation_alt_id")
		require.NotContains(t, statement, "idx_events_tenant_device_alt_id")
	}
}

type replayMigrationSQL struct {
	logger.Interface
	statements []string
}

func (r *replayMigrationSQL) Trace(_ context.Context, _ time.Time, sql func() (string, int64), _ error) {
	statement, _ := sql()
	r.statements = append(r.statements, statement)
}
