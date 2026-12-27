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

var _ = MigrationChain.Register(NewReportPermissionsMigration())

type reportPermissionMembershipRef struct {
	ID uint `gorm:"primarykey"`
}

func (reportPermissionMembershipRef) TableName() string { return "iam_memberships" }

// reportPermission is this migration's snapshot of iam_report_permissions: one member's standing
// agreement that a scheduled board report is read with their rights. It holds no credential.
//
//   - tenant_id is what the tenant purge sweeps the table by.
//   - membership_id CASCADES, so removing the member ends their reports, also when a pod of the
//     previous release removes them.
type reportPermission struct {
	ID        uint `gorm:"primarykey"`
	CreatedAt time.Time

	Token        string                         `gorm:"not null;size:36;uniqueIndex:idx_iam_report_permissions_token"`
	TenantId     string                         `gorm:"not null;size:128;index:idx_iam_report_permissions_tenant"`
	MembershipID uint                           `gorm:"not null;index:idx_iam_report_permissions_membership"`
	Membership   *reportPermissionMembershipRef `gorm:"foreignKey:MembershipID;constraint:OnDelete:CASCADE"`

	Scope               []string `gorm:"type:jsonb;serializer:json"`
	IdentityIncarnation string   `gorm:"not null;size:128"`
	SignInMethod        string   `gorm:"not null;size:16"`
	SecondFactor        bool     `gorm:"not null;default:false"`
	ConnectionID        uint     `gorm:"not null;default:0"`
	LinkID              uint     `gorm:"not null;default:0"`

	ExpiresAt time.Time `gorm:"not null"`
	RevokedAt *time.Time
}

func (reportPermission) TableName() string { return "iam_report_permissions" }

// NewReportPermissionsMigration creates iam_report_permissions. Individually re-runnable:
// AutoMigrate creates the table when it is absent and changes nothing when it is present. The
// foreign key briefly locks iam_memberships, which pods of the previous release are using.
func NewReportPermissionsMigration() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270601000151",
		Migrate: func(db *gorm.DB) error {
			install := func(tx *gorm.DB) error { return tx.AutoMigrate(&reportPermission{}) }
			if db.Dialector.Name() != "postgres" {
				return install(db)
			}
			// Provider bootstrap runs the whole chain in one transaction; keep the DDL inside it.
			if _, open := db.Statement.ConnPool.(gorm.TxCommitter); open {
				return install(db)
			}
			ctx, cancel := context.WithTimeout(db.Statement.Context, time.Minute)
			defer cancel()
			return rdb.AlterBusyTable(ctx, db, `"user-management".`+reportPermissionMembershipRef{}.TableName(), install)
		},
	}
}
