// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewProjectionAffinitySchema())

// ProjectionAffinityMigrationID is the ID of NewProjectionAffinitySchema. Exported so the
// affinity package's tests can name the migration they replay without restating it.
const ProjectionAffinityMigrationID = "20261204120000"

// projectionAffinityDDL is this migration's frozen snapshot: the literal statements, not a
// struct that a later model could retarget. Each is individually re-runnable, because
// migrations run with UseTransaction:false and replay from the top after a failure.
//
// The tables are created EMPTY on every install, whatever projection.deviceAffinity says.
// Nothing reads or writes them while the switch is off, and v1.12's tenant purge already
// classifies all eight (core/tenantpurge exempt.go), so a v1.12 purge worker still running
// beside a v1.13 pod in a rolling upgrade sees a classified catalog rather than refusing every
// purge over an unknown table. A v1.12 device-state pod starts against this schema too: it
// never touches these tables, and gormigrate's unknown-ID validation is off (core/rdb).
//
// Keys carry routing_version so a future bucket count can live beside v1 during its drain.
// A lease holds owner and expiry together or neither (released); its generation is never
// reset, so a fence comparing generations can never be fooled by a re-created row.
var projectionAffinityDDL = []string{
	`CREATE TABLE IF NOT EXISTS "device-state".projection_affinity_bootstrap (
		singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
		instance_id text NOT NULL,
		protocol_version integer NOT NULL,
		routing_version integer NOT NULL,
		bucket_count integer NOT NULL CHECK (bucket_count > 0),
		topology jsonb NOT NULL,
		source_positions jsonb NOT NULL,
		created_at timestamptz NOT NULL DEFAULT now()
	)`,
	`CREATE TABLE IF NOT EXISTS "device-state".projection_affinity_worker_leases (
		worker_id text PRIMARY KEY,
		capacity integer NOT NULL CHECK (capacity >= 0),
		expires_at timestamptz NOT NULL,
		updated_at timestamptz NOT NULL DEFAULT now()
	)`,
	`CREATE TABLE IF NOT EXISTS "device-state".projection_affinity_bucket_leases (
		routing_version integer NOT NULL,
		bucket integer NOT NULL CHECK (bucket >= 0),
		owner_id text,
		generation bigint NOT NULL CHECK (generation > 0),
		expires_at timestamptz,
		updated_at timestamptz NOT NULL DEFAULT now(),
		PRIMARY KEY (routing_version, bucket),
		CHECK ((owner_id IS NULL) = (expires_at IS NULL))
	)`,
	`CREATE TABLE IF NOT EXISTS "device-state".projection_affinity_relay_leases (
		source_stream text PRIMARY KEY,
		owner_id text,
		generation bigint NOT NULL CHECK (generation > 0),
		expires_at timestamptz,
		updated_at timestamptz NOT NULL DEFAULT now(),
		CHECK ((owner_id IS NULL) = (expires_at IS NULL))
	)`,
	`CREATE TABLE IF NOT EXISTS "device-state".projection_affinity_relay_progress (
		source_stream text PRIMARY KEY,
		window_first_seq bigint NOT NULL CHECK (window_first_seq > 0),
		window_last_seq bigint NOT NULL,
		committed_seq bigint NOT NULL CHECK (committed_seq >= 0),
		updated_at timestamptz NOT NULL DEFAULT now(),
		CHECK (window_last_seq >= window_first_seq)
	)`,
	`CREATE TABLE IF NOT EXISTS "device-state".projection_affinity_bucket_checkpoints (
		routing_version integer NOT NULL,
		bucket integer NOT NULL CHECK (bucket >= 0),
		stream_seq bigint NOT NULL CHECK (stream_seq >= 0),
		updated_at timestamptz NOT NULL DEFAULT now(),
		PRIMARY KEY (routing_version, bucket)
	)`,
	`CREATE TABLE IF NOT EXISTS "device-state".projection_affinity_source_dedup (
		source_stream text NOT NULL,
		source_seq bigint NOT NULL CHECK (source_seq > 0),
		member_index integer NOT NULL CHECK (member_index >= 0),
		tenant_id varchar(128) NOT NULL,
		routing_version integer NOT NULL,
		bucket integer NOT NULL CHECK (bucket >= 0),
		applied_at timestamptz NOT NULL DEFAULT now(),
		PRIMARY KEY (source_stream, source_seq, member_index)
	)`,
	`CREATE INDEX IF NOT EXISTS idx_projection_affinity_source_dedup_tenant
		ON "device-state".projection_affinity_source_dedup (tenant_id)`,
	`CREATE TABLE IF NOT EXISTS "device-state".projection_affinity_source_dispositions (
		source_stream text NOT NULL,
		source_seq bigint NOT NULL CHECK (source_seq > 0),
		member_index integer NOT NULL CHECK (member_index >= 0),
		tenant_id varchar(128) NOT NULL,
		disposition text NOT NULL,
		detail text,
		recorded_at timestamptz NOT NULL DEFAULT now(),
		PRIMARY KEY (source_stream, source_seq, member_index)
	)`,
	`CREATE INDEX IF NOT EXISTS idx_projection_affinity_source_dispositions_tenant
		ON "device-state".projection_affinity_source_dispositions (tenant_id)`,
}

// NewProjectionAffinitySchema appends the projection-affinity control tables (empty).
// PostgreSQL only: the chain never runs on SQLite, and a dialect that cannot take this DDL fails
// here, loudly, rather than skipping it.
func NewProjectionAffinitySchema() *gormigrate.Migration {
	return &gormigrate.Migration{ID: ProjectionAffinityMigrationID, Migrate: func(tx *gorm.DB) error {
		for _, stmt := range projectionAffinityDDL {
			if err := tx.Exec(stmt).Error; err != nil {
				return err
			}
		}
		return nil
	}}
}
