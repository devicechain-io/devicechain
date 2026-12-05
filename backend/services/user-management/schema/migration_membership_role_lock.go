// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(newMembershipRoleLockMigration())

func newMembershipRoleLockMigration() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20261204100000",
		Migrate: func(tx *gorm.DB) error {
			if tx.Dialector.Name() == "sqlite" {
				// SQLite already serializes writers.
				return nil
			}
			return tx.Transaction(func(tx *gorm.DB) error {
				for _, statement := range membershipRoleLockStatements {
					if err := tx.Exec(statement).Error; err != nil {
						return err
					}
				}
				return nil
			})
		},
	}
}

// FOR SHARE conflicts with the row lock acquired by a role UPDATE. The foreign
// key's FOR KEY SHARE does not. Taking the stronger lock before inserting the
// assignment makes a waiting role update see the committed holder in its
// generation trigger, including assignments written by an older pod.
var membershipRoleLockStatements = []string{
	`CREATE OR REPLACE FUNCTION "user-management".lock_assigned_membership_role() RETURNS trigger
	 LANGUAGE plpgsql AS $$
	 BEGIN
	   PERFORM 1 FROM "user-management".iam_roles WHERE id = NEW.role_id FOR SHARE;
	   RETURN NEW;
	 END $$`,
	`CREATE OR REPLACE TRIGGER lock_assigned_membership_role
	 BEFORE INSERT ON "user-management".iam_membership_tenant_roles
	 FOR EACH ROW EXECUTE FUNCTION "user-management".lock_assigned_membership_role()`,
}
