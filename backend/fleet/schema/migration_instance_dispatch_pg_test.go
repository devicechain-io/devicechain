// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build fleetpg

package schema

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/devicechain-io/dc-fleet/opjournal"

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
	// The restored guards guard: a statement trigger refuses even when no row is touched, and an
	// operation entering DISPATCHED without its record does not commit.
	refuse(t, db, "not permitted", `TRUNCATE provider_instance_operation_approvals`)
	// CASCADE: the delivery table now references the dispatches, and PG refuses a plain TRUNCATE of a
	// referenced table before the statement trigger runs.
	refuse(t, db, "not permitted", `TRUNCATE provider_instance_operation_dispatches CASCADE`)
	mustExec(t, db, `INSERT INTO provider_projects (id) VALUES ('project-a')`)
	mustExec(t, db, `INSERT INTO provider_clusters (id, project_id, registered_enrollment_uid) VALUES ('c1', 'project-a', 'e1')`)
	mustExec(t, db, `INSERT INTO provider_instances (id, project_id, cluster_id, enrollment_uid, instance_name)
		VALUES ('i1', 'project-a', 'c1', 'e1', 'one')`)
	journal := opjournal.New(db)
	op, err := journal.Request(context.Background(), opjournal.NewOperation{Project: "project-a", Instance: "i1",
		Action: "Upgrade", Request: json.RawMessage(`{}`), RequestID: "req-1",
		Requester: opjournal.Actor{Issuer: "i", Subject: "s", Incarnation: "n", Sid: "d"}})
	require.NoError(t, err)
	err = db.Transaction(func(tx *gorm.DB) error {
		j := opjournal.New(tx)
		if _, err := j.TransitionIn(tx, opjournal.Change{Project: "project-a", Operation: op.ID,
			From: opjournal.StateRequested, To: opjournal.StateApproved}); err != nil {
			return err
		}
		_, err := j.TransitionIn(tx, opjournal.Change{Project: "project-a", Operation: op.ID,
			From: opjournal.StateApproved, To: opjournal.StateDispatched})
		return err
	})
	require.ErrorContains(t, err, "no dispatch record")
}
