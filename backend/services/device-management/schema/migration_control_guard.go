// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"errors"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewControlGuardSchema())

const deviceControlGuardActivation = `ALTER TABLE "device-management".control_admission_policies
  ADD COLUMN IF NOT EXISTS activation_epoch bigint
  CONSTRAINT control_guard_shadow_only CHECK (activation_epoch IS NULL)`

// DeviceControlGuardFunctionSource is the catalog contract for the separate claim guard.
const DeviceControlGuardFunctionSource = `
DECLARE
  old_tenant text;
  new_tenant text;
BEGIN
  IF TG_OP IN ('UPDATE', 'DELETE') THEN
    IF OLD.entity_type = 'device' AND OLD.scope = 'SHARED' THEN
      old_tenant := OLD.tenant_id;
    END IF;
  END IF;
  IF TG_OP IN ('INSERT', 'UPDATE') THEN
    IF NEW.entity_type = 'device' AND NEW.scope = 'SHARED' THEN
      new_tenant := NEW.tenant_id;
    END IF;
  END IF;
  IF old_tenant IS NOT NULL OR new_tenant IS NOT NULL THEN
    IF EXISTS (
      SELECT 1 FROM "device-management".control_admission_policies p
      WHERE p.tenant_id IN (old_tenant, new_tenant) AND p.effective = 'ENFORCE' AND p.activation_epoch > 0
        AND current_setting('devicechain.control_write', true)
            IS DISTINCT FROM format('%s:%s:%s', p.activation_epoch, p.revision, p.tenant_id)
        AND (TG_OP <> 'DELETE' OR current_setting('devicechain.attr_purge_tenant', true) IS DISTINCT FROM p.tenant_id)
    ) THEN
      RAISE EXCEPTION 'device SHARED attribute write without a current control marker' USING ERRCODE = 'DCC01';
    END IF;
  END IF;
  IF TG_OP = 'DELETE' THEN
    RETURN OLD;
  END IF;
  RETURN NEW;
END;
`

const deviceControlGuardTrigger = `CREATE OR REPLACE TRIGGER dc_enforce_control_write
  BEFORE INSERT OR UPDATE OR DELETE ON "device-management".entity_attributes
  FOR EACH ROW EXECUTE FUNCTION "device-management".dc_require_control_write();
ALTER TABLE "device-management".entity_attributes DISABLE TRIGGER dc_enforce_control_write`

// NewControlGuardSchema installs the claim guard independently of the attribute writer protocol.
// The trigger stays disabled in v1.13 so attribute writes never acquire a policy-table lock.
func NewControlGuardSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270120000004",
		Migrate: func(tx *gorm.DB) error {
			if tx.Dialector.Name() != "postgres" {
				return nil
			}
			for _, ddl := range []string{
				deviceControlGuardActivation,
				`CREATE OR REPLACE FUNCTION "device-management".dc_require_control_write() RETURNS trigger
LANGUAGE plpgsql AS $control$` + DeviceControlGuardFunctionSource + `$control$`,
				deviceControlGuardTrigger,
			} {
				if err := tx.Exec(ddl).Error; err != nil {
					return err
				}
			}
			return nil
		},
		Rollback: func(*gorm.DB) error {
			return errors.New("the dormant control guard stays installed across binary rollbacks")
		},
	}
}
