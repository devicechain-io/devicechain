// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewControlJournalSchema())

const commandControlPolicyDDL = `CREATE TABLE IF NOT EXISTS control_admission_policies (
	tenant_id varchar(128) PRIMARY KEY,
	requested varchar(16) NOT NULL CHECK (requested IN ('INHERIT', 'SHADOW')),
	effective varchar(16) NOT NULL CHECK (effective = 'SHADOW'),
	revision bigint NOT NULL CHECK (revision >= 0),
	synced_at timestamptz
)`

// NewControlJournalSchema adds the v1.13 shadow policy and journal. Each DDL
// statement is a frozen snapshot and survives replay after an interrupted upgrade.
func NewControlJournalSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20261203161201",
		Migrate: func(tx *gorm.DB) error {
			for _, ddl := range []string{
				commandControlPolicyDDL,
				`CREATE TABLE IF NOT EXISTS control_admission_journal (
					tenant_id varchar(128) NOT NULL,
					stage varchar(32) NOT NULL,
					effect_id varchar(256) NOT NULL,
					attempt bigint NOT NULL,
					point varchar(256) NOT NULL,
					device varchar(128) NOT NULL,
					class varchar(32) NOT NULL,
					kind varchar(16) NOT NULL,
					writer text NOT NULL,
					result varchar(32) NOT NULL,
					reason varchar(32) NOT NULL,
					claim_token varchar(128) NOT NULL,
					observed_at timestamptz,
					valid_until timestamptz,
					generation bigint,
					generation_from varchar(32) NOT NULL,
					mode varchar(16) NOT NULL,
					policy_revision bigint NOT NULL,
					action varchar(16) NOT NULL,
					baseline varchar(32) NOT NULL,
					baseline_reason text NOT NULL,
					PRIMARY KEY (tenant_id, stage, effect_id, attempt, point)
				)`,
			} {
				if err := tx.Exec(ddl).Error; err != nil {
					return err
				}
			}
			return nil
		},
		Rollback: func(tx *gorm.DB) error {
			return tx.Exec(`DROP TABLE IF EXISTS control_admission_journal, control_admission_policies`).Error
		},
	}
}
