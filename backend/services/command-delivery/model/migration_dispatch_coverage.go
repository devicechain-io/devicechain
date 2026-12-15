// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"

	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// The coverage DDL replaces the guard body that v1.16 readiness probes compare
// verbatim, and the writer migration restores it. Registered with the writer
// DDL in the same transaction, an overlapping v1.16 pod never sees the body in
// between. The writer migration keeps its own ID and still runs on its own, for
// a database that recorded coverage before the two were joined.
var _ = MigrationChain.Register(withDispatchWriter(NewDispatchCoverageSchema()))

func withDispatchWriter(coverage *gormigrate.Migration) *gormigrate.Migration {
	migrate := coverage.Migrate
	coverage.Migrate = func(db *gorm.DB) error {
		return db.Transaction(func(tx *gorm.DB) error {
			if err := migrate(tx); err != nil {
				return err
			}
			return NewDispatchWriterSchema().Migrate(tx)
		})
	}
	return coverage
}

// Both disabled triggers use this snapshot. Once enabled, even a legacy
// worker's upsert takes the same device lock as dispatchAdmission. The
// separate statement after the lock sees any writer that committed first.
const dispatchCoverageSource = `
DECLARE
  active_epoch bigint;
  active_revision bigint;
  previous_tenant text;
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
    RETURN NULL;
  END IF;
  SELECT p.activation_epoch, p.revision INTO active_epoch, active_revision
  FROM "command-delivery".control_admission_policies p
  WHERE p.tenant_id IN (previous_tenant, NEW.tenant_id) AND p.effective = 'ENFORCE'
  LIMIT 1 FOR SHARE;
  IF NOT FOUND THEN
    RETURN NEW;
  END IF;
  IF TG_OP = 'INSERT' OR active_epoch IS NULL OR active_epoch <= 0 OR active_revision <= 0 THEN
    RETURN NULL;
  END IF;
  IF NOT EXISTS (
    SELECT 1 FROM pg_catalog.pg_trigger
    WHERE tgrelid = '"command-delivery".command_control_verdicts'::regclass
      AND tgname = 'dc_lock_dispatch_coverage' AND tgenabled = 'A' AND tgtype = 23
      AND tgfoid = '"command-delivery".dc_require_dispatch_control()'::regprocedure
  ) THEN
    RETURN NULL;
  END IF;
  PERFORM pg_advisory_xact_lock(hashtext(OLD.tenant_id), hashtext(OLD.device_token));
  IF NEW.dispatch_nonce IS NOT NULL AND NEW.dispatch_nonce <> ''
     AND NEW.dispatch_nonce IS DISTINCT FROM OLD.dispatch_nonce
     AND (NEW.tenant_id, NEW.id, NEW.token, NEW.created_at, NEW.device_token, NEW.name,
          NEW.origin_class, NEW.control_kind, NEW.control_writer)
         IS NOT DISTINCT FROM
         (OLD.tenant_id, OLD.id, OLD.token, OLD.created_at, OLD.device_token, OLD.name,
          OLD.origin_class, OLD.control_kind, OLD.control_writer)
     AND EXISTS (
      SELECT 1 FROM "command-delivery".command_control_verdicts v
      JOIN "command-delivery".command_control_floors f
        USING (tenant_id, placement_epoch, incarnation, generation, coverage_epoch, source_epoch)
      WHERE v.tenant_id = OLD.tenant_id AND v.command_id = OLD.id
        AND v.token = OLD.token AND v.created_at = OLD.created_at
        AND v.device = OLD.device_token AND v.point = OLD.name
        AND v.status = OLD.status AND v.dispatch_nonce IS NOT DISTINCT FROM OLD.dispatch_nonce
        AND v.activation_epoch = active_epoch AND v.policy_revision = active_revision
        AND f.synced_at > clock_timestamp() - interval '2 seconds'
        AND f.observed_at > clock_timestamp() - interval '2 seconds'
        AND v.refresh_after > clock_timestamp()
        AND v.decision::jsonb ->> 'Result' IN ('ADMITTED', 'MANUAL_OVER_HOLD')
        AND jsonb_typeof(v.decision::jsonb -> 'DeviceCoverage') = 'object'
        AND v.decision::jsonb ->> 'CoverageEpoch' <> ''
        AND NOT EXISTS (
          SELECT 1 FROM "command-delivery".command_control_verdicts peer
          WHERE peer.tenant_id = v.tenant_id AND peer.device = v.device AND peer.command_id <> v.command_id
            AND peer.placement_epoch = v.placement_epoch AND peer.incarnation = v.incarnation
            AND peer.generation = v.generation AND peer.coverage_epoch = v.coverage_epoch
            AND peer.source_epoch = v.source_epoch AND peer.refresh_after > clock_timestamp()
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

// NewDispatchCoverageSchema changes no row shapes or prepared statements.
func NewDispatchCoverageSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270304000000",
		Migrate: func(tx *gorm.DB) error {
			if tx.Dialector.Name() != "postgres" {
				return nil
			}
			return tx.Exec(`CREATE OR REPLACE FUNCTION "command-delivery".dc_require_dispatch_control() RETURNS trigger
LANGUAGE plpgsql AS $control$` + dispatchCoverageSource + `$control$;
CREATE OR REPLACE TRIGGER dc_lock_dispatch_coverage
  BEFORE INSERT OR UPDATE ON "command-delivery".command_control_verdicts
  FOR EACH ROW EXECUTE FUNCTION "command-delivery".dc_require_dispatch_control();
ALTER TABLE "command-delivery".command_control_verdicts DISABLE TRIGGER dc_lock_dispatch_coverage`).Error
		},
		Rollback: func(*gorm.DB) error {
			return errors.New("the dormant dispatch coverage guard survives binary rollback")
		},
	}
}
