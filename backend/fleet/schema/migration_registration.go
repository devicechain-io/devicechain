// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"github.com/devicechain-io/dc-microservice/rdb"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(&gormigrate.Migration{
	ID: "20270701000002",
	Migrate: func(db *gorm.DB) (err error) {
		type providerRegistration struct {
			Request            string  `gorm:"type:text;primaryKey"`
			TenantID           *string `gorm:"type:varchar;check:registration_instance_v1,tenant_id IS NULL"`
			Operator           string  `gorm:"type:text;not null"`
			Binding            string  `gorm:"type:text;not null"`
			ProjectID          string  `gorm:"type:text;not null"`
			ClusterID          string  `gorm:"type:text;not null"`
			EnrollmentUID      string  `gorm:"type:text;not null"`
			Operation          string  `gorm:"type:text;not null"`
			ExpectedGeneration string  `gorm:"type:text;not null"`
			Generation         string  `gorm:"type:text;not null"`
			State              string  `gorm:"type:text;not null"`
		}
		if !db.Migrator().HasTable(&providerRegistration{}) {
			if err := db.Migrator().CreateTable(&providerRegistration{}); err != nil {
				return err
			}
		}
		type providerCluster struct {
			RegistrationState      string `gorm:"type:text;not null;default:''"`
			RegistrationGeneration string `gorm:"type:text;not null;default:''"`
		}
		expand := func(tx *gorm.DB) error {
			m := tx.Migrator()
			for _, name := range []string{"RegistrationState", "RegistrationGeneration"} {
				if !m.HasColumn(&providerCluster{}, name) {
					if err := m.AddColumn(&providerCluster{}, name); err != nil {
						return err
					}
				}
			}
			return nil
		}
		// Legacy duplicates are dormant. Reserve the UID before publishing credentials.
		reserve := func(tx *gorm.DB) error {
			return tx.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS ux_registered_enrollment ON provider_clusters
				(registered_enrollment_uid) WHERE registration_state IN ('preparing','active')`).Error
		}
		// The provider installer fences schema, grants and ownership in
		// one transaction. AlterBusyTables must own its transactions.
		_, fenced := db.Statement.ConnPool.(gorm.TxCommitter)
		if fenced || db.Dialector.Name() == "sqlite" {
			if fenced && db.Dialector.Name() == "postgres" {
				var previous string
				if err := db.Raw("SELECT current_setting('lock_timeout')").Row().Scan(&previous); err != nil {
					return err
				}
				if err := db.Exec("SET LOCAL lock_timeout = '1s'").Error; err != nil {
					return err
				}
				defer func() {
					restore := db.Exec("SELECT set_config('lock_timeout', ?, true)", previous).Error
					if err == nil {
						err = restore
					}
				}()
			}
			if err := expand(db); err != nil {
				return err
			}
			return reserve(db)
		}
		if err := rdb.AlterBusyTables(db.Statement.Context, db, rdb.AccessExclusive, []string{"fleet.provider_clusters"}, expand); err != nil {
			return err
		}
		return rdb.AlterBusyTable(db.Statement.Context, db, "fleet.provider_clusters", reserve)
	},
})
