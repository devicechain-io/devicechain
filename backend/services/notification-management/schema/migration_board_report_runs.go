// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewBoardReportRunsSchema())

// NewBoardReportRunsSchema adds what sending a board report on its schedule needs.
//
//   - uix_board_report_runs_firing makes one firing of a report one run, however many replicas
//     plan it.
//   - uix_board_report_deliveries_run_email makes one mail of it for each person.
//   - board_report_deliveries holds personal data (addresses). Both tables carry tenant_id, so the
//     catalog-driven purge erases them with the tenant.
//
// Every statement is IF NOT EXISTS: migrations replay from the top after a failure.
func NewBoardReportRunsSchema() *gormigrate.Migration {
	const runs = `"notification-management".board_report_runs`
	const deliveries = `"notification-management".board_report_deliveries`
	statements := []string{
		`ALTER TABLE "notification-management".board_reports
			ADD COLUMN IF NOT EXISTS next_fire_at timestamp with time zone;`,
		`CREATE TABLE IF NOT EXISTS ` + runs + ` (
			id bigserial PRIMARY KEY,
			created_at timestamp with time zone NOT NULL,
			tenant_id varchar(128) NOT NULL,
			report_id bigint NOT NULL,
			scheduled_for timestamp with time zone NOT NULL,
			status varchar(16) NOT NULL,
			reason varchar(32),
			attempts smallint NOT NULL DEFAULT 0,
			next_attempt_at timestamp with time zone,
			finished_at timestamp with time zone
		);`,
		`CREATE UNIQUE INDEX IF NOT EXISTS uix_board_report_runs_firing ON ` + runs + ` (tenant_id, report_id, scheduled_for);`,
		`CREATE INDEX IF NOT EXISTS idx_board_report_runs_due ON ` + runs + ` (tenant_id, next_attempt_at) WHERE next_attempt_at IS NOT NULL;`,
		`CREATE TABLE IF NOT EXISTS ` + deliveries + ` (
			id bigserial PRIMARY KEY,
			tenant_id varchar(128) NOT NULL,
			run_id bigint NOT NULL,
			email varchar(320) NOT NULL,
			status varchar(16) NOT NULL,
			reason varchar(32),
			message_id varchar(64) NOT NULL,
			attempted_at timestamp with time zone
		);`,
		`CREATE UNIQUE INDEX IF NOT EXISTS uix_board_report_deliveries_run_email ON ` + deliveries + ` (tenant_id, run_id, email);`,
	}
	return &gormigrate.Migration{
		ID: "20270601000154",
		Migrate: func(tx *gorm.DB) error {
			for _, stmt := range statements {
				if err := tx.Exec(stmt).Error; err != nil {
					return err
				}
			}
			return nil
		},
		Rollback: func(tx *gorm.DB) error {
			return tx.Exec(`DROP TABLE IF EXISTS ` + deliveries + `, ` + runs + `;`).Error
		},
	}
}
