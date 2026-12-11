// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"errors"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewEffectPermitsSchema())

// NewEffectPermitsSchema adds the device-management permit receipts. The literal
// DDL is this migration's snapshot. tenant_id makes the table directly sweepable
// by the existing tenant purge catalog, even on a pod that predates the table.
func NewEffectPermitsSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270212000000",
		Migrate: func(tx *gorm.DB) error {
			if tx.Dialector.Name() != "postgres" {
				return nil
			}
			if err := tx.Exec(effectPermitsTable).Error; err != nil {
				return err
			}
			return tx.Exec(effectPermitsOwnerIndex).Error
		},
		Rollback: func(*gorm.DB) error {
			return errors.New("effect permits hold exclusion evidence and cannot be rolled back")
		},
	}
}

const effectPermitsTable = `CREATE TABLE IF NOT EXISTS "device-management".effect_permits (
    tenant_id character varying(128) NOT NULL,
    tenant_epoch timestamp with time zone NOT NULL,
    effect_id character varying(128) NOT NULL,
    device_id bigint NOT NULL,
    device_token character varying(128) NOT NULL,
    device_generation bigint NOT NULL,
    request_hash bytea NOT NULL,
    writer character varying(128) NOT NULL,
    point character varying(128) NOT NULL,
    state text NOT NULL,
    owner character varying(128) NOT NULL,
    generation bigint NOT NULL,
    evidence_kind text NOT NULL,
    evidence_ref text NOT NULL,
    created_at timestamp with time zone NOT NULL,
    PRIMARY KEY (tenant_id, tenant_epoch, effect_id),
    CONSTRAINT effect_permits_request_hash CHECK (octet_length(request_hash) = 32),
    CONSTRAINT effect_permits_state CHECK (
        (state = 'contended' AND owner = '' AND generation = 0)
        OR (state IN ('reserved', 'exposed', 'released') AND owner <> '' AND generation > 0)
    )
)`

const effectPermitsOwnerIndex = `CREATE UNIQUE INDEX IF NOT EXISTS effect_permits_one_device
    ON "device-management".effect_permits (tenant_id, tenant_epoch, device_id)
    WHERE state IN ('reserved', 'exposed')`
