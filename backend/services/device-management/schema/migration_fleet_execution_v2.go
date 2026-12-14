// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"database/sql"
	"errors"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewFleetExecutionV2Schema())

type fleetExecutionV2Header struct {
	ActiveWave sql.NullInt32
}

func (fleetExecutionV2Header) TableName() string { return "fleet_operations" }

type fleetExecutionV2Line struct {
	WaveNo       sql.NullInt32
	ImageVersion int32 `gorm:"not null;default:1"`
}

func (fleetExecutionV2Line) TableName() string { return "fleet_operation_lines" }

type fleetExecutionV2Buckets struct {
	Planned          int64 `gorm:"not null;default:0;check:chk_fleet_execution_counts,planned >= 0 AND posted >= 0 AND refused >= 0 AND skipped >= 0 AND cancelled >= 0 AND dispatching >= 0 AND posting_unknown >= 0 AND post_time_refusals >= 0 AND awaiting_evidence >= 0 AND failures >= 0 AND ambiguities >= 0"`
	Posted           int64 `gorm:"not null;default:0"`
	Refused          int64 `gorm:"not null;default:0"`
	Skipped          int64 `gorm:"not null;default:0"`
	Cancelled        int64 `gorm:"not null;default:0"`
	Dispatching      int64 `gorm:"not null;default:0"`
	PostingUnknown   int64 `gorm:"not null;default:0"`
	PostTimeRefusals int64 `gorm:"not null;default:0"`
	AwaitingEvidence int64 `gorm:"not null;default:0"`
	Failures         int64 `gorm:"not null;default:0"`
	Ambiguities      int64 `gorm:"not null;default:0"`
}

type fleetExecutionV2Counter struct {
	TenantId       string                  `gorm:"primaryKey;size:128"`
	OperationId    int64                   `gorm:"primaryKey;autoIncrement:false"`
	PlanGeneration int64                   `gorm:"not null;default:0"`
	Buckets        fleetExecutionV2Buckets `gorm:"embedded"`
}

func (fleetExecutionV2Counter) TableName() string { return "fleet_operation_counters" }

type fleetExecutionV2Wave struct {
	TenantId    string `gorm:"primaryKey;size:128"`
	OperationId int64  `gorm:"primaryKey;autoIncrement:false"`
	WaveNo      int32  `gorm:"primaryKey;autoIncrement:false"`
	FrozenSize  int32  `gorm:"not null"`
	OpenedAt    sql.NullTime
	DrainedAt   sql.NullTime
	Buckets     fleetExecutionV2Buckets `gorm:"embedded"`
}

func (fleetExecutionV2Wave) TableName() string { return "fleet_operation_waves" }

const fleetExecutionV2PlannedIndex = `CREATE INDEX IF NOT EXISTS ix_fleet_lines_wave_due
ON "device-management".fleet_operation_lines (tenant_id, operation_id, wave_no, next_attempt_at, ordinal)
WHERE posting = 'PLANNED' AND wave_no IS NOT NULL`

// The NULL wave is the operation total, including lines that have no assigned wave.
// Failure and ambiguity predicates match the existing threshold recounts.
const fleetExecutionV2DeltaPrefix = `SELECT l.tenant_id, l.operation_id, CASE WHEN per_wave THEN l.wave_no END AS wave_no,
  coalesce(sum(direction) FILTER (WHERE posting = 'PLANNED'), 0) AS planned,
  coalesce(sum(direction) FILTER (WHERE posting = 'POSTED'), 0) AS posted,
  coalesce(sum(direction) FILTER (WHERE posting = 'REFUSED'), 0) AS refused,
  coalesce(sum(direction) FILTER (WHERE posting = 'SKIPPED'), 0) AS skipped,
  coalesce(sum(direction) FILTER (WHERE posting = 'CANCELLED'), 0) AS cancelled,
  coalesce(sum(direction) FILTER (WHERE posting = 'DISPATCHING'), 0) AS dispatching,
  coalesce(sum(direction) FILTER (WHERE posting = 'POSTING_UNKNOWN'), 0) AS posting_unknown,
  coalesce(sum(direction) FILTER (WHERE posting = 'REFUSED' AND NOT refused_at_plan), 0) AS post_time_refusals,
  coalesce(sum(direction) FILTER (WHERE posting = 'POSTED' AND settlement IS NULL AND code <> 'TARGET_ERASED'), 0) AS awaiting_evidence,
  coalesce(sum(direction) FILTER (WHERE (posting = 'POSTED' AND settlement = 'FAILED') OR (posting = 'REFUSED' AND NOT refused_at_plan)), 0) AS failures,
  coalesce(sum(direction) FILTER (WHERE posting = 'POSTED' AND settlement = 'AMBIGUOUS' AND code <> 'TARGET_ERASED'), 0) AS ambiguities
FROM (`

const fleetExecutionV2DeltaSuffix = `) l
JOIN "device-management".fleet_operations o ON o.id = l.operation_id AND o.tenant_id = l.tenant_id
CROSS JOIN (SELECT false AS per_wave UNION ALL SELECT true) scope
WHERE o.driver_protocol = 2 AND (NOT per_wave OR l.wave_no IS NOT NULL)
GROUP BY 1, 2, 3
ORDER BY 1, 2, 3 NULLS FIRST`

const (
	fleetExecutionV2InsertRows = `SELECT new_lines.*, 1 AS direction FROM new_lines`
	fleetExecutionV2DeleteRows = `SELECT old_lines.*, -1 AS direction FROM old_lines`
	fleetExecutionV2UpdateRows = fleetExecutionV2InsertRows + " UNION ALL " + fleetExecutionV2DeleteRows
)

// A statement trigger sees only rows that the line writer actually changed. Group and lock
// counter rows in tenant, operation, then wave order after the statement has locked its lines.
// The caller can append events after the statement returns. The trigger never locks a header.
// Old pod erasure and snapshot cleanup use the same path without knowing about these tables.
const fleetExecutionV2TriggerFunction = `CREATE OR REPLACE FUNCTION "device-management".dc_count_fleet_execution_v2()
RETURNS trigger LANGUAGE plpgsql AS $fleet_counts$
DECLARE
  source text;
  d record;
BEGIN
  IF TG_TABLE_NAME = 'fleet_operations' THEN
    -- Older pods can retire a dropped snapshot header after all of its lines are gone.
    DELETE FROM "device-management".fleet_operation_counters
      WHERE tenant_id = OLD.tenant_id AND operation_id = OLD.id;
    DELETE FROM "device-management".fleet_operation_waves
      WHERE tenant_id = OLD.tenant_id AND operation_id = OLD.id;
    RETURN NULL;
  ELSIF TG_OP = 'INSERT' THEN
    source := '` + fleetExecutionV2InsertRows + `';
  ELSIF TG_OP = 'UPDATE' THEN
    source := '` + fleetExecutionV2UpdateRows + `';
  ELSE
    source := '` + fleetExecutionV2DeleteRows + `';
  END IF;
  FOR d IN EXECUTE $delta$` + fleetExecutionV2DeltaPrefix + `$delta$ || source || $delta$` + fleetExecutionV2DeltaSuffix + `$delta$
  LOOP
    -- The tenant sweep deletes the counter rows itself. Its existing transaction marker
    -- also avoids taking counter locks while it deletes lines.
    IF TG_OP = 'DELETE' AND current_setting('devicechain.attr_purge_tenant', true) = d.tenant_id THEN
      CONTINUE;
    END IF;
    IF d.wave_no IS NULL THEN
      IF TG_OP <> 'DELETE' THEN
        INSERT INTO "device-management".fleet_operation_counters (tenant_id, operation_id)
        VALUES (d.tenant_id, d.operation_id) ON CONFLICT DO NOTHING;
      END IF;
      UPDATE "device-management".fleet_operation_counters
      SET planned = planned + d.planned, posted = posted + d.posted, refused = refused + d.refused,
          skipped = skipped + d.skipped, cancelled = cancelled + d.cancelled, dispatching = dispatching + d.dispatching,
          posting_unknown = posting_unknown + d.posting_unknown, post_time_refusals = post_time_refusals + d.post_time_refusals,
          awaiting_evidence = awaiting_evidence + d.awaiting_evidence, failures = failures + d.failures,
          ambiguities = ambiguities + d.ambiguities
      WHERE tenant_id = d.tenant_id AND operation_id = d.operation_id;
    ELSE
      UPDATE "device-management".fleet_operation_waves
      SET planned = planned + d.planned, posted = posted + d.posted, refused = refused + d.refused,
          skipped = skipped + d.skipped, cancelled = cancelled + d.cancelled, dispatching = dispatching + d.dispatching,
          posting_unknown = posting_unknown + d.posting_unknown, post_time_refusals = post_time_refusals + d.post_time_refusals,
          awaiting_evidence = awaiting_evidence + d.awaiting_evidence, failures = failures + d.failures,
          ambiguities = ambiguities + d.ambiguities
      WHERE tenant_id = d.tenant_id AND operation_id = d.operation_id AND wave_no = d.wave_no;
      -- A purge may remove the waves before the lines, so only a write that adds
      -- lines requires the wave to exist.
      IF NOT FOUND AND TG_OP <> 'DELETE' THEN
        RAISE EXCEPTION 'missing fleet operation wave for line counter delta';
      END IF;
    END IF;
  END LOOP;
  RETURN NULL;
END;
$fleet_counts$`

// The NOT EXISTS skips, without waiting, an operation a replay finds already counted. ON CONFLICT
// alone would wait on a counter row another transaction has deleted but not committed, while this
// step holds the lines: a purge planned by an older build deletes counters before lines, and that
// closes a cycle. The snapshot still sees such a row, so the insert is never attempted. A new
// operation's counter cannot be in flight: its writer would hold the lines this step has locked.
const fleetExecutionV2Backfill = `INSERT INTO "device-management".fleet_operation_counters
  (tenant_id, operation_id, planned, posted, refused, skipped, cancelled, dispatching, posting_unknown,
   post_time_refusals, awaiting_evidence, failures, ambiguities)
SELECT tenant_id, operation_id, planned, posted, refused, skipped, cancelled, dispatching, posting_unknown,
       post_time_refusals, awaiting_evidence, failures, ambiguities
FROM (` + fleetExecutionV2DeltaPrefix + `SELECT fleet_operation_lines.*, 1 AS direction FROM "device-management".fleet_operation_lines` +
	fleetExecutionV2DeltaSuffix + `) counted
WHERE wave_no IS NULL AND NOT EXISTS (SELECT 1 FROM "device-management".fleet_operation_counters c
  WHERE c.tenant_id = counted.tenant_id AND c.operation_id = counted.operation_id)
ON CONFLICT (tenant_id, operation_id) DO NOTHING`

// NewFleetExecutionV2Schema expands the journals and counts existing protocol-2 lines.
//
// 🔴 NO TRANSACTION HERE HOLDS A LOCK ON ONE FLEET TABLE WHILE IT WAITS FOR ANOTHER. Live
// writers take the header and the lines in both orders: a create inserts its lines and then
// sets its header READY, while retention updates the header and then deletes the lines. A
// migration step that locked both tables, in either order, could close a cycle with one of
// them, and PostgreSQL would abort the migration or the writer (40P01). So the work is cut
// into transactions that each lock a single fleet table:
//
//  1. one ADD COLUMN per table, each committed alone (catalog-only, so brief);
//  2. the counter function and the header-drop trigger, under the header table's lock only.
//     The trigger deletes counter rows, so installing it before any exists is harmless, and
//     installing it first means no header can be deleted after the backfill below has
//     counted it without its counters going with it;
//  3. the lines' lock, the planned index, the line triggers and the backfill. Writers wait
//     while these three run so they stay atomic; readers continue. The backfill reads the
//     headers without a row lock, which waits for nothing but a DDL lock.
//
// gormigrate runs this without a transaction of its own, so every step is re-runnable, and
// a replay after commit preserves the counters already maintained.
func NewFleetExecutionV2Schema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270217000000",
		Migrate: func(db *gorm.DB) error {
			for _, table := range []any{&fleetExecutionV2Header{}, &fleetExecutionV2Line{}, &fleetExecutionV2Counter{}, &fleetExecutionV2Wave{}} {
				if err := db.Transaction(func(tx *gorm.DB) error { return tx.AutoMigrate(table) }); err != nil {
					return err
				}
			}
			if db.Dialector.Name() != "postgres" {
				return nil
			}
			for _, step := range fleetExecutionV2Steps {
				if err := db.Transaction(func(tx *gorm.DB) error {
					for _, ddl := range step {
						if err := tx.Exec(ddl).Error; err != nil {
							return err
						}
					}
					return nil
				}); err != nil {
					return err
				}
			}
			return nil
		},
		Rollback: func(*gorm.DB) error {
			return errors.New("fleet execution storage cannot be removed during a rolling upgrade")
		},
	}
}

// fleetExecutionV2Steps are the transactions after the columns. Each names the one fleet table
// it locks first; nothing later in it waits for a lock another fleet writer can hold.
var fleetExecutionV2Steps = [][]string{
	{
		`LOCK TABLE "device-management".fleet_operations IN SHARE ROW EXCLUSIVE MODE`,
		fleetExecutionV2TriggerFunction,
		`CREATE OR REPLACE TRIGGER dc_fleet_counts_drop_header AFTER DELETE ON "device-management".fleet_operations
FOR EACH ROW WHEN (OLD.driver_protocol = 2) EXECUTE FUNCTION "device-management".dc_count_fleet_execution_v2()`,
	},
	{
		`LOCK TABLE "device-management".fleet_operation_lines IN SHARE ROW EXCLUSIVE MODE`,
		fleetExecutionV2PlannedIndex,
		`CREATE OR REPLACE TRIGGER dc_fleet_counts_insert AFTER INSERT ON "device-management".fleet_operation_lines
REFERENCING NEW TABLE AS new_lines FOR EACH STATEMENT EXECUTE FUNCTION "device-management".dc_count_fleet_execution_v2()`,
		`CREATE OR REPLACE TRIGGER dc_fleet_counts_update AFTER UPDATE ON "device-management".fleet_operation_lines
REFERENCING OLD TABLE AS old_lines NEW TABLE AS new_lines FOR EACH STATEMENT EXECUTE FUNCTION "device-management".dc_count_fleet_execution_v2()`,
		`CREATE OR REPLACE TRIGGER dc_fleet_counts_delete AFTER DELETE ON "device-management".fleet_operation_lines
REFERENCING OLD TABLE AS old_lines FOR EACH STATEMENT EXECUTE FUNCTION "device-management".dc_count_fleet_execution_v2()`,
		fleetExecutionV2Backfill,
	},
}
