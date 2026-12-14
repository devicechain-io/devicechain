// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"

	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewDispatchWriterSchema())

// This function is the migration's snapshot. Only a writer that checked
// this claim under the policy and coverage locks can spend its verdict.
// A legacy confirmation must see an error so the transport retries it.
const dispatchWriterSource = `
DECLARE
  active_epoch bigint;
  active_revision bigint;
  previous_tenant text;
  checked_at timestamptz;
BEGIN
  IF TG_TABLE_NAME = 'command_control_verdicts' THEN
    PERFORM pg_advisory_xact_lock(hashtext(NEW.tenant_id), hashtext(NEW.device));
    RETURN NEW;
  END IF;
  IF NEW.status IS DISTINCT FROM 'SENT' THEN
    RETURN NEW;
  END IF;
  IF TG_OP = 'UPDATE' THEN
    IF OLD.status = 'SENT' AND NEW.dispatch_nonce IS NOT DISTINCT FROM OLD.dispatch_nonce THEN
      RETURN NEW;
    END IF;
    previous_tenant := OLD.tenant_id;
  END IF;
  IF EXISTS (SELECT 1 FROM "command-delivery".control_activation_stages
             WHERE tenant_id IN (previous_tenant, NEW.tenant_id)) THEN
    IF OLD.status = 'SENT' THEN
      RAISE EXCEPTION 'dispatch confirmation pending activation' USING ERRCODE = '40001';
    END IF;
    RETURN NULL;
  END IF;
  SELECT p.activation_epoch, p.revision INTO active_epoch, active_revision
  FROM "command-delivery".control_admission_policies p
  WHERE p.tenant_id IN (previous_tenant, NEW.tenant_id) AND p.effective = 'ENFORCE'
  LIMIT 1 FOR SHARE;
  IF NOT FOUND THEN
    RETURN NEW;
  END IF;
  IF current_setting('dc.dispatch_nonce', true) IS DISTINCT FROM NEW.dispatch_nonce THEN
    IF OLD.status = 'SENT' THEN
      RAISE EXCEPTION 'dispatch confirmation requires admission' USING ERRCODE = '40001';
    END IF;
    RETURN NULL;
  END IF;
  IF TG_OP = 'INSERT' OR active_epoch IS NULL OR active_epoch <= 0 OR active_revision <= 0 THEN
    RETURN NULL;
  END IF;
  IF NOT EXISTS (
    SELECT 1 FROM pg_catalog.pg_trigger
    WHERE tgrelid = '"command-delivery".command_control_verdicts'::regclass
      AND tgname = 'dc_lock_dispatch_coverage' AND tgenabled = 'A' AND tgtype = 23
      AND tgfoid = '"command-delivery".dc_require_dispatch_control_v2()'::regprocedure
  ) THEN
    RETURN NULL;
  END IF;
  PERFORM pg_advisory_xact_lock(hashtext(OLD.tenant_id), hashtext(OLD.device_token));
  checked_at := clock_timestamp();
  IF NEW.dispatch_nonce IS NOT NULL AND NEW.dispatch_nonce <> ''
     AND NEW.dispatch_nonce IS DISTINCT FROM OLD.dispatch_nonce
     AND (NEW.tenant_id, NEW.id, NEW.token, NEW.created_at, NEW.device_token, NEW.name,
          NEW.origin_class, NEW.control_kind, NEW.control_writer, NEW.batch_id)
         IS NOT DISTINCT FROM
         (OLD.tenant_id, OLD.id, OLD.token, OLD.created_at, OLD.device_token, OLD.name,
          OLD.origin_class, OLD.control_kind, OLD.control_writer, OLD.batch_id)
     AND EXISTS (
      SELECT 1 FROM "command-delivery".command_control_verdicts v
      JOIN "command-delivery".command_control_floors f
        USING (tenant_id, placement_epoch, incarnation, generation, coverage_epoch, source_epoch)
      CROSS JOIN LATERAL (
        SELECT regexp_replace(v.decision::jsonb ->> 'ObservedAt', '([.][0-9]{6})[0-9]+', '\1')::timestamptz AS observed,
               (v.decision::jsonb ->> 'ValidUntil')::timestamptz AS expires
      ) times
      WHERE v.tenant_id = OLD.tenant_id AND v.command_id = OLD.id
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
  RETURN NULL;
END;
`

// NewDispatchWriterSchema restores the exact disabled v1.16 guard for
// overlapping readiness probes. The new writer and coverage triggers
// share their own function and ship disabled in the same atomic DDL.
func NewDispatchWriterSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270305000000",
		Migrate: func(tx *gorm.DB) error {
			if tx.Dialector.Name() != "postgres" {
				return nil
			}
			return tx.Exec(`CREATE OR REPLACE FUNCTION "command-delivery".dc_require_dispatch_control() RETURNS trigger
LANGUAGE plpgsql AS $control$` + dispatchGuardFunctionSource + `$control$;
CREATE OR REPLACE FUNCTION "command-delivery".dc_require_dispatch_control_v2() RETURNS trigger
LANGUAGE plpgsql AS $control$` + dispatchWriterSource + `$control$;
CREATE OR REPLACE TRIGGER dc_enforce_dispatch_control_v2
  BEFORE INSERT OR UPDATE ON "command-delivery".commands
  FOR EACH ROW EXECUTE FUNCTION "command-delivery".dc_require_dispatch_control_v2();
ALTER TABLE "command-delivery".commands DISABLE TRIGGER dc_enforce_dispatch_control_v2;
CREATE OR REPLACE TRIGGER dc_lock_dispatch_coverage
  BEFORE INSERT OR UPDATE ON "command-delivery".command_control_verdicts
  FOR EACH ROW EXECUTE FUNCTION "command-delivery".dc_require_dispatch_control_v2();
ALTER TABLE "command-delivery".command_control_verdicts DISABLE TRIGGER dc_lock_dispatch_coverage`).Error
		},
		Rollback: func(*gorm.DB) error {
			return errors.New("the dormant dispatch writer guard survives binary rollback")
		},
	}
}
