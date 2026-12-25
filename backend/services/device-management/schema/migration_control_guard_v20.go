// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewControlGuardV20Schema())

type deviceControlPolicyV20Snapshot struct {
	TenantId, Requested, Effective string
	Revision                       int64
	SyncedAt                       *time.Time
	ActivationEpoch                *int64
}

func (deviceControlPolicyV20Snapshot) ddl() string {
	return `ALTER TABLE "device-management".control_admission_policies
 DROP CONSTRAINT control_admission_policies_requested_check,
 DROP CONSTRAINT control_admission_policies_effective_check,
 DROP CONSTRAINT control_guard_shadow_only,
 ADD CONSTRAINT control_admission_policies_requested_check CHECK (requested IN ('INHERIT','SHADOW','ENFORCE')),
 ADD CONSTRAINT control_admission_policies_effective_check CHECK (effective IN ('SHADOW','ENFORCE')),
 ADD CONSTRAINT control_policy_stamp_v20 CHECK (
 (effective='SHADOW' AND requested IN ('INHERIT','SHADOW') AND activation_epoch IS NULL AND revision >= 0)
 OR (effective='ENFORCE' AND requested='ENFORCE' AND activation_epoch IS NOT NULL AND activation_epoch > 0 AND revision > 0))`
}

// A volatile trigger gets a fresh READ COMMITTED snapshot after the lock.
// Reject older snapshots, which can otherwise miss an already committed stage.
// The transaction lock also covers the first write before any owner row exists.
const deviceGuardV20Source = `
DECLARE
  old_tenant text;
  new_tenant text;
  who text;
BEGIN
  IF TG_OP <> 'INSERT' AND OLD.entity_type = 'device' AND OLD.scope = 'SHARED' THEN
    old_tenant := OLD.tenant_id;
  END IF;
  IF TG_OP <> 'DELETE' AND NEW.entity_type = 'device' AND NEW.scope = 'SHARED' THEN
    new_tenant := NEW.tenant_id;
  END IF;
  FOREACH who IN ARRAY ARRAY[old_tenant, new_tenant] LOOP
    CONTINUE WHEN who IS NULL;
    CONTINUE WHEN TG_OP = 'DELETE' AND current_setting('devicechain.attr_purge_tenant', true) = who;
    IF current_setting('transaction_isolation') <> 'read committed' THEN
      RAISE EXCEPTION 'device SHARED attribute writes need READ COMMITTED transactions, this one is %',
        upper(current_setting('transaction_isolation'))
        USING ERRCODE = 'DCC01', HINT = 'Reset default_transaction_isolation to read committed for this database and its logins, then restart the service.';
    END IF;
    IF NOT pg_try_advisory_xact_lock_shared(hashtextextended('dm:control:' || who, 0)) THEN
      RAISE EXCEPTION 'control transition busy' USING ERRCODE = 'DCC01';
    END IF;
    IF EXISTS (SELECT FROM "device-management".control_activation_stages WHERE tenant_id = who)
       OR NOT EXISTS (
         SELECT FROM (SELECT who AS tenant_id) t
         LEFT JOIN "device-management".control_admission_policies p USING (tenant_id)
         LEFT JOIN "device-management".control_activation_identities i USING (tenant_id)
         LEFT JOIN LATERAL (
           SELECT * FROM "device-management".control_activation_releases
           WHERE tenant_id = who ORDER BY incarnation DESC, epoch DESC LIMIT 1
         ) r ON true
         WHERE (i.tenant_id IS NULL AND r.tenant_id IS NULL AND (p.tenant_id IS NULL OR p.effective = 'SHADOW'))
            OR (i.state = 'RELEASED' AND
                (i.incarnation,i.placement_group,i.placement_epoch,i.erasure_epoch,i.epoch,i.revision,i.request_id,i.target,i.binding_hash,i.released_at) =
                (r.incarnation,r.placement_group,r.placement_epoch,r.erasure_epoch,r.epoch,r.revision,r.request_id,r.target,r.binding_hash,r.released_at)
                AND p.effective = i.target AND
                ((p.effective = 'SHADOW' AND p.revision >= i.revision AND p.activation_epoch IS NULL)
                 OR (p.effective = 'ENFORCE' AND p.activation_epoch = i.epoch AND p.revision = i.revision
                     AND current_setting('devicechain.control_write', true) = format('%s:%s:%s', i.epoch, i.revision, who))))
       ) THEN
      RAISE EXCEPTION 'device SHARED write fenced by control admission' USING ERRCODE = 'DCC01';
    END IF;
    EXIT WHEN old_tenant = new_tenant;
  END LOOP;
  IF TG_OP = 'DELETE' THEN
    RETURN OLD;
  END IF;
  RETURN NEW;
END;
`

const installGuardV20 = `CREATE OR REPLACE FUNCTION "device-management".dc_require_control_write() RETURNS trigger
LANGUAGE plpgsql SECURITY INVOKER AS $control$` + deviceGuardV20Source + `$control$`

func requireReadCommittedDefault(tx *gorm.DB) error {
	return controljournal.CheckWriterIsolation(func(query string) *sql.Row { return tx.Raw(query).Row() })
}

func NewControlGuardV20Schema() *gormigrate.Migration {
	const id = "20270405000105"
	verified := ownerMigration(id, func(tx *gorm.DB) error { return inspectDeviceCatalog(tx, true, true) })
	return &gormigrate.Migration{ID: id, Rollback: verified.Rollback, Migrate: func(db *gorm.DB) error {
		if db.Dialector.Name() == "sqlite" {
			return nil
		}
		if err := requireReadCommittedDefault(db); err != nil {
			return err
		}
		var policy, guard bool
		if err := db.Raw(`SELECT EXISTS (SELECT FROM pg_catalog.pg_constraint
   WHERE conrelid='"device-management".control_admission_policies'::regclass AND conname='control_policy_stamp_v20'),
   (SELECT prosrc=? FROM pg_catalog.pg_proc WHERE oid='"device-management".dc_require_control_write()'::regprocedure)`, deviceGuardV20Source).Row().Scan(&policy, &guard); err != nil {
			return err
		}
		if policy {
			return verified.Migrate(db)
		}
		if !guard {
			state, err := DeviceGuardV118().Inspect(db)
			if err != nil {
				return err
			}
			if state != controljournal.GuardArmed {
				return errors.New("expected exact armed DM predecessor or complete successor")
			}
		}
		// A purge reaches stages and policy before attributes. Never hold
		// attributes while waiting for either. Install the guard first while
		// the old CHECK still rules out ENFORCE. On restart verify that exact
		// intermediate catalog before relaxing the policy.
		if err := inspectDeviceCatalog(db, false, guard); err != nil {
			return err
		}
		ctx := db.Statement.Context
		if !guard {
			if err := rdb.AlterBusyTable(ctx, db, writerSchema+"entity_attributes", func(tx *gorm.DB) error {
				return tx.Exec(installGuardV20).Error
			}); err != nil {
				return err
			}
		}
		return rdb.AlterBusyTables(ctx, db, rdb.AccessExclusive, []string{writerSchema + "control_admission_policies"}, func(tx *gorm.DB) error {
			if err := tx.Exec(deviceControlPolicyV20Snapshot{}.ddl()).Error; err != nil {
				return err
			}
			return inspectDeviceCatalog(tx, true, true)
		})
	}}
}

// CheckControlGuardV20 is a read-only check for owner ACK and readiness.
//
// It refuses a raised isolation default too. The revision guard lets such a writer pass
// until the tenant is enforced, and an old snapshot could outlast the activation.
func CheckControlGuardV20(tx *gorm.DB) error {
	tx, _, err := writerCatalogPass(tx)
	if err != nil {
		return err
	}
	if err := requireReadCommittedDefault(tx); err != nil {
		return err
	}
	if err := inspectDeviceCatalog(tx, true, true); err != nil {
		return err
	}
	if err := CheckControlHoldIntents(tx); err != nil {
		return err
	}
	return CheckControlConfigurationGuard(tx)
}

func inspectDeviceCatalog(tx *gorm.DB, policyInstalled, guardInstalled bool) error {
	tx, _, err := writerCatalogPass(tx)
	if err != nil {
		return err
	}
	if err := checkOwnerTables(tx); err != nil {
		return err
	}
	if err := checkControlTable(tx, "control_activation_stages", "954acecfb4edb0ca4a29120d53fce93812e59a49bc32f55dcd3e568aacc4535c"); err != nil {
		return err
	}
	policy := "8ba59a8aee076a14dc9eb22be7c70869774fefb357d06182c3f7d5328310d300"
	if policyInstalled {
		policy = "4828102b916c5278a5551af06fd822f868f4faa906837624d4c4c6a709d0147f"
	}
	if err := checkControlTable(tx, "control_admission_policies", policy); err != nil {
		return err
	}
	var defaults bool
	if err := tx.Raw(`SELECT coalesce(current_setting('devicechain.control_write',true),'') <> ''
 OR coalesce(current_setting('devicechain.attr_purge_tenant',true),'') <> ''
 OR EXISTS (SELECT FROM pg_catalog.pg_db_role_setting s, unnest(s.setconfig) setting
 WHERE (s.setdatabase=0 OR s.setdatabase=(SELECT oid FROM pg_catalog.pg_database WHERE datname=current_database()))
 AND lower(split_part(setting,'=',1)) IN ('devicechain.control_write','devicechain.attr_purge_tenant'))`).Scan(&defaults).Error; err != nil {
		return err
	}
	if defaults {
		return errors.New("unsafe control marker default")
	}
	expected, err := controljournal.BridgeTriggersV20(controljournal.DeviceManagement)
	if err != nil {
		return err
	}
	var rows []struct {
		Name, Enabled, Function, Source string
		Mask                            int
		Correct                         bool
	}
	if err := tx.Raw(`SELECT t.tgname AS name,t.tgenabled AS enabled,t.tgtype AS mask,p.proname AS function,p.prosrc AS source,
 (NOT t.tgisinternal AND t.tgqual IS NULL AND t.tgattr::text='' AND t.tgnargs=0 AND t.tgoldtable IS NULL AND t.tgnewtable IS NULL
 AND NOT p.prosecdef AND p.proconfig IS NULL AND l.lanname='plpgsql' AND p.pronamespace=c.relnamespace
 AND p.pronargs=0 AND p.provolatile='v' AND c.relkind='r' AND c.relpersistence='p') AS correct
 FROM pg_catalog.pg_trigger t JOIN pg_catalog.pg_class c ON c.oid=t.tgrelid
 JOIN pg_catalog.pg_proc p ON p.oid=t.tgfoid JOIN pg_catalog.pg_language l ON l.oid=p.prolang
 WHERE c.oid='"device-management".entity_attributes'::regclass
 AND (t.tgname <> 'dc_admit_control_writer' OR pg_catalog.to_regclass('"device-management".control_writer_admission') IS NULL)`).Scan(&rows).Error; err != nil {
		return err
	}
	if len(rows) != len(expected) {
		return errors.New("unexpected attribute trigger set")
	}
	for _, want := range expected {
		if guardInstalled && want.Trigger == "dc_enforce_control_write" {
			want.SourceSHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte(deviceGuardV20Source)))
		}
		found := false
		for _, got := range rows {
			if got.Correct && got.Name == want.Trigger && got.Enabled == want.Enabled && got.Function == want.Function && got.Mask == want.EventMask && fmt.Sprintf("%x", sha256.Sum256([]byte(got.Source))) == want.SourceSHA256 {
				found = true
			}
		}
		if !found {
			return fmt.Errorf("incorrect attribute guard %s", want.Trigger)
		}
	}
	return nil
}
