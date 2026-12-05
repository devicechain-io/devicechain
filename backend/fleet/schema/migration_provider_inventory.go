// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(&gormigrate.Migration{
	ID: "20261205120000",
	Migrate: func(tx *gorm.DB) error {
		// Literal DDL snapshots the Preview inventory independently of the live model.
		for _, ddl := range []string{
			`CREATE TABLE IF NOT EXISTS provider_projects (
				id text PRIMARY KEY
			)`,
			`CREATE TABLE IF NOT EXISTS provider_project_grants (
				project_id text REFERENCES provider_projects (id),
				issuer text,
				subject text,
				permission text,
				PRIMARY KEY (project_id, issuer, subject, permission)
			)`,
			`CREATE TABLE IF NOT EXISTS provider_clusters (
				id text PRIMARY KEY,
				project_id text NOT NULL REFERENCES provider_projects (id),
				registered_enrollment_uid text NOT NULL,
				current_enrollment_uid text NOT NULL DEFAULT '',
				enrollment_verified boolean NOT NULL DEFAULT false,
				connected boolean NOT NULL DEFAULT false,
				checked_at timestamptz,
				UNIQUE (project_id, id)
			)`,
			`CREATE TABLE IF NOT EXISTS provider_instances (
				id text PRIMARY KEY,
				project_id text NOT NULL,
				cluster_id text NOT NULL,
				enrollment_uid text NOT NULL,
				instance_name text NOT NULL,
				instance_uid text,
				adopted boolean NOT NULL DEFAULT false,
				deleting boolean NOT NULL DEFAULT false,
				generation bigint NOT NULL DEFAULT 0,
				observed_at timestamptz,
				spec jsonb,
				status jsonb,
				FOREIGN KEY (project_id, cluster_id) REFERENCES provider_clusters (project_id, id),
				UNIQUE (cluster_id, enrollment_uid, instance_uid)
			)`,
			`CREATE INDEX IF NOT EXISTS ix_provider_instances_project_id ON provider_instances (project_id, id)`,
		} {
			if err := tx.Exec(ddl).Error; err != nil {
				return err
			}
		}
		return nil
	},
})
