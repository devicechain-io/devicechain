// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewDashboardNotesSchema())

// dashboardNotesStatements is the table this migration adds, written out literally: the DDL IS
// the snapshot, as for the shares migration.
//
//   - dashboard_id cascades from dashboards, so a note never outlives its dashboard, also when a
//     pod of the previous release (which knows no notes) deletes the dashboard.
//   - A note is about the whole dashboard (no device) or about one device, named by its token and
//     pinned by its row id.
//   - ends_at is null for a note about a moment.
//   - idx_dashboard_notes_dashboard serves the one read there is, and the cascade.
var dashboardNotesStatements = []string{
	`CREATE TABLE IF NOT EXISTS "dashboard-management".dashboard_notes (
		tenant_id varchar(128) NOT NULL,
		id varchar(36) NOT NULL PRIMARY KEY,
		dashboard_id bigint NOT NULL
			REFERENCES "dashboard-management".dashboards (id) ON DELETE CASCADE,
		device_token varchar(128),
		device_id bigint,
		starts_at timestamptz NOT NULL,
		ends_at timestamptz,
		body varchar(500) NOT NULL,
		author varchar(256) NOT NULL,
		created_at timestamptz NOT NULL,
		updated_at timestamptz NOT NULL,
		CONSTRAINT ck_dashboard_notes_range CHECK (ends_at IS NULL OR ends_at > starts_at),
		CONSTRAINT ck_dashboard_notes_device CHECK ((device_token IS NULL) = (device_id IS NULL))
	);`,
	`CREATE INDEX IF NOT EXISTS idx_dashboard_notes_dashboard ` +
		`ON "dashboard-management".dashboard_notes (dashboard_id, starts_at DESC);`,
}

// NewDashboardNotesSchema adds dashboard_notes: the notes people pin to a time on a dashboard's
// charts. It starts empty and carries a tenant column, so the tenant purge of this release and of
// the previous one sweeps it.
//
// Re-runnable (IF NOT EXISTS), as migrations run with UseTransaction:false and replay from the
// top after a failure.
func NewDashboardNotesSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270601000141",
		Migrate: func(tx *gorm.DB) error {
			for _, stmt := range dashboardNotesStatements {
				if err := tx.Exec(stmt).Error; err != nil {
					return err
				}
			}
			return nil
		},
		Rollback: func(tx *gorm.DB) error {
			return tx.Exec(`DROP TABLE IF EXISTS "dashboard-management".dashboard_notes;`).Error
		},
	}
}
