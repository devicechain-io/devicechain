// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"fmt"

	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewRolloutFenceOwnershipMigration())

type legacyFenceFloorSnapshot struct {
	Instance string `gorm:"primaryKey"`
	Area     string `gorm:"primaryKey"`
	Level    int64
}

func (legacyFenceFloorSnapshot) TableName() string {
	return `"user-management".rollout_protocol_floors`
}

type legacyFenceAdvertisementSnapshot struct {
	Instance    string `gorm:"primaryKey"`
	Area        string `gorm:"primaryKey"`
	PodUID      string `gorm:"primaryKey"`
	Incarnation string `gorm:"primaryKey"`
	ImageDigest string
	Level       int64
	LastSeen    int64
}

func (legacyFenceAdvertisementSnapshot) TableName() string {
	return `"user-management".rollout_protocol_advertisements`
}

// NewRolloutFenceOwnershipMigration retires empty slice 1 tables created by
// the earlier migration on fresh installs. dcctl installs the private schema
// before the release and moves any existing tables in its owner transaction.
func NewRolloutFenceOwnershipMigration() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20261204010000",
		Migrate: func(db *gorm.DB) error {
			if db.Dialector.Name() != "postgres" {
				return nil
			}
			return db.Transaction(func(tx *gorm.DB) error {
				var provisioned bool
				row := tx.Raw("SELECT to_regnamespace('dc_rollout_fence') IS NOT NULL").Row()
				if err := row.Scan(&provisioned); err != nil || !provisioned {
					return err
				}
				for _, table := range []string{
					legacyFenceFloorSnapshot{}.TableName(), legacyFenceAdvertisementSnapshot{}.TableName(),
				} {
					if err := retireEmptyFenceTable(tx, table); err != nil {
						return err
					}
				}
				return nil
			})
		},
	}
}

func retireEmptyFenceTable(tx *gorm.DB, table string) error {
	var exists bool
	if err := tx.Raw("SELECT to_regclass(?) IS NOT NULL", table).Row().Scan(&exists); err != nil || !exists {
		return err
	}
	lock := "LOCK TABLE " + table + " IN ACCESS EXCLUSIVE MODE"
	if err := tx.Exec(lock).Error; err != nil {
		return err
	}
	var empty bool
	query := "SELECT NOT EXISTS (SELECT FROM " + table + ")"
	if err := tx.Raw(query).Row().Scan(&empty); err != nil {
		return err
	}
	if !empty {
		return fmt.Errorf("rollout fence: %s still holds data; provision the fence owner before migrating", table)
	}
	return tx.Exec("DROP TABLE " + table).Error
}
