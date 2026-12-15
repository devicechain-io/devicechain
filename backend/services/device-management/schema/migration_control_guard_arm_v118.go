// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"errors"

	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewControlGuardArmSchema())

// DeviceControlGuardArmSource is independent of the disabled v1.13 snapshot.
// Device deletion and orphan cleanup supply the same current stamp as a
// direct write. Only a tenant purge can omit it, and only for DELETE.
const DeviceControlGuardArmSource = `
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
      WHERE p.tenant_id IN (old_tenant, new_tenant) AND p.effective = 'ENFORCE'
        AND (p.activation_epoch IS NULL OR p.activation_epoch <= 0 OR p.revision <= 0
          OR current_setting('devicechain.control_write', true)
            IS DISTINCT FROM format('%s:%s:%s', p.activation_epoch, p.revision, p.tenant_id))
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

// DeviceGuardV118 pins the catalog for the arm migration and owner readiness.
func DeviceGuardV118() controljournal.GuardContract {
	return controljournal.GuardContract{
		Schema: "device-management", Function: "dc_require_control_write",
		DormantSource: DeviceControlGuardFunctionSource, ArmedSource: DeviceControlGuardArmSource,
		Triggers: []controljournal.GuardTrigger{
			{Table: "entity_attributes", Trigger: "dc_enforce_control_write", EventMask: 31},
		},
	}
}

const deviceArmID = "20270311000001"
const deviceArmLock = `LOCK TABLE "device-management".entity_attributes IN SHARE ROW EXCLUSIVE MODE;
LOCK TABLE "device-management".control_activation_stages, "device-management".control_admission_policies IN ACCESS SHARE MODE`
const deviceArmInstall = `CREATE OR REPLACE FUNCTION "device-management".dc_require_control_write() RETURNS trigger
LANGUAGE plpgsql AS $control$` + DeviceControlGuardArmSource + `$control$;
ALTER TABLE "device-management".entity_attributes ENABLE ALWAYS TRIGGER dc_enforce_control_write;`

// NewControlGuardArmSchema changes only function and trigger metadata. The SQL
// is the entire snapshot. No row, column or model changes during this roll.
func NewControlGuardArmSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: deviceArmID,
		Migrate: func(db *gorm.DB) error {
			return controljournal.ArmGuardV118(db, deviceArmID, DeviceGuardV118(), deviceArmLock, deviceArmInstall)
		},
		Rollback: func(*gorm.DB) error {
			return errors.New("the armed guard must remain installed")
		},
	}
}
