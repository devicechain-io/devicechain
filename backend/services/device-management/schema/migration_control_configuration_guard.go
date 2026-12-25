// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"crypto/sha256"
	"errors"
	"fmt"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewControlConfigurationGuardSchema())

// ControlConfigurationGuardTrigger refuses a configuration revision that no admission
// covered, and any change to a stored one. A sync or a repair can mint one without touching an attribute, so the attribute
// guard alone would let an older pod release held values while a tenant is enforced.
const ControlConfigurationGuardTrigger = "dc_enforce_configuration_control"

// The tenant fence, the activation state and the marker are the attribute guard's. A
// tenant that is not enforced needs no marker, so older pods keep minting there.
//
// Two rules differ, and both apply only to an enforced tenant. A stored revision is
// immutable, so an UPDATE is refused with or without a marker. A transaction must be READ
// COMMITTED, so that it reads the activation state as it is now. Refusing other levels for
// every tenant would stop an older pod whose default was raised.
//
// Function names are qualified because the trigger runs under the writer's search_path.
const configurationGuardSource = `
DECLARE
  tenants text[] := ARRAY[NEW.tenant_id];
  who text;
BEGIN
  IF TG_OP = 'UPDATE' AND OLD.tenant_id <> NEW.tenant_id THEN
    tenants := ARRAY[OLD.tenant_id, NEW.tenant_id];
  END IF;
  FOREACH who IN ARRAY tenants LOOP
    IF NOT pg_catalog.pg_try_advisory_xact_lock_shared(pg_catalog.hashtextextended('dm:control:' || who, 0)) THEN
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
                     AND TG_OP = 'INSERT' AND pg_catalog.current_setting('transaction_isolation') = 'read committed'
                     AND pg_catalog.current_setting('devicechain.control_write', true) = pg_catalog.format('%s:%s:%s', i.epoch, i.revision, who))))
       ) THEN
      RAISE EXCEPTION 'device configuration revision fenced by control admission'
        USING ERRCODE = 'DCC01', HINT = 'An enforced tenant takes new revisions only, from an admitted READ COMMITTED transaction.';
    END IF;
  END LOOP;
  RETURN NEW;
END;
`

const installConfigurationGuard = `CREATE OR REPLACE FUNCTION "device-management".dc_require_configuration_control() RETURNS trigger
LANGUAGE plpgsql SECURITY INVOKER AS $control$` + configurationGuardSource + `$control$`

// NewControlConfigurationGuardSchema changes only function and trigger metadata. No row,
// column or model changes during this roll.
func NewControlConfigurationGuardSchema() *gormigrate.Migration {
	install := func(tx *gorm.DB) error {
		for _, q := range []string{
			ownerSearchPath, ownerStatementTimeout,
			installConfigurationGuard,
			`CREATE OR REPLACE TRIGGER ` + ControlConfigurationGuardTrigger + `
 BEFORE INSERT OR UPDATE ON "device-management".device_configuration_revisions
 FOR EACH ROW EXECUTE FUNCTION "device-management".dc_require_configuration_control()`,
			`ALTER TABLE "device-management".device_configuration_revisions ENABLE ALWAYS TRIGGER ` + ControlConfigurationGuardTrigger,
		} {
			if err := tx.Exec(q).Error; err != nil {
				return err
			}
		}
		return CheckControlConfigurationGuard(tx)
	}
	m := ownerMigration("20270405000130", install)
	m.Migrate = func(db *gorm.DB) error {
		if db.Dialector.Name() == "sqlite" {
			return nil
		}
		if err := requireReadCommittedDefault(db); err != nil {
			return err
		}
		// v1.18.0 syncs keep appending revisions. Let the shared helper own
		// each attempt, including the catalog check before commit.
		return rdb.AlterBusyTable(db.Statement.Context, db, writerSchema+"device_configuration_revisions", install)
	}
	return m
}

// CheckControlConfigurationGuard requires exactly this trigger on the revisions table.
// Event mask 23 is BEFORE INSERT OR UPDATE FOR EACH ROW.
func CheckControlConfigurationGuard(tx *gorm.DB) error {
	// The writer admission guard is left out of the set below only once its
	// own catalog verifies, as checkControlTable does for the owner tables.
	if _, err := writerTableCatalog(tx, ""); err != nil {
		return err
	}
	var rows []struct {
		Name, Enabled, Function, Source string
		Mask                            int
		Correct                         bool
	}
	if err := tx.Raw(`SELECT t.tgname AS name,t.tgenabled AS enabled,t.tgtype AS mask,p.proname AS function,p.prosrc AS source,
 (t.tgqual IS NULL AND t.tgattr::text='' AND t.tgnargs=0 AND t.tgoldtable IS NULL AND t.tgnewtable IS NULL
 AND NOT p.prosecdef AND p.proconfig IS NULL AND l.lanname='plpgsql' AND p.pronamespace=c.relnamespace
 AND p.pronargs=0 AND p.provolatile='v' AND c.relkind='r' AND c.relpersistence='p'
 AND NOT c.relhasrules AND NOT c.relhassubclass AND NOT c.relispartition) AS correct
 FROM pg_catalog.pg_trigger t JOIN pg_catalog.pg_class c ON c.oid=t.tgrelid
 JOIN pg_catalog.pg_proc p ON p.oid=t.tgfoid JOIN pg_catalog.pg_language l ON l.oid=p.prolang
 WHERE c.oid='"device-management".device_configuration_revisions'::regclass
 AND (t.tgname <> 'dc_admit_control_writer' OR pg_catalog.to_regclass('"device-management".control_writer_admission') IS NULL) AND NOT t.tgisinternal`).Scan(&rows).Error; err != nil {
		return err
	}
	if len(rows) != 1 {
		return errors.New("unexpected configuration revision trigger set")
	}
	got := rows[0]
	if !got.Correct || got.Name != ControlConfigurationGuardTrigger || got.Enabled != "A" || got.Mask != 23 ||
		got.Function != "dc_require_configuration_control" ||
		sha256.Sum256([]byte(got.Source)) != sha256.Sum256([]byte(configurationGuardSource)) {
		return fmt.Errorf("incorrect configuration guard %s", ControlConfigurationGuardTrigger)
	}
	return nil
}
