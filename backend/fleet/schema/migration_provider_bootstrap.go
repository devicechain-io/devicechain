// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(&gormigrate.Migration{
	ID: "20270406000001",
	Migrate: func(tx *gorm.DB) error {
		type providerBootstrap struct {
			ID          string    `gorm:"type:text;primaryKey"`
			Binding     string    `gorm:"type:text;not null"`
			Subject     string    `gorm:"type:text;not null"`
			Incarnation string    `gorm:"type:text;not null"`
			Operator    string    `gorm:"type:text;not null"`
			CreatedAt   time.Time `gorm:"not null"`
		}
		type providerQuarantine struct {
			ProjectID   string `gorm:"type:text;primaryKey"`
			Issuer      string `gorm:"type:text;primaryKey"`
			Subject     string `gorm:"type:text;primaryKey"`
			Incarnation string `gorm:"type:text;primaryKey"`
			Permission  string `gorm:"type:text;primaryKey"`
		}
		type providerGrantAction struct {
			Request     string    `gorm:"type:text;primaryKey"`
			Operator    string    `gorm:"type:text;not null"`
			Operation   string    `gorm:"type:text;not null"`
			ProjectID   string    `gorm:"type:text;not null"`
			Issuer      string    `gorm:"type:text;not null"`
			Subject     string    `gorm:"type:text;not null"`
			Incarnation string    `gorm:"type:text;not null"`
			Permission  string    `gorm:"type:text;not null"`
			CreatedAt   time.Time `gorm:"not null"`
		}

		for _, snapshot := range []any{&providerBootstrap{}, &providerGrantAction{}, &providerQuarantine{}} {
			if !tx.Migrator().HasTable(snapshot) {
				if err := tx.Migrator().CreateTable(snapshot); err != nil {
					return err
				}
			}
		}
		return nil
	},
})
