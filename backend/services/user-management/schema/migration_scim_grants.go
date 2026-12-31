// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"context"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewScimGrantsMigration())

type scimGrantsDirectory struct {
	GrantsFromScim bool `gorm:"not null;default:false"`
}

func (scimGrantsDirectory) TableName() string { return "iam_scim_directories" }

func NewScimGrantsMigration() *gormigrate.Migration {
	return &gormigrate.Migration{ID: "20270622000204", Migrate: func(db *gorm.DB) error {
		add := func(tx *gorm.DB) error {
			d := &scimGrantsDirectory{}
			if tx.Migrator().HasColumn(d, "grants_from_scim") {
				return nil
			}
			return tx.Migrator().AddColumn(d, "GrantsFromScim")
		}
		if _, open := db.Statement.ConnPool.(gorm.TxCommitter); db.Dialector.Name() != "postgres" || open {
			return add(db)
		}
		ctx, cancel := context.WithTimeout(db.Statement.Context, time.Minute)
		defer cancel()
		return rdb.AlterBusyTables(ctx, db, rdb.AccessExclusive, []string{`"user-management".iam_scim_directories`}, add)
	}}
}
