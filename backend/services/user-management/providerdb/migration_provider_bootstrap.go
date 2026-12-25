// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package providerdb

import (
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb/migrationreg"
	"github.com/devicechain-io/dc-user-management/schema"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// The instance chain is a shared prefix. Keep the provider tail independent so
// future instance migrations cannot insert provider DDL into ordinary installs.
var providerChain = migrationreg.NewChain("provider-identity")
var Migrations []*gormigrate.Migration

func init() {
	Migrations = slices.Concat(schema.Migrations, providerChain.MustAssemble())
}

var _ = providerChain.Register(&gormigrate.Migration{
	ID: "20270406000000",
	Migrate: func(tx *gorm.DB) error {
		type providerRealm struct {
			ID          string `gorm:"type:text;primaryKey"`
			Binding     string `gorm:"type:text;not null"`
			FirstID     uint   `gorm:"not null"`
			Cluster     string `gorm:"type:text;not null"`
			Fingerprint string `gorm:"type:text;not null"`
		}
		type providerEnrollment struct {
			IdentityID  uint      `gorm:"primaryKey;autoIncrement:false"`
			ExpiresAt   time.Time `gorm:"not null"`
			Incarnation string    `gorm:"type:text;not null"`
		}
		type providerAction struct {
			Request   string    `gorm:"type:text;primaryKey"`
			Operator  string    `gorm:"type:text;not null"`
			Operation string    `gorm:"type:text;not null"`
			Principal string    `gorm:"type:text;not null"`
			SidHash   string    `gorm:"type:text;not null"`
			CreatedAt time.Time `gorm:"not null"`
		}

		for _, snapshot := range []any{&providerRealm{}, &providerEnrollment{}, &providerAction{}} {
			if !tx.Migrator().HasTable(snapshot) {
				if err := tx.Migrator().CreateTable(snapshot); err != nil {
					return err
				}
			}
		}
		return nil
	},
})
