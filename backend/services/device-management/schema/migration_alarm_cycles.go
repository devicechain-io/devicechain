// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"context"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewAlarmCyclesSchema())

// Frozen migration snapshots also give the tenant SQL guard the table names.
// A hot alarm can own millions of cycles. Detach one owner on DELETE, even
// while the concurrent index and FK are still being installed. Its NULL
// live ID queues cleanup after the last alarm in a tenant disappears.
// An alarm without an owner predates cutover and is pending backfill.
// An owner with a NULL pointer is complete (resolve-first or deleted
// history). Never infer pending from a missing cycle or a timestamp.
type alarmCycleOwner struct {
	CurrentCycleID *string `gorm:"type:uuid"`
	TenantId       string  `gorm:"primaryKey;size:128;not null"`
	AlarmID        uint    `gorm:"primaryKey;autoIncrement:false;not null"`
	LiveAlarmID    *uint   `gorm:"check:chk_alarm_cycle_owner,live_alarm_id = alarm_id"`
}

type alarmCycle struct {
	TenantId        string    `gorm:"primaryKey;size:128;not null"`
	CycleID         string    `gorm:"primaryKey;type:uuid;not null"`
	AlarmID         uint      `gorm:"not null"`
	AlarmToken      string    `gorm:"size:128;not null"`
	OriginatorType  string    `gorm:"size:32;not null"`
	OriginatorID    uint      `gorm:"not null"`
	AlarmKey        string    `gorm:"size:128;not null"`
	MetricKey       string    `gorm:"size:128;not null"`
	Severity        string    `gorm:"size:16;not null"`
	RaisedAt        time.Time `gorm:"not null"`
	ScopeAnchors    string    `gorm:"type:text[]"`
	PositionDerived *bool
}

type alarmCycleMilestone struct {
	TenantId       string    `gorm:"primaryKey;size:128;not null"`
	CycleID        string    `gorm:"primaryKey;type:uuid;not null"`
	Kind           string    `gorm:"primaryKey;size:5;not null;check:chk_alarm_cycle_kind,kind IN ('ACK','CLEAR')"`
	OccurredAt     time.Time `gorm:"not null"`
	AcknowledgedBy *string   `gorm:"size:256"`
}

// alarmCycleLockBudget bounds each search for a moment to alter alarms. Two of them
// fit in the 150 seconds that the startup probe allows a pod, and a pod that restarts
// goes on where this stopped.
const alarmCycleLockBudget = 45 * time.Second

// NewAlarmCyclesSchema commits capture before indexing. The trigger is
// the commit marker: even a restart after a failed concurrent build must
// not take the cutover locks again. Migrations are serialized by the area.
func NewAlarmCyclesSchema() *gormigrate.Migration {
	return &gormigrate.Migration{ID: "20270415000001", Migrate: func(db *gorm.DB) error {
		var captured bool
		if err := db.Raw(`SELECT EXISTS (SELECT FROM pg_trigger
			WHERE tgrelid = '"device-management".alarms'::regclass AND tgname = 'record_alarm_cycle')`).Scan(&captured).Error; err != nil {
			return err
		}
		if !captured {
			if err := withAlarmDDL(db, createAlarmCycleTables, alarmCycleCaptureSQL); err != nil {
				return err
			}
		}
		// Index builds can wait for unrelated snapshots. Give them their
		// own budget, outside both the transaction and the short lock wait.
		ctx, cancel := context.WithTimeout(db.Statement.Context, 5*time.Minute)
		defer cancel()
		if err := retryOwnerMigration(ctx, func() error {
			return indexAlarmCycles(db.WithContext(ctx))
		}); err != nil {
			return err
		}
		// Release the writer-conflicting ADD lock before validation.
		var linked bool
		if err := db.Raw(`SELECT EXISTS (SELECT FROM pg_constraint
			WHERE conrelid = '"device-management".alarm_cycle_owners'::regclass
			  AND conname = 'fk_alarm_cycle_owner_alarm')`).Scan(&linked).Error; err != nil {
			return err
		}
		if !linked {
			if err := withAlarmDDL(db, refuseBusyAlarmOwners, `ALTER TABLE "device-management".alarm_cycle_owners
				ADD CONSTRAINT fk_alarm_cycle_owner_alarm FOREIGN KEY (tenant_id, live_alarm_id)
				REFERENCES "device-management".alarms(tenant_id, id) NOT VALID`); err != nil {
				return err
			}
		}
		return db.Exec(`ALTER TABLE "device-management".alarm_cycle_owners VALIDATE CONSTRAINT fk_alarm_cycle_owner_alarm`).Error
	}}
}

// withAlarmDDL runs prepare and ddl while alarms is locked against writers. The capture
// step otherwise touches only tables that it creates itself. The FK step also locks the
// owners table, see refuseBusyAlarmOwners.
func withAlarmDDL(db *gorm.DB, prepare func(*gorm.DB) error, ddl string) error {
	ctx, cancel := context.WithTimeout(db.Statement.Context, alarmCycleLockBudget)
	defer cancel()
	return rdb.AlterBusyTable(ctx, db, `"device-management".alarms`, func(tx *gorm.DB) error {
		if prepare != nil {
			if err := prepare(tx); err != nil {
				return err
			}
		}
		return tx.Exec(ddl).Error
	})
}

// refuseBusyAlarmOwners takes the owners lock of the FK step without waiting. A tenant
// purge deletes owners before alarms, so waiting for it here, with alarms already locked,
// would deadlock. The refusal releases alarms, and AlterBusyTable tries again.
func refuseBusyAlarmOwners(tx *gorm.DB) error {
	return tx.Exec(`LOCK TABLE "device-management".alarm_cycle_owners IN SHARE ROW EXCLUSIVE MODE NOWAIT`).Error
}

func createAlarmCycleTables(tx *gorm.DB) error {
	for _, table := range []any{&alarmCycleOwner{}, &alarmCycle{}, &alarmCycleMilestone{}} {
		if !tx.Migrator().HasTable(table) {
			if err := tx.Migrator().CreateTable(table); err != nil {
				return err
			}
		}
	}
	if err := addForeignKeyIfAbsent(tx, "alarm_cycles", "fk_alarm_cycles_alarm",
		`ALTER TABLE "device-management".alarm_cycles ADD CONSTRAINT fk_alarm_cycles_alarm
   FOREIGN KEY (tenant_id, alarm_id) REFERENCES "device-management".alarm_cycle_owners(tenant_id, alarm_id) NOT VALID`); err != nil {
		return err
	}
	if err := addForeignKeyIfAbsent(tx, "alarm_cycle_milestones", "fk_alarm_cycle_milestones_cycle",
		`ALTER TABLE "device-management".alarm_cycle_milestones ADD CONSTRAINT fk_alarm_cycle_milestones_cycle
   FOREIGN KEY (tenant_id, cycle_id) REFERENCES "device-management".alarm_cycles(tenant_id, cycle_id)
   ON DELETE CASCADE NOT VALID`); err != nil {
		return err
	}
	return nil
}

// The triggers look up an owner by (tenant_id, alarm_id) and a cycle by (tenant_id, cycle_id).
// Until PostgreSQL has statistics for these tables, it cannot tell the primary key from another
// index that holds one of those columns, and it may read every row of the tenant for one alarm.
// A session keeps such a plan. So every other index on owners and cycles is partial, on a
// condition that these two lookups do not imply, and PostgreSQL cannot use it for them. The
// IS NOT NULL conditions exclude no useful row. A lookup by that column implies them.
func indexAlarmCycles(conn *gorm.DB) error {
	if err := buildProbeIndex(conn, "idx_alarm_cycle_live", `"device-management".alarm_cycle_owners`, "(tenant_id, live_alarm_id) WHERE live_alarm_id IS NOT NULL"); err != nil {
		return err
	}
	// buildProbeIndex creates non-unique indexes only. Repair a
	// failed concurrent UNIQUE build before IF NOT EXISTS can skip it.
	var invalid bool
	if err := conn.Raw(`SELECT EXISTS (SELECT FROM pg_index
                WHERE indexrelid = to_regclass('"device-management".uix_alarms_cycle_owner')
                  AND NOT indisvalid)`).Scan(&invalid).Error; err != nil {
		return err
	}
	if invalid {
		if err := dropProbeIndex(conn, "uix_alarms_cycle_owner"); err != nil {
			return err
		}
	}
	if err := conn.Exec(`CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS uix_alarms_cycle_owner
                ON "device-management".alarms (tenant_id, id)`).Error; err != nil {
		return err
	}
	// The new index serves every query of the old one on tenant_id alone. The old one must go:
	// the foreign key check of an owner could choose it and read every alarm of the tenant.
	if err := dropProbeIndex(conn, `"idx_device-management_alarms_tenant_id"`); err != nil {
		return err
	}
	for _, index := range []struct{ name, table, keys string }{
		{"idx_alarm_cycles_alarm", "alarm_cycles", "(tenant_id, alarm_id, cycle_id) WHERE alarm_id IS NOT NULL"},
		{"idx_alarm_cycle_detached", "alarm_cycle_owners", "(tenant_id, alarm_id) WHERE live_alarm_id IS NULL"},
		{"idx_alarm_cycle_expiry", "alarm_cycle_milestones", "(tenant_id, occurred_at, cycle_id) WHERE kind = 'CLEAR'"},
	} {
		if err := buildProbeIndex(conn, index.name, `"device-management".`+index.table, index.keys); err != nil {
			return err
		}
	}
	return nil
}

const alarmCycleCaptureSQL = `
CREATE OR REPLACE FUNCTION "device-management".detach_alarm_cycles() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
  UPDATE "device-management".alarm_cycle_owners SET live_alarm_id = NULL
    WHERE tenant_id = OLD.tenant_id AND alarm_id = OLD.id;
  RETURN OLD;
END
$$;

CREATE OR REPLACE TRIGGER detach_alarm_cycles
BEFORE DELETE ON "device-management".alarms
FOR EACH ROW EXECUTE FUNCTION "device-management".detach_alarm_cycles();

-- A reverse FK would form a cycle the tenant purge cannot order.
-- Clear only the exact pointer being deleted, never a concurrent re-raise.
CREATE OR REPLACE FUNCTION "device-management".forget_alarm_cycle() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
  UPDATE "device-management".alarm_cycle_owners SET current_cycle_id = NULL
    WHERE tenant_id = OLD.tenant_id AND alarm_id = OLD.alarm_id AND current_cycle_id = OLD.cycle_id;
  RETURN NULL;
END
$$;

CREATE OR REPLACE TRIGGER forget_alarm_cycle
AFTER DELETE ON "device-management".alarm_cycles
FOR EACH ROW EXECUTE FUNCTION "device-management".forget_alarm_cycle();

-- Called under the alarm lock by the fenced backfill or the first
-- transition of a legacy row. Equal legacy timestamps are ambiguous.
CREATE OR REPLACE FUNCTION "device-management".seed_alarm_cycle(a "device-management".alarms, next_id uuid)
RETURNS uuid LANGUAGE plpgsql AS $$
DECLARE
  surviving uuid;
BEGIN
  IF a.deleted_at IS NULL AND (a.state = 'ACTIVE' OR
      (a.state = 'CLEARED' AND a.cleared_time <> a.raised_time)) THEN
    surviving := gen_random_uuid();
  END IF;
  INSERT INTO "device-management".alarm_cycle_owners (tenant_id, alarm_id, live_alarm_id, current_cycle_id)
    VALUES (a.tenant_id, a.id, a.id, coalesce(next_id, surviving))
    ON CONFLICT DO NOTHING;
  IF NOT FOUND OR surviving IS NULL THEN
    RETURN NULL;
  END IF;
  INSERT INTO "device-management".alarm_cycles
    (tenant_id, cycle_id, alarm_id, alarm_token, originator_type, originator_id,
     alarm_key, metric_key, severity, raised_at, scope_anchors, position_derived)
  VALUES (a.tenant_id, surviving, a.id, a.token, a.originator_type, a.originator_id,
          a.alarm_key, a.metric_key, a.severity, a.raised_time, a.scope_anchors, a.position_derived);
  IF a.acknowledged_time IS NOT NULL THEN
    INSERT INTO "device-management".alarm_cycle_milestones
      (tenant_id, cycle_id, kind, occurred_at, acknowledged_by)
    VALUES (a.tenant_id, surviving, 'ACK', a.acknowledged_time, a.acknowledged_by);
  END IF;
  IF a.state = 'CLEARED' THEN
    INSERT INTO "device-management".alarm_cycle_milestones
      (tenant_id, cycle_id, kind, occurred_at)
    VALUES (a.tenant_id, surviving, 'CLEAR', a.cleared_time);
  END IF;
  RETURN surviving;
END
$$;

-- Live writers take locks in alarm, owner, cycle order. Old pods also
-- insert alarms, so the INSERT trigger creates even a resolve-first
-- owner. Preserve OLD before the first state, ACK or severity transition.
-- A classifier-only UPDATE never seeds history.
CREATE OR REPLACE FUNCTION "device-management".record_alarm_cycle() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
  next_id uuid;
  ack boolean := NEW.acknowledged AND (TG_OP = 'INSERT' OR NOT OLD.acknowledged);
  cleared boolean := NEW.state = 'CLEARED' AND OLD.state = 'ACTIVE';
BEGIN
  IF TG_OP = 'INSERT' OR (OLD.state = 'CLEARED' AND NEW.state = 'ACTIVE') THEN
    IF NEW.state = 'ACTIVE' THEN
      next_id := gen_random_uuid();
    END IF;
    -- Exactly one branch supplies the new pointer. On a legacy re-raise
    -- seed OLD with the new pointer even if OLD has no surviving cycle.
    WITH created AS (
      INSERT INTO "device-management".alarm_cycle_owners (tenant_id, alarm_id, live_alarm_id, current_cycle_id)
        SELECT NEW.tenant_id, NEW.id, NEW.id, next_id WHERE TG_OP = 'INSERT'
        RETURNING current_cycle_id
    ), advanced AS (
      UPDATE "device-management".alarm_cycle_owners SET current_cycle_id = next_id
        WHERE TG_OP = 'UPDATE' AND tenant_id = NEW.tenant_id AND alarm_id = NEW.id
        RETURNING current_cycle_id
    ), legacy AS MATERIALIZED (
      SELECT "device-management".seed_alarm_cycle(OLD, next_id)
        WHERE TG_OP = 'UPDATE' AND NOT EXISTS (SELECT FROM advanced)
    )
    INSERT INTO "device-management".alarm_cycles
      (tenant_id, cycle_id, alarm_id, alarm_token, originator_type, originator_id,
       alarm_key, metric_key, severity, raised_at, scope_anchors, position_derived)
    SELECT NEW.tenant_id, current_cycle_id, NEW.id, NEW.token, NEW.originator_type, NEW.originator_id,
           NEW.alarm_key, NEW.metric_key, NEW.severity, NEW.raised_time, NEW.scope_anchors, NEW.position_derived
      FROM (SELECT current_cycle_id FROM created
            UNION ALL SELECT current_cycle_id FROM advanced
            UNION ALL SELECT next_id FROM legacy) starts
      WHERE current_cycle_id IS NOT NULL;
    IF NOT ack OR next_id IS NULL THEN
      RETURN NULL;
    END IF;
  ELSIF NOT ack AND NOT cleared THEN
    -- Severity alone still has to preserve the original legacy snapshot.
    PERFORM "device-management".seed_alarm_cycle(OLD, NULL)
      WHERE NOT EXISTS (SELECT FROM "device-management".alarm_cycle_owners
        WHERE tenant_id = NEW.tenant_id AND alarm_id = NEW.id FOR KEY SHARE);
    RETURN NULL;
  END IF;

  -- Read the owner once. A NULL pointer or a parent lost to expiry
  -- suppresses the facts. Only an absent owner seeds OLD. That parent is
  -- ours and invisible to this statement's snapshot, so use its returned ID.
  WITH owner AS MATERIALIZED (
    SELECT current_cycle_id FROM "device-management".alarm_cycle_owners
      WHERE tenant_id = NEW.tenant_id AND alarm_id = NEW.id FOR KEY SHARE
  ), parent AS MATERIALIZED (
    SELECT CASE WHEN EXISTS (SELECT FROM owner) THEN
      (SELECT cycle_id FROM "device-management".alarm_cycles
        WHERE tenant_id = NEW.tenant_id AND cycle_id = (SELECT current_cycle_id FROM owner)
        FOR KEY SHARE)
    ELSE "device-management".seed_alarm_cycle(OLD, NULL) END AS cycle_id
  )
  INSERT INTO "device-management".alarm_cycle_milestones
    (tenant_id, cycle_id, kind, occurred_at, acknowledged_by)
  SELECT NEW.tenant_id, cycle_id, kind, occurred_at, acknowledged_by
    FROM parent CROSS JOIN (VALUES
      ('ACK', NEW.acknowledged_time, NEW.acknowledged_by, ack),
      ('CLEAR', NEW.cleared_time, NULL, cleared)
    ) AS facts(kind, occurred_at, acknowledged_by, happened)
    WHERE cycle_id IS NOT NULL AND happened;
  RETURN NULL;
END
$$;

CREATE OR REPLACE TRIGGER record_alarm_cycle
AFTER INSERT ON "device-management".alarms
FOR EACH ROW EXECUTE FUNCTION "device-management".record_alarm_cycle();

CREATE OR REPLACE TRIGGER record_alarm_transition
AFTER UPDATE OF state, acknowledged, severity ON "device-management".alarms
FOR EACH ROW WHEN (OLD.state IS DISTINCT FROM NEW.state OR (NEW.acknowledged AND NOT OLD.acknowledged)
                   OR OLD.severity IS DISTINCT FROM NEW.severity)
EXECUTE FUNCTION "device-management".record_alarm_cycle();

-- The stale-position BEFORE trigger can also turn false into unknown.
-- Withhold on either transition, never relaxing a historical verdict.
CREATE OR REPLACE FUNCTION "device-management".withhold_alarm_cycle() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
  UPDATE "device-management".alarm_cycles SET position_derived = NEW.position_derived
    WHERE tenant_id = NEW.tenant_id AND cycle_id = (
      SELECT current_cycle_id FROM "device-management".alarm_cycle_owners
      WHERE tenant_id = NEW.tenant_id AND alarm_id = NEW.id FOR KEY SHARE)
      AND position_derived IS NOT TRUE AND position_derived IS DISTINCT FROM NEW.position_derived;
  RETURN NULL;
END
$$;

CREATE OR REPLACE TRIGGER withhold_alarm_cycle
AFTER UPDATE ON "device-management".alarms
FOR EACH ROW WHEN (NEW.position_derived IS NOT FALSE
                   AND OLD.position_derived IS DISTINCT FROM NEW.position_derived)
EXECUTE FUNCTION "device-management".withhold_alarm_cycle();

CREATE OR REPLACE FUNCTION "device-management".reject_alarm_history_update() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
  IF TG_TABLE_NAME = 'alarm_cycles' THEN
    IF OLD.position_derived IS NOT TRUE AND NEW.position_derived IS NOT FALSE
       AND OLD.position_derived IS DISTINCT FROM NEW.position_derived THEN
      OLD.position_derived := NEW.position_derived;
      IF NEW IS NOT DISTINCT FROM OLD THEN
        RETURN NEW;
      END IF;
    END IF;
  END IF;
  RAISE EXCEPTION 'alarm history cannot be rewritten' USING ERRCODE = '55000';
END
$$;

CREATE OR REPLACE TRIGGER immutable_alarm_cycle
BEFORE UPDATE ON "device-management".alarm_cycles
FOR EACH ROW EXECUTE FUNCTION "device-management".reject_alarm_history_update();

CREATE OR REPLACE TRIGGER immutable_alarm_cycle_milestone
BEFORE UPDATE ON "device-management".alarm_cycle_milestones
FOR EACH ROW EXECUTE FUNCTION "device-management".reject_alarm_history_update();
`
