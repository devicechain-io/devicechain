// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"context"

	"github.com/devicechain-io/dc-microservice/rdb"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewAlarmCycleRuleCaptureSchema())

// Frozen trigger input. The migration installs DDL only, with no scan or
// backfill of alarms already active at the time of the upgrade.
type ruleCaptureAlarm struct {
	TenantId     string `gorm:"size:128;not null"`
	ID           uint   `gorm:"primaryKey"`
	State        string `gorm:"size:16"`
	Contributors []byte `gorm:"type:jsonb"`
}

func (ruleCaptureAlarm) TableName() string { return "alarms" }

// NewAlarmCycleRuleCaptureSchema installs both events atomically. Trigger
// names sort after record_alarm_cycle and record_alarm_transition respectively,
// so the owner already points at the new cycle even on a manual reactivation.
func NewAlarmCycleRuleCaptureSchema() *gormigrate.Migration {
	return &gormigrate.Migration{ID: "20270715000202", Migrate: func(db *gorm.DB) error {
		if db.Dialector.Name() != "postgres" {
			return nil
		}
		ctx, cancel := context.WithTimeout(db.Statement.Context, alarmCycleLockBudget)
		defer cancel()
		table := `"device-management".` + (ruleCaptureAlarm{}).TableName()
		return rdb.AlterBusyTable(ctx, db, table, func(tx *gorm.DB) error {
			return tx.Exec(alarmCycleRuleCaptureSQL).Error
		})
	}}
}

const alarmCycleRuleCaptureSQL = `
CREATE OR REPLACE FUNCTION "device-management".record_alarm_cycle_rules() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
  started boolean := TG_OP = 'INSERT' OR OLD.state = 'CLEARED';
  current_id uuid;
  edge record;
BEGIN
  IF jsonb_typeof(NEW.contributors) IS DISTINCT FROM 'object' THEN
    RETURN NULL;
  END IF;

  -- Only JSON true counts. Missing fields and non-object entries yield
  -- NULL on extraction. Compare the decision itself, ignoring display
  -- references that another raise or an older writer may have removed.
  FOR edge IN
    SELECT n.key AS rule_id, n.value AS contributor, OLD.contributors -> n.key AS previous
    FROM jsonb_each(NEW.contributors) n
    WHERE n.value -> 'active' = 'true'::jsonb
      AND (started OR OLD.contributors -> n.key -> 'active' IS DISTINCT FROM 'true'::jsonb)
  LOOP
    -- Only the first eligible edge touches the owner and cycle. Follow
    -- the alarm writer's lock order and skip a parent already lost to expiry.
    IF current_id IS NULL THEN
      SELECT current_cycle_id INTO current_id FROM "device-management".alarm_cycle_owners
        WHERE tenant_id = NEW.tenant_id AND alarm_id = NEW.id FOR KEY SHARE;
      IF current_id IS NULL THEN
        RETURN NULL;
      END IF;
      PERFORM 1 FROM "device-management".alarm_cycles
        WHERE tenant_id = NEW.tenant_id AND cycle_id = current_id FOR KEY SHARE;
      IF NOT FOUND THEN
        RETURN NULL;
      END IF;
    END IF;

    -- Even a malformed key larger than a btree entry must not veto
    -- the alarm or discard the other contributors.
    BEGIN
      INSERT INTO "device-management".alarm_cycle_rules
        (tenant_id, cycle_id, rule_id, role, profile_version)
      VALUES (NEW.tenant_id, current_id, edge.rule_id,
        CASE WHEN NOT started THEN 'JOINED'
             WHEN edge.contributor -> 'decisionTs' IS DISTINCT FROM edge.previous -> 'decisionTs'
               OR edge.contributor -> 'tier' IS DISTINCT FROM edge.previous -> 'tier'
               OR edge.contributor -> 'active' IS DISTINCT FROM edge.previous -> 'active'
             THEN 'RAISED' ELSE 'HELD' END,
        CASE WHEN jsonb_typeof(edge.contributor #> '{displayRaise,profileVersionToken}') = 'string'
             THEN edge.contributor #>> '{displayRaise,profileVersionToken}' ELSE '' END)
      ON CONFLICT DO NOTHING;
    EXCEPTION WHEN program_limit_exceeded OR data_exception THEN
      CONTINUE;
    END;
  END LOOP;
  RETURN NULL;
END
$$;

CREATE OR REPLACE TRIGGER record_alarm_cycle_rules
AFTER INSERT ON "device-management".alarms
FOR EACH ROW WHEN (NEW.state = 'ACTIVE')
EXECUTE FUNCTION "device-management".record_alarm_cycle_rules();

CREATE OR REPLACE TRIGGER record_alarm_transition_rules
AFTER UPDATE ON "device-management".alarms
FOR EACH ROW WHEN (NEW.state = 'ACTIVE' AND OLD.contributors IS DISTINCT FROM NEW.contributors)
EXECUTE FUNCTION "device-management".record_alarm_cycle_rules();
`
