// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewControlAdmissionPolicySchema())

func NewControlAdmissionPolicySchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20261203161203",
		Migrate: func(tx *gorm.DB) error {
			return tx.Exec(`CREATE TABLE IF NOT EXISTS iam_control_admission_policy_revisions (
				tenant_id varchar(128) NOT NULL,
				revision bigint NOT NULL CHECK (revision > 0),
				requested varchar(16) NOT NULL CHECK (requested IN ('INHERIT', 'SHADOW')),
				actor varchar(256) NOT NULL,
				reason varchar(1024) NOT NULL,
				created_at timestamptz NOT NULL,
				PRIMARY KEY (tenant_id, revision)
			)`).Error
		},
		Rollback: func(tx *gorm.DB) error {
			return tx.Exec(`DROP TABLE IF EXISTS iam_control_admission_policy_revisions`).Error
		},
	}
}
