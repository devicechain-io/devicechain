// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// The adoption policies' scope for what follows an adoption: the owner's approvals, the provider's
// authorizations, and the operations with their events, approvals, dispatches and deliveries. The
// runtime login sees and writes only rows of the project whose key its transaction bound.
//
// These policies are enabled here, unlike the adoption tables', which wait for every serving pod
// to hold a key: no released provider reads these tables through that login.
var _ = MigrationChain.Register(&gormigrate.Migration{
	ID: "20270601000103",
	Migrate: func(db *gorm.DB) error {
		const project = `(SELECT k.project_id FROM provider_adoption_keys k WHERE k.key_hash =
			pg_catalog.sha256(pg_catalog.convert_to(NULLIF(pg_catalog.current_setting('devicechain.adoption_key', true), ''), 'UTF8')))`
		const own = `project_id = ` + project
		const adopted = `plan_digest IN (SELECT a.plan_digest FROM provider_adoptions a WHERE a.project_id = ` + project + `)`
		const operation = `operation_id IN (SELECT o.id FROM provider_instance_operations o WHERE o.project_id = ` + project + `)`
		// Replaced atomically: a replay never leaves a table open to a running provider.
		return db.Transaction(func(tx *gorm.DB) error {
			for _, t := range []struct{ table, predicate string }{
				{"provider_management_approvals", own},
				{"provider_management_authorizations", adopted},
				{"provider_instance_operations", own},
				{"provider_instance_operation_events", operation},
				{"provider_instance_operation_approvals", operation},
				{"provider_instance_operation_dispatches", operation},
				{"provider_instance_operation_deliveries", operation},
			} {
				for _, statement := range []string{
					"DROP POLICY IF EXISTS adoption_project ON " + t.table,
					"CREATE POLICY adoption_project ON " + t.table + " USING (" + t.predicate + ")",
					"ALTER TABLE " + t.table + " ENABLE ROW LEVEL SECURITY",
				} {
					if err := tx.Exec(statement).Error; err != nil {
						return err
					}
				}
			}
			return nil
		})
	},
})
