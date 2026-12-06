// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

func NewReplayQuotaRegistrationSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20261205120000",
		Migrate: func(tx *gorm.DB) error {
			return tx.Exec(`CREATE TABLE IF NOT EXISTS "event-management".replay_quota_registrations (
				tenant_id varchar(128) NOT NULL, holder varchar(200) NOT NULL, scope varchar(64) NOT NULL,
				PRIMARY KEY (tenant_id, holder, scope))`).Error
		},
	}
}

var _ = MigrationChain.Register(NewReplayQuotaRegistrationSchema())
