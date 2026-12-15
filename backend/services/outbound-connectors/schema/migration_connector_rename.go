// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"fmt"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewConnectorRenameSchema())

// NewConnectorRenameSchema lets a rename pin one immutable snapshot. A v1.16
// delete removes history first, then the parent by token. Check at commit so
// either delete order still works when both statements name the same owner.
func NewConnectorRenameSchema() *gormigrate.Migration {
	type connector struct {
		RenameVersionID *uint `gorm:"index:idx_connectors_rename_version"`
	}
	type connectorVersion struct {
		ID uint
	}
	return &gormigrate.Migration{
		ID: "20270311000000",
		Migrate: func(tx *gorm.DB) error {
			m := tx.Migrator()
			if !m.HasColumn(&connector{}, "RenameVersionID") {
				parent, version := &gorm.Statement{DB: tx}, &gorm.Statement{DB: tx}
				if err := parent.Parse(&connector{}); err != nil {
					return err
				}
				if err := version.Parse(&connectorVersion{}); err != nil {
					return err
				}
				// Add the nullable column and constraint in one atomic statement.
				if err := tx.Exec(fmt.Sprintf("ALTER TABLE %s ADD COLUMN rename_version_id bigint "+
					"REFERENCES %s (id) DEFERRABLE INITIALLY DEFERRED",
					parent.Quote(parent.Table), version.Quote(version.Table))).Error; err != nil {
					return err
				}
			}
			const index = "idx_connectors_rename_version"
			if m.HasIndex(&connector{}, index) {
				return nil
			}
			return m.CreateIndex(&connector{}, index)
		},
		Rollback: func(*gorm.DB) error { return nil },
	}
}
