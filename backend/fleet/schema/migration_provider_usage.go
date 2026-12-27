// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// The usage a provider collected from its instances. Rows are keyed by cluster and instance
// name. Both survive a new enrollment and a re-created Instance object, so nothing is counted
// twice.
var _ = MigrationChain.Register(&gormigrate.Migration{
	ID: "20270601000111",
	Migrate: func(tx *gorm.DB) error {
		type providerUsageSource struct {
			ProjectID    string     `gorm:"type:text;primaryKey"`
			ClusterID    string     `gorm:"type:text;primaryKey"`
			InstanceName string     `gorm:"type:text;primaryKey"`
			CheckedAt    time.Time  `gorm:"type:timestamptz;not null"`
			CollectedAt  *time.Time `gorm:"type:timestamptz"`
			Problem      string     `gorm:"type:text;not null;default:''"`
		}
		type providerUsageReport struct {
			ProjectID    string    `gorm:"type:text;primaryKey"`
			ClusterID    string    `gorm:"type:text;primaryKey"`
			InstanceName string    `gorm:"type:text;primaryKey"`
			Day          string    `gorm:"type:text;primaryKey;check:provider_usage_reports_day_v1,length(day) = 10"`
			PublishedAt  time.Time `gorm:"type:timestamptz;not null"`
			CollectedAt  time.Time `gorm:"type:timestamptz;not null"`
		}
		type providerUsageDay struct {
			ProjectID         string `gorm:"type:text;primaryKey"`
			ClusterID         string `gorm:"type:text;primaryKey"`
			InstanceName      string `gorm:"type:text;primaryKey"`
			Tenant            string `gorm:"type:text;primaryKey"`
			Epoch             string `gorm:"type:text;primaryKey"`
			Day               string `gorm:"type:text;primaryKey;check:provider_usage_days_day_v1,length(day) = 10"`
			EventsIngested    *int64
			RegisteredDevices *int64
			CommandsAccepted  *int64
		}
		type providerUsageCorrection struct {
			ID           int64     `gorm:"primaryKey;autoIncrement"`
			ProjectID    string    `gorm:"type:text;not null"`
			ClusterID    string    `gorm:"type:text;not null"`
			InstanceName string    `gorm:"type:text;not null"`
			Tenant       string    `gorm:"type:text;not null"`
			Epoch        string    `gorm:"type:text;not null"`
			Day          string    `gorm:"type:text;not null"`
			Figure       string    `gorm:"type:text;not null"`
			OldValue     int64     `gorm:"not null"`
			NewValue     int64     `gorm:"not null"`
			PublishedAt  time.Time `gorm:"type:timestamptz;not null"`
			RecordedAt   time.Time `gorm:"type:timestamptz;not null"`
		}
		for _, snapshot := range []any{&providerUsageSource{}, &providerUsageReport{}, &providerUsageDay{}, &providerUsageCorrection{}} {
			if !tx.Migrator().HasTable(snapshot) {
				if err := tx.Migrator().CreateTable(snapshot); err != nil {
					return err
				}
			}
		}
		const source = " FOREIGN KEY (project_id, cluster_id, instance_name) REFERENCES provider_usage_sources (project_id, cluster_id, instance_name)"
		for _, c := range []struct{ table, name, definition string }{
			{"provider_usage_sources", "fk_provider_usage_sources_cluster", " FOREIGN KEY (project_id, cluster_id) REFERENCES provider_clusters (project_id, id)"},
			{"provider_usage_reports", "fk_provider_usage_reports_source", source},
			{"provider_usage_days", "fk_provider_usage_days_source", source},
			{"provider_usage_corrections", "fk_provider_usage_corrections_source", source},
		} {
			exists, err := constraintExists(tx, c.table, c.name)
			if err != nil {
				return err
			}
			if !exists {
				if err := tx.Exec("ALTER TABLE " + c.table + " ADD CONSTRAINT " + c.name + c.definition).Error; err != nil {
					return err
				}
			}
		}
		for _, index := range []string{
			"CREATE INDEX IF NOT EXISTS ix_provider_usage_days_month ON provider_usage_days (project_id, day)",
			"CREATE INDEX IF NOT EXISTS ix_provider_usage_corrections_month ON provider_usage_corrections (project_id, cluster_id, instance_name, day)",
		} {
			if err := tx.Exec(index).Error; err != nil {
				return err
			}
		}
		return nil
	},
})
