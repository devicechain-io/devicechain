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

var _ = MigrationChain.Register(NewScimGroupMigration())

type groupDirectory struct {
	ID       uint `gorm:"primaryKey"`
	TenantId string
}

func (groupDirectory) TableName() string { return "iam_scim_directories" }

type groupUser struct {
	ID          string `gorm:"primaryKey;size:36;uniqueIndex:idx_scim_user_scope"`
	DirectoryID uint   `gorm:"uniqueIndex:idx_scim_user_scope"`
	TenantId    string `gorm:"size:128;uniqueIndex:idx_scim_user_scope"`
}

func (groupUser) TableName() string { return "iam_scim_users" }

type scimGroup struct {
	ID          string `gorm:"primaryKey;size:36;uniqueIndex:idx_scim_group_scope"`
	DirectoryID uint   `gorm:"not null;uniqueIndex:idx_scim_group_scope;uniqueIndex:idx_scim_group_name;uniqueIndex:idx_scim_group_ext,where:external_id <> ''"`
	TenantId    string `gorm:"not null;size:128;index;uniqueIndex:idx_scim_group_scope"`
	DisplayName string `gorm:"not null;size:256;uniqueIndex:idx_scim_group_name"`
	ExternalID  string `gorm:"not null;size:512;uniqueIndex:idx_scim_group_ext,where:external_id <> ''"`
	Version     int64  `gorm:"not null"`
	CreatedAt   time.Time
	UpdatedAt   time.Time
	Directory   *groupDirectory `gorm:"foreignKey:DirectoryID,TenantId;references:ID,TenantId;constraint:OnDelete:CASCADE"`
}

func (scimGroup) TableName() string { return "iam_scim_groups" }

type scimGroupMember struct {
	GroupID     string     `gorm:"primaryKey;size:36"`
	UserID      string     `gorm:"primaryKey;size:36;index"`
	DirectoryID uint       `gorm:"not null"`
	TenantId    string     `gorm:"not null;size:128;index"`
	Group       *scimGroup `gorm:"foreignKey:GroupID,DirectoryID,TenantId;references:ID,DirectoryID,TenantId;constraint:OnDelete:CASCADE"`
	User        *groupUser `gorm:"foreignKey:UserID,DirectoryID,TenantId;references:ID,DirectoryID,TenantId;constraint:OnDelete:CASCADE"`
}

func (scimGroupMember) TableName() string { return "iam_scim_group_members" }

func NewScimGroupMigration() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270622000203",
		Migrate: func(db *gorm.DB) error {
			create := func(tx *gorm.DB) error {
				m := tx.Migrator()
				if !m.HasIndex(&groupUser{}, "idx_scim_user_scope") {
					if err := m.CreateIndex(&groupUser{}, "idx_scim_user_scope"); err != nil {
						return err
					}
				}
				for _, table := range []any{&scimGroup{}, &scimGroupMember{}} {
					if m.HasTable(table) {
						continue
					}
					if err := m.CreateTable(table); err != nil {
						return err
					}
				}
				return versionScimUserRemoval(tx)
			}
			if _, open := db.Statement.ConnPool.(gorm.TxCommitter); db.Dialector.Name() != "postgres" || open {
				return db.Transaction(create)
			}
			ctx, cancel := context.WithTimeout(db.Statement.Context, time.Minute)
			defer cancel()
			return rdb.AlterBusyTables(ctx, db, rdb.ShareRowExclusive, []string{
				`"user-management".iam_scim_directories`, `"user-management".iam_scim_users`,
			}, create)
		},
	}
}

// Identity deletion also removes the SCIM user. Advance surviving groups
// before the foreign key cascades erase the membership evidence.
func versionScimUserRemoval(tx *gorm.DB) error {
	const bump = `UPDATE iam_scim_groups SET version = version + 1, updated_at = CURRENT_TIMESTAMP
		WHERE id IN (SELECT group_id FROM iam_scim_group_members WHERE user_id = OLD.id);`
	if tx.Dialector.Name() == "sqlite" {
		return tx.Exec(`CREATE TRIGGER IF NOT EXISTS scim_user_removal BEFORE DELETE ON iam_scim_users
			FOR EACH ROW BEGIN ` + bump + ` END`).Error
	}
	if err := tx.Exec(`CREATE OR REPLACE FUNCTION "user-management".scim_user_removal()
		RETURNS trigger LANGUAGE plpgsql SET search_path = pg_catalog, "user-management", pg_temp
		AS $$ BEGIN
			-- In one order, or two users of the same groups deleted at once deadlock.
			PERFORM 1 FROM iam_scim_groups WHERE id IN (SELECT group_id FROM iam_scim_group_members WHERE user_id = OLD.id)
				ORDER BY id FOR NO KEY UPDATE;
			` + bump + ` RETURN OLD; END; $$`).Error; err != nil {
		return err
	}
	return tx.Exec(`CREATE OR REPLACE TRIGGER scim_user_removal BEFORE DELETE ON "user-management".iam_scim_users
		FOR EACH ROW EXECUTE FUNCTION "user-management".scim_user_removal()`).Error
}
