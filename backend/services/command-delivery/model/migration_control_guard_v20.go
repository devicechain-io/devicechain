// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"

	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewCommandGuardV20())

type commandPolicyV20Snapshot struct {
	TenantID, Requested, Effective string
	Revision                       int64
	ActivationEpoch                *int64
}

type commandStageV20Snapshot struct {
	TenantID                        string
	PreparedEpoch, PreparedRevision int64
}

type commandGrantV20Snapshot struct {
	TenantID, Token, DeviceToken, Name, Status                         string
	ID                                                                 int64
	BatchID                                                            *int64
	BatchToken, OriginClass, ControlKind, ControlWriter, DispatchNonce *string
}

// Share the first-transition fence with PREPARE even when no stage or
// projection exists. Never infer inheritance from a lost projection or
// a lost identity. The latest release must describe this exact operation.
const ownerVarsV20 = `
  active_epoch bigint;
  active_revision bigint;
  owner_placement bigint;
  owner_erasure bigint;
  owner_tenant text;
  unguarded boolean;
  released boolean;`

const ownerCheckV20 = `
  PERFORM pg_advisory_xact_lock_shared(hashtextextended(owner_tenant, 20270405000106));
  unguarded := NOT EXISTS (SELECT 1 FROM "command-delivery".control_activation_identities WHERE tenant_id = owner_tenant)
    AND NOT EXISTS (SELECT 1 FROM "command-delivery".control_activation_releases WHERE tenant_id = owner_tenant)
    AND NOT EXISTS (SELECT 1 FROM "command-delivery".control_activation_stages WHERE tenant_id = owner_tenant)
    AND NOT EXISTS (SELECT 1 FROM "command-delivery".control_admission_policies
                    WHERE tenant_id = owner_tenant AND effective = 'ENFORCE');
  IF NOT unguarded THEN
    SELECT p.activation_epoch, p.revision, i.placement_epoch, i.erasure_epoch,
           (s.tenant_id IS NULL AND i.state = 'RELEASED' AND i.target = p.effective
            AND (i.incarnation, i.placement_group, i.placement_epoch, i.erasure_epoch, i.epoch,
                 i.revision, i.request_id, i.target, i.binding_hash, i.released_at) =
                (r.incarnation, r.placement_group, r.placement_epoch, r.erasure_epoch, r.epoch,
                 r.revision, r.request_id, r.target, r.binding_hash, r.released_at)
            AND r.release_hash = sha256(r.authorization)
            AND i.erasure_epoch = COALESCE((SELECT CASE WHEN completed_at IS NULL THEN -1
                  ELSE (extract(epoch FROM epoch) * 1000000)::bigint END
                  FROM "command-delivery".purged_tenants WHERE token = owner_tenant
                  ORDER BY (completed_at IS NULL) DESC, epoch DESC LIMIT 1), 0)
            AND ((p.effective = 'ENFORCE' AND p.activation_epoch = i.epoch AND p.revision = i.revision)
              OR (p.effective = 'SHADOW' AND p.activation_epoch IS NULL AND p.revision >= i.revision))) IS TRUE
      INTO active_epoch, active_revision, owner_placement, owner_erasure, released
      FROM (VALUES (owner_tenant)) t(tenant_id)
      LEFT JOIN "command-delivery".control_admission_policies p USING (tenant_id)
      LEFT JOIN "command-delivery".control_activation_stages s USING (tenant_id)
      LEFT JOIN "command-delivery".control_activation_identities i USING (tenant_id)
      LEFT JOIN LATERAL (SELECT * FROM "command-delivery".control_activation_releases
                         WHERE tenant_id = owner_tenant ORDER BY incarnation DESC, epoch DESC LIMIT 1) r ON true;
    unguarded := released AND active_epoch IS NULL;
  END IF;`

// Enqueue is judged once per statement and tenant, after the rows are in: a
// batch of commands costs one lookup, and a refusal undoes the statement. No
// answer is kept between statements, so there is nothing to go stale.
const enqueueSourceV20 = `
DECLARE` + ownerVarsV20 + `
  marker text := current_setting('dc.control_enqueue', true);
BEGIN
  FOR owner_tenant IN SELECT DISTINCT tenant_id FROM inserted ORDER BY tenant_id LOOP` + ownerCheckV20 + `
    CONTINUE WHEN unguarded;
    IF released AND TG_TABLE_NAME = 'command_batches' THEN
      released := NOT EXISTS (SELECT 1 FROM inserted n WHERE n.tenant_id = owner_tenant
        AND (n.token <> '' AND marker = jsonb_build_array(
          owner_tenant, active_epoch, active_revision, 'batch', n.token)::text) IS NOT TRUE);
    ELSIF released THEN
      released := NOT EXISTS (SELECT 1 FROM inserted n
        LEFT JOIN "command-delivery".command_batches b
          ON b.tenant_id = n.tenant_id AND b.id = n.batch_id AND b.token = n.batch_token
        CROSS JOIN LATERAL (SELECT CASE WHEN n.batch_id IS NULL THEN 'direct' ELSE 'batch' END AS path,
                                   CASE WHEN n.batch_id IS NULL THEN n.token ELSE b.token END AS token) admitted
        WHERE n.tenant_id = owner_tenant
          AND (admitted.token <> '' AND marker = jsonb_build_array(
            owner_tenant, active_epoch, active_revision, admitted.path, admitted.token)::text) IS NOT TRUE);
    END IF;
    IF released IS NOT TRUE THEN
      RAISE EXCEPTION 'command enqueue requires admission' USING ERRCODE = '40001';
    END IF;
  END LOOP;
  RETURN NULL;
END;
`

const dispatchSourceV20 = `
DECLARE` + ownerVarsV20 + `
  checked_at timestamptz;
BEGIN
  IF TG_TABLE_NAME = 'command_control_verdicts' THEN
    IF TG_OP = 'UPDATE' AND (NEW.tenant_id, NEW.device, NEW.command_id, NEW.placement_epoch, NEW.incarnation)
       IS DISTINCT FROM (OLD.tenant_id, OLD.device, OLD.command_id, OLD.placement_epoch, OLD.incarnation) THEN
      RAISE EXCEPTION 'cannot move command coverage' USING ERRCODE = '40001';
    END IF;
    PERFORM pg_advisory_xact_lock(hashtext(NEW.tenant_id), hashtext(NEW.device));
    RETURN NEW;
  END IF;
  IF TG_OP = 'INSERT' AND NEW.status <> 'SENT' THEN
    RETURN NEW;
  END IF;
  IF TG_OP = 'UPDATE' AND NEW.tenant_id IS DISTINCT FROM OLD.tenant_id THEN
    RAISE EXCEPTION 'cannot move command between tenants' USING ERRCODE = '40001';
  END IF;
  IF TG_OP = 'UPDATE' AND NEW.status <> 'SENT' AND
     (NEW.id, NEW.token, NEW.created_at, NEW.device_token, NEW.device_incarnation, NEW.name, NEW.payload,
      NEW.origin_class, NEW.control_kind, NEW.control_writer, NEW.batch_id, NEW.batch_token)
     IS NOT DISTINCT FROM
     (OLD.id, OLD.token, OLD.created_at, OLD.device_token, OLD.device_incarnation, OLD.name, OLD.payload,
      OLD.origin_class, OLD.control_kind, OLD.control_writer, OLD.batch_id, OLD.batch_token) THEN
    RETURN NEW;
  END IF;
  owner_tenant := NEW.tenant_id;` + ownerCheckV20 + `
  IF unguarded THEN
    RETURN NEW;
  END IF;
  IF TG_OP = 'INSERT' THEN
    RETURN NULL;
  END IF;
  IF (NEW.id, NEW.token, NEW.created_at, NEW.device_token, NEW.device_incarnation, NEW.name, NEW.payload,
      NEW.origin_class, NEW.control_kind, NEW.control_writer, NEW.batch_id, NEW.batch_token)
     IS DISTINCT FROM
     (OLD.id, OLD.token, OLD.created_at, OLD.device_token, OLD.device_incarnation, OLD.name, OLD.payload,
      OLD.origin_class, OLD.control_kind, OLD.control_writer, OLD.batch_id, OLD.batch_token) THEN
    RAISE EXCEPTION 'cannot move protected command' USING ERRCODE = '40001';
  END IF;
  IF OLD.status = 'SENT' AND NEW.dispatch_nonce IS NOT DISTINCT FROM OLD.dispatch_nonce
     AND NEW.sent_time IS NOT DISTINCT FROM OLD.sent_time
     AND NEW.delivery_attempts IS NOT DISTINCT FROM OLD.delivery_attempts
     AND NEW.delivered_time IS NOT NULL AND OLD.delivered_time IS NULL THEN
    RETURN NEW;
  END IF;
  IF released AND OLD.status IN ('QUEUED','HELD','PARKED','SENT')
     AND NEW.dispatch_nonce IS NOT NULL AND NEW.dispatch_nonce <> ''
     AND NEW.dispatch_nonce IS DISTINCT FROM OLD.dispatch_nonce
     AND current_setting('dc.dispatch_nonce', true) = NEW.dispatch_nonce
     AND EXISTS (SELECT 1 FROM pg_catalog.pg_trigger
       WHERE tgrelid = '"command-delivery".command_control_verdicts'::regclass
         AND tgname = 'dc_lock_dispatch_coverage' AND tgenabled = 'A' AND tgtype = 23
         AND tgqual IS NULL AND tgattr::text = '' AND tgnargs = 0
         AND tgfoid = '"command-delivery".dc_require_dispatch_control_v2()'::regprocedure) THEN
    PERFORM pg_advisory_xact_lock(hashtext(OLD.tenant_id), hashtext(OLD.device_token));
    PERFORM 1 FROM "command-delivery".command_control_floors f
      WHERE f.tenant_id = OLD.tenant_id AND f.placement_epoch = owner_placement
        AND f.incarnation = owner_erasure FOR SHARE;
    PERFORM 1 FROM "command-delivery".command_control_verdicts v
      WHERE v.tenant_id = OLD.tenant_id AND v.command_id = OLD.id
        AND v.placement_epoch = owner_placement AND v.incarnation = owner_erasure FOR SHARE;
    checked_at := clock_timestamp();
    IF EXISTS (
      SELECT 1 FROM "command-delivery".command_control_verdicts v
      JOIN "command-delivery".command_control_floors f
        USING (tenant_id, placement_epoch, incarnation, generation, coverage_epoch, source_epoch)
      CROSS JOIN LATERAL (
        SELECT regexp_replace(v.decision::jsonb ->> 'ObservedAt', '([.][0-9]{6})[0-9]+', '\1')::timestamptz AS observed,
               (v.decision::jsonb ->> 'ValidUntil')::timestamptz AS expires
      ) times
      WHERE v.tenant_id = OLD.tenant_id AND v.command_id = OLD.id
        AND v.placement_epoch = owner_placement AND v.incarnation = owner_erasure
        AND v.token = OLD.token AND v.created_at = OLD.created_at
        AND v.device = OLD.device_token AND v.point = OLD.name
        AND v.class = CASE WHEN OLD.origin_class IN ('EMERGENCY', 'SAFETY', 'MANUAL', 'SCHEDULE')
                           THEN OLD.origin_class ELSE 'OPTIMIZATION' END
        AND v.kind = COALESCE(OLD.control_kind, CASE WHEN OLD.batch_id IS NULL THEN 'DIRECT' ELSE 'BULK' END)
        AND v.writer = CASE WHEN OLD.control_kind IS NULL THEN '' ELSE COALESCE(OLD.control_writer, '') END
        AND v.status = OLD.status AND v.dispatch_nonce IS NOT DISTINCT FROM OLD.dispatch_nonce
        AND v.activation_epoch = active_epoch AND v.policy_revision = active_revision
        AND ((f.presence = 'ABSENT' AND f.generation = 0 AND f.coverage_epoch = 0)
          OR (f.presence = 'PRESENT' AND f.generation > 0 AND f.coverage_epoch >= 0))
        AND f.synced_at > checked_at - interval '2 seconds'
        AND f.synced_at <= checked_at + interval '250 milliseconds'
        AND f.observed_at > checked_at - interval '2 seconds'
        AND f.observed_at <= checked_at + interval '250 milliseconds'
        AND v.refresh_after > checked_at
        AND v.read_at > checked_at - interval '2 seconds'
        AND v.read_at <= checked_at + interval '250 milliseconds'
        AND v.decision::jsonb ->> 'ObservedAt' ~ '^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}([.][0-9]+)?(Z|[-+][0-9]{2}:[0-9]{2})$'
        AND v.decision::jsonb ->> 'ValidUntil' ~ '^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}([.][0-9]+)?(Z|[-+][0-9]{2}:[0-9]{2})$'
        AND observed = v.read_at AND expires > checked_at AND expires > observed
        AND isfinite(expires)
        AND v.decision::jsonb -> 'Generation' = to_jsonb(f.generation)
        AND v.decision::jsonb -> 'FloorCoverageEpoch' = to_jsonb(f.coverage_epoch)
        AND v.decision::jsonb ->> 'Result' IN ('ADMITTED', 'MANUAL_OVER_HOLD')
        AND jsonb_typeof(v.decision::jsonb -> 'DeviceCoverage') = 'object'
        AND jsonb_typeof(v.decision::jsonb #> '{DeviceCoverage,Device}') = 'number'
        AND v.decision::jsonb #>> '{DeviceCoverage,Device}' ~ '^[1-9][0-9]*$'
        AND (v.decision::jsonb #>> '{DeviceCoverage,Device}')::numeric <= 18446744073709551615
        AND jsonb_typeof(v.decision::jsonb #> '{DeviceCoverage,Generation}') = 'number'
        AND v.decision::jsonb #>> '{DeviceCoverage,Generation}' ~ '^[0-9]+$'
        AND (v.decision::jsonb #>> '{DeviceCoverage,Generation}')::numeric <= 9223372036854775807
        AND jsonb_typeof(v.decision::jsonb -> 'CoverageEpoch') = 'string'
        AND v.decision::jsonb ->> 'CoverageEpoch' <> ''
        AND NOT EXISTS (
          SELECT 1 FROM "command-delivery".command_control_verdicts peer
          WHERE peer.tenant_id = v.tenant_id AND peer.device = v.device AND peer.command_id <> v.command_id
            AND peer.placement_epoch = v.placement_epoch AND peer.incarnation = v.incarnation
            AND peer.generation = v.generation AND peer.coverage_epoch = v.coverage_epoch
            AND peer.source_epoch = v.source_epoch AND peer.refresh_after > checked_at
            AND (peer.decision::jsonb -> 'DeviceCoverage' IS DISTINCT FROM v.decision::jsonb -> 'DeviceCoverage'
              OR peer.decision::jsonb ->> 'CoverageEpoch' IS DISTINCT FROM v.decision::jsonb ->> 'CoverageEpoch')
        )
      FOR SHARE OF f, v
    ) THEN
      RETURN NEW;
    END IF;
  END IF;
  IF OLD.status = 'SENT' THEN
    RAISE EXCEPTION 'dispatch confirmation requires admission' USING ERRCODE = '40001';
  END IF;
  RETURN NULL;
END;
`

const commandPolicySwap = `ALTER TABLE "command-delivery".control_admission_policies
  DROP CONSTRAINT control_guard_shadow_only,
  DROP CONSTRAINT control_admission_policies_requested_check,
  DROP CONSTRAINT control_admission_policies_effective_check,
  ADD CONSTRAINT control_admission_policies_requested_check CHECK (requested IN ('INHERIT','SHADOW','ENFORCE')),
  ADD CONSTRAINT control_admission_policies_effective_check CHECK (effective IN ('SHADOW','ENFORCE')),
  ADD CONSTRAINT control_policy_stamp_v20 CHECK (
    (effective = 'SHADOW' AND requested IN ('INHERIT','SHADOW') AND activation_epoch IS NULL AND revision >= 0)
    OR (effective = 'ENFORCE' AND requested = 'ENFORCE' AND activation_epoch IS NOT NULL AND activation_epoch > 0 AND revision > 0))`

const commandGuardSwap = `CREATE OR REPLACE FUNCTION "command-delivery".dc_require_dispatch_control_v2() RETURNS trigger
LANGUAGE plpgsql AS $control$` + dispatchSourceV20 + `$control$;
CREATE TRIGGER dc_require_control_enqueue AFTER INSERT ON "command-delivery".commands
  REFERENCING NEW TABLE AS inserted FOR EACH STATEMENT EXECUTE FUNCTION "command-delivery".dc_require_control_enqueue();
ALTER TABLE "command-delivery".commands ENABLE ALWAYS TRIGGER dc_require_control_enqueue`

const batchGuardSwap = `CREATE FUNCTION "command-delivery".dc_require_control_enqueue() RETURNS trigger
LANGUAGE plpgsql AS $control$` + enqueueSourceV20 + `$control$;
CREATE TRIGGER dc_require_control_batch_enqueue AFTER INSERT ON "command-delivery".command_batches
  REFERENCING NEW TABLE AS inserted FOR EACH STATEMENT EXECUTE FUNCTION "command-delivery".dc_require_control_enqueue();
ALTER TABLE "command-delivery".command_batches ENABLE ALWAYS TRIGGER dc_require_control_batch_enqueue`

type commandGuardStep int

const (
	bridgeGuard commandGuardStep = iota
	batchGuard
	dispatchGuard
	completeGuard
)

// Keep the SHADOW-only constraint until both enqueue paths and dispatch
// are guarded. The area advisory lock serializes installers. The probes only
// choose which exact catalog to verify, never authorize repairing drift.
func NewCommandGuardV20() *gormigrate.Migration {
	const id = "20270405000107"
	verified := commandMigrationV20(id, func(tx *gorm.DB) error { return inspectCommandGuard(tx, completeGuard) })
	return &gormigrate.Migration{ID: id, Rollback: verified.Rollback, Migrate: func(db *gorm.DB) error {
		if db.Dialector.Name() != "postgres" {
			return nil
		}
		// 110 replaces the dispatch function atomically with the gate
		// tables. A lost 107 marker must verify the entire successor.
		var successor bool
		if err := db.Raw(`SELECT to_regclass('"command-delivery".command_dispatch_gates') IS NOT NULL
			OR to_regclass('"command-delivery".command_dispatch_reservations') IS NOT NULL
			OR to_regclass('"command-delivery".control_handoff_receipts') IS NOT NULL`).Row().Scan(&successor); err != nil {
			return err
		}
		if successor {
			return commandMigrationV20(id, inspectHandoffGuard).Migrate(db)
		}
		var step commandGuardStep
		if err := db.Raw(`SELECT CASE
   WHEN EXISTS (SELECT FROM pg_constraint WHERE conrelid='"command-delivery".control_admission_policies'::regclass AND conname='control_policy_stamp_v20') THEN ?::int
   WHEN EXISTS (SELECT FROM pg_trigger WHERE tgrelid='"command-delivery".commands'::regclass AND tgname='dc_require_control_enqueue') THEN ?::int
   WHEN EXISTS (SELECT FROM pg_trigger WHERE tgrelid='"command-delivery".command_batches'::regclass AND tgname='dc_require_control_batch_enqueue') THEN ?::int
   ELSE ?::int END`, completeGuard, dispatchGuard, batchGuard, bridgeGuard).Row().Scan(&step); err != nil {
			return err
		}
		if step == completeGuard {
			return verified.Migrate(db)
		}
		if step < dispatchGuard {
			state, err := dispatchGuardV118().Inspect(db)
			if err != nil {
				return err
			}
			if state != controljournal.GuardArmed {
				return errors.New("unexpected command guard predecessor: " + state)
			}
		}
		if err := inspectCommandGuard(db, step); err != nil {
			return err
		}
		ctx := db.Statement.Context
		if step < batchGuard {
			if err := rdb.AlterBusyTable(ctx, db, writerSchema+"command_batches", func(tx *gorm.DB) error {
				return tx.Exec(batchGuardSwap).Error
			}); err != nil {
				return err
			}
		}
		if step < dispatchGuard {
			// The two triggers share one function. Drain old verdict writers
			// (which did not take the device lock) together with dispatch.
			// Purge deletes verdicts before commands. The verdict worker only
			// reads commands, which SHARE ROW EXCLUSIVE permits.
			if err := rdb.AlterBusyTables(ctx, db, rdb.ShareRowExclusive, []string{writerSchema + "command_control_verdicts", writerSchema + "commands"}, func(tx *gorm.DB) error {
				return tx.Exec(commandGuardSwap).Error
			}); err != nil {
				return err
			}
		}
		return rdb.AlterBusyTables(ctx, db, rdb.AccessExclusive, []string{writerSchema + "control_admission_policies"}, func(tx *gorm.DB) error {
			if err := tx.Exec(commandPolicySwap).Error; err != nil {
				return err
			}
			return inspectCommandGuard(tx, completeGuard)
		})
	}}
}
