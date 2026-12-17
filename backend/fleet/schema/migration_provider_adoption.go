// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(&gormigrate.Migration{
	ID: "20270403000000",
	Migrate: func(tx *gorm.DB) error {
		// Issuance is short-lived. The digest covers the public plan, which
		// deliberately omits the inventory ID and the actor's incarnation.
		type providerAdoptionPlan struct {
			Digest           string    `gorm:"type:text;primaryKey"`
			ProjectID        string    `gorm:"type:text;not null"`
			ClusterID        string    `gorm:"type:text;not null"`
			InstanceID       string    `gorm:"type:text;not null"`
			ActorIncarnation string    `gorm:"type:text;not null"`
			ExpiresAt        time.Time `gorm:"type:timestamptz;not null"`
			// Set by the acceptance, which a plan allows once.
			ConsumedAt *time.Time `gorm:"type:timestamptz"`
		}
		type providerAdoption struct {
			PlanDigest       string    `gorm:"type:text;primaryKey"`
			ProjectID        string    `gorm:"type:text;not null"`
			ClusterID        string    `gorm:"type:text;not null"`
			EnrollmentUID    string    `gorm:"type:text;not null"`
			InstanceID       string    `gorm:"type:text;not null"`
			InstanceName     string    `gorm:"type:text;not null"`
			InstanceUID      string    `gorm:"type:text;not null"`
			Generation       int64     `gorm:"not null"`
			ActorIssuer      string    `gorm:"type:text;not null"`
			ActorSubject     string    `gorm:"type:text;not null"`
			ActorIncarnation string    `gorm:"type:text;not null"`
			ActorSid         string    `gorm:"type:text;not null"`
			AcceptedAt       time.Time `gorm:"type:timestamptz;not null"`
		}
		type providerManagementAuthorization struct {
			PlanDigest       string    `gorm:"type:text;primaryKey"`
			ActorIssuer      string    `gorm:"type:text;not null"`
			ActorSubject     string    `gorm:"type:text;not null"`
			ActorIncarnation string    `gorm:"type:text;not null"`
			ActorSid         string    `gorm:"type:text;not null"`
			AuthorizedAt     time.Time `gorm:"type:timestamptz;not null"`
		}
		for _, snapshot := range []any{&providerAdoptionPlan{}, &providerAdoption{}, &providerManagementAuthorization{}} {
			if !tx.Migrator().HasTable(snapshot) {
				if err := tx.Migrator().CreateTable(snapshot); err != nil {
					return err
				}
			}
		}
		for _, c := range []struct{ table, name, definition string }{
			{"provider_adoptions", "fk_provider_adoptions_instance", "FOREIGN KEY (project_id, cluster_id, instance_id) REFERENCES provider_instances (project_id, cluster_id, id)"},
			{"provider_adoptions", "provider_adoptions_instance_key", "UNIQUE (instance_id)"},
			{"provider_management_authorizations", "fk_provider_management_authorizations_adoption", "FOREIGN KEY (plan_digest) REFERENCES provider_adoptions (plan_digest) ON DELETE CASCADE"},
		} {
			exists, err := constraintExists(tx, c.table, c.name)
			if err != nil {
				return err
			}
			if !exists {
				if err := tx.Exec("ALTER TABLE " + c.table + " ADD CONSTRAINT " + c.name + " " + c.definition).Error; err != nil {
					return err
				}
			}
		}
		return tx.Exec("CREATE INDEX IF NOT EXISTS ix_provider_adoption_plans_expiry ON provider_adoption_plans (project_id, expires_at)").Error
	},
})
