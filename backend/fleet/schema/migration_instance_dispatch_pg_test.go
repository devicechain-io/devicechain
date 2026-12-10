// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build fleetpg

package schema

import (
	"slices"
	"testing"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-fleet/internal/pgtest"
)

// The instance-dispatch migration resumes after stopping part way: each constraint, index and
// trigger it creates comes back when it runs again, and running it again changes nothing.
func TestFleetPGInstanceDispatchReplaysAfterPartialFailure(t *testing.T) {
	db := pgtest.OpenArea(t, "fleet").Gorm
	require.NoError(t, gormigrate.New(db, gormigrate.DefaultOptions, Migrations).Migrate())
	i := slices.IndexFunc(Migrations, func(m *gormigrate.Migration) bool { return m.ID == "20261210130000" })
	require.NotEqual(t, -1, i)
	migration := Migrations[i]

	type object struct{ kind, name, drop string }
	objects := []object{
		{"constraint", "ck_provider_instance_operations_request_id_v1",
			`ALTER TABLE provider_instance_operations DROP CONSTRAINT ck_provider_instance_operations_request_id_v1`},
		{"index", "uix_provider_instance_operations_request_id", `DROP INDEX uix_provider_instance_operations_request_id`},
		{"trigger", "tr_provider_instance_operation_approvals_guard",
			`DROP TRIGGER tr_provider_instance_operation_approvals_guard ON provider_instance_operation_approvals`},
		{"trigger", "tr_provider_instance_operation_approvals_no_truncate",
			`DROP TRIGGER tr_provider_instance_operation_approvals_no_truncate ON provider_instance_operation_approvals`},
		{"trigger", "tr_provider_instance_operation_dispatches_guard",
			`DROP TRIGGER tr_provider_instance_operation_dispatches_guard ON provider_instance_operation_dispatches`},
		{"trigger", "tr_provider_instance_operation_dispatches_no_truncate",
			`DROP TRIGGER tr_provider_instance_operation_dispatches_no_truncate ON provider_instance_operation_dispatches`},
		{"trigger", "tr_provider_instance_operations_dispatched",
			`DROP TRIGGER tr_provider_instance_operations_dispatched ON provider_instance_operations`},
	}
	present := func(o object) bool {
		t.Helper()
		var n int64
		query := map[string]string{
			"constraint": `SELECT count(*) FROM pg_constraint WHERE conname = ?`,
			"index":      `SELECT count(*) FROM pg_indexes WHERE schemaname = current_schema() AND indexname = ?`,
			"trigger":    `SELECT count(*) FROM pg_trigger WHERE NOT tgisinternal AND tgname = ?`,
		}[o.kind]
		require.NoError(t, db.Raw(query, o.name).Scan(&n).Error, o.name)
		return n == 1
	}
	for _, o := range objects {
		require.True(t, present(o), "%s %s after the migration", o.kind, o.name)
		mustExec(t, db, o.drop)
		require.False(t, present(o), "%s %s was not dropped", o.kind, o.name)
	}
	require.NoError(t, migration.Migrate(db))
	require.NoError(t, migration.Migrate(db))
	for _, o := range objects {
		require.True(t, present(o), "%s %s after the replay", o.kind, o.name)
	}
	// The restored guards guard: a statement trigger refuses even when no row is touched.
	refuse(t, db, "not permitted", `TRUNCATE provider_instance_operation_approvals`)
	refuse(t, db, "not permitted", `TRUNCATE provider_instance_operation_dispatches`)
}
