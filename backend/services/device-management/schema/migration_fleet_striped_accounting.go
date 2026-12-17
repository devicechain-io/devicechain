// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"errors"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewFleetStripedAccountingSchema())

type fleetStripedFormat struct {
	TenantId    string `gorm:"primaryKey;size:128"`
	OperationId int64  `gorm:"primaryKey;autoIncrement:false"`
}

func (fleetStripedFormat) TableName() string { return "fleet_operation_formats" }

type fleetStripedBuckets struct {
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

type fleetStripedRow struct {
	TenantId    string              `gorm:"primaryKey;size:128"`
	OperationId int64               `gorm:"primaryKey;autoIncrement:false"`
	Stripe      int16               `gorm:"primaryKey;autoIncrement:false;type:smallint;check:chk_fleet_stripe_id,stripe BETWEEN 0 AND 15"`
	WaveNo      int32               `gorm:"primaryKey;autoIncrement:false;check:chk_fleet_stripe_wave,wave_no BETWEEN -1 AND 19"`
	Buckets     fleetStripedBuckets `gorm:"embedded"`
}

func (fleetStripedRow) TableName() string { return "fleet_operation_stripes" }

// Commit each shape and each trigger phase independently. Only the new, empty
// tables are locked. Never backfill on replay.
func NewFleetStripedAccountingSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270315120000",
		Migrate: func(db *gorm.DB) error {
			for _, shape := range []any{
				&fleetStripedFormat{},
				&fleetStripedRow{},
			} {
				if err := db.Transaction(func(tx *gorm.DB) error {
					return tx.AutoMigrate(shape)
				}); err != nil {
					return err
				}
			}

			if db.Dialector.Name() != "postgres" {
				return nil
			}

			for _, phase := range fleetStripedAccountingSteps {
				if err := db.Transaction(func(tx *gorm.DB) error {
					for _, ddl := range phase {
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
			return errors.New("fleet accounting cannot be downgraded during a rolling upgrade")
		},
	}
}

var fleetStripedAccountingSteps = [][]string{
	{
		`LOCK TABLE "device-management".fleet_operation_formats IN SHARE ROW EXCLUSIVE MODE`,
		fleetAccountingFormatGuardFunction,
		fleetAccountingFormatGuardTrigger,
	},
	// Replacing a function takes no table lock. A line writer that already planned the
	// old body is safe: no striped operation can exist until a new pod creates one.
	{fleetStripedAccountingFunction},
	{fleetOrderedSourceInvalidation},
}

const fleetAccountingFormatGuardFunction = `CREATE OR REPLACE FUNCTION "device-management".dc_fleet_accounting_format_guard()
RETURNS trigger LANGUAGE plpgsql AS $guard$
BEGIN
  IF TG_OP = 'DELETE' AND (
    current_setting('devicechain.attr_purge_tenant', true) = OLD.tenant_id OR
    NOT EXISTS (SELECT FROM "device-management".fleet_operations
                WHERE tenant_id = OLD.tenant_id AND id = OLD.operation_id)
  ) THEN
    RETURN OLD;
  END IF;
  IF TG_OP <> 'INSERT' THEN
    RAISE EXCEPTION 'fleet accounting format is immutable';
  END IF;
  -- The selector is inserted between the header and runtime, in one transaction.
  IF NOT EXISTS (
    SELECT FROM "device-management".fleet_operations o
    WHERE o.tenant_id = NEW.tenant_id AND o.id = NEW.operation_id
      AND o.driver_protocol = 2 AND o.kind = 'config.set' AND o.target_kind = 'SNAPSHOT'
      AND o.contract_version = 2 AND o.snapshot_id > 0 AND o.planning_spec IS NOT NULL
      AND o.dispatch = 'PLANNING'
      AND NOT EXISTS (SELECT FROM "device-management".fleet_operation_runtime r
                      WHERE r.tenant_id = o.tenant_id AND r.operation_id = o.id)
  ) THEN
    RAISE EXCEPTION 'invalid striped fleet reservation';
  END IF;
  RETURN NEW;
END;
$guard$`

const fleetAccountingFormatGuardTrigger = `CREATE OR REPLACE TRIGGER dc_fleet_accounting_format_guard
BEFORE INSERT OR DELETE OR UPDATE
ON "device-management".fleet_operation_formats
FOR EACH ROW
EXECUTE FUNCTION "device-management".dc_fleet_accounting_format_guard()`

// A source can feed multiple planning operations. Visit their generation
// rows in the same order as a cross-operation line mutation.
const fleetOrderedSourceInvalidation = `CREATE OR REPLACE FUNCTION "device-management".dc_fleet_source_changed()
RETURNS trigger LANGUAGE plpgsql AS $source$
DECLARE
  op record;
BEGIN
  FOR op IN
    SELECT o.tenant_id, o.id FROM "device-management".fleet_operations o
    WHERE o.dispatch = 'PLANNING'
      AND EXISTS (SELECT FROM old_members m WHERE m.tenant_id = o.tenant_id AND m.snapshot_id = o.snapshot_id)
    ORDER BY o.tenant_id, o.id
  LOOP
    UPDATE "device-management".fleet_operation_counters c SET plan_generation = c.plan_generation
    WHERE c.tenant_id = op.tenant_id AND c.operation_id = op.id;
  END LOOP;
  RETURN NULL;
END;
$source$`

// Use the frozen v2 transition sources. Keep zero-delta groups, including
// the operation total on a move between waves. NULL sorts before wave zero.
const fleetStripedDeltaPrefix = `SELECT l.tenant_id, l.operation_id, CASE WHEN f.operation_id IS NULL THEN 0 ELSE 1 END AS fmt, o.dispatch,
  CASE WHEN f.operation_id IS NOT NULL THEN l.id % 16 ELSE 0 END AS stripe,
  MAX(CASE WHEN l.wave_no BETWEEN 0 AND 19 THEN 0 ELSE 1 END) AS invalid_wave,
  CASE WHEN per_wave THEN l.wave_no END AS wave_no,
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

const fleetStripedDeltaSuffix = `) l
JOIN "device-management".fleet_operations o ON o.id = l.operation_id AND o.tenant_id = l.tenant_id
LEFT JOIN "device-management".fleet_operation_formats f ON f.tenant_id = l.tenant_id AND f.operation_id = l.operation_id
CROSS JOIN (SELECT false AS per_wave UNION ALL SELECT true) scope
WHERE o.driver_protocol = 2 AND (NOT per_wave OR l.wave_no IS NOT NULL)
GROUP BY 1, 2, 3, 4, 5, 7
ORDER BY 1, 2, 5, 7 NULLS FIRST`

const fleetStripedAccountingFunction = `CREATE OR REPLACE FUNCTION "device-management".dc_count_fleet_execution_v2()
RETURNS trigger LANGUAGE plpgsql AS $fleet_counts$
DECLARE
  source text;
  d record;
  last_tenant text;
  last_operation bigint;
BEGIN
  IF TG_TABLE_NAME = 'fleet_operations' THEN
    -- Older pods can retire a dropped snapshot header after all of its lines are gone.
    DELETE FROM "device-management".fleet_operation_counters
      WHERE tenant_id = OLD.tenant_id AND operation_id = OLD.id;
    DELETE FROM "device-management".fleet_operation_stripes
      WHERE tenant_id = OLD.tenant_id AND operation_id = OLD.id;
    DELETE FROM "device-management".fleet_operation_waves
      WHERE tenant_id = OLD.tenant_id AND operation_id = OLD.id;
    DELETE FROM "device-management".fleet_operation_formats
      WHERE tenant_id = OLD.tenant_id AND operation_id = OLD.id;
    RETURN NULL;
  ELSIF TG_OP = 'INSERT' THEN
    source := '` + fleetExecutionV2InsertRows + `';
  ELSIF TG_OP = 'UPDATE' THEN
    source := '` + fleetExecutionV2UpdateRows + `';
  ELSE
    source := '` + fleetExecutionV2DeleteRows + `';
  END IF;
  FOR d IN EXECUTE $delta$` + fleetStripedDeltaPrefix + `$delta$ || source || $delta$` + fleetStripedDeltaSuffix + `$delta$
  LOOP
    -- The tenant sweep deletes the counter rows itself. Its existing transaction marker
    -- also avoids taking counter locks while it deletes lines.
    IF TG_OP = 'DELETE' AND current_setting('devicechain.attr_purge_tenant', true) = d.tenant_id THEN
      CONTINUE;
    END IF;
    IF d.fmt = 1 THEN
      IF d.invalid_wave <> 0 THEN
        RAISE EXCEPTION 'invalid striped fleet wave';
      END IF;
      -- The existing BEFORE UPDATE trigger advances an armed generation, even for
      -- identity-only changes. Never touch this shared row on the posting path.
      IF d.dispatch IN ('PLANNING', 'READY') AND
         (last_tenant, last_operation) IS DISTINCT FROM (d.tenant_id, d.operation_id) THEN
        UPDATE "device-management".fleet_operation_counters SET plan_generation = plan_generation
        WHERE tenant_id = d.tenant_id AND operation_id = d.operation_id;
        IF NOT FOUND THEN
          RAISE EXCEPTION 'missing fleet generation row';
        END IF;
        last_tenant := d.tenant_id;
        last_operation := d.operation_id;
      END IF;
      IF d.wave_no IS NOT NULL AND NOT EXISTS (
        SELECT FROM "device-management".fleet_operation_waves w
        WHERE w.tenant_id = d.tenant_id AND w.operation_id = d.operation_id AND w.wave_no = d.wave_no
      ) THEN
        RAISE EXCEPTION 'missing striped fleet wave';
      END IF;
      UPDATE "device-management".fleet_operation_stripes
      SET planned = planned + d.planned, posted = posted + d.posted, refused = refused + d.refused,
          skipped = skipped + d.skipped, cancelled = cancelled + d.cancelled, dispatching = dispatching + d.dispatching,
          posting_unknown = posting_unknown + d.posting_unknown, post_time_refusals = post_time_refusals + d.post_time_refusals,
          awaiting_evidence = awaiting_evidence + d.awaiting_evidence, failures = failures + d.failures,
          ambiguities = ambiguities + d.ambiguities
      WHERE tenant_id = d.tenant_id AND operation_id = d.operation_id
        AND stripe = d.stripe AND wave_no = coalesce(d.wave_no, -1);
      IF NOT FOUND THEN
        RAISE EXCEPTION 'missing fleet accounting stripe for operation %, stripe %, wave %',
          d.operation_id, d.stripe, coalesce(d.wave_no, -1);
      END IF;
    ELSIF d.fmt IS DISTINCT FROM 0 THEN
      RAISE EXCEPTION 'unknown fleet accounting format';
    ELSIF d.wave_no IS NULL THEN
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
