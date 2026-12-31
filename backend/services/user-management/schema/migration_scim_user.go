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

var _ = MigrationChain.Register(NewScimUserMigration())

type scimUserDirectory struct {
	ID       uint `gorm:"primaryKey"`
	TenantId string
}

func (scimUserDirectory) TableName() string { return "iam_scim_directories" }

type scimUserIdentity struct{ ID uint }

func (scimUserIdentity) TableName() string { return "iam_identities" }

type scimUser struct {
	ID          string             `gorm:"primaryKey;size:36"`
	DirectoryID uint               `gorm:"not null;uniqueIndex:idx_iam_scim_subject,priority:1"`
	TenantId    string             `gorm:"not null;size:128;index"`
	ExternalID  string             `gorm:"not null;size:512;uniqueIndex:idx_iam_scim_subject,priority:2"`
	IdentityID  uint               `gorm:"not null;uniqueIndex"`
	UserName    string             `gorm:"not null;size:256;uniqueIndex"`
	DisplayName string             `gorm:"not null;size:256"`
	Active      bool               `gorm:"not null"`
	Version     int64              `gorm:"not null"`
	CreatedAt   time.Time
	UpdatedAt   time.Time
	Directory   *scimUserDirectory `gorm:"foreignKey:DirectoryID,TenantId;references:ID,TenantId;constraint:OnDelete:CASCADE"`
	Identity    *scimUserIdentity  `gorm:"foreignKey:IdentityID;constraint:OnDelete:CASCADE"`
}

func (scimUser) TableName() string { return "iam_scim_users" }

func NewScimUserMigration() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270622000202",
		Migrate: func(db *gorm.DB) error {
			create := func(tx *gorm.DB) error {
				if tx.Migrator().HasTable(&scimUser{}) {
					return nil
				}
				return tx.Migrator().CreateTable(&scimUser{})
			}
			if _, open := db.Statement.ConnPool.(gorm.TxCommitter); db.Dialector.Name() != "postgres" || open {
				return db.Transaction(create)
			}
			ctx, cancel := context.WithTimeout(db.Statement.Context, time.Minute)
			defer cancel()
			return rdb.AlterBusyTables(ctx, db, rdb.ShareRowExclusive, []string{
				`"user-management".iam_scim_directories`, `"user-management".iam_identities`,
			}, create)
		},
	}
}
