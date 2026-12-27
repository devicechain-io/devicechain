// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(&gormigrate.Migration{
	ID: "20270601000101",
	Migrate: func(tx *gorm.DB) error {
		// Retain spent IDs independently of the lifetime of the adoption and
		// authorization. Only the instance side can supply a new decision.
		type providerManagementApproval struct {
			ID            string     `gorm:"type:text;primaryKey"`
			ProjectID     string     `gorm:"type:text;not null"`
			PlanDigest    string     `gorm:"type:text;not null"`
			InstanceUID   string     `gorm:"type:text;not null"`
			EnrollmentUID string     `gorm:"type:text;not null"`
			ApprovedAt    *time.Time `gorm:"type:timestamptz"`
			ConsumedAt    *time.Time `gorm:"type:timestamptz"`
			RevokedAt     *time.Time `gorm:"type:timestamptz"`
		}
		snapshot := &providerManagementApproval{}
		if !tx.Migrator().HasTable(snapshot) {
			if err := tx.Migrator().CreateTable(snapshot); err != nil {
				return err
			}
		}
		for _, statement := range []string{
			// Older writers leave this NULL. Never infer approval from an adoption.
			`ALTER TABLE provider_management_authorizations ADD COLUMN IF NOT EXISTS approval_id text`,
			`CREATE UNIQUE INDEX IF NOT EXISTS uix_provider_management_approvals_live
				ON provider_management_approvals (plan_digest, instance_uid, enrollment_uid) WHERE revoked_at IS NULL`,
			`CREATE OR REPLACE FUNCTION provider_management_approvals_guard() RETURNS trigger LANGUAGE plpgsql AS $fn$
	BEGIN
		IF TG_OP = 'UPDATE' AND OLD.revoked_at IS NULL
			AND (NEW.id, NEW.project_id, NEW.plan_digest, NEW.instance_uid, NEW.enrollment_uid)
				= (OLD.id, OLD.project_id, OLD.plan_digest, OLD.instance_uid, OLD.enrollment_uid)
			AND (OLD.consumed_at IS NULL OR NEW.consumed_at IS NOT DISTINCT FROM OLD.consumed_at) THEN
			RETURN NEW;
		END IF;
		RAISE EXCEPTION 'management approval cannot be removed, rebound or reused' USING ERRCODE = 'restrict_violation';
	END
	$fn$`,
			`CREATE OR REPLACE TRIGGER tr_provider_management_approvals_guard
				BEFORE UPDATE OR DELETE ON provider_management_approvals
				FOR EACH ROW EXECUTE FUNCTION provider_management_approvals_guard()`,
			// A TRUNCATE skips row triggers, and would forget which IDs are spent.
			`CREATE OR REPLACE TRIGGER tr_provider_management_approvals_no_truncate
				BEFORE TRUNCATE ON provider_management_approvals
				FOR EACH STATEMENT EXECUTE FUNCTION provider_management_approvals_guard()`,
		} {
			if err := tx.Exec(statement).Error; err != nil {
				return err
			}
		}
		return nil
	},
})
