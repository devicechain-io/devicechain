// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

type profileOutcomeSnapshot struct {
	OutcomeDeclaration *datatypes.JSON
}

func (profileOutcomeSnapshot) TableName() string { return "device_profiles" }

// OutcomeDeclarationSchema stores only the draft. A rollback would erase authored limits.
var OutcomeDeclarationSchema = MigrationChain.Register(&gormigrate.Migration{
	ID: "20270615000008",
	Migrate: func(tx *gorm.DB) error {
		snapshot := &profileOutcomeSnapshot{}
		if tx.Migrator().HasColumn(snapshot, "OutcomeDeclaration") {
			return nil
		}
		return tx.Migrator().AddColumn(snapshot, "OutcomeDeclaration")
	},
})
