// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewX509CrlSourcesSchema())

// NewX509CrlSourcesSchema adds the addresses a trust anchor's revocation lists are fetched from.
// The foreign key cascades, so a pod of the previous release, which does not know the table, can
// still delete an anchor.
func NewX509CrlSourcesSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270601000022",
		Migrate: func(tx *gorm.DB) error {
			for _, ddl := range []string{
				`CREATE TABLE IF NOT EXISTS "device-management".device_revocation_list_sources (
					trust_anchor_id bigint NOT NULL,
					url varchar(2048) NOT NULL,
					tenant_id varchar(128) NOT NULL,
					issuer_chain_pem text NOT NULL,
					refresh_seconds integer NOT NULL,
					next_fetch_at timestamptz NOT NULL,
					last_attempt_at timestamptz,
					last_success_at timestamptz,
					last_error varchar(512),
					created_at timestamptz,
					updated_at timestamptz,
					CONSTRAINT device_revocation_list_sources_pkey PRIMARY KEY (trust_anchor_id, url),
					CONSTRAINT fk_device_revocation_list_sources_anchor FOREIGN KEY (trust_anchor_id)
						REFERENCES "device-management".device_trust_anchors (id) ON DELETE CASCADE
				)`,
				`CREATE INDEX IF NOT EXISTS idx_device_revocation_list_sources_tenant
					ON "device-management".device_revocation_list_sources (tenant_id)`,
			} {
				if err := tx.Exec(ddl).Error; err != nil {
					return err
				}
			}
			return nil
		},
	}
}
