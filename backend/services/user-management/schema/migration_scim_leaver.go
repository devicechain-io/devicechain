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

var _ = MigrationChain.Register(NewScimLeaverMigration())

type scimLeaver struct {
	DeletedAt *time.Time
}

func (scimLeaver) TableName() string { return "iam_scim_users" }

func NewScimLeaverMigration() *gormigrate.Migration {
	return &gormigrate.Migration{ID: "20270622000205", Migrate: func(db *gorm.DB) error {
		add := func(tx *gorm.DB) error {
			d := &scimLeaver{}
			if tx.Migrator().HasColumn(d, "deleted_at") {
				return nil
			}
			return tx.Migrator().AddColumn(d, "DeletedAt")
		}
		if _, open := db.Statement.ConnPool.(gorm.TxCommitter); db.Dialector.Name() != "postgres" || open {
			return add(db)
		}
		ctx, cancel := context.WithTimeout(db.Statement.Context, time.Minute)
		defer cancel()
		return rdb.AlterBusyTables(ctx, db, rdb.AccessExclusive, []string{`"user-management".iam_scim_users`}, add)
	}}
}
