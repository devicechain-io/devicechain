// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"errors"
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewUnitAdmissionSchema())

// Frozen local snapshot. No reference to another service's schema.
type unitAdmissionSnapshot struct {
	TenantId   string `gorm:"primaryKey;size:128;not null"`
	DeviceID   uint   `gorm:"primaryKey;autoIncrement:false;not null"`
	Generation uint   `gorm:"not null;default:0"`
	Operation  string `gorm:"size:36;not null;default:''"`
	ClosedAt   *time.Time
	ReleasedAt *time.Time
	Expected   uint `gorm:"not null;default:0"`
}

func (unitAdmissionSnapshot) TableName() string { return "unit_admission_gates" }

func NewUnitAdmissionSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270410000035",
		Migrate: func(db *gorm.DB) error {
			return db.Transaction(func(tx *gorm.DB) error {
				if tx.Dialector.Name() == "postgres" {
					if err := tx.Exec("SET LOCAL lock_timeout = '500ms'").Error; err != nil {
						return err
					}
				}
				return tx.AutoMigrate(&unitAdmissionSnapshot{})
			})
		},
		Rollback: func(*gorm.DB) error {
			return errors.New("cannot discard physical unit admission and closure acknowledgements")
		},
	}
}
