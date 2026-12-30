// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(&gormigrate.Migration{
	ID: "20270701000001",
	Migrate: func(db *gorm.DB) error {
		type providerPlacement struct {
			ID            string    `gorm:"type:text;primaryKey"`
			TenantID      *string   `gorm:"type:varchar;check:placement_instance_v1,tenant_id IS NULL"`
			ProjectID     string    `gorm:"type:text;not null"`
			Token         string    `gorm:"type:text;not null"`
			ClusterID     string    `gorm:"type:text;not null"`
			EnrollmentUID string    `gorm:"type:text;not null"`
			InstanceName  string    `gorm:"type:text;not null"`
			InstanceUID   string    `gorm:"type:text;not null"`
			HTTPS         string    `gorm:"column:https;type:text;not null"`
			MQTT          string    `gorm:"type:text;not null"`
			RegisteredAt  time.Time `gorm:"not null"`
			RegisteredBy  string    `gorm:"type:jsonb;not null"`
			InstanceID    *string   `gorm:"type:text"`
			RequestID     *string   `gorm:"type:text"`
			Name          *string   `gorm:"type:text"`
			Tier          *string   `gorm:"type:text"`
			Pending       bool      `gorm:"not null;default:false"`
			PinnedHTTPS   *string   `gorm:"column:pinned_https;type:text"`
			PinnedMQTT    *string   `gorm:"type:text"`
			ConfirmedAt   *time.Time
			ConfirmedBy   *string    `gorm:"type:jsonb"`
			RetiredAt     *time.Time `gorm:"check:placement_retirement_v1,(retired_at IS NULL) = (retired_by IS NULL)"`
			RetiredBy     *string    `gorm:"type:jsonb"`
		}
		return db.Transaction(func(tx *gorm.DB) error {
			if !tx.Migrator().HasTable(&providerPlacement{}) {
				if err := tx.Migrator().CreateTable(&providerPlacement{}); err != nil {
					return err
				}
			}
			// Pending and active entries compete for the local token. Retirement and
			// abandonment release only that token, preserving directory and request IDs.
			if err := tx.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS ux_placement_local ON provider_placements
				(cluster_id, enrollment_uid, instance_uid, token) WHERE retired_at IS NULL`).Error; err != nil {
				return err
			}
			if err := tx.Exec("CREATE INDEX IF NOT EXISTS ix_placement_project ON provider_placements (project_id, id)").Error; err != nil {
				return err
			}
			if err := tx.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS ux_placement_request ON provider_placements
				(project_id, request_id) WHERE request_id <> ''`).Error; err != nil {
				return err
			}
			if tx.Dialector.Name() == "sqlite" {
				return nil
			}
			const own = `project_id = (SELECT k.project_id FROM provider_adoption_keys k WHERE k.key_hash =
				pg_catalog.sha256(pg_catalog.convert_to(NULLIF(pg_catalog.current_setting('devicechain.adoption_key', true), ''), 'UTF8')))`
			for _, stmt := range []string{
				"ALTER TABLE provider_placements ENABLE ROW LEVEL SECURITY",
				"DROP POLICY IF EXISTS adoption_project ON provider_placements",
				"CREATE POLICY adoption_project ON provider_placements USING (" + own + ")",
				"DROP POLICY IF EXISTS retire_once ON provider_placements",
				"CREATE POLICY retire_once ON provider_placements AS RESTRICTIVE FOR UPDATE USING (retired_at IS NULL) WITH CHECK (" +
					"(retired_at IS NOT NULL AND retired_by IS NOT NULL) OR " +
					"(NOT pending AND retired_at IS NULL AND confirmed_at IS NOT NULL AND confirmed_by IS NOT NULL AND https = pinned_https AND mqtt = pinned_mqtt))",
				// The policy above sees only the new row. This compares it with the
				// old one: a row may be confirmed or retired, and nothing else.
				`CREATE OR REPLACE FUNCTION provider_placements_guard() RETURNS trigger LANGUAGE plpgsql AS $fn$
	BEGIN
		IF OLD.retired_at IS NULL AND NEW.retired_at IS NOT NULL AND NEW.retired_by IS NOT NULL
			AND to_jsonb(NEW) - ARRAY['retired_at', 'retired_by'] = to_jsonb(OLD) - ARRAY['retired_at', 'retired_by'] THEN
			RETURN NEW;
		END IF;
		IF OLD.retired_at IS NULL AND NEW.retired_at IS NULL AND NEW.retired_by IS NULL
			AND OLD.pending AND NOT NEW.pending AND NEW.confirmed_at IS NOT NULL AND NEW.confirmed_by IS NOT NULL
			AND OLD.pinned_https <> '' AND OLD.pinned_mqtt <> ''
			AND NEW.https = OLD.pinned_https AND NEW.mqtt = OLD.pinned_mqtt
			AND to_jsonb(NEW) - ARRAY['pending', 'https', 'mqtt', 'confirmed_at', 'confirmed_by']
				= to_jsonb(OLD) - ARRAY['pending', 'https', 'mqtt', 'confirmed_at', 'confirmed_by'] THEN
			RETURN NEW;
		END IF;
		RAISE EXCEPTION 'a placement may only be confirmed or retired' USING ERRCODE = 'restrict_violation';
	END
	$fn$`,
				`CREATE OR REPLACE TRIGGER tr_provider_placements_guard
					BEFORE UPDATE ON provider_placements
					FOR EACH ROW EXECUTE FUNCTION provider_placements_guard()`,
			} {
				if err := tx.Exec(stmt).Error; err != nil {
					return err
				}
			}
			return nil
		})
	},
})
