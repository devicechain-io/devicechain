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

var _ = MigrationChain.Register(NewScimMigration())

type scimServedTenant struct {
	ConnectionID uint           `gorm:"primaryKey;autoIncrement:false"`
	TenantId     string         `gorm:"primaryKey;size:128"`
	Directory    *scimDirectory `gorm:"foreignKey:ConnectionID,TenantId;references:ConnectionID,TenantId;constraint:OnDelete:CASCADE"`
}

func (scimServedTenant) TableName() string { return "iam_idp_connection_tenants" }

type scimDirectory struct {
	ID                uint   `gorm:"primaryKey;uniqueIndex:idx_iam_scim_pair,priority:1"`
	ConnectionID      uint   `gorm:"not null;uniqueIndex"`
	TenantId          string `gorm:"not null;size:128;index;uniqueIndex:idx_iam_scim_pair,priority:2"`
	TenantIncarnation uint   `gorm:"not null"`
	Active            bool   `gorm:"not null;default:false"`
	CreatedAt         time.Time
	UpdatedAt         time.Time
	Tokens            []scimToken `gorm:"foreignKey:DirectoryID,TenantId;references:ID,TenantId;constraint:OnDelete:CASCADE"`
}

func (scimDirectory) TableName() string { return "iam_scim_directories" }

type scimToken struct {
	ID          uint       `gorm:"primaryKey"`
	DirectoryID uint       `gorm:"not null;index:idx_iam_scim_live,priority:1"`
	TenantId    string     `gorm:"not null;size:128;index"`
	Digest      string     `gorm:"not null;size:128;uniqueIndex"`
	KeyID       string     `gorm:"not null;size:32"`
	CreatedAt   time.Time  `gorm:"not null"`
	ExpiresAt   time.Time  `gorm:"not null;index:idx_iam_scim_live,priority:3"`
	RevokedAt   *time.Time `gorm:"index:idx_iam_scim_live,priority:2"`
	CreatedBy   string     `gorm:"not null;size:256"`
}

func (scimToken) TableName() string { return "iam_scim_tokens" }

func NewScimMigration() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270622000201",
		Migrate: func(db *gorm.DB) error {
			tables := func(tx *gorm.DB) error {
				return tx.AutoMigrate(&scimServedTenant{}, &scimDirectory{}, &scimToken{})
			}
			if _, open := db.Statement.ConnPool.(gorm.TxCommitter); db.Dialector.Name() != "postgres" || open {
				return tables(db)
			}
			ctx, cancel := context.WithTimeout(db.Statement.Context, time.Minute)
			defer cancel()
			return rdb.AlterBusyTable(ctx, db, `"user-management".iam_idp_connection_tenants`, tables)
		},
	}
}
