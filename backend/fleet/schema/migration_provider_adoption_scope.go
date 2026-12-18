// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(&gormigrate.Migration{
	ID:      "20270405000000",
	Migrate: installAdoptionScope,
})

func installAdoptionScope(db *gorm.DB) error {
	// This snapshot stores only verifiers. Multiple keys for one project allow
	// the provider pods to roll to a replacement key before the owner removes the old one.
	type providerAdoptionKey struct {
		KeyHash   []byte `gorm:"type:bytea;primaryKey;check:ck_provider_adoption_key_hash,octet_length(key_hash) = 32"`
		ProjectID string `gorm:"type:text;not null"`
	}
	// pg_catalog resolves the setting and hashes its bound value. An unset or
	// reset setting matches no key. Selecting the hash does not reveal the key.
	const predicate = `project_id = (
		SELECT k.project_id FROM provider_adoption_keys k WHERE k.key_hash =
			pg_catalog.sha256(pg_catalog.convert_to(NULLIF(pg_catalog.current_setting('devicechain.adoption_key', true), ''), 'UTF8'))
	)`
	// Replace the policies atomically, including on replay after activation. The
	// owner activates them separately once every serving pod can bind a key.
	return db.Transaction(func(tx *gorm.DB) error {
		if !tx.Migrator().HasTable(&providerAdoptionKey{}) {
			if err := tx.Migrator().CreateTable(&providerAdoptionKey{}); err != nil {
				return err
			}
		}
		const fk = "fk_provider_adoption_keys_project"
		exists, err := constraintExists(tx, "provider_adoption_keys", fk)
		if err != nil {
			return err
		}
		if !exists {
			if err := tx.Exec("ALTER TABLE provider_adoption_keys ADD CONSTRAINT " + fk +
				" FOREIGN KEY (project_id) REFERENCES provider_projects (id) ON DELETE CASCADE").Error; err != nil {
				return err
			}
		}
		for _, table := range []string{"provider_adoption_plans", "provider_adoptions"} {
			if err := tx.Exec("DROP POLICY IF EXISTS adoption_project ON " + table).Error; err != nil {
				return err
			}
			// PostgreSQL applies USING to visibility and, in the absence of a
			// separate WITH CHECK, also to the rows an INSERT or UPDATE creates.
			if err := tx.Exec("CREATE POLICY adoption_project ON " + table + " USING (" + predicate + ")").Error; err != nil {
				return err
			}
		}
		return nil
	})
}
