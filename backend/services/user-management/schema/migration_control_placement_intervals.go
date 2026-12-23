// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewControlPlacementIntervals())

// controlPlacementIntervalSnapshot restates the table below for the repository's tenant-table
// derivation. The DDL, not these tags, is what the migration installs.
type controlPlacementIntervalSnapshot struct {
	TenantID         string `gorm:"primaryKey;size:128"`
	Incarnation      int64  `gorm:"primaryKey"`
	FirstEpoch       int64  `gorm:"primaryKey"`
	VPartition       int    `gorm:"column:vpartition"`
	ShardGroup       int
	FromGeneration   int64
	BrokenGeneration *int64
	Protected        bool
	CreatedAt        time.Time
}

func (controlPlacementIntervalSnapshot) TableName() string { return "iam_control_placement_intervals" }

const placementIntervalTable = `CREATE TABLE IF NOT EXISTS iam_control_placement_intervals (
	tenant_id varchar(128) NOT NULL CHECK (tenant_id <> ''),
	incarnation bigint NOT NULL CHECK (incarnation > 0),
	first_epoch bigint NOT NULL CHECK (first_epoch > 0),
	vpartition integer NOT NULL CHECK (vpartition >= 0),
	shard_group integer NOT NULL CHECK (shard_group >= 0),
	from_generation bigint NOT NULL CHECK (from_generation >= 0),
	broken_generation bigint CHECK (broken_generation > from_generation),
	protected boolean NOT NULL DEFAULT true,
	created_at timestamptz NOT NULL,
	PRIMARY KEY (tenant_id, incarnation, first_epoch),
	CONSTRAINT control_interval_closed_unprotected CHECK (broken_generation IS NULL OR NOT protected)
)`

const placementIntervalIndexes = `CREATE UNIQUE INDEX IF NOT EXISTS ux_control_interval_open
	ON iam_control_placement_intervals (tenant_id, incarnation) WHERE broken_generation IS NULL;
CREATE INDEX IF NOT EXISTS ix_control_interval_vpartition
	ON iam_control_placement_intervals (vpartition) WHERE broken_generation IS NULL`

// Every placement writer, of any release, goes through these two tables, so the guard lives on
// them. A move that touches a protected interval is refused with an ordinary statement error: the
// writer's request fails and the writer carries on. Any other relevant move closes the open
// intervals it touches at the generation its own transaction commits (the writer bumps the config
// row after this, as every release does). A strict-isolation snapshot could predate the interval
// it should refuse, so only READ COMMITTED may move a route.
//
// Every writer locks the config row FOR UPDATE before it changes a route, and admission holds it
// FOR SHARE until its interval commits, so a writer that waited there sees that interval. The guard
// checks the order instead of trusting it: NOWAIT re-takes a lock this transaction already holds at
// once and never waits, so it cannot invert a lock order. A writer that changed the route first is
// refused while anyone holds the row, instead of slipping past an uncommitted interval.
const placementGuardPrelude = `
	IF current_setting('transaction_isolation') NOT IN ('read committed', 'read uncommitted') THEN
		RAISE EXCEPTION 'placement changes need READ COMMITTED transactions, this one is %',
			upper(current_setting('transaction_isolation'))
			USING ERRCODE = '55006', HINT = 'Reset default_transaction_isolation to read committed, then retry the change.';
	END IF;
	BEGIN
		SELECT generation + 1 INTO next FROM "user-management".iam_partition_config WHERE id = 1 FOR UPDATE NOWAIT;
	EXCEPTION WHEN lock_not_available THEN
		RAISE EXCEPTION 'placement changes must lock iam_partition_config before the route they change'
			USING ERRCODE = '55006', HINT = 'Lock the config row FOR UPDATE, change the route, then bump its generation, in one transaction.';
	END;
`

const assignmentGuardBody = `
DECLARE
	next bigint;
	vp integer;
BEGIN
	IF TG_OP = 'UPDATE' AND OLD.vpartition = NEW.vpartition AND OLD.shard_group = NEW.shard_group THEN
		RETURN NEW;
	END IF;` + placementGuardPrelude + `
	FOREACH vp IN ARRAY ARRAY[OLD.vpartition, CASE WHEN TG_OP = 'UPDATE' THEN NEW.vpartition END] LOOP
		CONTINUE WHEN vp IS NULL;
		IF EXISTS (SELECT FROM "user-management".iam_control_placement_intervals
			WHERE vpartition = vp AND broken_generation IS NULL AND protected) THEN
			RAISE EXCEPTION 'vpartition % is held by a control activation and cannot move', vp USING ERRCODE = '55006';
		END IF;
		UPDATE "user-management".iam_control_placement_intervals SET broken_generation = next
			WHERE vpartition = vp AND broken_generation IS NULL;
	END LOOP;
	IF TG_OP = 'DELETE' THEN
		RETURN OLD;
	END IF;
	RETURN NEW;
END;
`

// A pin change moves only its own tenant. Once the tenant row is gone (a purge completing) the
// incarnation is over and its intervals close rather than block the purge.
const overrideGuardBody = `
DECLARE
	next bigint;
	who text;
BEGIN
	IF TG_OP = 'UPDATE' AND OLD.tenant_token = NEW.tenant_token AND OLD.vpartition = NEW.vpartition THEN
		RETURN NEW;
	END IF;` + placementGuardPrelude + `
	FOREACH who IN ARRAY ARRAY[CASE WHEN TG_OP <> 'INSERT' THEN OLD.tenant_token END, CASE WHEN TG_OP <> 'DELETE' THEN NEW.tenant_token END] LOOP
		CONTINUE WHEN who IS NULL;
		IF EXISTS (SELECT FROM "user-management".iam_control_placement_intervals
			WHERE tenant_id = who AND broken_generation IS NULL AND protected)
			AND EXISTS (SELECT FROM "user-management".iam_tenants WHERE token = who AND purge_state = 'active') THEN
			RAISE EXCEPTION 'tenant % is held by a control activation and cannot move', who USING ERRCODE = '55006';
		END IF;
		UPDATE "user-management".iam_control_placement_intervals SET broken_generation = next, protected = false
			WHERE tenant_id = who AND broken_generation IS NULL;
	END LOOP;
	IF TG_OP = 'DELETE' THEN
		RETURN OLD;
	END IF;
	RETURN NEW;
END;
`

const assignmentGuardTrigger = `CREATE OR REPLACE TRIGGER guard_control_placement_assignment
	AFTER UPDATE OR DELETE ON iam_vpartition_assignments
	FOR EACH ROW EXECUTE FUNCTION "user-management".guard_control_placement_assignment()`

const overrideGuardTrigger = `CREATE OR REPLACE TRIGGER guard_control_placement_override
	AFTER INSERT OR UPDATE OR DELETE ON iam_tenant_vpartition_overrides
	FOR EACH ROW EXECUTE FUNCTION "user-management".guard_control_placement_override()`

// NewControlPlacementIntervals records the routes that owner-assisted activations rely on and
// guards every placement writer against moving one. Every statement is re-runnable.
func NewControlPlacementIntervals() *gormigrate.Migration {
	const placementID = "20270410000041"
	create := func(tx *gorm.DB) error {
		if err := tx.Exec(placementIntervalTable).Error; err != nil {
			return err
		}
		return tx.Exec(placementIntervalIndexes).Error
	}
	install := func(tx *gorm.DB) error {
		for _, stmt := range []string{
			`CREATE OR REPLACE FUNCTION "user-management".guard_control_placement_assignment()
				RETURNS trigger LANGUAGE plpgsql VOLATILE SET search_path = pg_catalog, pg_temp
				AS $$` + assignmentGuardBody + `$$`,
			`CREATE OR REPLACE FUNCTION "user-management".guard_control_placement_override()
				RETURNS trigger LANGUAGE plpgsql VOLATILE SET search_path = pg_catalog, pg_temp
				AS $$` + overrideGuardBody + `$$`,
			assignmentGuardTrigger,
			"ALTER TABLE iam_vpartition_assignments ENABLE ALWAYS TRIGGER guard_control_placement_assignment",
			overrideGuardTrigger,
			"ALTER TABLE iam_tenant_vpartition_overrides ENABLE ALWAYS TRIGGER guard_control_placement_override",
		} {
			if err := tx.Exec(stmt).Error; err != nil {
				return err
			}
		}
		for _, guard := range []struct{ table, name, body string }{
			{"iam_vpartition_assignments", "guard_control_placement_assignment", assignmentGuardBody},
			{"iam_tenant_vpartition_overrides", "guard_control_placement_override", overrideGuardBody},
		} {
			var valid bool
			if err := tx.Raw(`SELECT EXISTS (
				SELECT FROM pg_trigger t JOIN pg_proc p ON p.oid = t.tgfoid
				WHERE t.tgrelid = ?::regclass AND t.tgname = ? AND t.tgenabled = 'A'
				AND NOT t.tgisinternal AND p.oid = ?::regprocedure AND p.prosrc = ?
			)`, guard.table, guard.name, `"user-management".`+guard.name+"()", guard.body).Scan(&valid).Error; err != nil {
				return err
			}
			if !valid {
				return errors.New("unexpected control placement guard: " + guard.name)
			}
		}
		return nil
	}
	// The provider runs its whole chain inside the lease transaction.
	migration := journalMigrationV20(placementID, func(tx *gorm.DB) error {
		if err := create(tx); err != nil {
			return err
		}
		if err := tx.Exec("LOCK TABLE iam_tenant_vpartition_overrides, iam_vpartition_assignments IN SHARE ROW EXCLUSIVE MODE").Error; err != nil {
			return err
		}
		return install(tx)
	})
	fenced := migration.Migrate
	migration.Migrate = func(db *gorm.DB) error {
		if _, open := db.Statement.ConnPool.(gorm.TxCommitter); open || db.Dialector.Name() == "sqlite" {
			return fenced(db)
		}
		if err := db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec(`SET LOCAL search_path = "user-management", pg_catalog, pg_temp`).Error; err != nil {
				return err
			}
			return create(tx)
		}); err != nil {
			return err
		}
		// Publish both guards together. Replace triggers in place so readers
		// need not drain for DROP TRIGGER, even on a lost-marker replay.
		return rdb.AlterBusyTables(db.Statement.Context, db, rdb.ShareRowExclusive, []string{
			`"user-management".iam_tenant_vpartition_overrides`, `"user-management".iam_vpartition_assignments`,
		}, func(tx *gorm.DB) error {
			if err := tx.Exec(`SET LOCAL search_path = "user-management", pg_catalog, pg_temp`).Error; err != nil {
				return err
			}
			return install(tx)
		})
	}
	return migration
}
