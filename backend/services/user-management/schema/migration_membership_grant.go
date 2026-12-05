// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewMembershipGrantMigration())

type membershipGrantSnapshot struct {
	ID              uint  `gorm:"primaryKey"`
	GrantGeneration int64 `gorm:"not null;default:1"`
}

func (membershipGrantSnapshot) TableName() string { return "iam_memberships" }

// Database triggers also fence writes made by pods from before this migration.
// Scope changes and changes to the assigned roles retire the previous grant.
// NewMembershipGrantMigration adds the database-owned membership grant generation.
func NewMembershipGrantMigration() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20261204090000",
		Migrate: func(tx *gorm.DB) error {
			if !tx.Migrator().HasColumn(&membershipGrantSnapshot{}, "grant_generation") {
				if err := tx.Migrator().AddColumn(&membershipGrantSnapshot{}, "GrantGeneration"); err != nil {
					return err
				}
			}
			statements := membershipGrantTriggers
			if tx.Dialector.Name() == "sqlite" {
				statements = sqliteMembershipGrantTriggers
			}
			for _, statement := range statements {
				if err := tx.Exec(statement).Error; err != nil {
					return err
				}
			}
			return nil
		},
	}
}

var membershipGrantTriggers = []string{
	`CREATE OR REPLACE FUNCTION "user-management".advance_membership_grant() RETURNS trigger
	 LANGUAGE plpgsql AS $$
	 BEGIN
	   NEW.grant_generation := OLD.grant_generation + 1;
	   RETURN NEW;
	 END $$`,
	`CREATE OR REPLACE TRIGGER advance_membership_grant
	 BEFORE UPDATE OF enabled, scope, deleted_at, identity_id, tenant_id ON "user-management".iam_memberships
	 FOR EACH ROW WHEN (
	   OLD.enabled IS DISTINCT FROM NEW.enabled OR OLD.scope IS DISTINCT FROM NEW.scope OR
	   OLD.deleted_at IS DISTINCT FROM NEW.deleted_at OR OLD.identity_id IS DISTINCT FROM NEW.identity_id OR
	   OLD.tenant_id IS DISTINCT FROM NEW.tenant_id)
	 EXECUTE FUNCTION "user-management".advance_membership_grant()`,
	`CREATE OR REPLACE FUNCTION "user-management".advance_assigned_membership_grant() RETURNS trigger
	 LANGUAGE plpgsql AS $$
	 BEGIN
	   IF TG_OP = 'DELETE' THEN
	     UPDATE "user-management".iam_memberships SET grant_generation = grant_generation + 1 WHERE id = OLD.membership_id;
	   ELSE
	     UPDATE "user-management".iam_memberships SET grant_generation = grant_generation + 1 WHERE id = NEW.membership_id;
	   END IF;
	   RETURN NULL;
	 END $$`,
	`CREATE OR REPLACE TRIGGER advance_assigned_membership_grant
	 AFTER INSERT OR DELETE ON "user-management".iam_membership_tenant_roles
	 FOR EACH ROW EXECUTE FUNCTION "user-management".advance_assigned_membership_grant()`,
	`CREATE OR REPLACE FUNCTION "user-management".advance_role_membership_grants() RETURNS trigger
	 LANGUAGE plpgsql AS $$
	 BEGIN
	   UPDATE "user-management".iam_memberships SET grant_generation = grant_generation + 1
	   WHERE id IN (SELECT membership_id FROM "user-management".iam_membership_tenant_roles WHERE role_id = OLD.id);
	   RETURN NULL;
	 END $$`,
	`CREATE OR REPLACE TRIGGER advance_role_membership_grants
	 AFTER UPDATE OF authorities, deleted_at ON "user-management".iam_roles
	 FOR EACH ROW WHEN (OLD.authorities IS DISTINCT FROM NEW.authorities OR OLD.deleted_at IS DISTINCT FROM NEW.deleted_at)
	 EXECUTE FUNCTION "user-management".advance_role_membership_grants()`,
	`CREATE OR REPLACE FUNCTION "user-management".advance_identity_membership_grants() RETURNS trigger
	 LANGUAGE plpgsql AS $$
	 BEGIN
	   UPDATE "user-management".iam_memberships SET grant_generation = grant_generation + 1 WHERE identity_id = OLD.id;
	   RETURN NULL;
	 END $$`,
	`CREATE OR REPLACE TRIGGER advance_identity_membership_grants
	 AFTER UPDATE OF enabled, deleted_at ON "user-management".iam_identities
	 FOR EACH ROW WHEN (OLD.enabled IS DISTINCT FROM NEW.enabled OR OLD.deleted_at IS DISTINCT FROM NEW.deleted_at)
	 EXECUTE FUNCTION "user-management".advance_identity_membership_grants()`,
	`CREATE OR REPLACE FUNCTION "user-management".advance_tenant_membership_grants() RETURNS trigger
	 LANGUAGE plpgsql AS $$
	 BEGIN
	   UPDATE "user-management".iam_memberships SET grant_generation = grant_generation + 1 WHERE tenant_id = OLD.token;
	   RETURN NULL;
	 END $$`,
	`CREATE OR REPLACE TRIGGER advance_tenant_membership_grants
	 AFTER UPDATE OF enabled, purge_state, deleted_at ON "user-management".iam_tenants
	 FOR EACH ROW WHEN (OLD.enabled IS DISTINCT FROM NEW.enabled OR OLD.purge_state IS DISTINCT FROM NEW.purge_state OR
	   OLD.deleted_at IS DISTINCT FROM NEW.deleted_at)
	 EXECUTE FUNCTION "user-management".advance_tenant_membership_grants()`,
}

// The SQLite migration fixtures exercise the same generation changes as the
// PostgreSQL schema. SQLite advances the row in an AFTER trigger.
var sqliteMembershipGrantTriggers = []string{
	`CREATE TRIGGER IF NOT EXISTS advance_membership_grant
	 AFTER UPDATE OF enabled, scope, deleted_at, identity_id, tenant_id ON iam_memberships
	 FOR EACH ROW WHEN (
	   OLD.enabled IS NOT NEW.enabled OR OLD.scope IS NOT NEW.scope OR
	   OLD.deleted_at IS NOT NEW.deleted_at OR OLD.identity_id IS NOT NEW.identity_id OR OLD.tenant_id IS NOT NEW.tenant_id)
	 BEGIN
	   UPDATE iam_memberships SET grant_generation = grant_generation + 1 WHERE id = NEW.id;
	 END`,
	`CREATE TRIGGER IF NOT EXISTS advance_inserted_membership_grant
	 AFTER INSERT ON iam_membership_tenant_roles FOR EACH ROW
	 BEGIN
	   UPDATE iam_memberships SET grant_generation = grant_generation + 1 WHERE id = NEW.membership_id;
	 END`,
	`CREATE TRIGGER IF NOT EXISTS advance_removed_membership_grant
	 AFTER DELETE ON iam_membership_tenant_roles FOR EACH ROW
	 BEGIN
	   UPDATE iam_memberships SET grant_generation = grant_generation + 1 WHERE id = OLD.membership_id;
	 END`,
	`CREATE TRIGGER IF NOT EXISTS advance_role_membership_grants
	 AFTER UPDATE OF authorities, deleted_at ON iam_roles FOR EACH ROW
	 WHEN OLD.authorities IS NOT NEW.authorities OR OLD.deleted_at IS NOT NEW.deleted_at
	 BEGIN
	   UPDATE iam_memberships SET grant_generation = grant_generation + 1
	   WHERE id IN (SELECT membership_id FROM iam_membership_tenant_roles WHERE role_id = OLD.id);
	 END`,
	`CREATE TRIGGER IF NOT EXISTS advance_identity_membership_grants
	 AFTER UPDATE OF enabled, deleted_at ON iam_identities FOR EACH ROW
	 WHEN OLD.enabled IS NOT NEW.enabled OR OLD.deleted_at IS NOT NEW.deleted_at
	 BEGIN
	   UPDATE iam_memberships SET grant_generation = grant_generation + 1 WHERE identity_id = OLD.id;
	 END`,
	`CREATE TRIGGER IF NOT EXISTS advance_tenant_membership_grants
	 AFTER UPDATE OF enabled, purge_state, deleted_at ON iam_tenants FOR EACH ROW
	 WHEN OLD.enabled IS NOT NEW.enabled OR OLD.purge_state IS NOT NEW.purge_state OR OLD.deleted_at IS NOT NEW.deleted_at
	 BEGIN
	   UPDATE iam_memberships SET grant_generation = grant_generation + 1 WHERE tenant_id = OLD.token;
	 END`,
}
