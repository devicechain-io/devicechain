// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewShareLinksSchema())

// shareLinkStatements are the three tables public dashboard share links (Preview) use,
// written out literally: the DDL IS the snapshot, as for the shares migration beside it.
//
// 🔴 EVERY ONE IS CLASSIFIED BY THE PREVIOUS RELEASE'S TENANT PURGE, which is what lets this
// migration land while a v1.13 user-management pod may still run a purge. The two link tables
// carry tenant_id, so that purge sweeps them directly. dashboard_share_budgets carries none and
// v1.13 already ships its exemption (core/tenantpurge/exempt.go): request counters keyed by a
// bucket name, holding no tenant data.
//
//   - dashboard_share_links.digest is unique across the instance: the anonymous credential's
//     keyed digest is the only thing a viewer presents, so it is looked up without a tenant.
//   - idx_dashboard_share_links_dashboard serves the list of a dashboard's links and the
//     revocations by dashboard and by customer.
//   - No foreign keys: a link outlives nothing it names. Each read re-checks the dashboard, the
//     version, the share, the customer, the devices and the issuer, and a deleted dashboard's
//     links are revoked in the delete's own transaction.
var shareLinkStatements = []string{
	`CREATE TABLE IF NOT EXISTS "dashboard-management".dashboard_share_links (
		tenant_id varchar(128) NOT NULL,
		id varchar(36) NOT NULL PRIMARY KEY,
		digest bytea NOT NULL,
		key_id varchar(16) NOT NULL,
		dashboard_id bigint NOT NULL,
		dashboard_token varchar(128) NOT NULL,
		version_id bigint NOT NULL,
		version integer NOT NULL,
		share_since timestamptz NOT NULL,
		customer_id bigint NOT NULL,
		customer_token varchar(128) NOT NULL,
		issuer varchar(256) NOT NULL,
		issuer_grant varchar(64) NOT NULL,
		payload jsonb NOT NULL,
		manifest jsonb NOT NULL,
		created_at timestamptz NOT NULL,
		expires_at timestamptz NOT NULL,
		revoked_at timestamptz,
		revoked_reason varchar(32)
	);`,
	`CREATE UNIQUE INDEX IF NOT EXISTS uq_dashboard_share_links_digest ` +
		`ON "dashboard-management".dashboard_share_links (digest);`,
	`CREATE INDEX IF NOT EXISTS idx_dashboard_share_links_dashboard ` +
		`ON "dashboard-management".dashboard_share_links (tenant_id, dashboard_id, created_at DESC);`,
	`CREATE TABLE IF NOT EXISTS "dashboard-management".dashboard_share_link_audits (
		tenant_id varchar(128) NOT NULL,
		id bigserial PRIMARY KEY,
		link_id varchar(36) NOT NULL,
		dashboard_id bigint NOT NULL,
		customer_token varchar(128) NOT NULL,
		version integer NOT NULL,
		actor varchar(256) NOT NULL,
		action varchar(16) NOT NULL,
		reason varchar(32) NOT NULL,
		created_at timestamptz NOT NULL DEFAULT now()
	);`,
	`CREATE INDEX IF NOT EXISTS idx_dashboard_share_link_audits_link ` +
		`ON "dashboard-management".dashboard_share_link_audits (tenant_id, link_id);`,
	`CREATE TABLE IF NOT EXISTS "dashboard-management".dashboard_share_budgets (
		bucket varchar(160) NOT NULL PRIMARY KEY,
		window_minute bigint NOT NULL,
		spent integer NOT NULL,
		admitted bigint NOT NULL DEFAULT 0,
		throttled bigint NOT NULL DEFAULT 0
	);`,
}

// NewShareLinksSchema adds the share-link tables. They start empty; nothing writes them until
// an operator enables share links for a tenant and an administrator of that tenant issues one.
//
// Re-runnable (IF NOT EXISTS), as migrations run with UseTransaction:false and replay from the
// top after a failure.
func NewShareLinksSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20261206000100",
		Migrate: func(tx *gorm.DB) error {
			for _, stmt := range shareLinkStatements {
				if err := tx.Exec(stmt).Error; err != nil {
					return err
				}
			}
			return nil
		},
		Rollback: func(tx *gorm.DB) error {
			for _, table := range []string{"dashboard_share_budgets", "dashboard_share_link_audits", "dashboard_share_links"} {
				if err := tx.Exec(`DROP TABLE IF EXISTS "dashboard-management".` + table + `;`).Error; err != nil {
					return err
				}
			}
			return nil
		},
	}
}
