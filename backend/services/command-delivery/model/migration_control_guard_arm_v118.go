// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"

	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewDispatchGuardArmSchema())

// The armed body never reads policy for a verdict and never takes a device
// lock, so SHADOW traffic pays no lock. No verdict can authorize a new grant
// while staged or enforcing in this release; a confirmation of an already
// SENT command fails retryably instead of silently staying SENT. A future
// enforcing writer needs its own migration and protocol.
const dispatchArmSourceV118 = `
DECLARE
  previous_tenant text;
BEGIN
  IF TG_TABLE_NAME = 'command_control_verdicts' THEN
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
             WHERE tenant_id IN (previous_tenant, NEW.tenant_id))
     OR EXISTS (SELECT 1 FROM "command-delivery".control_admission_policies
                WHERE tenant_id IN (previous_tenant, NEW.tenant_id) AND effective = 'ENFORCE') THEN
    IF OLD.status = 'SENT' THEN
      RAISE EXCEPTION 'dispatch confirmation requires admission' USING ERRCODE = '40001';
    END IF;
    RETURN NULL;
  END IF;
  RETURN NEW;
END;
`

// dispatchGuardV118 pins the catalog for the arm migration and owner readiness.
// It arms the writer triggers that 20270305000000 installed disabled. The
// v1.16 trigger and its function stay exactly as overlapping v1.16 probes
// expect them: the companion check makes any drift there INCORRECT, so the
// migration, readiness and the grant drain all refuse it.
func dispatchGuardV118() controljournal.GuardContract {
	return controljournal.GuardContract{
		Schema: "command-delivery", Function: "dc_require_dispatch_control_v2",
		DormantSource: dispatchWriterSource, ArmedSource: dispatchArmSourceV118,
		Triggers: []controljournal.GuardTrigger{
			{Table: "commands", Trigger: "dc_enforce_dispatch_control_v2", EventMask: 23},
			{Table: "command_control_verdicts", Trigger: "dc_lock_dispatch_coverage", EventMask: 23},
		},
		DispatchStamps: true,
		Companion:      legacyDispatchGuardDormant,
	}
}

const dispatchArmID = "20270311000002"
const dispatchArmLock = `LOCK TABLE "command-delivery".commands, "command-delivery".command_control_verdicts IN SHARE ROW EXCLUSIVE MODE;
LOCK TABLE "command-delivery".control_activation_stages, "command-delivery".control_admission_policies IN ACCESS SHARE MODE`
const dispatchArmInstall = `CREATE OR REPLACE FUNCTION "command-delivery".dc_require_dispatch_control_v2() RETURNS trigger
LANGUAGE plpgsql AS $control$` + dispatchArmSourceV118 + `$control$;
ALTER TABLE "command-delivery".commands ENABLE ALWAYS TRIGGER dc_enforce_dispatch_control_v2;
ALTER TABLE "command-delivery".command_control_verdicts ENABLE ALWAYS TRIGGER dc_lock_dispatch_coverage;`

// NewDispatchGuardArmSchema changes only function and trigger metadata. The SQL
// is the entire snapshot. No row, column or model changes during this roll.
func NewDispatchGuardArmSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: dispatchArmID,
		Migrate: func(db *gorm.DB) error {
			return controljournal.ArmGuardV118(db, dispatchArmID, dispatchGuardV118(), dispatchArmLock, dispatchArmInstall)
		},
		Rollback: func(*gorm.DB) error {
			return errors.New("the armed guard must remain installed")
		},
	}
}
