// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(&gormigrate.Migration{
	ID: "20261205120000",
	Migrate: func(tx *gorm.DB) error {
		type providerProject struct {
			ID string `gorm:"type:text;primaryKey"`
		}
		type providerProjectGrant struct {
			ProjectID string `gorm:"type:text;primaryKey"`
			Issuer    string `gorm:"type:text;primaryKey"`
			Subject   string `gorm:"type:text;primaryKey"`
			// Incarnation binds the grant to one incarnation of the identity
			// (auth.IdentityIncarnation), so a deleted and re-created sign-in name
			// does not inherit the grants of the identity it replaced.
			Incarnation string `gorm:"type:text;primaryKey"`
			Permission  string `gorm:"type:text;primaryKey"`
		}
		type providerCluster struct {
			ID                      string     `gorm:"type:text;primaryKey"`
			ProjectID               string     `gorm:"type:text;not null"`
			RegisteredEnrollmentUID string     `gorm:"type:text;not null"`
			CurrentEnrollmentUID    string     `gorm:"type:text;not null;default:''"`
			EnrollmentVerified      bool       `gorm:"not null;default:false"`
			Connected               bool       `gorm:"not null;default:false"`
			CheckedAt               *time.Time `gorm:"type:timestamptz"`
		}
		type providerInstance struct {
			ID            string         `gorm:"type:text;primaryKey"`
			ProjectID     string         `gorm:"type:text;not null"`
			ClusterID     string         `gorm:"type:text;not null"`
			EnrollmentUID string         `gorm:"type:text;not null"`
			InstanceName  string         `gorm:"type:text;not null"`
			InstanceUID   *string        `gorm:"type:text"`
			Adopted       bool           `gorm:"not null;default:false"`
			Deleting      bool           `gorm:"not null;default:false"`
			Generation    int64          `gorm:"not null;default:0"`
			ObservedAt    *time.Time     `gorm:"type:timestamptz"`
			Spec          datatypes.JSON `gorm:"type:jsonb"`
			Status        datatypes.JSON `gorm:"type:jsonb"`
		}
		for _, snapshot := range []any{&providerProject{}, &providerProjectGrant{}, &providerCluster{}, &providerInstance{}} {
			if tx.Migrator().HasTable(snapshot) {
				continue
			}
			if err := tx.Migrator().CreateTable(snapshot); err != nil {
				return err
			}
		}

		// Add the named constraints independently so replay can finish a partially
		// applied migration. The cluster's composite key must precede its reference.
		for _, constraint := range []struct{ table, name, definition string }{
			{"provider_project_grants", "provider_project_grants_project_id_fkey", "FOREIGN KEY (project_id) REFERENCES provider_projects (id)"},
			{"provider_clusters", "provider_clusters_project_id_fkey", "FOREIGN KEY (project_id) REFERENCES provider_projects (id)"},
			{"provider_clusters", "provider_clusters_project_id_id_key", "UNIQUE (project_id, id)"},
			{"provider_instances", "provider_instances_project_id_cluster_id_fkey", "FOREIGN KEY (project_id, cluster_id) REFERENCES provider_clusters (project_id, id)"},
			{"provider_instances", "provider_instances_cluster_id_enrollment_uid_instance_uid_key", "UNIQUE (cluster_id, enrollment_uid, instance_uid)"},
		} {
			present, err := constraintExists(tx, constraint.table, constraint.name)
			if err != nil {
				return err
			}
			if !present {
				if err := tx.Exec("ALTER TABLE " + constraint.table + " ADD CONSTRAINT " + constraint.name + " " + constraint.definition).Error; err != nil {
					return err
				}
			}
		}
		return tx.Exec(`CREATE INDEX IF NOT EXISTS ix_provider_instances_project_id ON provider_instances (project_id, id)`).Error
	},
})
