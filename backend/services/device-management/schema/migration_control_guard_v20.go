// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-microservice/controljournal"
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

// requireReadCommittedDefault refuses to install the guard where it would then
// refuse every SHARED write. No service connection names an isolation level, so
// each one takes this default from the server, the database or its login. The
// migration may run under a different login from the service, so a raised
// default on any other role that can write attributes counts too. Stopping here
// leaves the previous guard in place and the previous release serving, and the
// next start tries again. Rank only isolation settings. A role setting for
// this database takes precedence over the role-wide setting (database 0).
func requireReadCommittedDefault(tx *gorm.DB) error {
	var raised []struct{ Login, Level string }
	if err := tx.Raw(`SELECT current_user::text AS login, current_setting('default_transaction_isolation') AS level
 WHERE current_setting('default_transaction_isolation') <> 'read committed'
 UNION ALL
 SELECT login, level FROM (
 SELECT r.rolname::text AS login, split_part(setting,'=',2) AS level,
 row_number() OVER (PARTITION BY r.oid ORDER BY s.setdatabase DESC) AS priority
 FROM pg_catalog.pg_db_role_setting s
 JOIN pg_catalog.pg_roles r ON r.oid=s.setrole, unnest(s.setconfig) setting
 WHERE (s.setdatabase=0 OR s.setdatabase=(SELECT oid FROM pg_catalog.pg_database WHERE datname=current_database()))
 AND r.rolname<>current_user AND r.rolcanlogin AND NOT r.rolsuper
 AND has_table_privilege(r.oid,'"device-management".entity_attributes',?)
 AND lower(split_part(setting,'=',1))='default_transaction_isolation'
 ) defaults WHERE priority=1 AND lower(level)<>'read committed'
 ORDER BY 1 LIMIT 1`, "INSERT,UPDATE,DELETE").Scan(&raised).Error; err != nil {
		return err
	}
	if len(raised) != 0 {
		return fmt.Errorf("PostgreSQL setting default_transaction_isolation is %q for login %q, and device attribute writes need "+
			"\"read committed\". Reset it on the server, database or role, then rerun dcctl upgrade. For manual migrations, "+
			"restart all device-management replicas and wait for old connections to close before retrying", raised[0].Level, raised[0].Login)
	}
	return nil
}

func NewControlGuardV20Schema() *gormigrate.Migration {
	return ownerMigration("20270405000105", func(tx *gorm.DB) error {
		if err := requireReadCommittedDefault(tx); err != nil {
			return err
		}
		for _, q := range []string{
			`LOCK TABLE "device-management".entity_attributes IN SHARE ROW EXCLUSIVE MODE`,
			`LOCK TABLE "device-management".control_activation_stages, "device-management".control_admission_policies IN SHARE ROW EXCLUSIVE MODE`, ownerLock} {
			if err := tx.Exec(q).Error; err != nil {
				return err
			}
		}
		if err := inspectDeviceCatalog(tx, true); err == nil {
			return nil
		}
		state, err := DeviceGuardV118().Inspect(tx)
		if err != nil {
			return err
		}
		if state != controljournal.GuardArmed {
			return errors.New("expected exact armed DM predecessor or complete successor")
		}
		if err := inspectDeviceCatalog(tx, false); err != nil {
			return err
		}
		for _, q := range []string{deviceControlPolicyV20Snapshot{}.ddl(), installGuardV20} {
			if err := tx.Exec(q).Error; err != nil {
				return err
			}
		}
		return inspectDeviceCatalog(tx, true)
	})
}

// CheckControlGuardV20 is a read-only check for owner ACK and readiness.
//
// It refuses a raised isolation default too. The revision guard lets such a writer pass
// until the tenant is enforced, and an old snapshot could outlast the activation.
func CheckControlGuardV20(tx *gorm.DB) error {
	if err := requireReadCommittedDefault(tx); err != nil {
		return err
	}
	if err := inspectDeviceCatalog(tx, true); err != nil {
		return err
	}
	if err := CheckControlHoldIntents(tx); err != nil {
		return err
	}
	return CheckControlConfigurationGuard(tx)
}

func inspectDeviceCatalog(tx *gorm.DB, final bool) error {
	if err := checkOwnerTables(tx); err != nil {
		return err
	}
	if err := checkControlTable(tx, "control_activation_stages", "954acecfb4edb0ca4a29120d53fce93812e59a49bc32f55dcd3e568aacc4535c"); err != nil {
		return err
	}
	policy := "8ba59a8aee076a14dc9eb22be7c70869774fefb357d06182c3f7d5328310d300"
	if final {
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
 WHERE c.oid='"device-management".entity_attributes'::regclass`).Scan(&rows).Error; err != nil {
		return err
	}
	if len(rows) != len(expected) {
		return errors.New("unexpected attribute trigger set")
	}
	for _, want := range expected {
		if final && want.Trigger == "dc_enforce_control_write" {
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
