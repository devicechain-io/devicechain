// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(newDashboardShareLinkMigration())

type shareLinkSnapshot struct {
	TenantId         string         `gorm:"size:128;not null;index"`
	ID               string         `gorm:"primaryKey;size:36"`
	Digest           []byte         `gorm:"not null;uniqueIndex"`
	KeyVersion       int            `gorm:"not null"`
	DashboardID      uint           `gorm:"not null;index"`
	VersionID        uint           `gorm:"not null"`
	Version          int32          `gorm:"not null"`
	CustomerID       string         `gorm:"not null;size:32"`
	CustomerToken    string         `gorm:"not null;size:128"`
	IssuerID         uint           `gorm:"not null"`
	IssuerGeneration int64          `gorm:"not null"`
	Payload          datatypes.JSON `gorm:"not null"`
	Manifest         datatypes.JSON `gorm:"not null"`
	CreatedAt        time.Time      `gorm:"not null"`
	ExpiresAt        time.Time      `gorm:"not null"`
	RevokedAt        *time.Time
}

func (shareLinkSnapshot) TableName() string { return "dashboard_share_links" }

type shareLinkAuditSnapshot struct {
	TenantId    string    `gorm:"size:128;not null;index"`
	ID          uint      `gorm:"primaryKey"`
	LinkID      string    `gorm:"not null;size:36;index"`
	DashboardID uint      `gorm:"not null"`
	CustomerID  string    `gorm:"not null;size:32"`
	VersionID   uint      `gorm:"not null"`
	Actor       string    `gorm:"not null;size:256"`
	Action      string    `gorm:"not null;size:16"`
	Reason      string    `gorm:"not null;size:128"`
	CreatedAt   time.Time `gorm:"not null"`
}

func (shareLinkAuditSnapshot) TableName() string { return "dashboard_share_link_audits" }

func newDashboardShareLinkMigration() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20261204090000",
		Migrate: func(tx *gorm.DB) error {
			return tx.Transaction(func(tx *gorm.DB) error {
				if err := tx.AutoMigrate(&shareLinkSnapshot{}, &shareLinkAuditSnapshot{}); err != nil {
					return err
				}
				for _, statement := range shareLinkRevocationTriggers {
					if err := tx.Exec(statement).Error; err != nil {
						return err
					}
				}
				return nil
			})
		},
	}
}

// Existing dashboard writers replace the whole share list under the dashboard
// lock. The deferred trigger sees the committed list, so replacing a retained
// share is harmless and removing a share revokes links in the same transaction.
// Database-side revocation also covers pods from the previous release.
var shareLinkRevocationTriggers = []string{
	`CREATE OR REPLACE FUNCTION "dashboard-management".revoke_removed_dashboard_shares() RETURNS trigger
	 LANGUAGE plpgsql AS $$
	 DECLARE
	   removed_dashboard bigint;
	   removed_customer varchar(128);
	   removed_tenant varchar(128);
	   reason_text varchar(128);
	   revoked_time timestamptz := statement_timestamp();
	 BEGIN
	   removed_tenant := OLD.tenant_id;
	   IF TG_TABLE_NAME = 'dashboards' THEN
	     removed_dashboard := OLD.id;
	   ELSE
	     IF OLD.anchor_kind <> 'customer' THEN RETURN NULL; END IF;
	     removed_dashboard := OLD.dashboard_id;
	     removed_customer := OLD.anchor_token;
	     IF EXISTS (
	       SELECT 1 FROM "dashboard-management".dashboard_shares
	       WHERE tenant_id = removed_tenant AND dashboard_id = removed_dashboard
	       AND anchor_kind = 'customer' AND anchor_token = removed_customer
	     ) THEN RETURN NULL; END IF;
	   END IF;
	   IF EXISTS (SELECT 1 FROM "dashboard-management".dashboards
	              WHERE tenant_id = removed_tenant AND id = removed_dashboard AND deleted_at IS NULL) THEN
	     reason_text := 'customer-unshared';
	   ELSE
	     reason_text := 'dashboard-deleted';
	   END IF;
	   WITH revoked AS (
	     UPDATE "dashboard-management".dashboard_share_links SET revoked_at = revoked_time
	     WHERE tenant_id = removed_tenant AND dashboard_id = removed_dashboard AND revoked_at IS NULL
	     AND (removed_customer IS NULL OR customer_token = removed_customer)
	     RETURNING tenant_id, id, dashboard_id, customer_id, version_id
	   )
	   INSERT INTO "dashboard-management".dashboard_share_link_audits
	     (tenant_id, link_id, dashboard_id, customer_id, version_id, actor, action, reason, created_at)
	   SELECT tenant_id, id, dashboard_id, customer_id, version_id, 'system', 'revoked', reason_text, revoked_time
	   FROM revoked;
	   RETURN NULL;
	 END $$`,
	`CREATE OR REPLACE TRIGGER revoke_dashboard_share_links
	 AFTER DELETE ON "dashboard-management".dashboards
	 FOR EACH ROW EXECUTE FUNCTION "dashboard-management".revoke_removed_dashboard_shares()`,
	`DROP TRIGGER IF EXISTS revoke_removed_customer_share_links ON "dashboard-management".dashboard_shares`,
	`CREATE CONSTRAINT TRIGGER revoke_removed_customer_share_links
	 AFTER DELETE ON "dashboard-management".dashboard_shares DEFERRABLE INITIALLY DEFERRED
	 FOR EACH ROW EXECUTE FUNCTION "dashboard-management".revoke_removed_dashboard_shares()`,
}
