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

// This literal schema snapshot is independent of the live models. The purge
// catalog visits this tenant_id table after the entity_* tables that write it.
// Versions are unique even if a purged tenant token is later reissued.
const eventScopeVersionsTable = `CREATE TABLE IF NOT EXISTS "device-management".event_scope_versions (
    tenant_id varchar(128) PRIMARY KEY,
    version text NOT NULL
);`

// The version is tenant-wide because facet refs gate membership reads and one
// target membership (or a group publish) can affect many devices' events.
// Transition tables let a bulk graph write bump each affected tenant once per
// statement. The same transaction commits both the write and its new version.
const bumpEventScopeVersion = `CREATE OR REPLACE FUNCTION "device-management".bump_event_scope_version()
RETURNS trigger
LANGUAGE plpgsql SECURITY INVOKER
AS $$
DECLARE
    tenants varchar[];
BEGIN
    IF TG_OP = 'INSERT' THEN
        SELECT array_agg(DISTINCT tenant_id) INTO tenants FROM new_scope_rows;
    ELSIF TG_OP = 'DELETE' THEN
        SELECT array_agg(DISTINCT tenant_id) INTO tenants FROM old_scope_rows;
    ELSE
        SELECT array_agg(DISTINCT tenant_id) INTO tenants
        FROM (SELECT tenant_id FROM old_scope_rows UNION ALL SELECT tenant_id FROM new_scope_rows) changed;
    END IF;

    INSERT INTO "device-management".event_scope_versions (tenant_id, version)
    SELECT tenant_id, pg_catalog.gen_random_uuid()::text
    FROM pg_catalog.unnest(tenants) AS affected(tenant_id)
    WHERE tenant_id IS NOT NULL
    ORDER BY tenant_id
    ON CONFLICT (tenant_id) DO UPDATE SET version = EXCLUDED.version;
    RETURN NULL;
END;
$$;`

func newEventScopeVersionsSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270211000000",
		Migrate: func(tx *gorm.DB) error {
			for _, ddl := range []string{eventScopeVersionsTable, bumpEventScopeVersion} {
				if err := tx.Exec(ddl).Error; err != nil {
					return err
				}
			}
			for _, table := range []string{
				"entity_relationships",
				"entity_relationship_types",
				"entity_group_memberships",
				"entity_groups",
				"entity_group_facet_refs",
			} {
				for _, op := range []struct{ name, event, rows string }{
					{"insert", "INSERT", "NEW TABLE AS new_scope_rows"},
					{"update", "UPDATE", "OLD TABLE AS old_scope_rows NEW TABLE AS new_scope_rows"},
					{"delete", "DELETE", "OLD TABLE AS old_scope_rows"},
				} {
					ddl := fmt.Sprintf(`CREATE OR REPLACE TRIGGER event_scope_%s AFTER %s ON "device-management".%s
REFERENCING %s FOR EACH STATEMENT EXECUTE FUNCTION "device-management".bump_event_scope_version();`, op.name, op.event, table, op.rows)
					if err := tx.Exec(ddl).Error; err != nil {
						return err
					}
				}
			}
			return nil
		},
		Rollback: func(*gorm.DB) error {
			return errors.New("event scope versions are required during rolling upgrades")
		},
	}
}
