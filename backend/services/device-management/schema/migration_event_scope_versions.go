// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"errors"
	"fmt"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(newEventScopeVersionsSchema())

// This literal schema snapshot is independent of the live models. The tenant purge
// classifies it by its tenant_id column. Versions are random, so a purged tenant token
// that is later reissued does not inherit its old versions.
const eventScopeVersionsTable = `CREATE TABLE IF NOT EXISTS "device-management".event_scope_versions (
    tenant_id varchar(128) PRIMARY KEY,
    version text NOT NULL
);`

// eventScopeGraphTables are the tables whose rows decide an event's tracked
// relationships, its memberships and the scoped-groups gate.
var eventScopeGraphTables = []string{
	"entity_relationships",
	"entity_relationship_types",
	"entity_group_memberships",
	"entity_groups",
	"entity_group_facet_refs",
}

// The version is tenant-wide because facet refs gate membership reads and one
// target membership (or a group publish) can affect many devices' events.
//
// 🔴 THE BUMP IS DEFERRED TO COMMIT, AND THAT IS ITS LOCK ORDER. The version row is one
// row per tenant, and the upsert holds its lock until commit. Taken in the middle of a
// transaction, as a statement trigger takes it, it closed a cycle with the
// membership-family lock: a group delete removes an edge (taking the version row), then
// asks for the family lock, while a publish holds the family lock and updates the group
// row (and waits for the version row). Deferred, every transaction takes the version row
// last, at commit, after every lock its statements take, so a waiter on it holds nothing
// the holder will ask for. Writers from the previous release fire the same trigger.
//
// Each transaction bumps a tenant once (a transaction-local setting remembers which), so
// a bulk statement pays one upsert per tenant, not per row. A DELETE only moves an
// existing version. The migration seeds a version for every tenant that already holds
// graph rows, and an insert creates one, so a delete that finds none is in a tenant whose
// version row the same transaction removed: the tenant purge. Re-creating it there would
// leave the purged tenant a row.
//
// An entity_relationships row whose relationship type is untracked (before and after)
// cannot reach an event: the resolver reads only tracked relationships. Device-authored
// relationship events create exactly those, so they do not invalidate the tenant's warm
// graph caches. A missing type is treated as tracked.
const bumpEventScopeVersion = `CREATE OR REPLACE FUNCTION "device-management".bump_event_scope_version()
RETURNS trigger
LANGUAGE plpgsql SECURITY INVOKER
AS $$
DECLARE
    bumped text := COALESCE(pg_catalog.current_setting('devicechain.event_scope_bumped', true), '');
    tenant varchar;
    old_type bigint;
    new_type bigint;
BEGIN
    -- Nested, so OLD.relationship_type_id is only planned on the table that has it.
    IF TG_TABLE_NAME = 'entity_relationships' THEN
        IF TG_OP <> 'INSERT' THEN
            old_type := OLD.relationship_type_id;
        END IF;
        IF TG_OP <> 'DELETE' THEN
            new_type := NEW.relationship_type_id;
        END IF;
        IF (old_type IS NULL OR EXISTS (
                SELECT 1 FROM "device-management".entity_relationship_types t
                WHERE t.id = old_type AND NOT t.tracked))
            AND (new_type IS NULL OR EXISTS (
                SELECT 1 FROM "device-management".entity_relationship_types t
                WHERE t.id = new_type AND NOT t.tracked)) THEN
            RETURN NULL;
        END IF;
    END IF;

    FOREACH tenant IN ARRAY ARRAY[
        CASE WHEN TG_OP <> 'INSERT' THEN OLD.tenant_id END,
        CASE WHEN TG_OP <> 'DELETE' THEN NEW.tenant_id END]::varchar[]
    LOOP
        CONTINUE WHEN tenant IS NULL OR pg_catalog.strpos(bumped, '|' || tenant || '|') > 0;
        IF TG_OP = 'DELETE' THEN
            UPDATE "device-management".event_scope_versions
            SET version = pg_catalog.gen_random_uuid()::text
            WHERE tenant_id = tenant;
        ELSE
            INSERT INTO "device-management".event_scope_versions (tenant_id, version)
            VALUES (tenant, pg_catalog.gen_random_uuid()::text)
            ON CONFLICT (tenant_id) DO UPDATE SET version = EXCLUDED.version;
        END IF;
        bumped := bumped || '|' || tenant || '|';
        PERFORM pg_catalog.set_config('devicechain.event_scope_bumped', bumped, true);
    END LOOP;
    RETURN NULL;
END;
$$;`

// eventScopeVersionTrigger installs the deferred bump on one graph table. A constraint
// trigger has no CREATE OR REPLACE, so the drop and the create share a transaction: a
// replay never leaves the table without it.
func eventScopeVersionTrigger(table string) []string {
	return []string{
		fmt.Sprintf(`DROP TRIGGER IF EXISTS event_scope_version ON "device-management".%s`, table),
		fmt.Sprintf(`CREATE CONSTRAINT TRIGGER event_scope_version AFTER INSERT OR UPDATE OR DELETE ON "device-management".%s
DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION "device-management".bump_event_scope_version()`, table),
	}
}

// eventScopeVersionSeed gives every tenant that already holds graph rows a version, after
// the triggers are installed. CREATE TRIGGER waits out in-flight writers, so a row written
// without the trigger is committed and visible here, and a row written with it bumped
// (and so created) the version itself.
const eventScopeVersionSeed = `INSERT INTO "device-management".event_scope_versions (tenant_id, version)
SELECT tenant_id, pg_catalog.gen_random_uuid()::text FROM (
    SELECT tenant_id FROM "device-management".entity_relationships
    UNION SELECT tenant_id FROM "device-management".entity_relationship_types
    UNION SELECT tenant_id FROM "device-management".entity_group_memberships
    UNION SELECT tenant_id FROM "device-management".entity_groups
    UNION SELECT tenant_id FROM "device-management".entity_group_facet_refs
) tenants
ORDER BY tenant_id
ON CONFLICT (tenant_id) DO NOTHING`

func newEventScopeVersionsSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270211000000",
		Migrate: func(tx *gorm.DB) error {
			for _, ddl := range []string{eventScopeVersionsTable, bumpEventScopeVersion} {
				if err := tx.Exec(ddl).Error; err != nil {
					return err
				}
			}
			// One table per transaction: each install holds one table's lock, never several
			// in an order a writer could cross.
			for _, table := range eventScopeGraphTables {
				if err := tx.Transaction(func(tx *gorm.DB) error {
					for _, ddl := range eventScopeVersionTrigger(table) {
						if err := tx.Exec(ddl).Error; err != nil {
							return err
						}
					}
					return nil
				}); err != nil {
					return err
				}
			}
			return tx.Exec(eventScopeVersionSeed).Error
		},
		Rollback: func(*gorm.DB) error {
			return errors.New("event scope versions are required during rolling upgrades")
		},
	}
}
