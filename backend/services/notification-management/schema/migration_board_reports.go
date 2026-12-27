// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewBoardReportsSchema())

// NewBoardReportsSchema adds the two tables of scheduled board reports. They start empty, and stay
// empty until an operator enables reports for a tenant and a member of it saves one.
//
//   - uix_board_reports_tenant_slot is the tenant's limit: a report holds one of a fixed number of
//     slots, so two saves at once cannot both take the last one.
//   - board_report_recipients holds personal data (addresses). Both tables carry tenant_id, so the
//     catalog-driven purge erases them with the tenant.
//
// Every statement is IF NOT EXISTS: migrations replay from the top after a failure.
func NewBoardReportsSchema() *gormigrate.Migration {
	const reports = `"notification-management".board_reports`
	const recipients = `"notification-management".board_report_recipients`
	statements := []string{
		`CREATE TABLE IF NOT EXISTS ` + reports + ` (
			id bigserial PRIMARY KEY,
			created_at timestamp with time zone NOT NULL,
			updated_at timestamp with time zone NOT NULL,
			tenant_id varchar(128) NOT NULL,
			token varchar(128) NOT NULL,
			slot smallint NOT NULL,
			name varchar(256) NOT NULL,
			dashboard_id bigint NOT NULL,
			dashboard_token varchar(128) NOT NULL,
			channel_id bigint NOT NULL,
			owner varchar(320) NOT NULL,
			permission varchar(36) NOT NULL,
			permission_expires_at timestamp with time zone NOT NULL,
			cron varchar(128) NOT NULL,
			time_zone varchar(64) NOT NULL,
			window_days smallint NOT NULL,
			paused_at timestamp with time zone,
			pause_reason varchar(32)
		);`,
		`CREATE UNIQUE INDEX IF NOT EXISTS uix_board_reports_tenant_token ON ` + reports + ` (tenant_id, token);`,
		`CREATE UNIQUE INDEX IF NOT EXISTS uix_board_reports_tenant_slot ON ` + reports + ` (tenant_id, slot);`,
		`CREATE TABLE IF NOT EXISTS ` + recipients + ` (
			id bigserial PRIMARY KEY,
			tenant_id varchar(128) NOT NULL,
			report_id bigint NOT NULL,
			email varchar(320) NOT NULL,
			stopped_at timestamp with time zone,
			removed_at timestamp with time zone
		);`,
		`CREATE UNIQUE INDEX IF NOT EXISTS uix_board_report_recipients_report_email ON ` + recipients + ` (tenant_id, report_id, email);`,
	}
	return &gormigrate.Migration{
		ID: "20270601000152",
		Migrate: func(tx *gorm.DB) error {
			for _, stmt := range statements {
				if err := tx.Exec(stmt).Error; err != nil {
					return err
				}
			}
			return nil
		},
		Rollback: func(tx *gorm.DB) error {
			return tx.Exec(`DROP TABLE IF EXISTS ` + recipients + `, ` + reports + `;`).Error
		},
	}
}
