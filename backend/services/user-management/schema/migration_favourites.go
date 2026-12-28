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

var _ = MigrationChain.Register(NewFavouritesMigration())

type favouriteMember struct {
	ID uint `gorm:"primarykey"`
}

func (favouriteMember) TableName() string { return "iam_memberships" }

type favourite struct {
	ID           uint             `gorm:"primarykey"`
	TenantId     string           `gorm:"not null;size:128;index"`
	MembershipID uint             `gorm:"not null;uniqueIndex:idx_iam_favourite_target"`
	Membership   *favouriteMember `gorm:"foreignKey:MembershipID;constraint:OnDelete:CASCADE"`
	Kind         string           `gorm:"not null;size:16;uniqueIndex:idx_iam_favourite_target"`
	PageKey      string           `gorm:"not null;size:64;uniqueIndex:idx_iam_favourite_target"`
	RecordID     int64            `gorm:"not null;uniqueIndex:idx_iam_favourite_target"`
}

func (favourite) TableName() string { return "iam_favourites" }

// NewFavouritesMigration bounds the FK lock on memberships during a rolling upgrade.
func NewFavouritesMigration() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270601000201",
		Migrate: func(db *gorm.DB) error {
			install := func(tx *gorm.DB) error { return tx.AutoMigrate(&favourite{}) }
			_, open := db.Statement.ConnPool.(gorm.TxCommitter)
			if db.Dialector.Name() != "postgres" || open {
				return install(db)
			}
			ctx, cancel := context.WithTimeout(db.Statement.Context, time.Minute)
			defer cancel()
			return rdb.AlterBusyTable(ctx, db, `"user-management".iam_memberships`, install)
		},
	}
}
