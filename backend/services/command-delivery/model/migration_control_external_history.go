// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewControlExternalHistorySchema())

type externalHistorySnapshot struct {
	TenantId, State                                          string
	PlacementGroup, PlacementEpoch, ErasureEpoch, Generation int64
}

func (externalHistorySnapshot) ddl() string {
	return `CREATE TABLE IF NOT EXISTS "command-delivery".control_external_route_history (
 tenant_id varchar(128) NOT NULL CHECK (length(btrim(tenant_id)) > 0),
 placement_group bigint NOT NULL CHECK (placement_group >= 0),
 placement_epoch bigint NOT NULL CHECK (placement_epoch >= 0),
 erasure_epoch bigint NOT NULL CHECK (erasure_epoch >= 0),
 state varchar(16) NOT NULL CHECK (state IN ('UNKNOWN','CLEAN','EXPOSED')),
 generation bigint NOT NULL CHECK (generation > 0),
 PRIMARY KEY (tenant_id, placement_group, placement_epoch, erasure_epoch)
)`
}

// NewControlExternalHistorySchema leaves every existing tenant UNKNOWN. No scan,
// reference or lock on commands can establish the absence of past grants.
func NewControlExternalHistorySchema() *gormigrate.Migration {
	return commandMigrationV20("20270415000001", func(tx *gorm.DB) error {
		for _, ddl := range []string{externalHistorySnapshot{}.ddl(),
			`LOCK TABLE "command-delivery".control_external_route_history IN SHARE ROW EXCLUSIVE MODE`,
			`COMMENT ON TABLE "command-delivery".control_external_route_history IS
 'Missing history is UNKNOWN. CLEAN requires monotonic purge epochs per tenant token in user-management and qualified writers since creation.'`} {
			if err := tx.Exec(ddl).Error; err != nil {
				return err
			}
		}
		return checkExternalHistory(tx)
	})
}

func checkExternalHistory(tx *gorm.DB) error {
	return checkControlTable(tx, "control_external_route_history", "2c3c816065f7523fb5edbefbcdee440735f9a51df4260ff0de2eb0c49ee77a3b")
}
