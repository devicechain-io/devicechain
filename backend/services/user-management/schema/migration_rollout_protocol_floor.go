// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewRolloutProtocolFloorMigration())

// The control store owns the shared ledger. These two snapshots freeze the
// schema as first shipped, independent of core/rolloutfence's live records.
type rolloutProtocolFloorSnapshot struct {
	Instance string `gorm:"primaryKey"`
	Area     string `gorm:"primaryKey"`
	Level    int64  `gorm:"not null;check:chk_rollout_protocol_floors_level,level > 0"`
}

func (rolloutProtocolFloorSnapshot) TableName() string { return "rollout_protocol_floors" }

type rolloutProtocolAdvertisementSnapshot struct {
	Instance    string `gorm:"primaryKey"`
	Area        string `gorm:"primaryKey"`
	PodUID      string `gorm:"primaryKey"`
	Incarnation string `gorm:"primaryKey"`
	ImageDigest string `gorm:"not null"`
	Level       int64  `gorm:"not null;check:chk_rollout_protocol_advertisements_level,level > 0"`
	LastSeen    int64  `gorm:"not null;check:chk_rollout_protocol_advertisements_last_seen,last_seen > 0"`
}

func (rolloutProtocolAdvertisementSnapshot) TableName() string {
	return "rollout_protocol_advertisements"
}

// NewRolloutProtocolFloorMigration adds empty tables without changing anything
// a released pod reads or writes. Replay preserves committed floors and heartbeats.
func NewRolloutProtocolFloorMigration() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20261204000000",
		Migrate: func(tx *gorm.DB) error {
			return tx.AutoMigrate(&rolloutProtocolFloorSnapshot{}, &rolloutProtocolAdvertisementSnapshot{})
		},
	}
}
