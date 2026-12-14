// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"errors"

	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewControlBudgetSchema())

// The dormant S5 store is created in one statement. No projection read
// by an older writer changes shape.
type controlBudgetSnapshot struct {
	TenantId string `gorm:"primaryKey;type:varchar(128);not null"`
	Scope    string `gorm:"primaryKey;type:varchar(128);not null"`
	Leases   string `gorm:"type:text;not null"`
}

func (controlBudgetSnapshot) TableName() string { return "control_budget_scopes" }

func NewControlBudgetSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270304000001",
		Migrate: func(tx *gorm.DB) error {
			m := tx.Migrator()
			if m.HasTable(&controlBudgetSnapshot{}) {
				return nil
			}
			return m.CreateTable(&controlBudgetSnapshot{})
		},
		Rollback: func(*gorm.DB) error {
			return errors.New("effect reservations survive binary rollback")
		},
	}
}
