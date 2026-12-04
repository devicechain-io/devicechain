// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewDispatchGuardSchema())

const dispatchGuardActivation = `ALTER TABLE "command-delivery".control_admission_policies
  ADD COLUMN IF NOT EXISTS activation_epoch bigint
  CONSTRAINT control_guard_shadow_only CHECK (activation_epoch IS NULL)`

// An enforcing worker will have to stamp the activation epoch and policy revision with its
// durable verdict. Existing workers leave both NULL, even after their normal verdict refresh.
const dispatchGuardVerdictStamp = `ALTER TABLE "command-delivery".command_control_verdicts
  ADD COLUMN IF NOT EXISTS activation_epoch bigint,
  ADD COLUMN IF NOT EXISTS policy_revision bigint`

const dispatchGuardFunctionSource = `
DECLARE
  active_epoch bigint;
  active_revision bigint;
  previous_tenant text;
BEGIN
  IF NEW.status IS DISTINCT FROM 'SENT' THEN
    RETURN NEW;
  END IF;
  IF TG_OP = 'UPDATE' THEN
    IF OLD.status = 'SENT' AND NEW.dispatch_nonce IS NOT DISTINCT FROM OLD.dispatch_nonce THEN
      RETURN NEW;
    END IF;
    previous_tenant := OLD.tenant_id;
  END IF;
  SELECT p.activation_epoch, p.revision INTO active_epoch, active_revision
  FROM "command-delivery".control_admission_policies p
  WHERE p.tenant_id IN (previous_tenant, NEW.tenant_id) AND p.effective = 'ENFORCE' AND p.activation_epoch > 0
  LIMIT 1;
  IF NOT FOUND THEN
    RETURN NEW;
  END IF;
  IF TG_OP = 'INSERT' THEN
    RETURN NULL;
  END IF;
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
        AND f.synced_at > statement_timestamp() - interval '2 seconds'
        AND v.refresh_after > statement_timestamp()
        AND v.decision::jsonb ->> 'Result' IN ('ADMITTED', 'MANUAL_OVER_HOLD')
    ) THEN
    RETURN NEW;
  END IF;
  RETURN NULL;
END;
`

const dispatchGuardTrigger = `CREATE OR REPLACE TRIGGER dc_enforce_dispatch_control
  BEFORE INSERT OR UPDATE ON "command-delivery".commands
  FOR EACH ROW EXECUTE FUNCTION "command-delivery".dc_require_dispatch_control();
ALTER TABLE "command-delivery".commands ENABLE ALWAYS TRIGGER dc_enforce_dispatch_control`

// NewDispatchGuardSchema installs the dormant dispatch fence. A stale row is skipped so
// the same statement can still advance other commands.
func NewDispatchGuardSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270112161941",
		Migrate: func(tx *gorm.DB) error {
			if tx.Dialector.Name() != "postgres" {
				return nil
			}
			for _, ddl := range []string{
				dispatchGuardActivation, dispatchGuardVerdictStamp,
				`CREATE OR REPLACE FUNCTION "command-delivery".dc_require_dispatch_control() RETURNS trigger
LANGUAGE plpgsql AS $control$` + dispatchGuardFunctionSource + `$control$`,
				dispatchGuardTrigger,
			} {
				if err := tx.Exec(ddl).Error; err != nil {
					return err
				}
			}
			return nil
		},
		Rollback: func(*gorm.DB) error {
			return errors.New("the dormant dispatch guard stays installed across binary rollbacks")
		},
	}
}
